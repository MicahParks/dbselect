package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.RoutineRunner  = (*PostgreSQL)(nil)
	_ engine.RoutineAlterer = (*PostgreSQL)(nil)
)

// routineIDSQL is a routine's id: its name and the types it takes, which are what PostgreSQL tells overloads by. A
// function and a procedure share their names.
const routineIDSQL = `p.proname || '(' || pg_catalog.oidvectortypes(p.proargtypes) || ')'`

// refcursor is the type of a cursor's name.
const refcursor = "refcursor"

// readRoutinesSQL is a schema's routines, or the one whose id is $2 where it is not empty. pg_get_functiondef refuses an
// aggregate.
const readRoutinesSQL = `
SELECT ` + routineIDSQL + `, p.proname, p.prokind::text, p.proretset,
       pg_catalog.format_type(p.prorettype, NULL),
       COALESCE(pg_catalog.pg_get_function_result(p.oid), ''),
       l.lanname,
       COALESCE(pg_catalog.obj_description(p.oid, 'pg_proc'), ''),
       CASE WHEN p.prokind <> 'a' THEN pg_catalog.pg_get_functiondef(p.oid) ELSE '' END,
       COALESCE((SELECT e.extname FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_extension e ON e.oid = d.refobjid
                 WHERE d.classid = 'pg_catalog.pg_proc'::regclass AND d.objid = p.oid
                   AND d.refclassid = 'pg_catalog.pg_extension'::regclass AND d.deptype = 'e'
                 LIMIT 1), ''),
       COALESCE((SELECT pg_catalog.json_agg(pg_catalog.json_build_object(
                          'name', COALESCE(p.proargnames[a.n], ''),
                          'mode', COALESCE(p.proargmodes[a.n]::text, 'i'),
                          'type', pg_catalog.format_type(a.type, NULL),
                          'typname', t.typname, 'typcategory', t.typcategory::text, 'pseudo', t.typtype = 'p',
                          'default', pg_catalog.pg_get_function_arg_default(p.oid, a.n::int),
                          'labels', CASE WHEN t.typtype = 'e' THEN ARRAY(SELECT e.enumlabel::text FROM pg_catalog.pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder) END
                        ) ORDER BY a.n)
                 FROM unnest(COALESCE(p.proallargtypes, p.proargtypes::oid[])) WITH ORDINALITY a(type, n)
                 JOIN pg_catalog.pg_type t ON t.oid = a.type), '[]')::text
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
JOIN pg_catalog.pg_language l ON l.oid = p.prolang
WHERE n.nspname = $1 AND ($2 = '' OR ` + routineIDSQL + ` = $2)
ORDER BY p.proname, 1`

type routineArgument struct {
	Name        string   `json:"name"`
	Mode        string   `json:"mode"`
	Type        string   `json:"type"`
	Typname     string   `json:"typname"`
	Typcategory string   `json:"typcategory"`
	Pseudo      bool     `json:"pseudo"`
	Default     *string  `json:"default"`
	Labels      []string `json:"labels"`
}

func (d *PostgreSQL) Routines(ctx context.Context, schema string) ([]*dbselectv1.RoutineDetails, error) {
	return d.readRoutines(ctx, d.pool, schema, "")
}

func (d *PostgreSQL) Routine(ctx context.Context, schema, id string) (*dbselectv1.RoutineDetails, error) {
	routines, err := d.readRoutines(ctx, d.pool, schema, id)
	if err != nil {
		return nil, err
	}
	if len(routines) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, schema, id)
	}
	return routines[0], nil
}

