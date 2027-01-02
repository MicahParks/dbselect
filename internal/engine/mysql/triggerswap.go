package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// triggerText is a CREATE TRIGGER cut around what its replacement writes anew. Its lines stay where they are.
type triggerText struct {
	// create runs to CREATE, and head from there to TRIGGER, OR REPLACE left out: the definer.
	create, head string
	// name and table are the parts of each as written, after a schema where they have one.
	name, table []sqlsplit.Name
	// when is what stands between the two names, and each what follows the table, to ROW.
	when, each string
	// order is FOLLOWS or PRECEDES and the other trigger's name, or empty.
	order, body string
}

func parseTrigger(text string, syntax sqlsplit.Syntax) (triggerText, error) {
	var t triggerText
	wrong := errors.New("a trigger is one statement: CREATE TRIGGER, its name, BEFORE or AFTER, INSERT, UPDATE, or DELETE, ON a table, FOR EACH ROW, and what it does")
	before, rest, found := sqlsplit.CutWord(text, syntax, "CREATE")
	if !found {
		return t, wrong
	}
	t.create = text[:len(text)-len(rest)]
	if len(sqlsplit.Words(before, syntax, 1)) > 0 {
		return t, wrong
	}
	_, rest = sqlsplit.CutLead(rest, syntax, "OR", "REPLACE")
	if t.head, rest, found = sqlsplit.CutWord(rest, syntax, "TRIGGER"); !found {
		return t, wrong
	}
	if lead, after := sqlsplit.CutLead(rest, syntax, "IF", "NOT", "EXISTS"); len(lead) == 3 {
		rest = after
	}
	t.name, rest = sqlsplit.CutName(rest, syntax)
	after, rest, found := sqlsplit.CutWord(rest, syntax, "ON")
	if t.when = after; !found || len(t.name) == 0 || len(t.name) > 2 {
		return t, wrong
	}
	t.table, rest = sqlsplit.CutName(rest, syntax)
	each, body, found := sqlsplit.CutWord(rest, syntax, "ROW")
	if !found || len(t.table) == 0 || len(t.table) > 2 || !strings.EqualFold(strings.Join(sqlsplit.Words(each, syntax, 3), " "), "FOR EACH") {
		return t, wrong
	}
	t.each, t.body = rest[:len(rest)-len(body)], body
	// A label of the body's may be called so, and has no name after it.
	if lead, after := sqlsplit.CutLead(body, syntax, "FOLLOWS", "PRECEDES"); len(lead) == 1 {
		if other, after := sqlsplit.CutName(after, syntax); len(other) == 1 {
			t.order, t.body = lead[0]+" "+quote(other[0].Text), after
		}
	}
	if len(sqlsplit.Tokens(t.body, syntax)) == 0 {
		return t, wrong
	}
	return t, nil
}

// fires is when the trigger fires, in upper case: AFTER INSERT.
func (t triggerText) fires(syntax sqlsplit.Syntax) string {
	return strings.ToUpper(strings.Join(sqlsplit.Words(t.when, syntax, 8), " "))
}

// saysDefiner reports a text that names its definer, or may in a comment the server reads.
func (t triggerText) saysDefiner(syntax sqlsplit.Syntax) bool {
	return len(sqlsplit.Words(t.head, syntax, 1)) > 0 || sqlsplit.HidesCode(t.head, syntax)
}

// onTable is the table the trigger is on, in schema where the text names none.
func (t triggerText) onTable(schema string) string { return within(schema, t.table) }

func within(schema string, name []sqlsplit.Name) string {
	if len(name) == 2 {
		return quote(name[0].Text, name[1].Text)
	}
	return quote(schema, name[0].Text)
}

// making is the statement: or is OR REPLACE, or empty.
func (t triggerText) making(or, schema string) string {
	return t.create + or + t.head + "TRIGGER " + within(schema, t.name) + t.when + "ON " + t.onTable(schema) + t.each + spaced(t.order) + t.body
}

// trying is a trigger of the same kind on the same table that does nothing, and that the server takes where it takes t.
func (t triggerText) trying(schema, name string) string {
	return "CREATE" + t.head + "TRIGGER " + quote(schema, name) + t.when + "ON " + t.onTable(schema) + t.each + spaced(t.order) + " IF FALSE THEN" + t.body + "\n;END IF"
}

func spaced(s string) string {
	if s == "" {
		return ""
	}
	return " " + s
}

