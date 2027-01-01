package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.Debugger = (*PostgreSQL)(nil)

const plpgsql = "plpgsql"

// plUnit is a routine as the debugger sees it.
type plUnit struct {
	oid              uint32
	schema, id, name string
	language, owner  string
	procedure        bool
	// source is RoutineDetails.source, and offset how many of its lines come before the body's first.
	source string
	offset int
	body   plBody
	// sql is the text of a body in SQL.
	sql string
	// err is a body that does not read as PL/pgSQL.
	err error
	// returns is a routine that hands back one value, which its RETURN gives.
	returns, trigger bool
	arguments        []string
	// path is the search_path the routine sets for itself, nil where the caller's stands.
	path *string
	// mine is one this login may start a debugging in, and used one that an object other than a routine depends on.
	mine, used bool
	// alone is one whose name no other schema has, so that the name alone says which it is.
	alone bool
	// version is the catalog row's, which a CREATE OR REPLACE changes.
	version string
}

func (u *plUnit) unit() *dbselectv1.DebugUnit {
	return dbselectv1.DebugUnit_builder{
		Kind:   dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE.Enum(),
		Schema: proto.String(u.schema), Id: proto.String(u.id), Name: proto.String(u.schema + "." + u.id),
		Part: dbselectv1.RoutinePart_ROUTINE_PART_SOURCE.Enum(),
	}.Build()
}

// lines are the lines of source a breakpoint may stand on.
func (u *plUnit) lines() []uint32 {
	if u.undebuggable() != "" {
		return nil
	}
	lines := u.body.lines()
	out := make([]uint32, len(lines))
	for i, line := range lines {
		out[i] = uint32(line + u.offset)
	}
	return out
}

func (u *plUnit) undebuggable() string {
	switch {
	case u.language == "c" || u.language == "internal":
		return "it is compiled code, and PostgreSQL's debugger steps through PL/pgSQL alone"
	case u.language == "sql":
		return "it is written in SQL, and PostgreSQL's debugger steps through PL/pgSQL alone: the server runs it as part of the query that calls it"
	case u.language != plpgsql:
		return "it is written in " + u.language + ", and PostgreSQL's debugger steps through PL/pgSQL alone"
	case u.err != nil:
		return "dbSelect cannot read its source as PL/pgSQL"
	case u.body.empty():
		return "it has no statement to stop at"
	}
	return ""
}

// traps reports a routine pldbgapi ends the server in: it stops as the routine ends without a RETURN, and reads the
// statement it stands on, of which there is none.
func (u *plUnit) traps() bool {
	return u.language == plpgsql && u.returns && u.err == nil && u.body.empty()
}

// plTraps are the routines there are now that trap, of the ones that where picks.
func (d *PostgreSQL) plTraps(ctx context.Context, where string, args ...any) ([]*plUnit, error) {
	candidates, err := d.plUnits(ctx, where+` AND l.lanname = 'plpgsql' AND p.prorettype <> 'pg_catalog.void'::pg_catalog.regtype::oid AND p.prosrc !~* '\mreturn\M'`, args...)
	return slices.DeleteFunc(candidates, func(u *plUnit) bool { return !u.traps() }), err
}

// colon reports a variable whose name pldbgapi's protocol would cut.
func (u *plUnit) colon() bool {
	return slices.ContainsFunc(u.arguments, func(a string) bool { return strings.Contains(a, ":") }) ||
		slices.ContainsFunc(u.body.declared, func(d plDeclared) bool { return strings.Contains(d.name, ":") })
}

// recursive reports a routine whose text calls one of its own name.
func (u *plUnit) recursive() bool {
	return slices.ContainsFunc(u.body.statements, func(s plStatement) bool {
		uses, dynamic := plUses(s.tokens)
		return dynamic || slices.ContainsFunc(uses, func(use plUse) bool { return use.verb == callVerb && plFold(use.name[len(use.name)-1]) == u.name })
	})
}