func (d *DB) readRoutines(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, schema, id string) ([]*dbselectv1.RoutineDetails, error) {
	rows, err := q.Query(ctx, readRoutinesSQL, schema, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read the routines: %w", err)
	}
	defer rows.Close()
	var out []*dbselectv1.RoutineDetails
	for rows.Next() {
		var id, name, prokind, returns, result, language, comment, source, extension, arguments string
		var set bool
		if err := rows.Scan(&id, &name, &prokind, &set, &returns, &result, &language, &comment, &source, &extension, &arguments); err != nil {
			return nil, fmt.Errorf("failed to read a routine: %w", err)
		}
		var args []routineArgument
		if err := json.Unmarshal([]byte(arguments), &args); err != nil {
			return nil, fmt.Errorf("failed to read a routine's arguments: %w", err)
		}
		r := dbselectv1.RoutineDetails_builder{
			Id:         proto.String(id),
			Schema:     proto.String(schema),
			Name:       proto.String(name),
			Kind:       prokinds[prokind].Enum(),
			ReturnType: proto.String(result),
			Language:   proto.String(language),
			Comment:    proto.String(comment),
			Source:     proto.String(source),
			Extension:  proto.String(extension),
		}
		if source != "" {
			r.Source = proto.String(strings.TrimRight(source, "\n") + "\n")
		}
		for _, a := range args {
			// A TABLE's columns are its result's.
			if a.Mode != "t" {
				r.Arguments = append(r.Arguments, argumentOf(a))
			}
		}
		switch {
		case prokind == "a":
			r.Unreadable = proto.String("PostgreSQL writes no source for an aggregate")
			r.Unrunnable = proto.String("an aggregate runs over a query's rows: call it from a query tab")
			r.Uneditable = proto.String("an aggregate is made again by CREATE OR REPLACE AGGREGATE, in a query tab")
		case prokind == "w":
			r.Unrunnable = proto.String("a window function runs over a query's rows: call it from a query tab")
		case returns == "trigger" || returns == "event_trigger":
			r.Unrunnable = proto.String("a trigger runs this function: it cannot be called alone")
		}
		if extension != "" {
			r.Uneditable = proto.String("the extension " + extension + " made it: an update of the extension replaces it")
		}
		out = append(out, r.Build())
	}
	return out, rows.Err()
}

func argumentOf(a routineArgument) *dbselectv1.RoutineArgument {
	mode := dbselectv1.ArgumentMode_ARGUMENT_MODE_IN
	switch a.Mode {
	case "o":
		mode = dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT
	case "b":
		mode = dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT
	}
	b := dbselectv1.RoutineArgument_builder{
		Name:       proto.String(a.Name),
		Mode:       mode.Enum(),
		DataType:   proto.String(a.Type),
		Category:   category(a.Typcategory, a.Typname).Enum(),
		Variadic:   proto.Bool(a.Mode == "v"),
		HasDefault: proto.Bool(a.Default != nil),
		EnumLabels: a.Labels,
	}
	if a.Default != nil {
		b.DefaultValue = a.Default
	}
	if a.Pseudo && !strings.HasPrefix(a.Type, "any") && mode != dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT {
		b.Unfillable = proto.String("no value has the type " + a.Type)
	}
	return b.Build()
}

// castOf is the type a value's parameter is cast to, so that overloads are told apart as the routine's id tells them.
// A polymorphic argument takes any type, and a value typed in a form is text.
func castOf(a *dbselectv1.RoutineArgument) string {
	switch a.GetDataType() {
	case "anyelement", "anynonarray", "anyenum", "anycompatible", "anycompatiblenonarray", `"any"`:
		return "text"
	case "anyarray", "anycompatiblearray":
		return "text[]"
	}
	return a.GetDataType()
}

// callOf writes a call of the routine and its parameters. An argument left to its default is not named, and those
// after it are named, which PostgreSQL asks of them.
func callOf(r *dbselectv1.RoutineDetails, args []engine.CallArgument) (string, []*dbselectv1.Cell, error) {
	procedure := r.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
	var parts []string
	var values []*dbselectv1.Cell
	left := -1
	for i, a := range args {
		out := a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT
		if out && !procedure {
			continue
		}
		if a.Value == nil && !out {
			if left < 0 {
				left = i
			}
			continue
		}
		part := "NULL"
		if !out {
			values = append(values, a.Value)
			part = fmt.Sprintf("$%d::%s", len(values), castOf(a.RoutineArgument))
		}
		if left >= 0 {
			if a.GetName() == "" {
				return "", nil, fmt.Errorf("%s has no name, so PostgreSQL takes no value for it while %s is left to its default: give that one a value", a.Label(i), args[left].Label(left))
			}
			part = ident(a.GetName()) + " => " + part
		}
		if a.GetVariadic() {
			part = "VARIADIC " + part
		}
		parts = append(parts, part)
	}
	call := ident(r.GetSchema(), r.GetName()) + "(" + strings.Join(parts, ", ") + ")"
	switch {
	case procedure:
		return "CALL " + call, values, nil
	case strings.HasSuffix(r.GetReturnType(), "record") && !slices.ContainsFunc(args, returnsValue):
		// A record of no declared columns is a value alone: FROM would ask for the columns.
		return "SELECT " + call, values, nil
	}
	return "SELECT * FROM " + call, values, nil
}

// returnsValue is an argument that hands a value back.
func returnsValue(a engine.CallArgument) bool {
	return a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT || a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT
}