// madeTrigger is a trigger as the server has it.
type madeTrigger struct {
	name, fires, definer, mode, charset, collation, created string
}

const madeTriggersSQL = `
SELECT TRIGGER_NAME, CONCAT(ACTION_TIMING, ' ', EVENT_MANIPULATION), DEFINER, SQL_MODE, CHARACTER_SET_CLIENT, COLLATION_CONNECTION, COALESCE(CAST(CREATED AS CHAR), '')
FROM information_schema.TRIGGERS
WHERE EVENT_OBJECT_SCHEMA = ? AND EVENT_OBJECT_TABLE = ?
ORDER BY ACTION_TIMING, EVENT_MANIPULATION, ACTION_ORDER, TRIGGER_NAME`

// madeTriggers are a table's, in the order they fire in.
func madeTriggers(ctx context.Context, conn *sql.Conn, schema, table string) ([]madeTrigger, error) {
	var out []madeTrigger
	err := sqldb.Each(ctx, conn, madeTriggersSQL, []any{schema, table}, func(rows *sql.Rows) error {
		var t madeTrigger
		if err := rows.Scan(&t.name, &t.fires, &t.definer, &t.mode, &t.charset, &t.collation, &t.created); err != nil {
			return err
		}
		out = append(out, t)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's triggers: %w", err)
	}
	return out, nil
}

// place is where among the triggers of its event the one at i fires, as FOLLOWS or PRECEDES says it: beside the nearest
// that stays. Empty is one that is alone.
func place(made []madeTrigger, i int, stays func(name string) bool) string {
	beside := func(other madeTrigger) bool {
		return other.fires == made[i].fires && other.name != made[i].name && !isTrial(other.name) && stays(other.name)
	}
	for _, other := range slices.Backward(made[:i]) {
		if beside(other) {
			return "FOLLOWS " + quote(other.name)
		}
	}
	for _, other := range made[i+1:] {
		if beside(other) {
			return "PRECEDES " + quote(other.name)
		}
	}
	return ""
}

// errTriggersMoved is a table whose triggers are no longer those a swap was planned by.
var errTriggersMoved = errors.New("the table's triggers were changed just now: refresh, and change the trigger again")

// replaceTrigger plans a trigger's replacement by definition, one CREATE TRIGGER. The new one has the old one's place
// among the table's, its sql_mode, character set, and collation, and its definer where the login may name that.
//
// MariaDB replaces a trigger by one statement. MySQL has none, and neither has one that gives it another name: the table
// is locked, a copy that does nothing shows whether the server takes the new one, and the drop and the CREATE are sent
// together.
func (d *DB) replaceTrigger(ctx context.Context, schema, table, name, definition string, stays func(string) bool) (engine.RoutinePlan, error) {
	if d.plan != nil {
		return d.fileTrigger(schema, table, name, definition)
	}
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return engine.RoutinePlan{}, err
	}
	defer func() { _ = conn.Close() }()
	plan, run, err := d.planTrigger(ctx, conn, schema, table, name, definition, stays)
	if err != nil || run == nil {
		return plan, err
	}
	plan.Run = func(ctx context.Context) error {
		// The table's triggers may be others by the time it is locked.
		for try := 1; ; try++ {
			err := d.runTrigger(ctx, schema, table, name, definition, stays)
			if !errors.Is(err, errTriggersMoved) || try == 3 {
				return err
			}
		}
	}
	return plan, nil
}

func (d *DB) runTrigger(ctx context.Context, schema, table, name, definition string, stays func(string) bool) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	_, run, err := d.planTrigger(ctx, conn, schema, table, name, definition, stays)
	// The pool may have no other.
	_ = conn.Close()
	if err != nil {
		return err
	}
	if run == nil {
		return errTriggersMoved
	}
	return run(ctx)
}