// plUnitsSQL runs with the login's own search_path, as every query here does: an operator that takes two types as they
// are is pg_catalog's, and where a cast would be the server's to find, one that anybody made in public comes before it.
const plUnitsSQL = `
SELECT p.oid, n.nspname, ` + routineIDSQL + `, p.proname, l.lanname, pg_catalog.pg_get_userbyid(p.proowner), p.prokind = 'p',
       CASE WHEN p.prokind IN ('f', 'p') THEN COALESCE(pg_catalog.pg_get_functiondef(p.oid), '') ELSE '' END, COALESCE(p.prosrc, ''),
       p.prokind = 'f' AND p.prorettype <> 'pg_catalog.void'::pg_catalog.regtype::oid AND NOT p.proretset AND p.proargmodes IS NULL,
       p.prorettype IN ('pg_catalog.trigger'::pg_catalog.regtype::oid, 'pg_catalog.event_trigger'::pg_catalog.regtype::oid),
       COALESCE(p.proargnames, '{}'), ` + routinePathSQL + `,
       r.rolsuper OR p.proowner = r.oid,
       EXISTS (SELECT FROM pg_catalog.pg_depend d WHERE d.refclassid = 'pg_catalog.pg_proc'::pg_catalog.regclass::oid AND d.refobjid = p.oid),
       NOT EXISTS (SELECT FROM pg_catalog.pg_proc o WHERE o.proname = p.proname AND o.pronamespace <> p.pronamespace), p.xmin::text
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
JOIN pg_catalog.pg_language l ON l.oid = p.prolang
JOIN pg_catalog.pg_roles r ON r.rolname = current_user
WHERE `

// plUnits reads the routines that where picks.
func (d *PostgreSQL) plUnits(ctx context.Context, where string, args ...any) ([]*plUnit, error) {
	rows, err := d.pool.Query(ctx, plUnitsSQL+where+" ORDER BY p.oid", args...)
	if err != nil {
		return nil, fmt.Errorf("failed to read the routines to debug: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*plUnit, error) {
		var u plUnit
		var source, body string
		if err := row.Scan(&u.oid, &u.schema, &u.id, &u.name, &u.language, &u.owner, &u.procedure, &source, &body, &u.returns, &u.trigger, &u.arguments, &u.path, &u.mine, &u.used, &u.alone, &u.version); err != nil {
			return nil, err
		}
		if source != "" {
			u.source = strings.TrimRight(source, "\n") + "\n"
		}
		if at := strings.LastIndex(u.source, body); at > 0 {
			u.offset = strings.Count(u.source[:at], "\n")
		}
		switch u.language {
		case plpgsql:
			u.body, u.err = readPL(body)
		case "sql":
			// A body written BEGIN ATOMIC is no text of its own.
			u.sql = cmp.Or(body, source)
		}
		return &u, nil
	})
}

func (d *PostgreSQL) plUnit(ctx context.Context, schema, id string) (*plUnit, error) {
	units, err := d.plUnits(ctx, "n.nspname = $1 AND "+routineIDSQL+" = $2", schema, id)
	if err != nil {
		return nil, err
	}
	if len(units) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, schema, id)
	}
	return units[0], nil
}

func (d *PostgreSQL) DebugSource(ctx context.Context, unit *dbselectv1.DebugUnit) (*dbselectv1.DebugSource, error) {
	if unit.GetKind() != dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE {
		return nil, fmt.Errorf("%w: a trigger here runs a function, which is what is debugged", engine.ErrRoutineNotFound)
	}
	u, err := d.plUnit(ctx, unit.GetSchema(), unit.GetId())
	if err != nil {
		return nil, err
	}
	out := dbselectv1.DebugSource_builder{Unit: u.unit(), Source: proto.String(u.source), Version: proto.String(engine.DebugVersion(u.source)), Lines: u.lines(), Undebuggable: proto.String(u.undebuggable())}.Build()
	if u.source == "" {
		out.SetUnreadable("PostgreSQL writes no source for an aggregate or a window function")
	}
	return out, nil
}

// plServer is what the server has of pldbgapi.
type plServer struct {
	super bool
	role  string
	// schema is the extension's, empty where it is not in this database, and quoted its name as SQL.
	schema, quoted string
	version        string
	available      bool
	temporary      bool
	// missing is what would let the login use the extension, as GRANT statements, empty where it may.
	missing string
	// preloads is shared_preload_libraries, empty where the login may not read it.
	preloads string
	traps    bool
}

