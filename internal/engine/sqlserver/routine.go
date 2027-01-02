package sqlserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/golang-sql/sqlexp"
	mssql "github.com/microsoft/go-mssqldb"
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

// A schema's routines, or the one named by @p2 where it is not empty: the routines, their parameters, and the columns
// of the functions that return a table. A function's own value is its parameter 0.
const (
	ofRoutines = `o.type IN ('P', 'PC', 'FN', 'IF', 'TF', 'FS', 'FT') AND SCHEMA_NAME(o.schema_id) = @p1 AND (@p2 = '' OR o.name = @p2)`

	readRoutinesSQL = `
SELECT o.name, RTRIM(o.type), m.definition, COALESCE(OBJECTPROPERTY(o.object_id, 'IsEncrypted'), 0), o.is_ms_shipped,
       COALESCE((SELECT CAST(ep.value AS NVARCHAR(4000)) FROM sys.extended_properties ep
                 WHERE ep.class = 1 AND ep.major_id = o.object_id AND ep.minor_id = 0 AND ep.name = 'MS_Description'), '')
FROM sys.all_objects o
LEFT JOIN sys.all_sql_modules m ON m.object_id = o.object_id
WHERE ` + ofRoutines + `
ORDER BY o.name`

	// A vector's system type is varbinary, so only an alias is looked up by it.
	typeColumns = `CASE WHEN t.is_user_defined = 1 THEN COALESCE(TYPE_NAME(t.system_type_id), t.name) ELSE t.name END, t.name, SCHEMA_NAME(t.schema_id), t.is_user_defined, t.is_table_type`

	readParametersSQL = `
SELECT o.name, p.parameter_id, p.name, p.is_output, p.is_cursor_ref, p.has_default_value, COALESCE(CAST(p.default_value AS NVARCHAR(4000)), ''),
       p.max_length, p.precision, p.scale, ` + typeColumns + `
FROM sys.all_parameters p
JOIN sys.all_objects o ON o.object_id = p.object_id
JOIN sys.types t ON t.user_type_id = p.user_type_id
WHERE ` + ofRoutines + `
ORDER BY o.name, p.parameter_id`

	readTableColumnsSQL = `
SELECT o.name, c.name, c.max_length, c.precision, c.scale, ` + typeColumns + `
FROM sys.all_columns c
JOIN sys.all_objects o ON o.object_id = c.object_id
JOIN sys.types t ON t.user_type_id = c.user_type_id
WHERE ` + ofRoutines + `
ORDER BY o.name, c.column_id`
)

// declaredType is the type of a parameter or a column, as the catalog holds it.
type declaredType struct {
	maxLength, precision, scale int
	// base is the system type, and name the type itself: its own where it is an alias.
	base, name, schema string
	userDefined, table bool
}

func (t *declaredType) dest() []any {
	return []any{&t.maxLength, &t.precision, &t.scale, &t.base, &t.name, &t.schema, &t.userDefined, &t.table}
}

func (t *declaredType) String() string {
	switch {
	case t.userDefined:
		return quote(t.schema, t.name)
	case t.name == "vector":
		// Eight bytes of header, and four a dimension.
		return fmt.Sprintf("vector(%d)", (t.maxLength-8)/4)
	}
	return typeName(t.name, t.maxLength, t.precision, t.scale)
}

func (d *DB) Routines(ctx context.Context, schema string) ([]*dbselectv1.RoutineDetails, error) {
	return d.readRoutines(ctx, schema, "")
}

func (d *DB) Routine(ctx context.Context, schema, id string) (*dbselectv1.RoutineDetails, error) {
	if id != "" {
		routines, err := d.readRoutines(ctx, schema, id)
		if err != nil {
			return nil, err
		}
		if len(routines) == 1 {
			return routines[0], nil
		}
	}
	return nil, fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, schema, id)
}

func (d *DB) readRoutines(ctx context.Context, schema, name string) ([]*dbselectv1.RoutineDetails, error) {
	return again(func() ([]*dbselectv1.RoutineDetails, error) { return d.routines(ctx, schema, name) })
}

