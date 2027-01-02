package oracle

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sijms/go-ora/v3/network"
	oratypes "github.com/sijms/go-ora/v3/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.RoutineRunner  = (*DB)(nil)
	_ engine.RoutineAlterer = (*DB)(nil)
)

// showsBodiesSQL is not zero for a login that ALL_OBJECTS lists every schema's package bodies to: one missing there is
// one the package does not have.
const showsBodiesSQL = `SELECT COUNT(*) FROM sys.session_privs WHERE privilege = 'DEBUG ANY PROCEDURE'`

// Each is a schema's, or the named objects' where %s is a condition on their names.
const (
	routineObjectsSQL = `
SELECT object_name, object_type FROM sys.all_objects
WHERE owner = :1 AND object_type IN ('FUNCTION', 'PROCEDURE', 'PACKAGE', 'PACKAGE BODY')%s
ORDER BY object_name, object_type`

	// A standalone routine's row has no procedure_name, and a package's own neither.
	subprogramsSQL = `
SELECT object_name, procedure_name, subprogram_id, pipelined, aggregate FROM sys.all_procedures
WHERE owner = :1 AND object_type IN ('FUNCTION', 'PROCEDURE', 'PACKAGE')%s
ORDER BY object_name, subprogram_id`

	routineArgumentsSQL = `
SELECT package_name, object_name, subprogram_id, position, argument_name, data_type, in_out, defaulted,
       type_owner, type_name, type_subname, type_object_type
FROM sys.all_arguments
WHERE owner = :1 AND data_level = 0%s
ORDER BY package_name, object_name, subprogram_id, position`

	// One row an object, for the driver fetches rows 25 at a time.
	sourcesSQL = `
SELECT name, type, JSON_ARRAYAGG(text ORDER BY line NULL ON NULL RETURNING CLOB) FROM sys.all_source
WHERE owner = :1 AND type IN ('FUNCTION', 'PROCEDURE', 'PACKAGE', 'PACKAGE BODY')%s
GROUP BY name, type`

	compileErrorsSQL = `
SELECT name, type, line, position, text, attribute FROM sys.all_errors
WHERE owner = :1 AND type IN ('FUNCTION', 'PROCEDURE', 'PACKAGE', 'PACKAGE BODY')%s
ORDER BY name, type, sequence`
)

// sourceHead is what CREATE's statement has before the text the dictionary keeps, which begins at its kind.
const sourceHead = "CREATE OR REPLACE "

const readOnlyRoutine = "this connection is read-only, and Oracle cannot hold a routine to reading: a routine can turn the session's READ_ONLY off"

// packagedID is a packaged routine's id: its overloads differ by their subprogram ID.
func packagedID(pkg, name string, subprogram int) string {
	return pkg + "/" + name + "/" + strconv.Itoa(subprogram)
}

// packageOf is the package of a routine's id, empty for a routine that stands alone.
func packageOf(r *dbselectv1.RoutineDetails) string {
	if r.GetId() == r.GetName() {
		return ""
	}
	at := strings.LastIndex(r.GetId(), "/")
	return strings.TrimSuffix(r.GetId()[:max(at, 0)], "/"+r.GetName())
}

// objectsOf are the names of the objects an id may name: itself, or what comes before a slash of it.
func objectsOf(id string) []string {
	names := []string{id}
	for i, c := range id {
		if c == '/' && i > 0 {
			names = append(names, id[:i])
		}
	}
	return names
}

func (d *DB) Routines(ctx context.Context, schema string) ([]*dbselectv1.RoutineDetails, error) {
	return d.readRoutines(ctx, schema, nil)
}

// Routine reads a routine, a package, or a package's routine.
func (d *DB) Routine(ctx context.Context, schema, id string) (*dbselectv1.RoutineDetails, error) {
	routines, err := d.readRoutines(ctx, schema, objectsOf(id))
	if err != nil {
		return nil, err
	}
	routine, ok := engine.FindRoutine(routines, id)
	if !ok {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, schema, id)
	}
	return routine, nil
}

// objectKey is a dictionary object: its name and its type.
type objectKey struct{ name, kind string }

type subprogram struct {
	key                  routineKey
	pipelined, aggregate bool
}

type routineArgument struct {
	routine  routineKey
	position int
	name     string
	mode     string
	defaults bool
	kind     plsqlType
}