func (d *DB) planTrigger(ctx context.Context, conn *sql.Conn, schema, table, name, definition string, stays func(string) bool) (engine.RoutinePlan, func(context.Context) error, error) {
	var plan engine.RoutinePlan
	made, err := madeTriggers(ctx, conn, schema, table)
	if err != nil {
		return plan, nil, err
	}
	at := slices.IndexFunc(made, func(t madeTrigger) bool { return t.name == name })
	if at < 0 {
		// Another dropped it since it was read.
		plan.Statements = []engine.Statement{engine.DDL(definition)}
		return plan, nil, nil
	}
	was := made[at]
	syntax := syntaxOfMode(was.mode)
	p, err := parseTrigger(definition, syntax)
	if err != nil {
		return plan, nil, err
	}
	source, err := triggerSource(ctx, conn, schema, name)
	if err != nil {
		return plan, nil, err
	}
	old, err := parseTrigger(source, syntax)
	if err != nil {
		return plan, nil, fmt.Errorf("the trigger's own source could not be read, so it could not be put back: %w", err)
	}
	old.order = place(made, at, func(string) bool { return true })
	if p.order == "" && p.fires(syntax) == was.fires {
		p.order = place(made, at, stays)
	}

	var login, mode string
	if err := conn.QueryRowContext(ctx, "SELECT CURRENT_USER(), @@SESSION.sql_mode").Scan(&login, &mode); err != nil {
		return plan, nil, err
	}
	names := login == was.definer
	if !names {
		if names, err = d.mayName(ctx, conn, was.definer); err != nil {
			return plan, nil, fmt.Errorf("failed to read whether this login may name the trigger's definer: %w", err)
		}
	}
	keepsDefiner := login != was.definer && !p.saysDefiner(syntax)
	if keepsDefiner && names {
		p.head = spaced(strings.TrimSpace(old.head)) + p.head
	}
	if keepsDefiner && !names {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("The trigger %s runs with the rights of %s, a login that this one may not name: it will run with those of %s.", name, was.definer, login))
	}
	session := madeUnder{charset: was.charset, collation: was.collation, setup: []string{"SET SESSION sql_mode = " + engine.Literal(was.mode)}}
	kept := "the old trigger was kept"
	named := p.name[len(p.name)-1].Text
	same := named == name && p.onTable(schema) == old.onTable(schema)
	if named != name {
		var taken int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ? AND TRIGGER_NAME = ?", schema, named).Scan(&taken); err != nil {
			return plan, nil, err
		}
		if taken > 0 && !strings.EqualFold(named, name) {
			return plan, nil, fmt.Errorf("there is a trigger %s in %s already", named, schema)
		}
	}
	set := func(stmts ...string) {
		if was.mode != mode {
			stmts = slices.Concat([]string{"SET SESSION sql_mode = " + engine.Literal(was.mode)}, stmts, []string{"SET SESSION sql_mode = " + engine.Literal(mode)})
		}
		for _, st := range stmts {
			plan.Statements = append(plan.Statements, engine.DDL(st))
		}
	}
	explain := func(err error) error {
		var refused *mysql.MySQLError
		if errors.As(err, &refused) && refused.Number == needsPrivilege && keepsDefiner {
			return &engine.RoutineRefused{What: fmt.Sprintf("%s, which runs with the rights of %s. Write DEFINER = CURRENT_USER after CREATE to have it run with yours", kept, was.definer), Err: refused}
		}
		return err
	}

	if d.mariaDB() && same {
		statement := p.making(" OR REPLACE", schema)
		set(statement)
		return plan, func(ctx context.Context) error {
			return explain(d.replaceAtOnce(ctx, session, statement))
		}, nil
	}

	drop, create := "DROP TRIGGER "+quote(schema, name), p.making("", schema)
	lock := "LOCK TABLES " + old.onTable(schema) + " WRITE"
	if other := p.onTable(schema); other != old.onTable(schema) {
		lock += ", " + other + " WRITE"
	}
	if why := lockRefused(ctx, conn, schema); why == "" {
		set(lock, drop, create, "UNLOCK TABLES")
	} else {
		lock = ""
		set(drop, create)
		plan.Warnings = append(plan.Warnings, "A row that someone writes at the moment the trigger is replaced is written without it, since "+why+".")
	}
	trial, back := newTrial(), "the old trigger was put back"
	if !names {
		old.head, back = " ", back+", and runs with the rights of your login"
	}
	dropCopy := "DROP TRIGGER IF EXISTS " + quote(schema, trial)
	s := swap{
		name: "TRIGGER " + quote(schema, name), kept: back,
		session: session, was: session, lock: lock,
		ready: func(ctx context.Context, conn *sql.Conn) error {
			now, err := madeTriggers(ctx, conn, schema, table)
			if err != nil {
				return err
			}
			if !slices.Equal(now, made) {
				return errTriggersMoved
			}
			var left []string
			for _, t := range now {
				left = append(left, t.name)
			}
			clearTrials(ctx, conn, "TRIGGER", schema, left)
			return nil
		},
		trial:   []string{p.trying(schema, trial), dropCopy},
		drop:    dropCopy,
		making:  []string{drop, create},
		restore: []string{old.making("", schema)},
		standing: func(ctx context.Context, conn *sql.Conn) (standing, error) {
			return triggerStanding(ctx, conn, schema, was, named)
		},
	}
	return plan, func(ctx context.Context) error { return explain(d.swap(ctx, s)) }, nil
}