func (d *DB) routines(ctx context.Context, schema, name string) ([]*dbselectv1.RoutineDetails, error) {
	args := []any{schema, name}
	var out []*dbselectv1.RoutineDetails
	byName := map[string]*dbselectv1.RoutineDetails{}
	defaults := map[string]map[string]string{}
	err := d.each(ctx, readRoutinesSQL, args, func(rows *sql.Rows) error {
		var name, objectType, comment string
		var definition sql.NullString
		var encrypted, shipped bool
		if err := rows.Scan(&name, &objectType, &definition, &encrypted, &shipped, &comment); err != nil {
			return err
		}
		r := dbselectv1.RoutineDetails_builder{
			Id:       proto.String(name),
			Schema:   proto.String(schema),
			Name:     proto.String(name),
			Kind:     dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION.Enum(),
			Language: proto.String("SQL"),
			Comment:  proto.String(comment),
		}
		if objectType == "P" || objectType == "PC" {
			r.Kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE.Enum()
		}
		clr := objectType == "PC" || objectType == "FS" || objectType == "FT"
		switch {
		case clr:
			r.Language = proto.String("CLR")
			r.Unreadable = proto.String("it is written in .NET: the database holds its compiled assembly, not its source")
		case encrypted:
			r.Unreadable = proto.String("SQL Server holds it encrypted, so its source cannot be read")
		case !definition.Valid:
			r.Unreadable = proto.String("this login may not read its source: it needs VIEW DEFINITION on it")
		default:
			r.Source = proto.String(renamed(definition.String, schema, name))
			defaults[name] = parameterDefaults(definition.String)
		}
		switch {
		case shipped:
			r.Uneditable = proto.String("it is SQL Server's own")
		case r.Unreadable != nil:
			r.Uneditable = r.Unreadable
		}
		routine := r.Build()
		out = append(out, routine)
		byName[name] = routine
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the routines: %w", err)
	}

	err = d.each(ctx, readParametersSQL, args, func(rows *sql.Rows) error {
		var routine, name, clrDefault string
		var id int
		var output, cursor, hasDefault bool
		var t declaredType
		if err := rows.Scan(append([]any{&routine, &id, &name, &output, &cursor, &hasDefault, &clrDefault}, t.dest()...)...); err != nil {
			return err
		}
		r, ok := byName[routine]
		if !ok {
			return nil
		}
		if id == 0 {
			r.SetReturnType(t.String())
			return nil
		}
		a := dbselectv1.RoutineArgument_builder{
			Name:     proto.String(name),
			Mode:     dbselectv1.ArgumentMode_ARGUMENT_MODE_IN.Enum(),
			DataType: proto.String(t.String()),
			Category: categoryOf(t.base).Enum(),
		}
		// The catalog says a default of a .NET routine alone.
		if text, ok := defaults[routine][strings.ToLower(name)]; ok {
			a.HasDefault, a.DefaultValue = proto.Bool(true), proto.String(text)
		} else if hasDefault {
			a.HasDefault, a.DefaultValue = proto.Bool(true), proto.String(clrDefault)
		}
		switch {
		case cursor:
			a.Mode = dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT.Enum()
			a.DataType = proto.String("cursor")
			a.Category = dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER.Enum()
			a.Unfillable = proto.String(cursorUnshown)
		case t.table:
			a.HasDefault = proto.Bool(true)
			a.Unfillable = proto.String("a table: a run passes it empty")
		case output:
			// T-SQL's OUTPUT takes a value too, and one left out goes in as NULL.
			a.Mode = dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT.Enum()
			if a.HasDefault == nil {
				a.HasDefault, a.DefaultValue = proto.Bool(true), proto.String("NULL")
			}
		}
		r.SetArguments(append(r.GetArguments(), a.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the routines' parameters: %w", err)
	}

	columns := map[string][]string{}
	err = d.each(ctx, readTableColumnsSQL, args, func(rows *sql.Rows) error {
		var routine, name string
		var t declaredType
		if err := rows.Scan(append([]any{&routine, &name}, t.dest()...)...); err != nil {
			return err
		}
		columns[routine] = append(columns[routine], name+" "+t.String())
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the columns of the table functions: %w", err)
	}
	for name, r := range byName {
		if r.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION && r.GetReturnType() == "" {
			r.SetReturnType("TABLE(" + strings.Join(columns[name], ", ") + ")")
		}
	}
	return out, nil
}

const cursorUnshown = "a cursor: T-SQL alone reads it, from a query tab"

// renamed is a routine's definition under the name it has: sp_rename and a move to another schema leave the
// definition as it was written.
func renamed(definition, schema, name string) string {
	p, err := engine.ParseRoutine(definition, sqlsplit.TSQL)
	if err != nil || p.Name.Text == name && (p.Schema.Text == "" || p.Schema.Text == schema) {
		return definition
	}
	return p.Named(quote(schema, name))
}

// token is a T-SQL token that is neither space nor a comment.
type token struct {
	text       string
	start, end int
}

// tokensOf are the tokens of a routine's header. A name in quotes keeps them.
func tokensOf(r []rune) []token {
	var out []token
	word := func(c rune) bool {
		return unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("_@#$.", c)
	}
	for i := 0; i < len(r); {
		start := i
		next := func(n int) rune {
			if i+n < len(r) {
				return r[i+n]
			}
			return 0
		}
		quoted := func(end rune) {
			for i++; i < len(r); i++ {
				if r[i] != end {
					continue
				}
				if next(1) != end {
					i++
					return
				}
				i++
			}
		}
		switch c := r[i]; {
		case unicode.IsSpace(c):
			i++
			continue
		case c == '-' && next(1) == '-':
			for i < len(r) && r[i] != '\n' {
				i++
			}
			continue
		case c == '/' && next(1) == '*':
			depth := 0
			for i < len(r) {
				switch {
				case r[i] == '/' && next(1) == '*':
					depth++
					i += 2
				case r[i] == '*' && next(1) == '/':
					depth--
					i += 2
				default:
					i++
				}
				if depth == 0 {
					break
				}
			}
			continue
		case (c == 'N' || c == 'n') && next(1) == '\'':
			i++
			quoted('\'')
		case c == '\'' || c == '"':
			quoted(c)
		case c == '[':
			quoted(']')
		case word(c):
			for i < len(r) && word(r[i]) {
				i++
			}
		default:
			i++
		}
		out = append(out, token{text: string(r[start:i]), start: start, end: i})
	}
	return out
}

// parameterDefaults are the defaults a routine's header declares, by the parameter's name in lower case, each as it is
// written: the catalog holds none of them.
func parameterDefaults(definition string) map[string]string {
	_, rest := sqlsplit.CutLead(definition, sqlsplit.TSQL, "CREATE", "OR", "ALTER", "PROCEDURE", "PROC", "FUNCTION")
	_, rest = sqlsplit.CutName(rest, sqlsplit.TSQL)
	r := []rune(rest)
	tokens := tokensOf(r)
	i := 0
	is := func(words ...string) bool {
		return i < len(tokens) && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(tokens[i].text, w) })
	}
	if is(";") {
		// A numbered procedure's number.
		i += 2
	}
	if is("(") {
		i++
	}
	defaults := map[string]string{}
	for i < len(tokens) && strings.HasPrefix(tokens[i].text, "@") {
		name := strings.ToLower(tokens[i].text)
		if i++; is("AS") {
			i++
		}
		depth, from := 0, -1
		to := 0
		for ; i < len(tokens) && (depth > 0 || !is(",", ")", "AS", "WITH", "FOR", "RETURNS")); i++ {
			switch tokens[i].text {
			case "(":
				depth++
			case ")":
				depth--
			case "=":
				from = tokens[i].end
				continue
			}
			if from >= 0 && !is("OUT", "OUTPUT", "READONLY") {
				to = tokens[i].end
			}
		}
		if from >= 0 && to > from {
			defaults[name] = strings.TrimSpace(string(r[from:to]))
		}
		if !is(",") {
			break
		}
		i++
	}
	return defaults
}

// constant is a parameter's default as an expression: a bare word there is a string, and nowhere else.
func constant(text string) string {
	tokens := tokensOf([]rune(text))
	if len(tokens) != 1 || strings.EqualFold(text, "NULL") {
		return text
	}
	c := []rune(tokens[0].text)
	switch {
	case c[0] == '[' || c[0] == '"':
		names, _ := sqlsplit.CutName(text, sqlsplit.TSQL)
		if len(names) == 1 {
			return nLiteral(names[0].Text)
		}
	case unicode.IsLetter(c[0]) && c[len(c)-1] != '\'':
		return nLiteral(tokens[0].text)
	}
	return text
}

// localType is the type of the variable an argument goes through: T-SQL has no variable of the types its large ones
// replaced.
func localType(dataType string) string {
	switch dataType {
	case "text":
		return "varchar(max)"
	case "ntext":
		return "nvarchar(max)"
	case "image":
		return "varbinary(max)"
	}
	return dataType
}

// shown is a variable as a result shows it: SQL Server sends the types it keeps in .NET as bytes of its own.
func shown(variable, dataType string) string {
	switch dataType {
	case "hierarchyid", "geography", "geometry":
		return variable + ".ToString()"
	}
	return variable
}

// batchOf writes the batch that calls the routine: each value is a parameter put in a variable of the argument's own
// type. What the routine hands back is the last result set, its first column named mark.
func batchOf(r *dbselectv1.RoutineDetails, args []engine.CallArgument, maxRows int, mark string) (batch string, values []any) {
	procedure := r.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
	declare := []string{"@dbselect_returned int"}
	if !procedure && !returnsTable(r) {
		declare[0] = "@dbselect_returned " + r.GetReturnType()
	}
	var set, pass []string
	returned := []string{shown("@dbselect_returned", r.GetReturnType()) + " AS " + quote(mark)}
	for i, a := range args {
		variable := "@dbselect_" + strconv.Itoa(i+1)
		output := a.GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_IN
		if a.Value == nil && !output && procedure {
			continue
		}
		if a.Value == nil && !output && a.GetUnfillable() == "" {
			pass = append(pass, "DEFAULT")
			continue
		}
		declare = append(declare, variable+" "+localType(a.GetDataType()))
		switch {
		case a.Value != nil:
			values = append(values, engine.Arg(a.Value))
			param := dialect.Param(len(values))
			if a.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
				param = hexBytes.Decode(param)
			}
			set = append(set, "SET "+variable+" = "+param+";")
		case a.GetUnfillable() == "" && !strings.EqualFold(a.GetDefaultValue(), "NULL"):
			set = append(set, "SET "+variable+" = "+constant(a.GetDefaultValue())+";")
		}
		switch {
		case !procedure:
			pass = append(pass, variable)
		case output:
			pass = append(pass, a.GetName()+" = "+variable+" OUTPUT")
			if a.GetDataType() != "cursor" {
				returned = append(returned, shown(variable, a.GetDataType())+" AS "+quote(a.GetName()))
			}
		default:
			pass = append(pass, a.GetName()+" = "+variable)
		}
	}
	name := quote(r.GetSchema(), r.GetName())
	arguments := strings.Join(pass, ", ")
	var b strings.Builder
	b.WriteString("DECLARE " + strings.Join(declare, ", ") + ";\n")
	if len(set) > 0 {
		// A value of the wrong type ends its statement alone, and the call would go on without it: THROW ends the batch.
		b.WriteString("BEGIN TRY\n" + strings.Join(set, "\n") + "\nEND TRY\nBEGIN CATCH\nTHROW;\nEND CATCH;\n")
	}
	switch {
	case procedure:
		b.WriteString("EXEC @dbselect_returned = " + name + " " + arguments + ";\nSELECT " + strings.Join(returned, ", ") + ";")
	case returnsTable(r):
		b.WriteString("SELECT TOP (" + strconv.Itoa(maxRows+1) + ") * FROM " + name + "(" + arguments + ");")
	default:
		b.WriteString("SET @dbselect_returned = " + name + "(" + arguments + ");\nSELECT " + returned[0] + ";")
	}
	return b.String(), values
}

func returnsTable(r *dbselectv1.RoutineDetails) bool {
	return strings.HasPrefix(r.GetReturnType(), "TABLE(")
}

// messages are what the server sends of a batch, in its order, read as they arrive: the driver holds a few, and stops
// reading the batch's rows while no one takes the next.
type messages struct {
	mu   sync.Mutex
	held []sqlexp.RawMessage
	came chan struct{}
}

func (m *messages) read(ctx context.Context, from *sqlexp.ReturnMessage) {
	for {
		message := from.Message(ctx)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		m.held = append(m.held, message)
		m.mu.Unlock()
		select {
		case m.came <- struct{}{}:
		default:
		}
	}
}

// next is the next message, or ctx's end.
func (m *messages) next(ctx context.Context) (sqlexp.RawMessage, error) {
	for {
		m.mu.Lock()
		if len(m.held) > 0 {
			message := m.held[0]
			m.held = m.held[1:]
			m.mu.Unlock()
			return message, nil
		}
		m.mu.Unlock()
		select {
		case <-m.came:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// RunRoutine calls the routine in a batch of its own, outside a transaction, so that what it commits is its own
// affair. SQL Server opens no read-only connection to hold it to.
func (d *DB) RunRoutine(ctx context.Context, c engine.RoutineCall, send engine.SendRoutine) error {
	args, err := c.Arguments()
	if err != nil {
		return err
	}
	mark := "dbselect_" + rand.Text()
	batch, values := batchOf(c.Routine, args, c.MaxRows, mark)
	return d.Runner.RunRoutine(ctx, c, d.info.ReadOnly, send, func(ctx context.Context, run *sqldb.RoutineRun) (string, error) {
		tag := "EXEC"
		if c.Routine.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION {
			tag = "SELECT"
		}
		return tag, call(ctx, run, c.Routine, args, batch, values, mark)
	})
}

// call runs the batch and sends its messages, its result sets, and what the routine handed back. A batch goes on past
// an error that ends one statement, so the first is what the run failed with, and those after it are messages.
func call(ctx context.Context, run *sqldb.RoutineRun, r *dbselectv1.RoutineDetails, args []engine.CallArgument, batch string, values []any, mark string) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var queue sqlexp.ReturnMessage
	rows, err := run.Conn.QueryContext(ctx, batch, append([]any{&queue}, values...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	sent := &messages{came: make(chan struct{}, 1)}
	crash.Go(func() {
		defer stop()
		sent.read(ctx, &queue)
	})

	var refused error
	for more := true; more; {
		message, err := sent.next(ctx)
		if err != nil {
			return err
		}
		switch message := message.(type) {
		case sqlexp.MsgNotice:
			err = run.Send.Message(message.Message.String())
		case sqlexp.MsgError:
			if refused == nil {
				refused = message.Error
				break
			}
			var after mssql.Error
			if errors.As(message.Error, &after) {
				err = run.Send.Message(fmt.Sprintf("Msg %d: %s", after.Number, after.Message))
			}
		case sqlexp.MsgNext:
			more, err = result(run, rows, r, args, mark, refused == nil)
		case sqlexp.MsgNextResultSet:
			more = rows.NextResultSet()
		}
		if err != nil {
			return err
		}
	}
	if refused == nil {
		refused = rows.Err()
	}
	return refused
}

// result sends the result set rows is at, or what the routine handed back, which is the last: more is one that another
// may follow. A function that failed handed back nothing.
func result(run *sqldb.RoutineRun, rows *sql.Rows, r *dbselectv1.RoutineDetails, args []engine.CallArgument, mark string, succeeded bool) (more bool, err error) {
	names, err := rows.Columns()
	if err != nil {
		return false, err
	}
	if len(names) == 0 || names[0] != mark {
		return true, run.Result(rows, returnsTable(r))
	}
	_, cells, err := run.Row(rows)
	function := r.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
	if err != nil || len(cells) == 0 || function && !succeeded {
		return false, err
	}
	first := dbselectv1.RoutineOutput_builder{DataType: proto.String("int"), Category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER.Enum(), Value: cells[0]}
	if function {
		first.DataType, first.Category = proto.String(r.GetReturnType()), categoryOf(r.GetReturnType()).Enum()
	}
	outputs := []*dbselectv1.RoutineOutput{first.Build()}
	cells = cells[1:]
	for _, a := range args {
		if a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_IN {
			continue
		}
		output := dbselectv1.RoutineOutput_builder{
			Name:     proto.String(a.GetName()),
			DataType: proto.String(a.GetDataType()),
			Category: a.GetCategory().Enum(),
		}
		if a.GetDataType() == "cursor" {
			output.Unshown = proto.String(cursorUnshown)
		} else {
			output.Value, cells = cells[0], cells[1:]
		}
		outputs = append(outputs, output.Build())
	}
	return false, run.Send.Outputs(outputs)
}

const settingsSQL = `
SELECT m.uses_ansi_nulls, m.uses_quoted_identifier, CASE WHEN OBJECT_ID(@p2) = m.object_id THEN 1 ELSE 0 END
FROM sys.sql_modules m
WHERE m.object_id = OBJECT_ID(@p1)`

// PlanRoutine is ALTER, which keeps the routine's permissions and its comment, under the two settings a module keeps
// from the session that made it.
func (d *DB) PlanRoutine(ctx context.Context, routine *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart, source string) (engine.RoutinePlan, error) {
	var plan engine.RoutinePlan
	batches, err := sqlsplit.Split(source, sqlsplit.TSQL)
	if err != nil {
		return plan, err
	}
	if len(batches) != 1 {
		return plan, errors.New("the source is one batch: the statement that makes the routine, and nothing after a GO")
	}
	// What comes before the batch stays, so that an error's line is the source's.
	source = string([]rune(source)[:batches[0].Offset+batches[0].Length])
	p, err := engine.ParseRoutine(source, sqlsplit.TSQL)
	if err != nil {
		return plan, err
	}
	if err := p.SameRoutine(routine, part, func(n sqlsplit.Name, want string) bool { return strings.EqualFold(n.Text, want) }); err != nil {
		return plan, err
	}
	schema := p.Schema.Text
	if schema == "" {
		schema = routine.GetSchema()
	}
	var ansiNulls, quotedIdentifier, same bool
	err = d.row(ctx, settingsSQL, quote(routine.GetSchema(), routine.GetName()), quote(schema, p.Name.Text)).Scan(&ansiNulls, &quotedIdentifier, &same)
	if errors.Is(err, sql.ErrNoRows) {
		return plan, fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, routine.GetSchema(), routine.GetName())
	}
	if err != nil {
		return plan, fmt.Errorf("failed to read the routine's settings: %w", err)
	}
	if !same {
		// Only the database knows whether its names' case tells them apart.
		return plan, fmt.Errorf("the source makes %s.%s, and this is %s.%s: run it in a query tab to make another routine", schema, p.Name.Text, routine.GetSchema(), routine.GetName())
	}
	plan.ID = routine.GetId()
	if !ansiNulls {
		plan.Setup = append(plan.Setup, engine.DDL("SET ANSI_NULLS OFF"))
	}
	if !quotedIdentifier {
		plan.Setup = append(plan.Setup, engine.DDL("SET QUOTED_IDENTIFIER OFF"))
	}
	plan.Statements = []engine.Statement{engine.DDL(p.Altering(quote(routine.GetSchema())))}
	return plan, nil
}

func (d *DB) ApplyRoutine(ctx context.Context, plan engine.RoutinePlan) error {
	return d.Alone(ctx, func(conn *sql.Conn) error {
		for _, st := range slices.Concat(plan.Setup, plan.Statements) {
			if _, err := conn.ExecContext(ctx, st.SQL); err != nil {
				return refusedSource(err)
			}
		}
		return nil
	})
}

// refusedSource is the first of a source's errors, which the driver returns after the others.
func refusedSource(err error) error {
	var refused mssql.Error
	if !errors.As(err, &refused) {
		return err
	}
	if len(refused.All) > 0 {
		refused = refused.All[0]
	}
	return &engine.RoutineRefused{Line: int(refused.LineNo), Err: refused}
}
