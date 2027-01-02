package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.RoutineRunner  = (*MySQL)(nil)
	_ engine.RoutineAlterer = (*MySQL)(nil)
	_ engine.RoutineAlterer = (*MariaDB)(nil)
)

const (
	// readRoutinesSQL is a schema's routines, or the one of a type and a name where they are not empty. MariaDB lists
	// its packages there too.
	readRoutinesSQL = `
SELECT r.ROUTINE_TYPE, r.ROUTINE_NAME, COALESCE(r.DTD_IDENTIFIER, ''), COALESCE(r.ROUTINE_COMMENT, ''), r.ROUTINE_DEFINITION,
       r.IS_DETERMINISTIC, r.SQL_DATA_ACCESS, r.SECURITY_TYPE, COALESCE(r.ROUTINE_BODY, ''), COALESCE(r.EXTERNAL_LANGUAGE, ''),
       CASE WHEN r.COLLATION_NAME <> s.DEFAULT_COLLATION_NAME THEN CONCAT(' CHARSET ', r.CHARACTER_SET_NAME, ' COLLATE ', r.COLLATION_NAME) ELSE '' END
FROM information_schema.ROUTINES r JOIN information_schema.SCHEMATA s ON s.SCHEMA_NAME = r.ROUTINE_SCHEMA
WHERE r.ROUTINE_SCHEMA = ? AND r.ROUTINE_TYPE IN ('FUNCTION', 'PROCEDURE') AND (? = '' OR r.ROUTINE_TYPE = ? AND r.ROUTINE_NAME = ?)
ORDER BY r.ROUTINE_NAME, r.ROUTINE_TYPE`

	// parametersSQL leaves out a function's result, which it lists at position 0. %s is the default, where the
	// server has any.
	parametersSQL = `
SELECT p.ROUTINE_TYPE, p.SPECIFIC_NAME, COALESCE(p.PARAMETER_NAME, ''), COALESCE(p.PARAMETER_MODE, 'IN'), p.DTD_IDENTIFIER, %s,
       CASE WHEN p.COLLATION_NAME <> s.DEFAULT_COLLATION_NAME THEN CONCAT(' CHARSET ', p.CHARACTER_SET_NAME, ' COLLATE ', p.COLLATION_NAME) ELSE '' END
FROM information_schema.PARAMETERS p JOIN information_schema.SCHEMATA s ON s.SCHEMA_NAME = p.SPECIFIC_SCHEMA
WHERE p.SPECIFIC_SCHEMA = ? AND p.ORDINAL_POSITION > 0 AND (? = '' OR p.ROUTINE_TYPE = ? AND p.SPECIFIC_NAME = ?)
ORDER BY p.SPECIFIC_NAME, p.ROUTINE_TYPE, p.ORDINAL_POSITION`

	hasDefaultsSQL = `
SELECT COUNT(*) FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = 'information_schema' AND TABLE_NAME = 'PARAMETERS' AND COLUMN_NAME = 'PARAMETER_DEFAULT'`

	routineGrantsSQL = `
SELECT User, Host, Proc_priv FROM mysql.procs_priv
WHERE Db = ? AND Routine_name = ? AND Routine_type = ?
ORDER BY User, Host`

	// noRoutine is the server's refusal of a routine that is not there (ER_SP_DOES_NOT_EXIST).
	noRoutine = 1305

	// copiesSQL are what a change that the server or the app did not end left, by their kind.
	copiesSQL = `
SELECT ROUTINE_NAME, COALESCE(ROUTINE_COMMENT, ''), CREATED < NOW() - INTERVAL 1 HOUR FROM information_schema.ROUTINES
WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = ? AND ROUTINE_NAME LIKE '` + trialPrefix + `%'`

	restoreFor = 30 * time.Second
)

// routineID is a routine's id. A function and a procedure of one name are two routines, and neither has overloads.
func routineID(routineType, name string) string {
	return routineType + " " + name
}

func (d *MySQL) Routines(ctx context.Context, schema string) ([]*dbselectv1.RoutineDetails, error) {
	return d.readRoutines(ctx, schema, "", "")
}