// plServerSQL asks the catalog alone. The last is a database with a cast, or a domain's check, that runs a routine of
// its own: see plContext.
const plServerSQL = `
SELECT r.rolsuper, r.rolname, COALESCE(n.nspname, ''), COALESCE(e.extversion, ''),
       EXISTS (SELECT FROM pg_catalog.pg_available_extensions a WHERE a.name = 'pldbgapi'),
       pg_catalog.concat_ws(E';\n',
         CASE WHEN NOT pg_catalog.has_schema_privilege(n.oid, 'USAGE') THEN pg_catalog.format('GRANT USAGE ON SCHEMA %I TO %I', n.nspname, r.rolname) END,
         (SELECT 'GRANT EXECUTE ON FUNCTION ' || pg_catalog.string_agg(pg_catalog.format('%I.%I(%s)', n.nspname, p.proname, pg_catalog.oidvectortypes(p.proargtypes)), ', ' ORDER BY p.proname) || pg_catalog.format(' TO %I', r.rolname)
          FROM pg_catalog.pg_proc p
          WHERE p.pronamespace = n.oid AND NOT pg_catalog.has_function_privilege(p.oid, 'EXECUTE') AND p.proname IN ('pldbg_oid_debug', 'pldbg_attach_to_port', 'pldbg_wait_for_breakpoint',
            'pldbg_continue', 'pldbg_step_into', 'pldbg_step_over', 'pldbg_set_breakpoint', 'pldbg_drop_breakpoint', 'pldbg_get_breakpoints', 'pldbg_get_stack', 'pldbg_select_frame',
            'pldbg_get_variables', 'pldbg_deposit_value', 'pldbg_abort_target'))),
       pg_catalog.has_database_privilege(pg_catalog.current_database(), 'TEMPORARY'),
       COALESCE((SELECT s.setting FROM pg_catalog.pg_settings s WHERE s.name = 'shared_preload_libraries'), ''),
       EXISTS (SELECT FROM pg_catalog.pg_cast c JOIN pg_catalog.pg_proc p ON p.oid = c.castfunc JOIN pg_catalog.pg_language l ON l.oid = p.prolang WHERE l.lanname NOT IN ('c', 'internal'))
       OR EXISTS (
         SELECT FROM pg_catalog.pg_constraint c JOIN pg_catalog.pg_depend d ON d.classid = 'pg_catalog.pg_constraint'::pg_catalog.regclass::oid AND d.objid = c.oid
         LEFT JOIN pg_catalog.pg_operator o ON d.refclassid = 'pg_catalog.pg_operator'::pg_catalog.regclass::oid AND o.oid = d.refobjid
         JOIN pg_catalog.pg_proc p ON p.oid = COALESCE(o.oprcode::oid, d.refobjid) JOIN pg_catalog.pg_language l ON l.oid = p.prolang
         WHERE c.contypid <> 0::oid AND (d.refclassid = 'pg_catalog.pg_proc'::pg_catalog.regclass::oid OR o.oid IS NOT NULL) AND l.lanname NOT IN ('c', 'internal'))
FROM pg_catalog.pg_roles r
LEFT JOIN pg_catalog.pg_extension e ON e.extname = 'pldbgapi'
LEFT JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace
WHERE r.rolname = current_user`

func (d *PostgreSQL) plServer(ctx context.Context) (plServer, error) {
	var s plServer
	err := d.pool.QueryRow(ctx, plServerSQL).Scan(&s.super, &s.role, &s.schema, &s.version, &s.available, &s.missing, &s.temporary, &s.preloads, &s.traps)
	if err != nil {
		return s, fmt.Errorf("failed to read what the server has of the debugger: %w", err)
	}
	s.quoted = ident(s.schema)
	return s, nil
}

