package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// onlyRead are the privileges that change nothing, on MySQL and on MariaDB. Any other, one a later version adds among
// them, counts as one that writes: EXECUTE does, since a routine may run with its definer's rights.
var onlyRead = []string{
	"USAGE", "SELECT", "SHOW VIEW", "SHOW DATABASES", "SHOW_ROUTINE", "SHOW CREATE ROUTINE", "PROCESS",
	"REPLICATION CLIENT", "BINLOG MONITOR", "REPLICA MONITOR", "SLAVE MONITOR",
}

var errGrant = errors.New("it has a grant that dbSelect can't read")

// held is one line of SHOW GRANTS.
type held struct {
	// privileges are in upper case, without their columns, and on is what they are on, as the line has it.
	privileges []string
	on         string
	// global is a grant on *.*. Any other but PROXY names a database: a name, or where whole says so a pattern.
	global   bool
	database string
	whole    bool
	// roles are what a line gives in place of privileges, as it has them, to a user and not to another role.
	roles  []string
	toUser bool
	// toEvery is a grant to PUBLIC, and passes one its holder may give to others.
	toEvery bool
	passes  bool
}

// token is a word of a grant, or a name in quotes.
type token struct {
	text   string
	quoted bool
	// at and end are its place in the line.
	at, end int
}

func (t token) is(word string) bool {
	return !t.quoted && strings.EqualFold(t.text, word)
}

// tokens splits a line of SHOW GRANTS. A quote that does not end is an error, and so is a backslash in a string, which
// the session's settings read one way or another.
func tokens(line string) ([]token, error) {
	var out []token
	for i := 0; i < len(line); {
		switch c := line[i]; {
		case c == ' ':
			i++
		case c == '`' || c == '"' || c == '\'':
			var name strings.Builder
			at := i
			for i++; ; i++ {
				if i >= len(line) || c == '\'' && line[i] == '\\' {
					return nil, errGrant
				}
				if line[i] == c {
					if i+1 >= len(line) || line[i+1] != c {
						break
					}
					i++
				}
				name.WriteByte(line[i])
			}
			i++
			out = append(out, token{text: name.String(), quoted: true, at: at, end: i})
		case strings.IndexByte("(),.@*", c) >= 0:
			out = append(out, token{text: line[i : i+1], at: i, end: i + 1})
			i++
		default:
			at := i
			for i < len(line) && strings.IndexByte(" `\"'(),.@*", line[i]) < 0 {
				i++
			}
			out = append(out, token{text: line[at:i], at: at, end: i})
		}
	}
	return out, nil
}

// parseGrant reads a line of SHOW GRANTS, nil for one that gives nothing. An error is a line that may give anything.
func parseGrant(line string) (*held, error) {
	all, err := tokens(line)
	if err != nil {
		return nil, err
	}
	switch {
	case len(all) == 0:
		return nil, errGrant
	case all[0].is("REVOKE") || len(all) > 2 && all[0].is("SET") && all[1].is("DEFAULT") && all[2].is("ROLE"):
		return nil, nil
	case !all[0].is("GRANT"):
		return nil, errGrant
	}
	rest := all[1:]
	// What is given is a list up to ON, or for roles up to TO. A name in quotes is a role's, outside of a list of columns.
	var given [][]token
	depth, start := 0, 0
	end := slices.IndexFunc(rest, func(t token) bool {
		switch {
		case t.is("("):
			depth++
		case t.is(")"):
			depth--
		}
		return depth == 0 && (t.is("ON") || t.is("TO"))
	})
	if end <= 0 {
		return nil, errGrant
	}
	depth = 0
	for i, t := range rest[:end] {
		switch {
		case t.is("("):
			depth++
		case t.is(")"):
			depth--
		case t.is(",") && depth == 0:
			given = append(given, rest[start:i])
			start = i + 1
		}
	}
	given = append(given, rest[start:end])
	g := &held{}
	to := rest[end:]
	if to[0].is("ON") {
		at := slices.IndexFunc(to, func(t token) bool { return t.is("TO") })
		if at < 2 {
			return nil, errGrant
		}
		on := to[1:at]
		to = to[at:]
		g.on = line[on[0].at:on[len(on)-1].end]
		for _, item := range given {
			var words []string
			for _, t := range item {
				if t.is("(") {
					break
				}
				if t.quoted {
					return nil, errGrant
				}
				words = append(words, strings.ToUpper(t.text))
			}
			if len(words) == 0 {
				return nil, errGrant
			}
			g.privileges = append(g.privileges, strings.Join(words, " "))
		}
		// A routine's grant names its kind before it.
		level := on
		for len(level) > 3 && !level[0].quoted && !level[1].is(".") {
			level = level[1:]
		}
		switch {
		case slices.Contains(g.privileges, "PROXY"):
		case len(level) != 3 || !level[1].is("."):
			return nil, errGrant
		case level[0].is("*"):
			g.global = true
		default:
			g.database, g.whole = level[0].text, level[2].is("*")
		}
	} else {
		for _, item := range given {
			g.roles = append(g.roles, line[item[0].at:item[len(item)-1].end])
		}
	}
	if len(to) < 2 {
		return nil, errGrant
	}
	g.toUser = len(to) > 2 && to[2].is("@")
	g.toEvery = to[1].is("PUBLIC")
	for i := 1; i < len(to); i++ {
		if to[i].is("OPTION") && (to[i-1].is("GRANT") || to[i-1].is("ADMIN")) {
			g.passes = true
		}
	}
	return g, nil
}

