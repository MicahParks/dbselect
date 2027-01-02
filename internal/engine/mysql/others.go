package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// Planning a query runs the stored functions in a subquery of one row, and on MariaDB in a derived table and for the
// value of a key, with the rights of whoever plans it where the function is SQL SECURITY INVOKER. Neither server says
// whose query one of its list is. So each is planned only where no name in it leads to a function of an account that is
// neither the one that plans nor one with SUPER. Its text is read as it stands, comments and strings too, and a function
// of the name counts in whatever database it is: what is refused for nothing costs a suggestion, and what is missed runs.

const (
	namedRoutinesSQL = `SELECT ROUTINE_SCHEMA, ROUTINE_NAME, DEFINER, ROUTINE_DEFINITION FROM information_schema.ROUTINES WHERE `
	// A table without its database is the text's own.
	namedTablesSQL = `SELECT TABLE_SCHEMA, TABLE_NAME FROM information_schema.TABLES WHERE `
	viewQuerySQL   = `SELECT VIEW_DEFINITION FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`
	accountsSQL    = `SELECT CURRENT_USER(), 'SELF' UNION ALL SELECT GRANTEE, PRIVILEGE_TYPE FROM information_schema.USER_PRIVILEGES WHERE PRIVILEGE_TYPE IN ('SUPER', ?)`
)

var (
	namesRoutine = inText("ROUTINE_NAME")
	namesTable   = inText("TABLE_NAME") + " AND (TABLE_SCHEMA = ? OR " + inText("TABLE_SCHEMA") + ")"
	// viewCalls finds the functions in a view as the server writes it, where it quotes a stored function's name alone.
	viewCalls = regexp.MustCompile("`((?:[^`]|``)+)`\\(")
)

// inText is the condition that a text has the name: among its words, its first argument, or as it stands, the two after,
// for a name that must be quoted. LIKE compares a name as the server itself does, where é is e, and LOCATE does not.
func inText(name string) string {
	like := func(name, beside string) string {
		for _, c := range []string{"|", "_", "%"} {
			name = "REPLACE(" + name + ", '" + c + "', '|" + c + "')"
		}
		return "? LIKE CONCAT('%" + beside + "', " + name + ", '" + beside + "%') COLLATE utf8mb4_general_ci ESCAPE '|'"
	}
	name = "CONVERT(" + name + " USING utf8mb4)"
	return "(" + like(name, " ") + " OR " + name + " REGEXP '[^0-9A-Za-z_$]' AND (" +
		like("REPLACE("+name+", '`', '``')", "") + " OR " + like("REPLACE("+name+`, '"', '""')`, "") + "))"
}

// theServers are the accounts that the server's own functions are of, which no one signs in to.
var theServers = []string{"mysql.sys@localhost", "mariadb.sys@localhost"}

// wordsOf is every word of a text once, each between spaces. A name may hold letters, digits, _, $, and what is past
// ASCII; it may begin with a digit, and it may follow a number, or a comment's version, with nothing between.
func wordsOf(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool {
		return r < 0x80 && r != '_' && r != '$' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	})
	for _, word := range slices.Clone(words) {
		for i := 1; i < len(word) && i <= len("500000") && word[i-1] >= '0' && word[i-1] <= '9'; i++ {
			words = append(words, word[i:])
		}
		if bare := strings.TrimLeft(word, "0123456789"); bare != word && bare != "" {
			words = append(words, bare, strings.TrimLeft(bare[1:], "0123456789"))
		}
	}
	slices.Sort(words)
	return " " + strings.Join(slices.Compact(words), " ") + " "
}

// body is a text whose names are followed: the query, a view, or a function.
type body struct {
	text, database string
	view           bool
}

// othersCode is why a query of the server's list is not planned. Nil is one that is.
func (d *MySQL) othersCode(ctx context.Context, conn *sql.Conn, q engine.PlannedQuery, query string) error {
	if q.Typed {
		return nil
	}
	refused := func(why string, args ...any) error {
		return &engine.PassedOver{Runs: true, Reason: fmt.Sprintf(why, args...) + ", so it was not planned."}
	}
	// readsAll is the right to read every function.
	readsAll := "SHOW_ROUTINE"
	if d.mariaDB() {
		readsAll = "SELECT"
	}
	trusted := slices.Clone(theServers)
	var self string
	var readers []string
	if err := sqldb.Each(ctx, conn, accountsSQL, []any{readsAll}, func(rows *sql.Rows) error {
		var account, right string
		if err := rows.Scan(&account, &right); err != nil {
			return err
		}
		// A grantee is 'u'@'h', and every other account u@h.
		if at := strings.LastIndex(account, "'@'"); right != "SELF" && at > 0 {
			account = account[1:at] + "@" + account[at+len("'@'"):len(account)-1]
		}
		switch right {
		case readsAll:
			readers = append(readers, account)
		case "SELF":
			self = account
			fallthrough
		default:
			trusted = append(trusted, account)
		}
		return nil
	}); err != nil {
		return err
	}
	seen := map[string]bool{}
	for bodies := []body{{text: query, database: q.GetDatabase()}}; len(bodies) > 0; bodies = bodies[1:] {
		b := bodies[0]
		words := wordsOf(b.text)
		in := []any{words, b.text, b.text}
		var routines []string
		if err := sqldb.Each(ctx, conn, namedRoutinesSQL+namesRoutine, in, func(rows *sql.Rows) error {
			var database, name, definer string
			var definition sql.NullString
			if err := rows.Scan(&database, &name, &definer, &definition); err != nil {
				return err
			}
			routines = append(routines, strings.ToLower(name))
			key := "routine " + quote(database, name)
			switch {
			case !slices.Contains(trusted, definer):
				return refused("Planning it could run the function %s of the account %s with your rights", quote(database, name), definer)
			case slices.Contains(theServers, definer) || seen[key]:
			// It may call with its account's rights what this one is not shown.
			case !definition.Valid || definer != self && !slices.Contains(readers, self):
				return refused("Planning it could run what the function %s calls, which your login may not see", quote(database, name))
			default:
				seen[key] = true
				bodies = append(bodies, body{text: definition.String, database: database})
			}
			return nil
		}); err != nil {
			return err
		}
		if b.view {
			for _, call := range viewCalls.FindAllStringSubmatch(b.text, -1) {
				if name := strings.ReplaceAll(call[1], "``", "`"); !slices.Contains(routines, strings.ToLower(name)) {
					return refused("Planning it could run the function %s, which a view calls and your login may not see", quote(name))
				}
			}
		}
		var tables [][2]string
		if err := sqldb.Each(ctx, conn, namedTablesSQL+namesTable, slices.Concat(in, []any{b.database}, in), func(rows *sql.Rows) error {
			var t [2]string
			if err := rows.Scan(&t[0], &t[1]); err != nil {
				return err
			}
			if key := "table " + quote(t[0], t[1]); !seen[key] {
				seen[key] = true
				tables = append(tables, t)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, t := range tables {
			var definition string
			err := sqldb.Each(ctx, conn, viewQuerySQL, []any{t[0], t[1]}, func(rows *sql.Rows) error {
				var text sql.NullString
				if err := rows.Scan(&text); err != nil {
					return err
				}
				if definition = text.String; definition == "" {
					return refused("It reads the view %s, whose query your login may not read", quote(t[0], t[1]))
				}
				return nil
			})
			if err != nil {
				return err
			}
			if definition != "" {
				bodies = append(bodies, body{text: definition, database: t[0], view: true})
			}
		}
	}
	return nil
}