// problems are what stands in the way of debugging on this server, whatever the call.
func (d *PostgreSQL) problems(s plServer) []*dbselectv1.DebugProblem {
	blocks := func(message, fix, statement string) *dbselectv1.DebugProblem {
		return dbselectv1.DebugProblem_builder{Blocks: proto.Bool(true), Message: proto.String(message), Fix: proto.String(fix), Statement: proto.String(statement)}.Build()
	}
	var out []*dbselectv1.DebugProblem
	if d.params.Pooler {
		out = append(out, blocks("The connection goes through a pooler, which gives each transaction another session, and the debugger needs the same two to the end.",
			"Use a connection straight to the server.", ""))
	}
	switch {
	case s.schema == "" && !s.available:
		out = append(out, blocks("The server does not have pldbgapi, the extension that debugs PL/pgSQL.",
			"On a server of your own, install its package, such as postgresql-18-pldebugger, and then make the extension in this database as a superuser. A hosted server offers it or does not: its list of extensions says so.",
			"CREATE EXTENSION pldbgapi"))
	case s.schema == "":
		out = append(out, blocks("The extension pldbgapi, which debugs PL/pgSQL, is not in this database.", "A superuser makes it, or on a hosted server its administrator.", "CREATE EXTENSION pldbgapi"))
	case s.missing != "":
		out = append(out, blocks("This login may not use pldbgapi's functions.", "A superuser grants them. Each login still debugs only the routines it owns.", s.missing))
	}
	return out
}

// shadowed are the libraries that take the one place PL/pgSQL has for a debugger after plugin_debugger did.
func (s plServer) shadowed() []string {
	var after []string
	seen := false
	for library := range strings.SplitSeq(s.preloads, ",") {
		library = strings.Trim(strings.TrimSpace(library), `"`)
		library = library[strings.LastIndex(library, "/")+1:]
		switch {
		case library == "plugin_debugger":
			seen = true
		case seen && slices.Contains([]string{"plprofiler", "plpgsql_check", "pg_hint_plan", "plpgsql_lint"}, library):
			after = append(after, library)
		}
	}
	return after
}

// statementUnsupported says why the connection debugs no statement.
func (d *PostgreSQL) statementUnsupported(s plServer) string {
	switch {
	case d.info.ReadOnly:
		return "a statement is debugged through a temporary function, which a read-only connection does not make: debug the routine itself"
	case !s.temporary:
		return "a statement is debugged through a temporary function, and this login may make none: GRANT TEMPORARY ON DATABASE would let it"
	}
	return ""
}

// debugged is the routine a call names and what stands in the way of its debugging.
func (d *PostgreSQL) debugged(ctx context.Context, s plServer, schema, id string) (*plUnit, []*dbselectv1.DebugProblem, error) {
	u, err := d.plUnit(ctx, schema, id)
	if err != nil {
		return nil, nil, err
	}
	var out []*dbselectv1.DebugProblem
	problem := func(message, fix, statement string) {
		out = append(out, dbselectv1.DebugProblem_builder{Blocks: proto.Bool(true), Message: proto.String(message), Fix: proto.String(fix), Statement: proto.String(statement), Unit: u.unit()}.Build())
	}
	if why := u.undebuggable(); why != "" {
		problem(fmt.Sprintf("%s.%s cannot be debugged: %s.", u.schema, u.id, why), "", "")
	}
	if u.trigger {
		problem(fmt.Sprintf("%s.%s is a trigger's function, which nothing calls alone.", u.schema, u.id), "Debug a statement that fires the trigger, with a breakpoint in the function.", "")
	}
	if !u.mine {
		problem(fmt.Sprintf("%s.%s belongs to %s, and PostgreSQL's debugger starts only in a routine the login itself owns, or for a superuser.", u.schema, u.id, u.owner),
			"Connect as "+u.owner+", or as a superuser.", "")
	}
	return u, out, nil
}