// returnsCursor is a routine that hands back a cursor, which lives as long as its transaction.
func returnsCursor(r *dbselectv1.RoutineDetails, args []engine.CallArgument) bool {
	return strings.TrimPrefix(r.GetReturnType(), "SETOF ") == refcursor || slices.ContainsFunc(args, func(a engine.CallArgument) bool {
		return returnsValue(a) && a.GetDataType() == refcursor
	})
}

func (d *PostgreSQL) RunRoutine(ctx context.Context, c engine.RoutineCall, send engine.SendRoutine) error {
	args, err := c.Arguments()
	if err != nil {
		return err
	}
	sql, values, err := callOf(c.Routine, args)
	if err != nil {
		return err
	}
	send, failedToSend := send.Failed()
	cfg := d.console.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		text := n.Message
		if n.Severity != "NOTICE" {
			text = n.Severity + ": " + text
		}
		_ = send.Message(text)
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer (&console{d: d.DB, conn: conn}).Close()
	pc := conn.PgConn()

	qctx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := engine.NewRunning(cancel)
	defer d.runs.Add(c.QueryID, run)()

	// A procedure may commit for itself, which a transaction around it would refuse, so there is one only where a
	// cursor or a read-only connection needs it.
	var begin, end []string
	switch {
	case d.info.ReadOnly:
		begin, end = d.readOnlyBegin(), d.readOnlyEnd()
	case returnsCursor(c.Routine, args):
		begin, end = []string{"BEGIN"}, []string{"COMMIT"}
	}
	start := time.Now()
	stopped, err := engine.EachStatement([]sqlsplit.Statement{{SQL: sql, Length: len([]rune(sql))}}, send.Event, func(index uint32, sql string) error {
		fail := failer(qctx, index, func(event *dbselectv1.ExecuteQueryResponse) error {
			// The position is in the app's own call, which the customer did not write.
			event.GetFailed().GetError().ClearPosition()
			return send.Event(event)
		})
		for _, statement := range begin {
			if _, err := pc.Exec(qctx, statement).ReadAll(); err != nil {
				return fail(err)
			}
		}
		done, err := d.call(qctx, pc, c, sql, values, send)
		if err := failedToSend(); err != nil {
			return err
		}
		if err != nil {
			return fail(err)
		}
		for _, statement := range end {
			if _, err := pc.Exec(qctx, statement).ReadAll(); err != nil {
				return fail(err)
			}
		}
		done.SetIndex(index)
		done.SetDurationMillis(uint64(time.Since(start).Milliseconds()))
		return send.Event(dbselectv1.ExecuteQueryResponse_builder{Done: done}.Build())
	})
	if err != nil {
		return err
	}
	return send.Event(engine.Finished(start, stopped && run.Cancelled(qctx), 1, dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
}

// call runs the call and sends what it hands back: a set of rows as a result, one row of values as outputs, and
// each cursor among them as a result after.
func (d *DB) call(ctx context.Context, pc *pgconn.PgConn, c engine.RoutineCall, sql string, values []*dbselectv1.Cell, send engine.SendRoutine) (*dbselectv1.StatementDone, error) {
	rr := pc.ExecParams(ctx, sql, cellArgs(values), nil, nil, nil)
	columns, err := d.columnsFor(ctx, rr.FieldDescriptions())
	if err != nil {
		_, _ = rr.Close()
		return nil, err
	}
	returns := c.Routine.GetReturnType()
	set := strings.HasPrefix(returns, "SETOF ") || strings.HasPrefix(returns, "TABLE(")
	cursorsOnly := returns == "SETOF "+refcursor
	var cursors []string
	if set && !cursorsOnly {
		r := routineResults{send: send, max: c.MaxRows}
		done, err := r.stream(columns, rr)
		if err != nil {
			return nil, err
		}
		return done, nil
	}
	var outputs []*dbselectv1.RoutineOutput
	for rr.NextRow() {
		row := engine.RowOf(rr.Values())
		for i, cell := range row.GetCells() {
			if columns[i].GetDataType() == refcursor {
				if !cell.GetIsNull() {
					cursors = append(cursors, cell.GetText())
				}
				if cursorsOnly {
					continue
				}
			}
			if returns == "void" {
				continue
			}
			output := dbselectv1.RoutineOutput_builder{
				Name:     proto.String(columns[i].GetName()),
				DataType: proto.String(columns[i].GetDataType()),
				Category: columns[i].GetCategory().Enum(),
				Value:    cell,
			}
			if len(columns) == 1 && c.Routine.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION && !slices.ContainsFunc(c.Routine.GetArguments(), func(a *dbselectv1.RoutineArgument) bool {
				return returnsValue(engine.CallArgument{RoutineArgument: a})
			}) {
				output.Name = nil
			}
			outputs = append(outputs, output.Build())
		}
	}
	tag, err := rr.Close()
	if err != nil {
		return nil, err
	}
	if err := send.Outputs(outputs); err != nil {
		return nil, err
	}
	done := dbselectv1.StatementDone_builder{CommandTag: proto.String(tag.String())}.Build()
	r := routineResults{send: send, max: c.MaxRows}
	for i, cursor := range cursors {
		// One past the rows kept says there are more.
		rr := pc.ExecParams(ctx, fmt.Sprintf("FETCH FORWARD %d FROM %s", c.MaxRows+1, ident(cursor)), nil, nil, nil, nil)
		columns, err := d.columnsFor(ctx, rr.FieldDescriptions())
		if err != nil {
			_, _ = rr.Close()
			return nil, err
		}
		last, err := r.stream(columns, rr)
		if err != nil {
			return nil, fmt.Errorf("the cursor %s: %w", cursor, err)
		}
		if last.GetRowCount() > uint64(c.MaxRows) {
			last.SetRowCount(uint64(c.MaxRows))
			last.SetRowCountCapped(true)
		}
		if i == len(cursors)-1 {
			last.SetCommandTag(tag.String())
			return last, nil
		}
		if err := r.end(last); err != nil {
			return nil, err
		}
	}
	return done, nil
}

// routineResults sends the result sets of one call, counted from 0.
type routineResults struct {
	send engine.SendRoutine
	max  int
	n    uint32
}

// stream sends a result set's columns and its rows, the first max of them, and returns its end.
func (r *routineResults) stream(columns []*dbselectv1.ResultColumn, rr *pgconn.ResultReader) (*dbselectv1.StatementDone, error) {
	result := r.n
	r.n++
	event := func(e *dbselectv1.ExecuteQueryResponse) error {
		if err := r.send.Event(e); err != nil {
			_, _ = rr.Close()
			return err
		}
		return nil
	}
	if len(columns) > 0 {
		if err := event(dbselectv1.ExecuteQueryResponse_builder{
			Columns: dbselectv1.ResultColumns_builder{Result: proto.Uint32(result), Columns: columns}.Build(),
		}.Build()); err != nil {
			return nil, err
		}
	}
	var batch []*dbselectv1.Row
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		rows := batch
		batch = nil
		return event(dbselectv1.ExecuteQueryResponse_builder{
			Rows: dbselectv1.RowBatch_builder{Result: proto.Uint32(result), Rows: rows}.Build(),
		}.Build())
	}
	var total uint64
	for rr.NextRow() {
		if total++; total > uint64(r.max) {
			continue
		}
		if batch = append(batch, engine.RowOf(rr.Values())); len(batch) == engine.RowBatchSize {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	tag, err := rr.Close()
	if err != nil {
		return nil, err
	}
	return dbselectv1.StatementDone_builder{
		CommandTag: proto.String(tag.String()),
		RowCount:   proto.Uint64(total),
		Truncated:  proto.Bool(total > uint64(r.max)),
	}.Build(), nil
}

// end ends a result set another follows.
func (r *routineResults) end(d *dbselectv1.StatementDone) error {
	return r.send.Event(dbselectv1.ExecuteQueryResponse_builder{ResultDone: dbselectv1.ResultDone_builder{
		Result:         proto.Uint32(r.n - 1),
		RowCount:       proto.Uint64(d.GetRowCount()),
		Truncated:      proto.Bool(d.GetTruncated()),
		RowCountCapped: proto.Bool(d.GetRowCountCapped()),
	}.Build()}.Build())
}

const (
	// invalidDefinition is CREATE OR REPLACE refused for what only a new function may have: another result, or an
	// argument's other name.
	invalidDefinition = "42P13"

	// madeSQL is the routine of a name that the open transaction wrote.
	madeSQL = `
SELECT p.oid::int8, ` + routineIDSQL + `
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = $1 AND p.proname = $2 AND p.xmin::text = (pg_catalog.pg_current_xact_id()::text::int8 % 4294967296)::text`

	keptSQL = `
SELECT pg_catalog.pg_get_userbyid(p.proowner), pg_catalog.pg_get_userbyid(p.proowner) = current_user,
       p.proacl IS NULL,
       COALESCE((SELECT pg_catalog.json_agg(pg_catalog.json_build_object(
                          'grantee', CASE WHEN a.grantee = 0 THEN '' ELSE pg_catalog.pg_get_userbyid(a.grantee) END,
                          'option', a.is_grantable) ORDER BY a.grantee)
                 FROM pg_catalog.aclexplode(p.proacl) a
                 WHERE a.privilege_type = 'EXECUTE' AND a.grantee <> p.proowner), '[]')::text,
       (SELECT count(*) FROM pg_catalog.pg_seclabel s WHERE s.classoid = 'pg_catalog.pg_proc'::regclass AND s.objoid = p.oid)
         + (SELECT count(*) FROM pg_catalog.pg_depend d WHERE d.classid = 'pg_catalog.pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'x')
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = $1 AND ` + routineIDSQL + ` = $2`
)

// trial runs fn in a transaction it rolls back.
func (d *PostgreSQL) trial(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return fn(tx)
}

// PlanRoutine tries the source in a transaction it rolls back, since only PostgreSQL tells a source that replaces the
// routine from one that makes an overload beside it: one that does not replace it drops it first.
func (d *PostgreSQL) PlanRoutine(ctx context.Context, routine *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart, source string) (engine.RoutinePlan, error) {
	p, err := engine.ParseRoutine(source, sqlsplit.PostgreSQL)
	if err != nil {
		return engine.RoutinePlan{}, err
	}
	err = p.SameRoutine(routine, part, func(n sqlsplit.Name, want string) bool {
		return n.Text == want || !n.Quoted && strings.ToLower(n.Text) == want
	})
	if err != nil {
		return engine.RoutinePlan{}, err
	}
	schema := routine.GetSchema()
	var plan engine.RoutinePlan
	replaced := false
	err = d.trial(ctx, func(tx pgx.Tx) error {
		var oid int64
		err := tx.QueryRow(ctx, `SELECT p.oid::int8 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1 AND `+routineIDSQL+` = $2`, schema, routine.GetId()).Scan(&oid)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, schema, routine.GetId())
		}
		if err != nil {
			return err
		}
		statement := trimmed(p.Replacing(ident(schema)))
		made, id, err := makes(ctx, tx, statement, routine)
		if refused, ok := errors.AsType[*pgconn.PgError](err); ok && refused.Code == invalidDefinition {
			return nil
		}
		if err != nil {
			return refusedAt("", statement, err)
		}
		if replaced = made == oid; replaced {
			plan = engine.RoutinePlan{Statements: []engine.Statement{engine.DDL(statement)}, ID: id}
		}
		return nil
	})
	if err != nil || replaced {
		return plan, err
	}
	// The source makes another routine, or PostgreSQL asks for the old one to go first.
	err = d.trial(ctx, func(tx pgx.Tx) (err error) {
		plan, err = d.planRemake(ctx, tx, routine, p)
		return err
	})
	return plan, err
}

func trimmed(statement string) string {
	return strings.TrimRight(statement, "; \t\r\n")
}

// refusedAt is a refusal of statement, whose lines are the source's.
func refusedAt(what, statement string, err error) error {
	refused := &engine.RoutineRefused{What: what, Err: err}
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok && pg.Position > 0 {
		r := []rune(statement)
		refused.Line = 1 + strings.Count(string(r[:min(int(pg.Position)-1, len(r))]), "\n")
	}
	return refused
}

// makes runs a CREATE and returns the routine of the name it made or replaced, by its oid and its id.
func makes(ctx context.Context, tx pgx.Tx, statement string, routine *dbselectv1.RoutineDetails) (oid int64, id string, err error) {
	if err := one(ctx, tx, statement); err != nil {
		return 0, "", err
	}
	err = tx.QueryRow(ctx, madeSQL, routine.GetSchema(), routine.GetName()).Scan(&oid, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", errors.New("the source makes no routine of this name")
	}
	return oid, id, err
}

// kept is what a drop loses of a routine.
type kept struct {
	owner string
	// owned is a routine whose owner is the login.
	owned bool
	// ungranted is a routine whose grants were never changed from those a new one has.
	ungranted bool
	grants    []grant
	// others counts its security labels and the extensions it depends on.
	others int64
}

type grant struct {
	// Grantee is empty for PUBLIC.
	Grantee string `json:"grantee"`
	Option  bool   `json:"option"`
}

func (g grant) role() string {
	if g.Grantee == "" {
		return "PUBLIC"
	}
	return ident(g.Grantee)
}

func keptOf(ctx context.Context, tx pgx.Tx, schema, id string) (kept, error) {
	var k kept
	var grants string
	if err := tx.QueryRow(ctx, keptSQL, schema, id).Scan(&k.owner, &k.owned, &k.ungranted, &grants, &k.others); err != nil {
		return k, fmt.Errorf("failed to read the routine's owner and grants: %w", err)
	}
	return k, json.Unmarshal([]byte(grants), &k.grants)
}

// planRemake drops the routine and makes it from its new source, then puts back what the drop loses, each statement
// run in tx to prove it.
func (d *PostgreSQL) planRemake(ctx context.Context, tx pgx.Tx, routine *dbselectv1.RoutineDetails, p engine.RoutineSource) (engine.RoutinePlan, error) {
	var plan engine.RoutinePlan
	schema, kind := routine.GetSchema(), strings.ToLower(p.Kind)
	was, err := keptOf(ctx, tx, schema, routine.GetId())
	if err != nil {
		return plan, err
	}
	drop := engine.DDL("DROP " + p.Kind + " " + signature(schema, routine))
	if _, err := tx.Exec(ctx, drop.SQL); err != nil {
		return plan, &engine.RoutineRefused{What: "the new source needs the old " + kind + " dropped first", Err: err}
	}
	create := engine.DDL(trimmed(p.Creating(ident(schema))))
	_, id, err := makes(ctx, tx, create.SQL, routine)
	if err != nil {
		return plan, refusedAt("", create.SQL, err)
	}
	after, err := d.readRoutines(ctx, tx, schema, id)
	if err != nil {
		return plan, err
	}
	now, err := keptOf(ctx, tx, schema, id)
	if err != nil {
		return plan, err
	}
	target := p.Kind + " " + signature(schema, after[0])
	var back []engine.Statement
	if !was.ungranted {
		if now.ungranted {
			// PostgreSQL grants a new routine to everyone.
			now.grants = []grant{{}}
		}
		for _, g := range now.grants {
			if !slices.Contains(was.grants, g) {
				back = append(back, engine.DDL("REVOKE ALL ON "+target+" FROM "+g.role()))
			}
		}
		for _, g := range was.grants {
			if slices.Contains(now.grants, g) {
				continue
			}
			option := ""
			if g.Option {
				option = " WITH GRANT OPTION"
			}
			back = append(back, engine.DDL("GRANT EXECUTE ON "+target+" TO "+g.role()+option))
		}
	}
	if comment := routine.GetComment(); comment != "" {
		back = append(back, engine.DDL("COMMENT ON "+target+" IS "+engine.Literal(comment)))
	}
	if !was.owned {
		back = append(back, engine.DDL("ALTER "+target+" OWNER TO "+ident(was.owner)))
	}
	for _, st := range back {
		if _, err := tx.Exec(ctx, st.SQL); err != nil {
			return plan, &engine.RoutineRefused{What: "the old " + kind + "'s grants, comment, or owner cannot be put back on the new one", Err: err}
		}
	}
	plan.ID, plan.Drops = id, true
	plan.Statements = append([]engine.Statement{drop, create}, back...)
	plan.Warnings = append(plan.Warnings, "The new signature or result needs the old "+kind+" dropped first. Its owner, grants, and comment are put back. PostgreSQL does not know which functions call it by name: one that calls it with the old arguments fails when it next runs.")
	if was.others > 0 {
		plan.Warnings = append(plan.Warnings, "Its security labels and the extensions it depends on are not put back.")
	}
	return plan, nil
}

// signature names a routine as DROP, GRANT, and ALTER find it: by the types it takes.
func signature(schema string, r *dbselectv1.RoutineDetails) string {
	var types []string
	for _, a := range r.GetArguments() {
		if a.GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT {
			types = append(types, a.GetDataType())
		}
	}
	return ident(schema, r.GetName()) + "(" + strings.Join(types, ", ") + ")"
}

// one runs a statement by the extended protocol, where the server refuses text of more than one: PL/pgSQL's and a
// BEGIN ATOMIC body's semicolons are its own to read.
func one(ctx context.Context, tx pgx.Tx, sql string) error {
	_, err := tx.Conn().PgConn().ExecParams(ctx, sql, nil, nil, nil, nil).Close()
	return err
}

// ApplyRoutine runs the plan in one transaction.
func (d *PostgreSQL) ApplyRoutine(ctx context.Context, plan engine.RoutinePlan) error {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, st := range plan.Statements {
		if err := one(ctx, tx, st.SQL); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