// scanArgument reads a row of routineArgumentsSQL. A routine of no arguments has a row that says so, which is not ok.
func scanArgument(rows *sql.Rows, schema string) (a routineArgument, ok bool, err error) {
	var pkg, name, dataType, mode, defaulted, owner, typeName, subname, of sql.NullString
	err = rows.Scan(&pkg, &a.routine.name, &a.routine.subprogram, &a.position, &name, &dataType, &mode, &defaulted, &owner, &typeName, &subname, &of)
	if err != nil || !dataType.Valid {
		return a, false, err
	}
	if a.routine.pkg = pkg.String; !pkg.Valid {
		a.routine.subprogram = 0
	}
	a.name, a.mode, a.defaults = name.String, mode.String, defaulted.String == "Y"
	a.kind = typeOf(dataType.String, namedType{owner: owner.String, name: typeName.String, sub: subname.String, of: of.String}, schema)
	return a, true, nil
}

// readRoutines reads the schema's routines, or those of the objects named.
func (d *DB) readRoutines(ctx context.Context, schema string, names []string) ([]*dbselectv1.RoutineDetails, error) {
	var (
		objects     []objectKey
		subprograms []subprogram
		arguments   []routineArgument
		sources     = map[objectKey]string{}
		refusals    = map[objectKey][]*dbselectv1.CompileError{}
		statements  = map[objectKey]declared{}
		unreadable  = map[objectKey]string{}
	)
	args := []any{schema}
	marks := make([]string, len(names))
	for i, name := range names {
		args = append(args, name)
		marks[i] = ":" + strconv.Itoa(i+2)
	}
	g, gctx := crash.WithContext(ctx)
	read := func(what, query, column string, fn func(rows *sql.Rows) error) {
		named := ""
		if len(names) > 0 {
			named = " AND " + column + " IN (" + strings.Join(marks, ", ") + ")"
		}
		g.Go(func() error {
			if err := d.each(gctx, fmt.Sprintf(query, named), args, fn); err != nil {
				return fmt.Errorf("failed to read the routines' %s: %w", what, err)
			}
			return nil
		})
	}
	read("names", routineObjectsSQL, "object_name", func(rows *sql.Rows) error {
		var o objectKey
		if err := rows.Scan(&o.name, &o.kind); err != nil {
			return err
		}
		objects = append(objects, o)
		return nil
	})
	read("kinds", subprogramsSQL, "object_name", func(rows *sql.Rows) error {
		var object, pipelined, aggregate string
		var name sql.NullString
		var id int
		if err := rows.Scan(&object, &name, &id, &pipelined, &aggregate); err != nil {
			return err
		}
		s := subprogram{pipelined: pipelined == "YES", aggregate: aggregate == "YES"}
		if name.Valid {
			s.key = routineKey{pkg: object, name: name.String, subprogram: id}
		} else {
			s.key = routineKey{name: object}
		}
		subprograms = append(subprograms, s)
		return nil
	})
	read("arguments", routineArgumentsSQL, "NVL(package_name, object_name)", func(rows *sql.Rows) error {
		a, ok, err := scanArgument(rows, schema)
		if ok {
			arguments = append(arguments, a)
		}
		return err
	})
	read("source", sourcesSQL, "name", func(rows *sql.Rows) error {
		var o objectKey
		var lines string
		if err := rows.Scan(&o.name, &o.kind, &lines); err != nil {
			return err
		}
		var text []string
		if err := json.Unmarshal([]byte(lines), &text); err != nil {
			return err
		}
		sources[o] = strings.Join(text, "")
		return nil
	})
	read("errors", compileErrorsSQL, "name", func(rows *sql.Rows) error {
		var o objectKey
		var line, column int
		var text, attribute string
		if err := rows.Scan(&o.name, &o.kind, &line, &column, &text, &attribute); err != nil {
			return err
		}
		part := dbselectv1.RoutinePart_ROUTINE_PART_SOURCE
		if o.kind == "PACKAGE BODY" {
			part = dbselectv1.RoutinePart_ROUTINE_PART_BODY
		}
		refusals[o] = append(refusals[o], dbselectv1.CompileError_builder{
			Part:    part.Enum(),
			Line:    proto.Uint32(uint32(line)),
			Column:  proto.Uint32(uint32(column)),
			Message: proto.String(strings.TrimSpace(text)),
			Warning: proto.Bool(attribute != "ERROR"),
		}.Build())
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	for _, o := range objects {
		statements[o], unreadable[o] = readable(sources[o])
		for _, e := range refusals[o] {
			line := int(e.GetLine())
			line, column := statements[o].at(line, characters(sources[o], line, int(e.GetColumn())))
			e.SetLine(uint32(line))
			e.SetColumn(uint32(column))
		}
	}

	var out []*dbselectv1.RoutineDetails
	byKey := map[routineKey]*dbselectv1.RoutineDetails{}
	add := func(id, name string, kind dbselectv1.RoutineKind) *dbselectv1.RoutineDetails {
		r := dbselectv1.RoutineDetails_builder{
			Id:       proto.String(id),
			Schema:   proto.String(schema),
			Name:     proto.String(name),
			Kind:     kind.Enum(),
			Language: proto.String("PL/SQL"),
		}.Build()
		if d.info.ReadOnly {
			r.SetUnrunnable(readOnlyRoutine)
		}
		return r
	}
	packages := map[string]*dbselectv1.RoutineDetails{}
	bodies := map[string]bool{}
	for _, o := range objects {
		if o.kind == "PACKAGE BODY" {
			bodies[o.name] = true
			continue
		}
		kind := dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
		switch o.kind {
		case "PROCEDURE":
			kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
		case "PACKAGE":
			kind = dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE
		}
		r := add(o.name, o.name, kind)
		if o.kind == "PACKAGE" {
			packages[o.name] = r
			r.SetUnrunnable("a package holds routines: run one of them")
		} else {
			byKey[routineKey{name: o.name}] = r
		}
		r.SetSource(statements[o].statement)
		r.SetUnreadable(unreadable[o])
		r.SetErrors(refusals[o])
		out = append(out, r)
	}
	all := schema == d.info.Username
	if !all && len(bodies) < len(packages) {
		var n int
		if err := d.db.QueryRowContext(ctx, showsBodiesSQL).Scan(&n); err != nil {
			return nil, err
		}
		all = n > 0
	}
	for name, r := range packages {
		o := objectKey{name, "PACKAGE BODY"}
		why := unreadable[o]
		if !bodies[name] {
			why = "Oracle shows this login no body: it shows one to the package's owner, and to a login that may debug it"
			if all {
				why = engine.NoPackageBody
			}
		}
		r.SetBody(statements[o].statement)
		r.SetBodyUnreadable(why)
		r.SetErrors(append(r.GetErrors(), refusals[o]...))
	}
	for _, s := range subprograms {
		r, ok := byKey[s.key]
		if p, in := packages[s.key.pkg]; in && s.key.pkg != "" {
			// A package's own row, under its name, is among neither.
			r, ok = add(packagedID(s.key.pkg, s.key.name, s.key.subprogram), s.key.name, dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE), true
			r.SetUneditable("it is a package's: change it in the package's source")
			p.SetRoutines(append(p.GetRoutines(), r))
			byKey[s.key] = r
		}
		if ok && s.aggregate {
			r.SetUnrunnable("an aggregate runs over a query's rows: call it from a query tab")
		}
		if ok && s.pipelined {
			r.SetReturnType(pipelined)
		}
	}
	for _, a := range arguments {
		r, ok := byKey[a.routine]
		if !ok {
			continue
		}
		if a.position == 0 {
			r.SetKind(dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION)
			// PIPELINED is the only word that says a function runs in a query alone.
			r.SetReturnType(strings.TrimSpace(a.kind.name + " " + r.GetReturnType()))
			if a.kind.declare == "" && !strings.HasSuffix(r.GetReturnType(), pipelined) && r.GetUnrunnable() == "" {
				r.SetUnrunnable(unnamed)
			}
			continue
		}
		mode := dbselectv1.ArgumentMode_ARGUMENT_MODE_IN
		switch a.mode {
		case "OUT":
			mode = dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT
		case "IN/OUT":
			mode = dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT
		}
		argument := dbselectv1.RoutineArgument_builder{
			Name:       proto.String(a.name),
			Mode:       mode.Enum(),
			DataType:   proto.String(a.kind.name),
			Category:   a.kind.category.Enum(),
			HasDefault: proto.Bool(a.defaults),
		}
		if mode != dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT {
			argument.Unfillable = proto.String(a.kind.unfillable)
		} else if a.kind.declare == "" && r.GetUnrunnable() == "" {
			r.SetUnrunnable(unnamed)
		}
		r.SetArguments(append(r.GetArguments(), argument.Build()))
	}
	return out, nil
}

const unnamed = "it returns a type no variable of a call can have: call it from a block in a query tab"

// pipelined ends the return type of a function that returns its rows one by one, which only a query calls.
const pipelined = "PIPELINED"

// readable is the statement that makes an object from its source in the dictionary, or why there is none.
func readable(source string) (d declared, unreadable string) {
	if source == "" {
		return d, "Oracle shows this login no source: it shows one to the routine's owner, and to a login that may run or debug it"
	}
	_, named := sqlsplit.CutLead(source, sqlsplit.Oracle, "FUNCTION", "PROCEDURE", "PACKAGE", "BODY")
	_, rest := sqlsplit.CutName(named, sqlsplit.Oracle)
	if words := sqlsplit.Words(rest, sqlsplit.Oracle, 1); len(words) > 0 && strings.EqualFold(words[0], "WRAPPED") {
		return d, "Oracle holds this one wrapped, so its source cannot be read"
	}
	kind := source[:len(source)-len(named)]
	blank := len(named) - len(strings.TrimLeft(named, " "))
	if blank > 1 {
		d.blanks = blank - 1
		named = named[d.blanks:]
	}
	d.statement = sourceHead + kind + named
	d.line = strings.Count(kind, "\n") + 1
	d.column = len([]rune(kind[strings.LastIndex(kind, "\n")+1:])) + 1
	return d, ""
}

// declared is a routine's statement, and where it is not its source in the dictionary: Oracle keeps blanks for the
// schema a CREATE names, which would grow at each save. From column on line, both from 1, blanks of them are left out.
type declared struct {
	statement            string
	line, column, blanks int
}

// at moves an error's place in the dictionary's source to its place in the statement.
func (d declared) at(line, column int) (int, int) {
	if line == d.line && column > d.column {
		column = max(column-d.blanks, d.column)
	}
	if line == 1 {
		column += len(sourceHead)
	}
	return line, column
}

// characters is the character of a line that Oracle counts to in bytes, both from 1; 0 stays 0.
func characters(source string, line, column int) int {
	lines := strings.Split(source, "\n")
	if line < 1 || line > len(lines) || column < 1 || column > len(lines[line-1]) {
		return column
	}
	return utf8.RuneCountInString(lines[line-1][:column-1]) + 1
}

// namedType is a type an argument has by its name: a package's or a schema's, or a table's row.
type namedType struct{ owner, name, sub, of string }

// plsqlType is how a call holds a value of a type.
type plsqlType struct {
	// name is the type as the argument shows it.
	name     string
	category dbselectv1.TypeCategory
	// declare is the type of the block's variable, empty where none can be named.
	declare string
	// in reads the variable's value from its parameter, %s, and unfillable says why there is none.
	in, unfillable string
	// out writes the variable, %s, as a column of a query, and unshown says why there is none.
	out, unshown string
}

const inBlock = ": build one in a block, in a query tab"

// typeOf is an argument's type, of which schema is the routine's.
func typeOf(dataType string, named namedType, schema string) plsqlType {
	t := plsqlType{name: dataType, category: categoryOf(dataType), declare: dataType, in: "%s", out: "%s"}
	switch dataType {
	case "VARCHAR2", "VARCHAR", "LONG", "CHAR":
		// An OUT CHAR is as long as the variable it is read into.
		t.declare, t.out = "VARCHAR2(32767)", "TO_CLOB(%s)"
		if dataType == "CHAR" {
			t.out = "TO_CLOB(RTRIM(%s))"
		}
	case "NVARCHAR2", "NCHAR":
		t.declare, t.out = "NVARCHAR2(16383)", "TO_NCLOB(%s)"
		if dataType == "NCHAR" {
			t.out = "TO_NCLOB(RTRIM(%s))"
		}
	case "NUMBER", "FLOAT", "INTEGER":
		t.declare, t.in = "NUMBER", "TO_NUMBER(%s)"
	case "BINARY_INTEGER", "PLS_INTEGER":
		t.category, t.declare, t.in = dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "PLS_INTEGER", "TO_NUMBER(%s)"
	case "BINARY_FLOAT", "BINARY_DOUBLE":
		t.in = "TO_" + dataType + "(%s)"
	case "DATE":
		t.in = "TO_DATE(%s, " + dateFormat + ")"
	case "TIMESTAMP":
		t.declare, t.in = "TIMESTAMP(9)", "TO_TIMESTAMP(%s, 'SYYYY-MM-DD HH24:MI:SSXFF')"
	case "TIMESTAMP WITH TIME ZONE":
		t.declare, t.in = "TIMESTAMP(9) WITH TIME ZONE", zonedValue("%s", "")
	case "TIMESTAMP WITH LOCAL TIME ZONE":
		t.declare, t.in = "TIMESTAMP(9) WITH LOCAL TIME ZONE", zonedValue("%s", "")
	case "INTERVAL DAY TO SECOND":
		t.declare, t.in = "INTERVAL DAY(9) TO SECOND(9)", "TO_DSINTERVAL(%s)"
	case "INTERVAL YEAR TO MONTH":
		t.declare, t.in = "INTERVAL YEAR(9) TO MONTH", "TO_YMINTERVAL(%s)"
	case "CLOB", "NCLOB", "BLOB", "ROWID", "UROWID":
	case "RAW", "LONG RAW":
		t.declare, t.in, t.out = "RAW(32767)", "HEXTORAW(%s)", "TO_BLOB(%s)"
	case "BOOLEAN", "PL/SQL BOOLEAN":
		t.name, t.category, t.declare, t.in = "BOOLEAN", dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL, "BOOLEAN", "%s = '1'"
	case "JSON":
		t.in = "JSON(%s)"
	case "VECTOR":
		t.in = "TO_VECTOR(%s)"
	case "OPAQUE/XMLTYPE", "XMLTYPE":
		t.name, t.category, t.declare, t.in = "XMLTYPE", categoryOf("XMLTYPE"), "SYS.XMLTYPE", "SYS.XMLTYPE(%s)"
	case "REF CURSOR":
		t.declare, t.unfillable = cursorType, "a cursor is opened in PL/SQL"+inBlock
	default:
		what := "a value"
		switch dataType {
		case "PL/SQL RECORD":
			what = "a record"
		case "TABLE", "VARRAY", "PL/SQL TABLE":
			what = "a collection"
		case "OBJECT":
			what = "an object"
		}
		t.declare, t.name = named.declared(), named.shown(dataType, schema)
		t.unfillable, t.unshown = what+" of "+t.name+" has no text"+inBlock, what+" of "+t.name+" has no text"
	}
	return t
}

const cursorType = "SYS_REFCURSOR"

// declared is the type as a variable is declared of it, empty where it has no name.
func (n namedType) declared() string {
	switch {
	case n.name == "":
		return ""
	case n.sub != "":
		return quote(n.owner, n.name, n.sub)
	case n.of == "TABLE" || n.of == "VIEW":
		return quote(n.owner, n.name) + "%ROWTYPE"
	case n.owner == "PUBLIC" || n.owner == "":
		return quote(n.name)
	}
	return quote(n.owner, n.name)
}

func (n namedType) shown(dataType, schema string) string {
	if n.name == "" {
		return dataType
	}
	name := n.name
	if n.sub != "" {
		name += "." + n.sub
	}
	if n.owner != "" && n.owner != schema {
		name = n.owner + "." + name
	}
	if n.sub == "" && (n.of == "TABLE" || n.of == "VIEW") {
		name += "%ROWTYPE"
	}
	return name
}

const (
	// outputColumn begins the names of the columns of what a call hands back.
	outputColumn = "DBSELECT$OUTPUT"

	printing = "BEGIN SYS.DBMS_OUTPUT.ENABLE(NULL); END;"
	// mostPrinted is the most lines read of what a routine printed.
	mostPrinted = 10000
	// printedSQL returns the lines a routine printed, each ended by a line feed and its own written \n.
	printedSQL = `
DECLARE
  dbselect_line VARCHAR2(32767);
  dbselect_status INTEGER;
  dbselect_lines CLOB;
  dbselect_rows SYS_REFCURSOR;
BEGIN
  FOR i IN 1 .. :1 LOOP
    SYS.DBMS_OUTPUT.GET_LINE(dbselect_line, dbselect_status);
    EXIT WHEN dbselect_status <> 0;
    dbselect_lines := dbselect_lines || REPLACE(REPLACE(TO_CLOB(dbselect_line), '\', '\\'), CHR(10), '\n') || CHR(10);
  END LOOP;
  OPEN dbselect_rows FOR SELECT dbselect_lines FROM sys.dual;
  SYS.DBMS_SQL.RETURN_RESULT(dbselect_rows);
END;`
)

var unescaped = strings.NewReplacer(`\\`, `\`, `\n`, "\n")

// RunRoutine calls the routine from a block that holds each argument in a variable of its type, so that overloads are
// told apart, and hands back each cursor, then the output values, as the results of one statement. A pipelined
// function runs in a query alone. A read-only connection runs none: Oracle does not hold a routine to reading.
func (d *DB) RunRoutine(ctx context.Context, c engine.RoutineCall, send engine.SendRoutine) error {
	if d.info.ReadOnly {
		return errors.New(readOnlyRoutine)
	}
	args, err := c.Arguments()
	if err != nil {
		return err
	}
	call, err := d.callOf(ctx, c.Routine, args)
	if err != nil {
		return err
	}
	return d.Runner.RunRoutine(ctx, c, false, send, func(ctx context.Context, run *sqldb.RoutineRun) (string, error) {
		if _, err := run.Conn.ExecContext(ctx, printing); err != nil {
			return "", err
		}
		outputs, refused := call.run(ctx, run)
		if ctx.Err() == nil {
			if err := sendPrinted(ctx, run); err != nil && refused == nil {
				return "", err
			}
		}
		if refused != nil {
			return "", unplaced(refused)
		}
		if err := run.Send.Outputs(outputs); err != nil {
			return "", err
		}
		// The console's connection commits nothing by itself.
		return "CALL", run.Commit(ctx)
	})
}

var blockPlace = regexp.MustCompile(`(?m)^(ORA-06550: line \d+, column \d+:|PL/SQL: Statement ignored)\n?`)

// unplaced is a refusal of the call's block without the lines and columns of the block, which the customer did not
// write.
func unplaced(err error) error {
	const notCompiled = 6550
	var refused *network.OracleError
	if !errors.As(err, &refused) || refused.ErrCode != notCompiled {
		return err
	}
	return &network.OracleError{ErrCode: notCompiled, ErrMsg: strings.TrimSpace(blockPlace.ReplaceAllString(refused.ErrMsg, ""))}
}

func sendPrinted(ctx context.Context, run *sqldb.RoutineRun) error {
	rows, err := run.Conn.QueryContext(ctx, printedSQL, mostPrinted+1)
	if err != nil {
		return fmt.Errorf("failed to read what the routine printed: %w", err)
	}
	_, cells, err := run.Row(rows)
	if err != nil || len(cells) == 0 || cells[0].GetIsNull() {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(cells[0].GetText(), "\n"), "\n")
	for i, line := range lines {
		if i == mostPrinted {
			return run.Send.Message(fmt.Sprintf("The routine printed more: the first %d lines are shown.", mostPrinted))
		}
		if err := run.Send.Message(unescaped.Replace(line)); err != nil {
			return err
		}
	}
	return nil
}

// routineCall is a call's SQL, its parameters, and what it hands back, whose shown values are the columns of its last
// result where it has any.
type routineCall struct {
	sql     string
	params  []any
	outputs []routineOutput
}

type routineOutput struct {
	name string
	kind plsqlType
}

func (c routineCall) run(ctx context.Context, run *sqldb.RoutineRun) ([]*dbselectv1.RoutineOutput, error) {
	rows, err := run.Conn.QueryContext(ctx, c.sql, c.params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []*dbselectv1.Cell
	for {
		columns, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		if len(columns) > 0 && strings.HasPrefix(columns[0], outputColumn) {
			if _, values, err = run.Row(rows); err != nil {
				return nil, err
			}
			break
		}
		if err := run.Result(rows, true); err != nil {
			return nil, err
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var outputs []*dbselectv1.RoutineOutput
	for _, o := range c.outputs {
		output := dbselectv1.RoutineOutput_builder{
			Name:     proto.String(o.name),
			DataType: proto.String(o.kind.name),
			Category: o.kind.category.Enum(),
		}
		if o.kind.unshown != "" {
			output.Unshown = proto.String(o.kind.unshown)
		} else {
			if len(values) == 0 {
				return nil, errors.New("the call handed back fewer values than the routine returns")
			}
			output.Value, values = values[0], values[1:]
		}
		outputs = append(outputs, output.Build())
	}
	return outputs, nil
}

// callOf writes a call of the routine, each argument named, so one left to its default is only left out. The types are
// read from the dictionary again: a record's name is not in the routine's details.
func (d *DB) callOf(ctx context.Context, r *dbselectv1.RoutineDetails, args []engine.CallArgument) (routineCall, error) {
	var call routineCall
	pkg := packageOf(r)
	key := routineKey{name: r.GetName()}
	target := quote(r.GetSchema(), r.GetName())
	object := r.GetName()
	if pkg != "" {
		id, err := strconv.Atoi(r.GetId()[strings.LastIndex(r.GetId(), "/")+1:])
		if err != nil {
			return call, fmt.Errorf("%w: %s", engine.ErrRoutineNotFound, r.GetId())
		}
		key.pkg, key.subprogram = pkg, id
		target, object = quote(r.GetSchema(), pkg, r.GetName()), pkg
	}
	types := map[int]plsqlType{}
	err := d.each(ctx, fmt.Sprintf(routineArgumentsSQL, " AND NVL(package_name, object_name) = :2"), []any{r.GetSchema(), object}, func(rows *sql.Rows) error {
		a, ok, err := scanArgument(rows, r.GetSchema())
		if ok && a.routine == key {
			types[a.position] = a.kind
		}
		return err
	})
	if err != nil {
		return call, fmt.Errorf("failed to read the routine's types: %w", err)
	}

	inQuery := strings.HasSuffix(r.GetReturnType(), pipelined)
	var b block
	assigned := ""
	if r.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION && !inQuery {
		const result = "dbselect_result"
		assigned = result + " := "
		b.declare(result, types[0].declare)
		call.outputs = b.hand(result, "", types[0])
	}
	var named []string
	pass := func(a engine.CallArgument, value string) {
		named = append(named, quote(a.GetName())+" => "+value)
	}
	for i, a := range args {
		kind, ok := types[i+1]
		if !ok {
			return call, errors.New("the routine's arguments changed: open it again")
		}
		returns := a.GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_IN
		if a.Value == nil && !returns {
			continue
		}
		value := "NULL"
		if a.Value != nil && !a.Value.GetIsNull() {
			param, err := kind.param(a.Value.GetText())
			if err != nil {
				return call, fmt.Errorf("%s: %w", a.Label(i), err)
			}
			call.params = append(call.params, param)
			value = strings.ReplaceAll(kind.in, "%s", ":"+strconv.Itoa(len(call.params)))
		}
		if inQuery {
			pass(a, value)
			continue
		}
		variable := "dbselect_a" + strconv.Itoa(i+1)
		b.declare(variable, kind.declare)
		if a.Value != nil {
			b.do(variable + " := " + value)
		}
		pass(a, variable)
		if returns {
			call.outputs = append(call.outputs, b.hand(variable, a.GetName(), kind)...)
		}
	}
	routine := target
	if len(named) > 0 {
		routine += "(" + strings.Join(named, ", ") + ")"
	}
	if inQuery {
		if len(named) == 0 {
			routine += "()"
		}
		call.sql = "SELECT * FROM TABLE(" + routine + ")"
		return call, nil
	}
	call.sql = b.text(assigned + routine)
	return call, nil
}

// param is a value's parameter, from its text as a result shows it.
func (t plsqlType) param(text string) (any, error) {
	if zone, ok := zoneOf(t.declare); ok {
		return zonedText(text, zone)
	}
	switch t.declare {
	case "BOOLEAN":
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true", "t", "yes", "y", "1":
			return "1", nil
		case "false", "f", "no", "n", "0":
			return "0", nil
		}
		return nil, fmt.Errorf("%q is neither true nor false", text)
	case "RAW(32767)":
		return strings.TrimPrefix(text, `\x`), nil
	case "BLOB":
		bytes, err := hex.DecodeString(strings.TrimPrefix(text, `\x`))
		if err != nil {
			return nil, fmt.Errorf("a BLOB is written as \\x and its hex: %w", err)
		}
		var blob oratypes.Blob
		return &blob, blob.SetValue(bytes)
	case "CLOB", "NCLOB":
		var clob oratypes.Clob
		return &clob, clob.SetValue(text)
	}
	return text, nil
}

// block is the PL/SQL a call is written in.
type block struct {
	declared, before, after, columns []string
}

func (b *block) declare(variable, declared string) {
	b.declared = append(b.declared, variable+" "+declared)
}

func (b *block) do(statement string) {
	b.before = append(b.before, statement)
}

// hand returns a variable's value to the client: a cursor as a result, and any other as a column of the block's last.
func (b *block) hand(variable, name string, kind plsqlType) []routineOutput {
	switch {
	case kind.declare == cursorType:
		// A routine may leave its cursor unopened.
		b.after = append(b.after, "IF "+variable+"%ISOPEN THEN SYS.DBMS_SQL.RETURN_RESULT("+variable+"); END IF")
		return nil
	case kind.unshown != "":
	case kind.declare == "BOOLEAN":
		// SQL has a BOOLEAN from 23ai on.
		text := variable + "_text"
		b.declare(text, "VARCHAR2(5)")
		b.after = append(b.after, text+" := CASE WHEN "+variable+" THEN 'true' WHEN NOT "+variable+" THEN 'false' END")
		b.columns = append(b.columns, text)
	default:
		b.columns = append(b.columns, strings.ReplaceAll(kind.out, "%s", variable))
	}
	return []routineOutput{{name: name, kind: kind}}
}

func (b *block) text(call string) string {
	statements := append(append(b.before, call), b.after...)
	if len(b.columns) > 0 {
		const rows = "dbselect_rows"
		b.declare(rows, cursorType)
		columns := make([]string, len(b.columns))
		for i, c := range b.columns {
			columns[i] = c + " AS " + quote(outputColumn+strconv.Itoa(i+1))
		}
		statements = append(statements, "OPEN "+rows+" FOR SELECT "+strings.Join(columns, ", ")+" FROM sys.dual", "SYS.DBMS_SQL.RETURN_RESULT("+rows+")")
	}
	var text strings.Builder
	if len(b.declared) > 0 {
		text.WriteString("DECLARE\n  " + strings.Join(b.declared, ";\n  ") + ";\n")
	}
	text.WriteString("BEGIN\n  " + strings.Join(statements, ";\n  ") + ";\nEND;")
	return text.String()
}

// PlanRoutine replaces a part of the routine, whose grants stay. Oracle keeps a source that does not compile, and
// Routine reads why.
func (d *DB) PlanRoutine(_ context.Context, routine *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart, source string) (engine.RoutinePlan, error) {
	if packageOf(routine) != "" {
		return engine.RoutinePlan{}, errors.New(routine.GetUneditable())
	}
	p, err := newSource(routine, part, source)
	if err != nil {
		return engine.RoutinePlan{}, err
	}
	statement := unslashed(p.Replacing(quote(routine.GetSchema())))
	return engine.RoutinePlan{Statements: []engine.Statement{engine.DDL(statement)}, ID: routine.GetId()}, nil
}

// newSource is a source of a part of a routine, which must make that part of it and no other.
func newSource(routine *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart, source string) (engine.RoutineSource, error) {
	p, err := engine.ParseRoutine(source, sqlsplit.Oracle)
	if err != nil {
		return p, err
	}
	return p, p.SameRoutine(routine, part, func(n sqlsplit.Name, want string) bool {
		return n.Text == want || !n.Quoted && strings.ToUpper(n.Text) == want
	})
}

// unslashed is a statement without the slash on a line of its own that has SQL*Plus run it, which Oracle would compile.
func unslashed(statement string) string {
	statement = strings.TrimSpace(statement)
	if at := strings.LastIndex(statement, "\n"); at >= 0 && strings.TrimSpace(statement[at:]) == "/" {
		statement = strings.TrimSpace(statement[:at])
	}
	return statement
}

func (d *DB) ApplyRoutine(ctx context.Context, plan engine.RoutinePlan) error {
	if _, err := d.Runner.ApplyDDL(ctx, plan.Statements); err != nil {
		return &engine.RoutineRefused{Err: err}
	}
	return nil
}