func (d *PostgreSQL) CheckDebug(ctx context.Context, call *dbselectv1.DebugCall) (*dbselectv1.CheckDebugResponse, error) {
	s, err := d.plServer(ctx)
	if err != nil {
		return nil, err
	}
	out := dbselectv1.CheckDebugResponse_builder{
		Problems: d.problems(s),
		Support: dbselectv1.DebugSupport_builder{
			StatementUnsupported:        proto.String(d.statementUnsupported(s)),
			StopOnExceptionsUnsupported: proto.String("PostgreSQL's debugger does not stop at an exception. One that ends the routine says where it was raised"),
			TypedPathsUnsupported:       proto.String("PostgreSQL's debugger reads whole variables, which are all listed, and no expression"),
		}.Build(),
		Connections: proto.Uint32(3),
	}.Build()
	add := func(problems ...*dbselectv1.DebugProblem) { out.SetProblems(append(out.GetProblems(), problems...)) }
	if after := s.shadowed(); len(after) > 0 {
		add(dbselectv1.DebugProblem_builder{
			Message: proto.String(fmt.Sprintf("The server loads %s after plugin_debugger. PL/pgSQL tells one library of its statements, the last that asks, so the routine may run to its end without a stop.", strings.Join(after, " and "))),
			Fix:     proto.String("Put plugin_debugger last in shared_preload_libraries, and restart the server."),
		}.Build())
	}
	if s.version == "1.0" || s.version == "1.1" {
		add(dbselectv1.DebugProblem_builder{
			Message:   proto.String("This database has pldbgapi " + s.version + ", whose functions every login may call. Before pldebugger 1.11 a login could take over another's debugging with them and run SQL as that login (CVE-2026-145349)."),
			Fix:       proto.String("Install pldebugger 1.11 or later, restart the server where it preloads plugin_debugger, and update the extension in each database that has it. A login that is no superuser is then granted the functions."),
			Statement: proto.String("ALTER EXTENSION pldbgapi UPDATE"),
		}.Build())
	}
	var w plWalk
	switch call.WhichWhat() {
	case dbselectv1.DebugCall_Routine_case:
		u, problems, err := d.debugged(ctx, s, call.GetRoutine().GetSchema(), call.GetRoutine().GetId())
		if err != nil {
			return nil, err
		}
		add(problems...)
		if w, err = d.walk(ctx, u.texts()...); err != nil {
			return nil, err
		}
		if u.procedure && u.body.commits() {
			w.commit(u)
		}
	case dbselectv1.DebugCall_Statement_case:
		if why := d.statementUnsupported(s); why != "" {
			add(dbselectv1.DebugProblem_builder{Blocks: proto.Bool(true), Message: proto.String(strings.ToUpper(why[:1]) + why[1:] + ".")}.Build())
		}
		if w, err = d.walk(ctx, plText{tokens: sqlsplit.Tokens(call.GetStatement(), sqlsplit.PostgreSQL)}); err != nil {
			return nil, err
		}
	}
	out.SetTables(w.tables)
	out.SetMoreTables(w.more())
	out.SetNotUndone(w.notUndone)
	out.SetCommitsItself(w.commits)
	return out, nil
}

// plWalk is what a call would do, as far as the text of the routines it runs says.
type plWalk struct {
	tables    []*dbselectv1.DebugTable
	notUndone []string
	commits   bool
	// notifies is a notification, which the transaction sends and has no id for.
	notifies bool
	met      map[uint32]bool
	// callers are the routines in PL/pgSQL whose text calls each.
	callers map[uint32][]uint32
	// dynamic is SQL made as it runs, unread a routine whose text is none of PostgreSQL's SQL, and many more routines
	// than are read.
	dynamic, unread, many bool
}

func (w plWalk) more() string {
	var why []string
	if w.dynamic {
		why = append(why, "SQL that is built as it runs")
	}
	if w.unread {
		why = append(why, "a routine in another language")
	}
	if w.many {
		why = append(why, "the routines past the first 200")
	}
	return "These are what the source names. A foreign key's cascade, a view, a rule, a default, and an operator may reach others" + map[bool]string{true: ", and so may " + strings.Join(why, ", ")}[len(why) > 0]
}

const plWalkMost = 200

// plText is SQL of a routine's, or of no routine's where unit is nil.
type plText struct {
	tokens []sqlsplit.Token
	unit   *plUnit
}