// writes says what the grant lets its holder do beside reading, empty where that is nothing.
func (g *held) writes() string {
	whose := ""
	if g.toEvery {
		whose = ", which this server gives every login"
	}
	for _, p := range g.privileges {
		switch {
		case p == "PROXY":
			return "it may act as another login"
		case !slices.Contains(onlyRead, p):
			return fmt.Sprintf("it has %s on %s%s", p, g.on, whose)
		}
	}
	switch {
	case g.passes && len(g.roles) > 0:
		return "it may give its role to other logins"
	case g.passes:
		return fmt.Sprintf("it may give its privileges on %s to other logins%s", g.on, whose)
	}
	return ""
}

// covers reports a grant on database as a whole by its very name, which the server then reads before what it gives every
// login there. Another case may be another database.
func (g *held) covers(database string) bool {
	return g.whole && (g.database == database || unescaped.Replace(g.database) == database)
}

// names reports a grant on something in database, or by a pattern that takes it in.
func (g *held) names(database string) bool {
	if g.global || len(g.privileges) == 0 {
		return false
	}
	if !g.whole {
		return strings.EqualFold(g.database, database)
	}
	var pattern strings.Builder
	pattern.WriteString("(?is)^")
	for i := 0; i < len(g.database); i++ {
		switch c := g.database[i]; {
		case c == '%':
			pattern.WriteString(".*")
		case c == '_':
			pattern.WriteString(".")
		case c == '\\' && i+1 < len(g.database):
			i++
			pattern.WriteString(regexp.QuoteMeta(g.database[i : i+1]))
		default:
			pattern.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	matched, err := regexp.MatchString(pattern.String()+"$", database)
	return err == nil && matched
}

// unescaped is a database's name out of the pattern that means it alone.
var unescaped = strings.NewReplacer(`\_`, `_`, `\%`, `%`)

// mayWrite says what the connection's login may do beside reading, empty where that is nothing: by its own grants, by
// those of each role it may turn on, and by what the server gives it that no grant of its lists. What cannot be read
// counts as a write.
func mayWrite(ctx context.Context, conn *sql.Conn, mariadb bool, looked *looked) string {
	own, why := grantsOf(ctx, conn, "SHOW GRANTS")
	if why != "" {
		return why
	}
	var roles []string
	for _, g := range own {
		if g.toUser {
			roles = append(roles, g.roles...)
		}
	}
	if len(roles) > 0 {
		if why := rolesWrite(ctx, conn, mariadb, roles); why != "" {
			return why
		}
	}
	return unlistedWrites(ctx, conn, own, looked)
}

// grantsOf reads what a SHOW GRANTS lists, and says what of it writes.
func grantsOf(ctx context.Context, conn *sql.Conn, show string) ([]*held, string) {
	lines, err := texts(ctx, conn, show)
	if err != nil || len(lines) == 0 {
		return nil, "dbSelect can't read its grants"
	}
	var out []*held
	for _, line := range lines {
		g, err := parseGrant(line)
		if err != nil {
			return nil, err.Error()
		}
		if g == nil {
			continue
		}
		if why := g.writes(); why != "" {
			return nil, why
		}
		out = append(out, g)
	}
	return out, ""
}

// rolesWrite reads the grants of the roles the login may turn on. MySQL lists them under USING. MariaDB lists a role's
// to who holds it only while it is on, so each is turned on in turn, and the one that was on after them.
func rolesWrite(ctx context.Context, conn *sql.Conn, mariadb bool, roles []string) (why string) {
	byRole := func(why string) string {
		if why == "" {
			return ""
		}
		return "by a role, " + why
	}
	if !mariadb {
		_, why := grantsOf(ctx, conn, "SHOW GRANTS FOR CURRENT_USER USING "+strings.Join(roles, ", "))
		return byRole(why)
	}
	const unread = "dbSelect can't read the grants of its roles"
	var was sql.NullString
	if err := conn.QueryRowContext(ctx, "SELECT CURRENT_ROLE()").Scan(&was); err != nil {
		return unread
	}
	back := "SET ROLE NONE"
	if was.Valid {
		back = "SET ROLE " + quote(was.String)
	}
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), back); err != nil && why == "" {
			why = unread
		}
	}()
	for _, role := range roles {
		if _, err := conn.ExecContext(ctx, "SET ROLE "+role); err != nil {
			return unread
		}
		if _, why := grantsOf(ctx, conn, "SHOW GRANTS"); why != "" {
			return byRole(why)
		}
	}
	return ""
}