// triggerStanding looks for the old trigger, and for one of the new one's name made since.
func triggerStanding(ctx context.Context, conn *sql.Conn, schema string, was madeTrigger, named string) (standing, error) {
	found := neither
	err := sqldb.Each(ctx, conn, "SELECT TRIGGER_NAME, COALESCE(CAST(CREATED AS CHAR), '') FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?", []any{schema}, func(rows *sql.Rows) error {
		var name, created string
		if err := rows.Scan(&name, &created); err != nil {
			return err
		}
		switch {
		case name == was.name && created == was.created:
			found = oldStands
		case name == named && found == neither:
			found = newStands
		}
		return nil
	})
	return found, err
}

// replaceAtOnce replaces a trigger by one statement, on a connection whose session is the old one's.
func (d *DB) replaceAtOnce(ctx context.Context, session madeUnder, statement string) error {
	return d.Alone(ctx, func(conn *sql.Conn) error {
		texts, taken, err := encoded(ctx, conn, session.charset, []string{statement})
		if err != nil {
			return err
		}
		if !taken {
			texts, session.charset, session.collation = []string{statement}, "", ""
		}
		if err := session.set(ctx, conn); err != nil {
			return err
		}
		return heard(conn.ExecContext(ctx, texts[0]))
	})
}

// heard is what came of the one statement that replaces a program: refused, or not known where the answer was lost.
func heard(_ sql.Result, err error) error {
	err = engine.Alone(err, func(err error) bool { return describe(err) != nil && !sessionEnded(err) || unmade(err) })
	if err == nil || errors.Is(err, engine.ErrCommitUnheard) {
		return err
	}
	return &engine.RoutineRefused{Line: errorLine(err), Err: err}
}

// triggerSource is a trigger as SHOW CREATE has it.
func triggerSource(ctx context.Context, q sqldb.Queryer, schema, name string) (string, error) {
	var source sql.NullString
	err := sqldb.Each(ctx, q, "SHOW CREATE TRIGGER "+quote(schema, name), nil, func(rows *sql.Rows) error {
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		// The columns after the statement are not the same on every version.
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(sql.RawBytes)
		}
		values[2] = &source
		return rows.Scan(values...)
	})
	if err != nil {
		return "", fmt.Errorf("failed to read the trigger %s: %w", name, err)
	}
	return source.String, nil
}

// lockRefused is why the login cannot lock a table of the schema, by one that is none: the server looks for that last. A
// cluster may let nobody.
func lockRefused(ctx context.Context, conn *sql.Conn, schema string) string {
	_, err := conn.ExecContext(ctx, "LOCK TABLES "+quote(schema, newTrial())+" WRITE")
	var refused *mysql.MySQLError
	if !errors.As(err, &refused) || refused.Number == noTable {
		return ""
	}
	if refused.Number == accessDeniedToDatabase || refused.Number == tablePrivilege {
		return fmt.Sprintf("this login may not lock the table (LOCK TABLES on %s)", schema)
	}
	return fmt.Sprintf("the server does not lock the table (%s)", refused.Message)
}

// fileTrigger is replaceTrigger for a file, which the client runs statement by statement, and stops at the first refused.
func (d *DB) fileTrigger(schema, table, name, definition string) (engine.RoutinePlan, error) {
	var plan engine.RoutinePlan
	p, err := parseTrigger(definition, sqlsplit.MySQL)
	if err != nil {
		return plan, err
	}
	var stmts []string
	if d.mariaDB() && p.name[len(p.name)-1].Text == name {
		stmts = []string{p.making(" OR REPLACE", schema)}
	} else {
		h := fnv.New32a()
		_, _ = h.Write([]byte(name))
		trial := trialPrefix + fmt.Sprintf("%08x", h.Sum32())
		stmts = []string{
			"LOCK TABLES " + quote(schema, table) + " WRITE",
			p.trying(schema, trial), "DROP TRIGGER " + quote(schema, trial),
			"DROP TRIGGER " + quote(schema, name), p.making("", schema),
			"UNLOCK TABLES",
		}
	}
	for _, st := range stmts {
		plan.Statements = append(plan.Statements, engine.DDL(st))
	}
	return plan, nil
}