// texts are the SQL of a routine's body, nothing where it is in no language of PostgreSQL's own.
func (u *plUnit) texts() []plText {
	var out []plText
	for _, s := range u.body.statements {
		out = append(out, plText{tokens: s.tokens, unit: u})
	}
	for _, d := range u.body.declared {
		out = append(out, plText{tokens: d.tokens, unit: u})
	}
	if u.language == "sql" {
		out = []plText{{tokens: sqlsplit.Tokens(u.sql, sqlsplit.PostgreSQL), unit: u}}
	}
	return out
}

// inside is the SQL of a DO's block, and read whether all of it was.
func (t plText) inside() (texts []plText, read bool) {
	if plWord(t.tokens, 0) != "DO" {
		return nil, true
	}
	for i, token := range t.tokens {
		if token.Kind != sqlsplit.Literal || plWord(t.tokens, i-1) == "LANGUAGE" {
			continue
		}
		body, err := readPL(plLiteral(token.Text))
		if err != nil {
			return nil, false
		}
		block := plUnit{body: body}
		for _, inner := range block.texts() {
			more, read := inner.inside()
			if !read {
				return nil, false
			}
			inner.unit = t.unit
			texts = append(append(texts, inner), more...)
		}
		return texts, true
	}
	return nil, false
}

// walk follows SQL through the routines it calls and the triggers of the tables it writes to, a wave of texts at a time:
// each costs two questions, however much it names.
func (d *PostgreSQL) walk(ctx context.Context, wave ...plText) (plWalk, error) {
	w := plWalk{met: map[uint32]bool{}, callers: map[uint32][]uint32{}}
	written := map[uint32]*dbselectv1.DebugTable{}
	for len(wave) > 0 {
		var names plNames
		for _, t := range wave {
			inside, read := t.inside()
			wave, w.unread = append(wave, inside...), w.unread || !read
		}
		uses := make([][]plUse, len(wave))
		for i, t := range wave {
			var dynamic bool
			uses[i], dynamic = plUses(t.tokens)
			w.dynamic = w.dynamic || dynamic
			names.add(uses[i])
		}
		if err := d.plLook(ctx, &names); err != nil {
			return w, err
		}
		var next []plText
		for i, t := range wave {
			var path *string
			if t.unit != nil {
				path = t.unit.path
			}
			schemas := d.searched(path)
			for _, use := range uses[i] {
				var reached []*plUnit
				if use.verb == callVerb {
					switch name := plFold(use.name[len(use.name)-1]); name {
					case "nextval", "setval":
						w.undone(plSequence)
					case "dblink", "dblink_exec", "dblink_send_query":
						w.undone(plElsewhere)
					case plNotify:
						w.notifies = true
					}
					reached = names.called(use, schemas)
				} else if table := names.table(use, schemas); table != nil {
					at := written[table.oid]
					if at == nil {
						at = dbselectv1.DebugTable_builder{Schema: proto.String(table.schema), Name: proto.String(table.name)}.Build()
						if t.unit != nil {
							at.SetUnit(t.unit.unit())
						}
						written[table.oid] = at
						w.tables = append(w.tables, at)
					}
					if !slices.Contains(at.GetWrites(), use.verb) {
						at.SetWrites(append(at.GetWrites(), use.verb))
					}
					if (use.verb == "INSERT" || use.verb == "MERGE") && table.sequence {
						w.undone(plSequence)
					}
					reached = names.fired(table, use.verb)
				}
				for _, u := range reached {
					if t.unit != nil && t.unit.language == plpgsql && !slices.Contains(w.callers[u.oid], t.unit.oid) {
						w.callers[u.oid] = append(w.callers[u.oid], t.unit.oid)
					}
					if w.met[u.oid] {
						continue
					}
					if len(w.met) == plWalkMost {
						w.many = true
						return w, nil
					}
					w.met[u.oid] = true
					if u.language != plpgsql && u.language != "sql" || u.err != nil {
						w.unread = w.unread || u.language != "c" && u.language != "internal"
						continue
					}
					if u.procedure && u.body.commits() {
						w.commit(u)
					}
					next = append(next, u.texts()...)
				}
			}
		}
		wave = next
	}
	return w, nil
}