func (d *MySQL) Routine(ctx context.Context, schema, id string) (*dbselectv1.RoutineDetails, error) {
	routineType, name, _ := strings.Cut(id, " ")
	routines, err := d.readRoutines(ctx, schema, routineType, name)
	if err != nil {
		return nil, err
	}
	if len(routines) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, schema, name)
	}
	r := routines[0]
	if r.GetUnreadable() != "" {
		return r, nil
	}
	made, err := d.showCreate(ctx, schema, routineType, name)
	if err != nil {
		return nil, err
	}
	r.SetSource(made.source)
	return r, nil
}

func (d *MySQL) readRoutines(ctx context.Context, schema, routineType, name string) ([]*dbselectv1.RoutineDetails, error) {
	args := []any{schema, routineType, routineType, name}
	var out []*dbselectv1.RoutineDetails
	byID := map[string]*dbselectv1.RoutineDetails{}
	texts := map[string]*routineText{}
	err := d.each(ctx, readRoutinesSQL, args, func(rows *sql.Rows) error {
		var routineType, name, returns, comment, deterministic, access, security, bodyLanguage, language, collated string
		var body sql.NullString
		if err := rows.Scan(&routineType, &name, &returns, &comment, &body, &deterministic, &access, &security, &bodyLanguage, &language, &collated); err != nil {
			return err
		}
		kind := dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
		if routineType == "PROCEDURE" {
			kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
		}
		if language == "" || bodyLanguage == "SQL" {
			language = "SQL"
		}
		id := routineID(routineType, name)
		r := dbselectv1.RoutineDetails_builder{
			Id:         proto.String(id),
			Schema:     proto.String(schema),
			Name:       proto.String(name),
			Kind:       kind.Enum(),
			ReturnType: proto.String(returns),
			Language:   proto.String(language),
			Comment:    proto.String(comment),
		}.Build()
		if !body.Valid {
			r.SetUnreadable("MySQL shows a routine's source to its definer, and to a login with SHOW_ROUTINE: this login is neither")
			if d.mariaDB() {
				r.SetUnreadable("MariaDB shows a routine's source to its definer, and to a login that may read mysql.proc: this login is neither")
			}
			r.SetUneditable(r.GetUnreadable())
		}
		var characteristics []string
		if language != "SQL" {
			characteristics = append(characteristics, "LANGUAGE "+language)
		}
		if deterministic == "YES" {
			characteristics = append(characteristics, "DETERMINISTIC")
		}
		if access != "CONTAINS SQL" {
			characteristics = append(characteristics, access)
		}
		if security != "DEFINER" {
			characteristics = append(characteristics, "SQL SECURITY "+security)
		}
		if comment != "" {
			characteristics = append(characteristics, "COMMENT "+d.literal(comment))
		}
		out, byID[id], texts[id] = append(out, r), r, &routineText{characteristics: characteristics, body: body.String, returns: collated}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the routines: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	defaults := "NULL"
	if d.mariaDB() {
		var n int
		if err := d.db.QueryRowContext(ctx, hasDefaultsSQL).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			defaults = "p.PARAMETER_DEFAULT"
		}
	}
	err = d.each(ctx, fmt.Sprintf(parametersSQL, defaults), args, func(rows *sql.Rows) error {
		var routineType, name, parameter, mode, dataType, collated string
		var value sql.NullString
		if err := rows.Scan(&routineType, &name, &parameter, &mode, &dataType, &value, &collated); err != nil {
			return err
		}
		r, ok := byID[routineID(routineType, name)]
		if !ok {
			return nil
		}
		modes := map[string]dbselectv1.ArgumentMode{
			"OUT":   dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT,
			"INOUT": dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT,
		}
		in, ok := modes[mode]
		if !ok {
			in = dbselectv1.ArgumentMode_ARGUMENT_MODE_IN
		}
		a := dbselectv1.RoutineArgument_builder{
			Name:       proto.String(parameter),
			Mode:       in.Enum(),
			DataType:   proto.String(dataType),
			Category:   categoryOf(dataType).Enum(),
			HasDefault: proto.Bool(value.Valid),
			EnumLabels: enumLabels(dataType),
		}
		if value.Valid {
			a.DefaultValue = proto.String(value.String)
		}
		r.SetArguments(append(r.GetArguments(), a.Build()))
		texts[r.GetId()].arguments = append(texts[r.GetId()].arguments, collated)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the routines' parameters: %w", err)
	}
	for _, r := range out {
		if r.GetUnreadable() == "" {
			if text := texts[r.GetId()]; misread(text.body) {
				routineType, name, _ := strings.Cut(r.GetId(), " ")
				made, err := d.showCreate(ctx, schema, routineType, name)
				if err != nil {
					return nil, err
				}
				if body, ok := bodyIn(made.source, text.body); ok {
					text.body = body
				}
			}
			r.SetSource(assembled(r, texts[r.GetId()]))
		}
	}
	return out, nil
}

// routineText is what a routine's CREATE says beyond its details: arguments and returns are the collation of each that
// is not the database's own.
type routineText struct {
	characteristics []string
	body            string
	arguments       []string
	returns         string
}

// aggregates is the statement only an aggregate function of MariaDB's may hold, and each does. information_schema
// lists it as any other function.
const aggregates = "FETCH GROUP NEXT ROW"

// assembled is a routine's CREATE from what information_schema says of it, its definer left out.
func assembled(r *dbselectv1.RoutineDetails, made *routineText) string {
	routineType, _, _ := strings.Cut(r.GetId(), " ")
	var parameters []string
	for i, a := range r.GetArguments() {
		p := quote(a.GetName()) + " " + a.GetDataType() + made.arguments[i]
		if a.GetHasDefault() {
			p += " DEFAULT " + a.GetDefaultValue()
		}
		switch {
		case routineType == "FUNCTION":
		case a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT:
			p = "OUT " + p
		case a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT:
			p = "INOUT " + p
		default:
			p = "IN " + p
		}
		parameters = append(parameters, p)
	}
	create := "CREATE "
	if words := sqlsplit.Words(made.body, sqlsplit.MySQL, math.MaxInt); strings.Contains(strings.ToUpper(strings.Join(words, " ")), aggregates) {
		create += "AGGREGATE "
	}
	text := create + routineType + " " + quote(r.GetName()) + "(" + strings.Join(parameters, ", ") + ")"
	if routineType == "FUNCTION" {
		text += " RETURNS " + r.GetReturnType() + made.returns
	}
	text += "\n"
	for _, c := range made.characteristics {
		text += "    " + c + "\n"
	}
	return text + made.body
}

// creation is a routine as SHOW CREATE writes it, and the settings it was made under.
type creation struct {
	source, sqlMode, collation string
}

func (d *MySQL) showCreate(ctx context.Context, schema, routineType, name string) (creation, error) {
	return showCreate(ctx, d.db, routineType+" "+quote(schema, name))
}

// showCreate reads a routine by its kind and its name.
func showCreate(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, routine string) (creation, error) {
	var c creation
	var label, client, database string
	var source sql.NullString
	if err := q.QueryRowContext(ctx, "SHOW CREATE "+routine).Scan(&label, &c.sqlMode, &source, &client, &c.collation, &database); err != nil {
		return c, fmt.Errorf("failed to read the routine's source: %w", err)
	}
	c.source = source.String
	return c, nil
}

// variable is the user variable argument i is bound to: a procedure writes its output to one.
func variable(i int) string {
	return "@dbselect_" + strconv.Itoa(i+1)
}

func (d *MySQL) RunRoutine(ctx context.Context, c engine.RoutineCall, send engine.SendRoutine) error {
	args, err := c.Arguments()
	if err != nil {
		return err
	}
	for i := 1; i < len(args); i++ {
		if left := args[i-1]; left.Value == nil && left.GetHasDefault() && args[i].Value != nil {
			return fmt.Errorf("MariaDB takes arguments by their place, so %s needs a value where %s has one", left.Label(i-1), args[i].Label(i))
		}
	}
	return d.Runner.RunRoutine(ctx, c, d.info.ReadOnly, send, func(ctx context.Context, run *sqldb.RoutineRun) (string, error) {
		var variables, returned []string
		var outputs []engine.CallArgument
		for i, a := range args {
			if a.Value == nil && a.GetHasDefault() {
				continue
			}
			variables = append(variables, variable(i))
			if a.GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_IN {
				returned, outputs = append(returned, variable(i)), append(outputs, a)
			}
			if err := bind(ctx, run.Conn, variable(i), a); err != nil {
				return "", err
			}
		}
		call := quote(c.Routine.GetSchema(), c.Routine.GetName()) + "(" + strings.Join(variables, ", ") + ")"
		var values []*dbselectv1.RoutineOutput
		verb := "CALL"
		if c.Routine.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION {
			verb = "SELECT"
			returned = []string{call}
			outputs = []engine.CallArgument{{RoutineArgument: dbselectv1.RoutineArgument_builder{
				DataType: proto.String(c.Routine.GetReturnType()),
				Category: categoryOf(c.Routine.GetReturnType()).Enum(),
			}.Build()}}
		} else {
			rows, err := run.Conn.QueryContext(ctx, "CALL "+call)
			if err != nil {
				return "", err
			}
			if err := run.Results(rows); err != nil {
				return "", err
			}
			// The warnings are the last statement's that is not a SHOW: the outputs are read after them.
			if err := sendWarnings(ctx, run); err != nil {
				return "", err
			}
		}
		if len(returned) > 0 {
			rows, err := run.Conn.QueryContext(ctx, "SELECT "+strings.Join(returned, ", "))
			if err != nil {
				return "", err
			}
			_, cells, err := run.Row(rows)
			if err != nil {
				return "", err
			}
			for i, cell := range cells {
				values = append(values, dbselectv1.RoutineOutput_builder{
					Name:     proto.String(outputs[i].GetName()),
					DataType: proto.String(outputs[i].GetDataType()),
					Category: outputs[i].GetCategory().Enum(),
					Value:    cell,
				}.Build())
			}
			if verb == "SELECT" {
				if err := sendWarnings(ctx, run); err != nil {
					return "", err
				}
			}
		}
		// A routine may leave a transaction it began.
		if err := run.Commit(ctx); err != nil {
			return "", err
		}
		return verb, run.Send.Outputs(values)
	})
}

// bind sets a user variable to an argument's value, a parameter of a prepared statement: a query's would be written
// into its text by the driver.
func bind(ctx context.Context, conn *sql.Conn, variable string, a engine.CallArgument) error {
	param := "?"
	if a.Value != nil && !a.Value.GetIsNull() && a.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
		param = hexBytes.Decode(param)
		if name, _, _ := strings.Cut(strings.ToLower(a.GetDataType()), "("); name == "bit" {
			param = hexBits.Decode("?")
		}
	}
	st, err := conn.PrepareContext(ctx, "SET "+variable+" = "+param)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	var value any
	if a.Value != nil {
		value = engine.Arg(a.Value)
	}
	_, err = st.ExecContext(ctx, value)
	return err
}

func sendWarnings(ctx context.Context, run *sqldb.RoutineRun) error {
	return sqldb.Each(ctx, run.Conn, "SHOW WARNINGS", nil, func(rows *sql.Rows) error {
		var level, message string
		var code int
		if err := rows.Scan(&level, &code, &message); err != nil {
			return err
		}
		return run.Send.Message(fmt.Sprintf("%s %d: %s", level, code, message))
	})
}

// PlanRoutine changes nothing. MariaDB replaces a routine where it is. MySQL cannot, and commits each statement, so
// the plan carries a trial that proves the source, and the grants that follow it, on a copy before the drop.
func (d *MySQL) PlanRoutine(ctx context.Context, routine *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart, source string) (engine.RoutinePlan, error) {
	var plan engine.RoutinePlan
	p, err := engine.ParseRoutine(source, sqlsplit.MySQL)
	if err != nil {
		return plan, err
	}
	err = p.SameRoutine(routine, part, func(n sqlsplit.Name, want string) bool { return strings.EqualFold(n.Text, want) })
	if err != nil {
		return plan, err
	}
	schema, name := routine.GetSchema(), routine.GetName()
	was, err := d.showCreate(ctx, schema, p.Kind, name)
	if err != nil {
		return plan, err
	}
	var mode, collation string
	if err := d.db.QueryRowContext(ctx, "SELECT @@SESSION.sql_mode, @@SESSION.collation_connection").Scan(&mode, &collation); err != nil {
		return plan, err
	}
	if was.sqlMode != mode {
		plan.Setup = append(plan.Setup, engine.DDL("SET SESSION sql_mode = "+engine.Literal(was.sqlMode)))
	}
	// The connection's text is utf8mb4, so only its collations hold here.
	if was.collation != collation && strings.HasPrefix(was.collation, "utf8mb4_") {
		plan.Setup = append(plan.Setup, engine.DDL("SET SESSION collation_connection = "+engine.Literal(was.collation)))
	}
	plan.ID = routineID(p.Kind, p.Name.Text)
	if d.mariaDB() {
		plan.Statements = []engine.Statement{engine.DDL(p.Replacing(quote(schema)))}
		return plan, nil
	}

	old, err := engine.ParseRoutine(was.source, sqlsplit.MySQL)
	if err != nil {
		return plan, fmt.Errorf("the routine's own source could not be read, so it could not be put back: %w", err)
	}
	target := p.Kind + " " + quote(schema, name)
	grants, warning, err := d.routineGrants(ctx, schema, name, p.Kind)
	if err != nil {
		return plan, err
	}
	if warning != "" {
		plan.Warnings = append(plan.Warnings, warning)
	}
	on := func(target string) []engine.Statement {
		var out []engine.Statement
		for _, g := range grants {
			out = append(out, engine.DDL(g.on(target)))
		}
		return out
	}
	trial := quote(schema, newTrial())
	plan.Drops = true
	plan.Trial = append([]engine.Statement{engine.DDL(p.Named(trial))}, on(p.Kind+" "+trial)...)
	plan.Trial = append(plan.Trial, engine.DDL("DROP "+p.Kind+" IF EXISTS "+trial))
	plan.Statements = append([]engine.Statement{engine.DDL("DROP " + target), engine.DDL(p.Creating(quote(schema)))}, on(target)...)
	plan.Restore = append([]engine.Statement{engine.DDL(old.Creating(quote(schema)))}, on(target)...)
	if len(grants) > 0 {
		plan.Warnings = append(plan.Warnings, droppedWithGrants)
	}
	left, err := d.leftCopies(ctx, schema, p.Kind)
	if err != nil {
		return plan, err
	}
	for _, c := range left {
		if warning != "" || !strings.HasPrefix(c.comment, copyOf(target)) {
			continue
		}
		lacks, _, err := d.lacking(ctx, schema, p.Kind, c.name, target, plan.Restore[1:])
		if err != nil {
			return plan, err
		}
		if len(lacks) > 0 {
			// They are not given here: whoever may make a routine could have made the copy.
			plan.Warnings = append(plan.Warnings, "An earlier change of this routine was cut off before its grants were back. Its copy from then, "+c.name+
				", has these, which the routine lacks: "+strings.Join(lacks, "; ")+". Run those you want back, then drop the copy.")
		}
	}
	return plan, nil
}

// droppedWithGrants is what a change of a routine that others may run can lose.
const droppedWithGrants = "MySQL can't replace a routine, so this drops it and makes it again, then gives back its grants. If that is cut off, a copy of it whose name starts with " +
	trialPrefix + " stays beside it, and the copy's comment says how to put it right."

const copyComment = "dbSelect's copy of "

// copyOf begins the comment of a copy of a routine, which the change that made it drops as it ends.
func copyOf(target string) string { return copyComment + target + ", " }

// noteOn is that comment: what puts right what is wrong where the copy is still there. It names no account, since
// whoever may run the copy reads it.
func noteOn(target, copied, drop string) string {
	return copyOf(target) + "made to change it. If this is still here, that change was cut off. " +
		"If the routine is missing, make it again from this source, under its own name. " +
		"Then give it the grants that are on this copy: SELECT User, Host, Proc_priv FROM mysql.procs_priv WHERE Routine_name = " +
		engine.Literal(copied) + ". Then drop this copy: " + drop
}

// leftCopy is a copy of a routine that a change which was cut off left. old is one that no change can still be using.
type leftCopy struct {
	name, comment string
	old           bool
}

func (d *MySQL) leftCopies(ctx context.Context, schema, kind string) ([]leftCopy, error) {
	var out []leftCopy
	err := d.each(ctx, copiesSQL, []any{schema, kind}, func(rows *sql.Rows) error {
		var c leftCopy
		if err := rows.Scan(&c.name, &c.comment, &c.old); err != nil {
			return err
		}
		if isTrial(c.name) {
			out = append(out, c)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to look for copies of the routine: %w", err)
	}
	return out, nil
}

// lacking are the grants on a copy that are not among held, as the grants of target that they were. known is false
// where the login may not read them.
func (d *MySQL) lacking(ctx context.Context, schema, kind, copied, target string, held []engine.Statement) (lacks []string, known bool, err error) {
	grants, warning, err := d.routineGrants(ctx, schema, copied, kind)
	for _, g := range grants {
		if st := g.on(target); !slices.ContainsFunc(held, func(h engine.Statement) bool { return h.SQL == st }) {
			lacks = append(lacks, st)
		}
	}
	return lacks, warning == "", err
}

// clearCopies drops what changes that were cut off left, but for a copy of another routine, and for one with a grant that
// this routine lacks.
func (d *MySQL) clearCopies(ctx context.Context, conn *sql.Conn, schema, kind, target string, held []engine.Statement) {
	left, err := d.leftCopies(ctx, schema, kind)
	if err != nil {
		return
	}
	for _, c := range left {
		if !c.old {
			continue
		}
		if strings.HasPrefix(c.comment, copyComment) {
			if !strings.HasPrefix(c.comment, copyOf(target)) {
				continue
			}
			if lacks, known, err := d.lacking(ctx, schema, kind, c.name, target, held); err != nil || !known || len(lacks) > 0 {
				continue
			}
		}
		_, _ = conn.ExecContext(ctx, "DROP "+kind+" IF EXISTS "+quote(schema, c.name))
	}
}

type routineGrant struct{ privileges, account, option string }

func (g routineGrant) on(target string) string {
	return "GRANT " + g.privileges + " ON " + target + " TO " + g.account + g.option
}

// routineGrants are the grants on a routine, which its drop takes with it, or a warning where the login may not read
// them.
func (d *MySQL) routineGrants(ctx context.Context, schema, name, kind string) (grants []routineGrant, warning string, err error) {
	err = d.each(ctx, routineGrantsSQL, []any{schema, name, kind}, func(rows *sql.Rows) error {
		var user, host, privileges string
		if err := rows.Scan(&user, &host, &privileges); err != nil {
			return err
		}
		g := routineGrant{account: engine.Literal(user) + "@" + engine.Literal(host)}
		var kept []string
		for _, p := range strings.Split(privileges, ",") {
			switch {
			case p == "Grant":
				g.option = " WITH GRANT OPTION"
			case p != "":
				kept = append(kept, strings.ToUpper(p))
			}
		}
		if g.privileges = strings.Join(kept, ", "); g.privileges == "" {
			g.privileges = "USAGE"
		}
		grants = append(grants, g)
		return nil
	})
	var refused *mysql.MySQLError
	if errors.As(err, &refused) {
		return nil, "MySQL drops the routine to change it, and its grants with it. This login may not read them (mysql.procs_priv), so they are not put back: grant EXECUTE again to each account that had it.", nil
	}
	return grants, "", err
}

// ApplyRoutine runs the plan on a connection of its own, whose settings go with it. Where a statement after the drop
// is refused, though its trial was not, the old routine is put back.
func (d *MySQL) ApplyRoutine(ctx context.Context, plan engine.RoutinePlan) error {
	if plan.Run != nil {
		return plan.Run(ctx)
	}
	if plan.Drops {
		return d.swapRoutine(ctx, plan)
	}
	return d.Alone(ctx, func(conn *sql.Conn) error {
		for _, st := range plan.Setup {
			if _, err := conn.ExecContext(ctx, st.SQL); err != nil {
				return err
			}
		}
		for _, st := range plan.Statements {
			if _, err := conn.ExecContext(ctx, st.SQL); err != nil {
				return &engine.RoutineRefused{Line: errorLine(err), Err: err}
			}
		}
		return nil
	})
}

// unended is one statement without the semicolon that may end it.
func unended(text string) string {
	tokens := sqlsplit.Tokens(text, sqlsplit.MySQL)
	if len(tokens) == 0 || tokens[len(tokens)-1].Text != ";" {
		return text
	}
	last, runes := tokens[len(tokens)-1], []rune(text)
	return string(runes[:last.Offset]) + string(runes[last.End:])
}

// swapRoutine runs a plan that drops the routine.
func (d *MySQL) swapRoutine(ctx context.Context, plan engine.RoutinePlan) error {
	sqlOf := func(stmts []engine.Statement) []string {
		out := make([]string, len(stmts))
		for i, st := range stmts {
			out[i] = st.SQL
		}
		return out
	}
	old, err := engine.ParseRoutine(plan.Restore[0].SQL, sqlsplit.MySQL)
	if err != nil {
		return err
	}
	schema := quote(old.Schema.Text)
	target := strings.TrimPrefix(plan.Statements[0].SQL, "DROP ")
	session := madeUnder{setup: sqlOf(plan.Setup)}
	trial, making := sqlOf(plan.Trial), sqlOf(plan.Statements)
	trial[0], making[1] = unended(trial[0]), unended(making[1])
	// The copy holds the new source and the grants until the routine does.
	last := len(trial) - 1
	drop := trial[last]
	trial, making = trial[:last:last], append(making, drop)
	var note string
	var apart func(ctx context.Context, conn *sql.Conn) (bool, error)
	if copied, err := engine.ParseRoutine(trial[0], sqlsplit.MySQL); err == nil {
		note = "ALTER " + copied.Kind + " " + quote(copied.Schema.Text, copied.Name.Text) + " COMMENT " + literal(noteOn(target, copied.Name.Text, drop))
		// The server keeps the semicolon after some sources as their own, and one that others follow has one after it.
		trial = append(trial, "SELECT ROUTINE_DEFINITION INTO @dbselect_kept FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = "+
			engine.Literal(copied.Schema.Text)+" AND ROUTINE_NAME = "+engine.Literal(copied.Name.Text)+" AND ROUTINE_TYPE = "+engine.Literal(copied.Kind))
		apart = func(ctx context.Context, conn *sql.Conn) (bool, error) {
			var body sql.NullString
			err := conn.QueryRowContext(ctx, "SELECT @dbselect_kept").Scan(&body)
			return !body.Valid || !strings.HasSuffix(strings.TrimSpace(trial[0]), strings.TrimSpace(body.String)), err
		}
	}
	return d.swap(ctx, swap{
		name: target, kept: "the old source was put back",
		session: session, was: session,
		ready: func(ctx context.Context, conn *sql.Conn) error {
			d.clearCopies(ctx, conn, old.Schema.Text, old.Kind, target, plan.Restore[1:])
			return nil
		},
		trial: trial, making: making, restore: sqlOf(plan.Restore), apart: apart, drop: drop, note: note,
		standing: func(ctx context.Context, conn *sql.Conn) (standing, error) {
			made, err := showCreate(ctx, conn, target)
			var refused *mysql.MySQLError
			if errors.As(err, &refused) && refused.Number == noRoutine {
				return neither, nil
			}
			if err != nil {
				return neither, err
			}
			if now, err := engine.ParseRoutine(made.source, sqlsplit.MySQL); err == nil && now.Creating(schema) == plan.Restore[0].SQL {
				return oldStands, nil
			}
			return newStands, nil
		},
	})
}

// ApplyDDL runs each change that leaves the old one standing where it is refused by itself, and the others as they come.
func (d *MySQL) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	return engine.ApplySchema(ctx, d, d.Runner, stmts)
}

var atLine = regexp.MustCompile(` at line (\d+)$`)

// errorLine is the line a syntax error names, or zero.
func errorLine(err error) int {
	var refused *mysql.MySQLError
	if !errors.As(err, &refused) {
		return 0
	}
	m := atLine.FindStringSubmatch(refused.Message)
	if m == nil {
		return 0
	}
	line, _ := strconv.Atoi(m[1])
	return line
}