// from is the condition that a row of the grant tables, by its Host, is for where the session comes from: its address, or
// the name the server found for it, whose address is then not known.
const from = `(Host = '' OR SUBSTRING_INDEX(USER(), '@', -1) LIKE Host OR Host LIKE '%/%'
    OR SUBSTRING_INDEX(USER(), '@', -1) REGEXP '[g-zG-Z]' AND Host REGEXP '^[0-9]')`

// namesake is the condition that a row is for the login's name at another host. The server picks one account of a name
// for a session, and then gives it what every account of the name has on a database, a table, or a routine.
const namesake = `User = LEFT(CURRENT_USER(), CHAR_LENGTH(CURRENT_USER()) - LOCATE('@', REVERSE(CURRENT_USER())))
    AND Host <> SUBSTRING_INDEX(CURRENT_USER(), '@', -1)`

const wholeWrites = `'Y' IN (
    Insert_priv, Update_priv, Delete_priv, Create_priv, Drop_priv, Grant_priv, Index_priv, Alter_priv, Create_tmp_table_priv,
    Lock_tables_priv, Create_view_priv, Create_routine_priv, Alter_routine_priv, Execute_priv, Event_priv, Trigger_priv)`

// unlisted are the grants that reach the login and that no SHOW GRANTS of its own lists, each by the name of what it is
// on. A grant to the user with no name is one to every user: older MariaDB makes one for test.
var unlisted = []struct {
	sql string
	why func(on string) string
}{
	{"SELECT Db FROM mysql.db WHERE User = '' AND " + from + " AND " + wholeWrites + " LIMIT 1", everyLogin},
	{"SELECT Db FROM mysql.db WHERE " + namesake + " AND " + from + " AND " + wholeWrites + " LIMIT 1", nameElsewhere},
	{"SELECT Db FROM mysql.tables_priv WHERE " + namesake + " AND " + from + ` AND
    (LOWER(Table_priv) NOT IN ('', 'select', 'show view', 'select,show view') OR LOWER(Column_priv) NOT IN ('', 'select')) LIMIT 1`, nameElsewhere},
	{"SELECT Db FROM mysql.procs_priv WHERE " + namesake + " AND " + from + " AND LOWER(Proc_priv) NOT IN ('', 'show create routine') LIMIT 1", nameElsewhere},
}

func everyLogin(database string) string {
	return "this server lets every login do more than read in " + quote(database) + ", until an administrator deletes the rows of mysql.db whose User is empty and runs FLUSH PRIVILEGES, on each node of a cluster"
}

func nameElsewhere(database string) string {
	return "its name at another host may do more than read in " + quote(database) + ", and the server gives it the same: a login of another name has none of it"
}

// notListed is for a login that cannot read which of the two it is.
func notListed(database string) string {
	return "the server lets it do more in " + quote(database) + " than its grants list, by a row of mysql.db that an administrator can find: its User is empty, which is every login, or this login's name at another host"
}

// looked remembers the databases found to hold nothing unlisted, each for a while: a server may have thousands, and each
// takes a request or two.
type looked struct {
	mu    sync.Mutex
	own   string
	until map[string]time.Time
}

const lookedFor = 5 * time.Minute