const (
	plSequence = "Numbers taken from a sequence"
	// plElsewhere commits in a session of its own.
	plElsewhere = "What it does through dblink"
	plNotify    = "pg_notify"
)

func (w *plWalk) commit(u *plUnit) {
	w.commits = true
	w.undone("What " + u.schema + "." + u.id + " commits itself")
}

func (w *plWalk) undone(what string) {
	if !slices.Contains(w.notUndone, what) {
		w.notUndone = append(w.notUndone, what)
	}
}

type plTable struct {
	oid          uint32
	schema, name string
	// triggers are the functions of its triggers, and events when each fires, as pg_trigger.tgtype has it.
	triggers []uint32
	events   []int16
	// sequence is a column numbered from a sequence.
	sequence bool
}

// plEvents are the bits of pg_trigger.tgtype for what each verb fires.
var plEvents = map[string]int16{"INSERT": 4 | 16, "DELETE": 8, "UPDATE": 16, "MERGE": 4 | 8 | 16, "TRUNCATE": 32}

// plNames are the tables and the routines that some SQL names, by name alone: the schema is each text's own to find.
type plNames struct {
	written, calls []string
	tables         []plTable
	routines       []*plUnit
}

func (n *plNames) add(uses []plUse) {
	for _, use := range uses {
		if name := plFold(use.name[len(use.name)-1]); use.verb == callVerb {
			n.calls = append(n.calls, name)
		} else {
			n.written = append(n.written, name)
		}
	}
}

// plLook finds what names names, and the functions of the tables' triggers.
func (d *PostgreSQL) plLook(ctx context.Context, names *plNames) error {
	if len(names.written) > 0 {
		rows, err := d.pool.Query(ctx, `
SELECT c.oid, n.nspname, c.relname,
       ARRAY(SELECT t.tgfoid FROM pg_catalog.pg_trigger t WHERE t.tgrelid = c.oid AND NOT t.tgisinternal AND t.tgenabled <> 'D' ORDER BY t.tgname, t.oid),
       ARRAY(SELECT t.tgtype FROM pg_catalog.pg_trigger t WHERE t.tgrelid = c.oid AND NOT t.tgisinternal AND t.tgenabled <> 'D' ORDER BY t.tgname, t.oid),
       EXISTS (SELECT FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid AND a.attidentity <> '')
       OR EXISTS (SELECT FROM pg_catalog.pg_attrdef f WHERE f.adrelid = c.oid AND pg_catalog.pg_get_expr(f.adbin, f.adrelid) LIKE 'nextval(%')
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = ANY($1) AND c.relkind IN ('r', 'p', 'v', 'm', 'f')`, names.written)
		if err != nil {
			return fmt.Errorf("failed to find the tables the routine names: %w", err)
		}
		names.tables, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (t plTable, err error) {
			return t, row.Scan(&t.oid, &t.schema, &t.name, &t.triggers, &t.events, &t.sequence)
		})
		if err != nil {
			return fmt.Errorf("failed to find the tables the routine names: %w", err)
		}
	}
	var fired []uint32
	for _, t := range names.tables {
		fired = append(fired, t.triggers...)
	}
	if len(fired) == 0 && len(names.calls) == 0 {
		return nil
	}
	var err error
	names.routines, err = d.plUnits(ctx, `p.oid = ANY($1) OR p.proname = ANY($2) AND l.lanname NOT IN ('c', 'internal') AND p.prokind IN ('f', 'p')
  AND n.nspname NOT IN ('pg_catalog', 'information_schema')`, fired, names.calls)
	return err
}

// table is the table a use names, nil where there is none.
func (n *plNames) table(use plUse, schemas []string) *plTable {
	if schema := use.schema(); schema != "" {
		schemas = []string{schema}
	}
	for _, schema := range schemas {
		for i, t := range n.tables {
			if t.schema == schema && t.name == plFold(use.name[len(use.name)-1]) {
				return &n.tables[i]
			}
		}
	}
	return nil
}

// called are the routines a use names, every overload of one: the types of a call are the server's to know.
func (n *plNames) called(use plUse, schemas []string) []*plUnit {
	if schema := use.schema(); schema != "" {
		schemas = []string{schema}
	}
	var out []*plUnit
	for _, u := range n.routines {
		if u.name == plFold(use.name[len(use.name)-1]) && slices.Contains(schemas, u.schema) {
			out = append(out, u)
		}
	}
	return out
}

func (n *plNames) fired(t *plTable, verb string) []*plUnit {
	var out []*plUnit
	for i, oid := range t.triggers {
		if at := slices.IndexFunc(n.routines, func(u *plUnit) bool { return u.oid == oid }); at >= 0 && t.events[i]&plEvents[verb] != 0 && !slices.Contains(out, n.routines[at]) {
			out = append(out, n.routines[at])
		}
	}
	return out
}

func (u plUse) schema() string {
	if len(u.name) < 2 {
		return ""
	}
	return plFold(u.name[len(u.name)-2])
}

// searched are the schemas an unqualified name may be in, in order.
func (d *PostgreSQL) searched(path *string) []string {
	if path == nil {
		return slices.Compact([]string{cmp.Or(d.info.DefaultSchema, "public"), "public"})
	}
	var schemas []string
	for _, chain := range scan.Chains(*path) {
		schemas = append(schemas, plFold(chain[0]))
	}
	return schemas
}

// OpenDebug implements engine.Debugger.
func (d *PostgreSQL) OpenDebug(ctx context.Context, call engine.DebugCall) (engine.DebugRun, error) {
	server, err := d.plServer(ctx)
	if err != nil {
		return nil, err
	}
	problems := d.problems(server)
	r := &plRun{d: d, call: call, units: map[uint32]*plUnit{}, replaced: map[uint32]bool{}, watched: map[uint32]bool{}, done: make(chan struct{})}
	if call.Routine != nil {
		var more []*dbselectv1.DebugProblem
		r.entry, more, err = d.debugged(ctx, server, call.Routine.GetSchema(), call.Routine.GetId())
		if err != nil {
			return nil, err
		}
		r.units[r.entry.oid] = r.entry
		problems = append(problems, more...)
	} else if why := d.statementUnsupported(server); why != "" {
		return nil, errors.New(why)
	}
	if len(problems) > 0 {
		return nil, errors.New(problems[0].GetMessage())
	}
	texts := []plText{{tokens: sqlsplit.Tokens(call.Statement, sqlsplit.PostgreSQL)}}
	if r.entry != nil {
		texts = r.entry.texts()
	}
	w, err := d.walk(ctx, texts...)
	if err != nil {
		return nil, err
	}
	r.callers, r.notifies, r.elsewhere, r.leaves = w.callers, w.notifies, slices.Contains(w.notUndone, plElsewhere), w.notUndone
	r.s = &plSession{d: d, schema: server.quoted, super: server.super, role: server.role, traps: server.traps}
	if err := r.open(ctx, server.temporary && !d.info.ReadOnly); err != nil {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelFor)
		defer cancel()
		r.s.end(stopCtx)
		return nil, err
	}
	return r, nil
}

// open makes the connections, and has the target stop at the first of its routines. temporary lets it make one.
func (r *plRun) open(ctx context.Context, temporary bool) error {
	if err := r.s.open(ctx, r.call.Abandoned, r.notice); err != nil {
		return err
	}
	target := r.s.target.conn.PgConn()
	first := "'pg_temp.dbselect_debug'::pg_catalog.regproc::oid"
	if temporary {
		// Its RETURN is written out: pldbgapi forgets a step into at one PL/pgSQL adds.
		if _, err := target.Exec(ctx, "CREATE FUNCTION pg_temp.dbselect_debug() RETURNS void LANGUAGE plpgsql AS 'BEGIN RETURN; END'").ReadAll(); err != nil {
			return err
		}
		r.helper = "SELECT pg_temp.dbselect_debug()"
	} else {
		first = fmt.Sprintf("%d::oid", r.entry.oid)
	}
	_, err := target.Exec(ctx, fmt.Sprintf("SELECT %s.pldbg_oid_debug(%s)", r.s.schema, first)).ReadAll()
	return err
}