// fresh are the databases to look at, for a login whose own grants are own.
func (l *looked) fresh(own []*held, databases []string) []string {
	var text strings.Builder
	for _, g := range own {
		fmt.Fprintf(&text, "%q %q\n", g.privileges, g.on)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.own != text.String() || l.until == nil {
		l.own, l.until = text.String(), map[string]time.Time{}
	}
	now := time.Now()
	return slices.DeleteFunc(databases, func(d string) bool { return now.Before(l.until[d]) })
}

func (l *looked) reads(database string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.until[database] = time.Now().Add(lookedFor)
}

// openSchemas are open to every login and take no write.
var openSchemas = []string{"information_schema", "performance_schema", "metrics_schema"}

// unlistedWrites says where the server lets the login do more than read by a grant that its own do not list. Only a login
// that reads the grant tables is told. Any other is judged by what it may do: open a database no grant of its own names,
// or change a column in one that they name.
func unlistedWrites(ctx context.Context, conn *sql.Conn, own []*held, looked *looked) string {
	var refused *mysql.MySQLError
	for i, u := range unlisted {
		on, err := texts(ctx, conn, u.sql)
		switch {
		case err == nil && len(on) > 0:
			return u.why(on[0])
		case err == nil:
		case errors.As(err, &refused) && i == 0:
			return judged(ctx, conn, own, looked)
		// 1142, 1143, and 1146: the login may not read the table, or one of its columns, or there is none.
		case refused == nil || !slices.Contains([]uint16{1142, 1143, 1146}, refused.Number):
			return "dbSelect can't read what the server gives it beside its grants"
		}
	}
	return ""
}

func judged(ctx context.Context, conn *sql.Conn, own []*held, looked *looked) string {
	seen, err := texts(ctx, conn, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA")
	if err != nil {
		return "dbSelect can't read which databases it sees"
	}
	// The databases an installation opens to every login, which it may make where they are gone.
	for _, database := range []string{"test", "test_dbselect"} {
		if !slices.Contains(seen, database) {
			seen = append(seen, database)
		}
	}
	// Refused for a database the login has nothing in, though there be none of the name.
	opens := func(database string) bool {
		_, err := conn.ExecContext(ctx, "SHOW CREATE DATABASE "+quote(database))
		var refused *mysql.MySQLError
		return !errors.As(err, &refused) || refused.Number != accessDeniedToDatabase
	}
	// SELECT and SHOW VIEW on the whole server open every database, even where a partial revoke takes mysql away, and on
	// TiDB SHOW DATABASES does too, mysql among them.
	opensAll := slices.ContainsFunc(own, func(g *held) bool {
		return g.global && (slices.Contains(g.privileges, "SELECT") || slices.Contains(g.privileges, "SHOW VIEW") ||
			slices.Contains(g.privileges, "SHOW DATABASES") && opens("mysql"))
	})
	for _, database := range looked.fresh(own, seen) {
		switch {
		case slices.Contains(openSchemas, strings.ToLower(database)):
		case slices.ContainsFunc(own, func(g *held) bool { return g.covers(database) }):
		case opensAll || slices.ContainsFunc(own, func(g *held) bool { return g.names(database) }):
			// A grant on a database is one on each of its tables, so any of them tells.
			tables, err := texts(ctx, conn, "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? LIMIT 1", database)
			if err != nil {
				return notListed(database)
			}
			for _, table := range tables {
				written, err := texts(ctx, conn, "SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND (PRIVILEGES LIKE '%insert%' OR PRIVILEGES LIKE '%update%') LIMIT 1", database, table)
				if err != nil || len(written) > 0 {
					return notListed(database)
				}
			}
		default:
			if opens(database) {
				return notListed(database)
			}
		}
		looked.reads(database)
	}
	return ""
}

// texts are the first column of a query's rows.
func texts(ctx context.Context, conn *sql.Conn, query string, args ...any) ([]string, error) {
	var out []string
	err := sqldb.Each(ctx, conn, query, args, func(rows *sql.Rows) error {
		var text string
		if err := rows.Scan(&text); err != nil {
			return err
		}
		out = append(out, text)
		return nil
	})
	return out, err
}

// notHeld refuses a read-only query on a server that takes no XA transaction, for a login that may write.
func notHeld(why string) error {
	return &engine.NotHeldError{Server: "takes no XA transaction, as a Galera cluster takes none", Login: why}
}
