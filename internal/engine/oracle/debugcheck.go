package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.Debugger      = (*DB)(nil)
	_ engine.DebugPreparer = (*DB)(nil)
)

const (
	// mostUnits is how many units a check follows a call through.
	mostUnits = 60

	// debugUsesSQL is what the units use but Oracle's own, a synonym as what it stands for too.
	debugUsesSQL = `
SELECT name, type, referenced_owner, referenced_name, referenced_type FROM sys.all_dependencies
WHERE owner = :1 AND name IN (%s)
  AND referenced_type IN ('FUNCTION', 'PROCEDURE', 'PACKAGE', 'TYPE', 'TABLE', 'VIEW', 'SYNONYM')
  AND referenced_owner NOT IN (SELECT username FROM sys.all_users WHERE oracle_maintained = 'Y' AND username <> 'PUBLIC')`

	debugTriggersSQL = `
SELECT table_name, owner, trigger_name, triggering_event FROM sys.all_triggers
WHERE table_owner = :1 AND table_name IN (%s) AND status = 'ENABLED' AND base_object_type IN ('TABLE', 'VIEW')`

	debugSynonymsSQL = `
SELECT synonym_name, table_owner, table_name FROM sys.all_synonyms
WHERE owner = :1 AND synonym_name IN (%s) AND db_link IS NULL`

	// namedSQL are the objects of those names but Oracle's own.
	namedSQL = `
SELECT object_name, object_type, 'x' FROM sys.all_objects
WHERE owner = :1 AND object_name IN (%s) AND object_type IN ('FUNCTION', 'PROCEDURE', 'PACKAGE', 'TYPE', 'TABLE', 'VIEW')
  AND owner NOT IN (SELECT username FROM sys.all_users WHERE oracle_maintained = 'Y')`

	// namesOnly is what a check by names cannot say.
	namesOnly = "These are what the source names. A foreign key's cascade, a view, and a default may reach others."

	grantsSession = "GRANT DEBUG CONNECT SESSION TO "
	onlyCode      = "only a query, a write, a call, or a block runs code to debug"
)

// definitions are the statements that commit what was written before them.
var definitions = []string{"CREATE", "ALTER", "DROP", "TRUNCATE", "RENAME", "GRANT", "REVOKE", "COMMENT", "ANALYZE", "AUDIT", "PURGE", "FLASHBACK"}

// committing are Oracle's own packages that commit in what they do.
var committing = []string{"DBMS_STATS", "DBMS_MVIEW", "DBMS_SNAPSHOT", "DBMS_REFRESH", "DBMS_REDEFINITION", "DBMS_SCHEDULER", "DBMS_AQADM", "DBMS_RLS", "DBMS_DDL", "DBMS_UTILITY",
	"DBMS_SPM", "DBMS_TRANSACTION", "CTX_DDL", "DBMS_PARALLEL_EXECUTE"}

// part is code a call may run: a whole unit, or the scope of a routine of it.
type part struct {
	unit  *debugUnit
	scope *scope
}

// reach is what a call may run, and what that may do.
type reach struct {
	// units are in the order they are reached, the call's own first.
	units  []*debugUnit
	tables []*dbselectv1.DebugTable
	// more says why there may be other tables, and kept what a rollback leaves.
	more, kept []string
	// uses are what each unit uses.
	uses map[entry][]entry
	// synonyms are what each stands for.
	synonyms map[entry][]entry
}

func (r *reach) note(list *[]string, text string) {
	if !slices.Contains(*list, text) {
		*list = append(*list, text)
	}
}

// callStart is where a debugged call begins: a routine's code, or a statement.
type callStart struct {
	routine *debugUnit
	// name is the routine in its package, and empty for one that stands alone.
	name      string
	statement string
}

// CheckDebug reads the catalog alone: nothing of the call runs.
func (d *DB) CheckDebug(ctx context.Context, call *dbselectv1.DebugCall) (*dbselectv1.CheckDebugResponse, error) {
	out := dbselectv1.CheckDebugResponse_builder{Support: &dbselectv1.DebugSupport{}, Connections: proto.Uint32(2)}.Build()
	problem := func(p dbselectv1.DebugProblem_builder) {
		out.SetProblems(append(out.GetProblems(), p.Build()))
	}
	refuse := func(message string) {
		problem(dbselectv1.DebugProblem_builder{Blocks: proto.Bool(true), Message: proto.String(message)})
	}
	if d.info.ReadOnly {
		refuse(upperFirst(readOnlyRoutine) + ".")
		return out, nil
	}
	if d.params.OneConnection {
		refuse("Debugging needs two connections, and this database is opened with one.")
		return out, nil
	}
	g := d.debugging()
	if err := g.readRights(ctx); err != nil {
		return nil, err
	}
	login := quote(d.info.Username)
	if !g.rights["DEBUG CONNECT SESSION"] {
		problem(dbselectv1.DebugProblem_builder{
			Blocks:    proto.Bool(true),
			Message:   proto.String("This login may not debug a session of its own."),
			Fix:       proto.String("A DBA grants it DEBUG CONNECT SESSION. Connect again after the grant where it came through a role."),
			Statement: proto.String(grantsSession + login),
		})
	}
	var there int
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.all_objects WHERE owner = 'SYS' AND object_name = 'DBMS_DEBUG' AND object_type = 'PACKAGE'").Scan(&there); err != nil {
		return nil, err
	}
	if there == 0 {
		problem(dbselectv1.DebugProblem_builder{
			Blocks:    proto.Bool(true),
			Message:   proto.String("This login may not run DBMS_DEBUG, the package Oracle's debugger is."),
			Fix:       proto.String("A DBA grants it, as Oracle grants it to every login by itself."),
			Statement: proto.String("GRANT EXECUTE ON SYS.DBMS_DEBUG TO " + login),
		})
	}

	start, err := g.start(ctx, call)
	if err != nil {
		return nil, err
	}
	if call.HasRoutine() {
		routine, err := d.Routine(ctx, call.GetRoutine().GetSchema(), call.GetRoutine().GetId())
		if err != nil {
			return nil, err
		}
		if why := routine.GetUnrunnable(); why != "" {
			refuse(upperFirst(why) + ".")
		}
	} else if why := undebugged(start.statement); why != "" {
		refuse(upperFirst(why) + ".")
		return out, nil
	}
	r, err := g.reach(ctx, start)
	if err != nil {
		return nil, err
	}
	units := slices.Clone(r.units)
	for i, u := range slices.Backward(units) {
		// Ahead of its body, which its compiling marks invalid.
		if spec := g.units[entry{u.owner, u.name, packageKind}]; u.kind == packageBodyKind && spec.varies() && !slices.Contains(units, spec) {
			units = slices.Insert(units, i, spec)
		}
	}
	for _, u := range units {
		own := u == start.routine
		if own && u.invalid {
			problem(dbselectv1.DebugProblem_builder{
				Message: proto.String(upperFirst(u.shown()) + " is marked invalid: Oracle compiles it at the call, and refuses the call where it does not compile."),
				Unit:    u.debugUnit(),
			})
		}
		why, preparable := g.undebuggable(u)
		if why == "" {
			continue
		}
		lacks := "no breakpoint in it stops, and a step goes over it."
		if u.kind == packageKind {
			lacks = "the variables it declares do not show."
		}
		p := dbselectv1.DebugProblem_builder{
			Message: proto.String(upperFirst(why) + ": " + lacks),
			Unit:    u.debugUnit(),
			Prepare: proto.Bool(preparable),
		}
		switch {
		case preparable:
			p.Fix, p.Statement = proto.String("Compile it for debugging. It can be put back as it was."), proto.String(u.prepare())
		case u.unreadable != "":
		case u.level > 1 && !u.debug && (u.owner == d.info.Username || g.rights["DEBUG ANY PROCEDURE"] || u.granted):
			p.Fix, p.Statement = proto.String("Its owner compiles it for debugging."), proto.String(u.prepare())
		default:
			p.Fix, p.Statement = proto.String("Its owner, or a DBA, grants DEBUG on it. That right lets the login do all that the code can do."), proto.String("GRANT DEBUG ON "+quote(u.owner, u.name)+" TO "+login)
		}
		problem(p)
	}
	out.SetTables(r.tables)
	out.SetMoreTables(strings.Join(append([]string{namesOnly}, r.more...), " "))
	out.SetNotUndone(r.kept)
	prepared, err := g.stillPrepared(ctx, r.units)
	if err != nil {
		return nil, err
	}
	out.SetPrepared(prepared)
	return out, nil
}

// varies reports a unit that declares a variable outside its routines, which is no constant.
func (u *debugUnit) varies() bool {
	return u != nil && slices.ContainsFunc(u.code.root.variables, func(v variable) bool { return !v.constant })
}

// undebugged says why a statement is none to debug.
func undebugged(statement string) string {
	statements, err := sqlsplit.Split(statement, sqlsplit.Oracle)
	switch {
	case err != nil:
		return err.Error()
	case len(statements) != 1:
		return "one statement is debugged at a time"
	}
	words := sqlsplit.Words(statements[0].SQL, sqlsplit.Oracle, 1)
	if len(words) == 0 || !slices.Contains([]string{"SELECT", "WITH", "INSERT", "UPDATE", "DELETE", "MERGE", "CALL", "BEGIN", "DECLARE"}, strings.ToUpper(words[0])) {
		return onlyCode
	}
	return ""
}

const preparedSQL = `SELECT name, type, plsql_ccflags FROM sys.all_plsql_object_settings WHERE owner = :1 AND plsql_ccflags LIKE '%` + preparedFlag + `:%'`

// stillPrepared are the units compiled for debugging and not put back, of the schemas units are in.
func (g *debugging) stillPrepared(ctx context.Context, units []*debugUnit) ([]*dbselectv1.DebugUnit, error) {
	owners := []string{g.info.DefaultSchema}
	for _, u := range units {
		if !slices.Contains(owners, u.owner) {
			owners = append(owners, u.owner)
		}
	}
	var out []*dbselectv1.DebugUnit
	for _, owner := range owners {
		rows, err := dictionary{DB: g.DB}.rows(ctx, preparedSQL, 3, owner)
		if err != nil {
			return nil, fmt.Errorf("failed to read what is compiled for debugging: %w", err)
		}
		for _, row := range rows {
			out = append(out, entry{owner, row[0], row[1]}.debugUnit())
		}
	}
	return out, nil
}

// start is where the call begins.
func (g *debugging) start(ctx context.Context, call *dbselectv1.DebugCall) (callStart, error) {
	if !call.HasRoutine() {
		return callStart{statement: call.GetStatement()}, nil
	}
	r := call.GetRoutine()
	u, err := g.unitOf(ctx, dbselectv1.DebugUnit_builder{Schema: proto.String(r.GetSchema()), Id: proto.String(r.GetId())}.Build())
	if err != nil {
		return callStart{}, err
	}
	start := callStart{routine: u}
	if u.kind == packageBodyKind {
		rest := strings.TrimPrefix(r.GetId(), u.name+"/")
		start.name = rest[:max(strings.LastIndexByte(rest, '/'), 0)]
	}
	return start, nil
}

// reach follows a call through the source of what it runs: by names, so it may find code the call would not come to.
func (g *debugging) reach(ctx context.Context, start callStart) (*reach, error) {
	r := &reach{uses: map[entry][]entry{}, synonyms: map[entry][]entry{}}
	var next []part
	if start.routine != nil {
		next = partsOf(start.routine, start.name)
	} else {
		text := &debugUnit{entry: entry{owner: g.info.DefaultSchema}, code: parsePLSQL(start.statement)}
		if err := g.usesOfStatement(ctx, r, text); err != nil {
			return nil, err
		}
		next = []part{{text, text.code.root}}
	}
	seen := map[part]bool{}
	for len(next) > 0 {
		var units []*debugUnit
		now := next[:0:0]
		for _, p := range next {
			if seen[p] {
				continue
			}
			if p.unit.kind != "" && !slices.Contains(r.units, p.unit) {
				if len(r.units) == mostUnits {
					r.note(&r.more, fmt.Sprintf("The call reaches more than the %d routines looked at.", mostUnits))
					continue
				}
				r.units = append(r.units, p.unit)
				units = append(units, p.unit)
			}
			seen[p] = true
			now = append(now, p)
		}
		if err := g.readUses(ctx, r, units); err != nil {
			return nil, err
		}
		var found []called
		var written []*dbselectv1.DebugTable
		for _, p := range now {
			calls, tables := r.scan(p)
			found = append(found, calls...)
			written = append(written, tables...)
		}
		fired, err := g.addTables(ctx, r, written)
		if err != nil {
			return nil, err
		}
		found = append(found, fired...)
		objects := make([]entry, len(found))
		for i, c := range found {
			objects[i] = c.entry
		}
		if err := g.load(ctx, objects); err != nil {
			return nil, err
		}
		next = nil
		for _, c := range found {
			for _, kind := range c.bodies() {
				u := g.units[entry{c.owner, c.name, kind}]
				if u != nil && u.unreadable == "" {
					next = append(next, partsOf(u, c.routine)...)
				} else if u != nil || g.hides(c) {
					name := c.owner + "." + c.name
					r.note(&r.more, name+" shows this login none of its code, which may write to other tables.")
					r.note(&r.kept, "what "+name+" commits, whose code this login may not read")
				}
				if u != nil && u.unreadable != "" && !slices.Contains(r.units, u) {
					r.units = append(r.units, u)
				}
			}
		}
	}
	return r, nil
}

// hides reports a routine whose package declares it and shows no body: one without a body declares none.
func (g *debugging) hides(c called) bool {
	spec := g.units[entry{c.owner, c.name, packageKind}]
	if c.kind != packageKind || spec == nil || c.routine == "" {
		return false
	}
	for i := range spec.code.tokens {
		if word := spec.code.word(i); (word == "PROCEDURE" || word == "FUNCTION") && spec.code.name(i+1) == c.routine {
			return true
		}
	}
	return false
}

// called is code a part of a call names, and the routine of it where it is a package.
type called struct {
	entry
	routine string
}

// bodies are the kinds of units that hold the code.
func (c called) bodies() []string {
	switch c.kind {
	case packageKind:
		return []string{packageBodyKind}
	case typeKind:
		return []string{typeBodyKind}
	}
	return []string{c.kind}
}

// partsOf are the scopes of the unit's routines of a name, and a package's own statements, or the whole unit.
func partsOf(u *debugUnit, name string) []part {
	var out []part
	for _, s := range u.code.root.inner {
		if name != "" && s.kind == routineScope && s.name == name || name != "" && u.kind == packageBodyKind && s.kind == blockScope {
			out = append(out, part{u, s})
		}
	}
	if len(out) == 0 {
		return []part{{u, u.code.root}}
	}
	return out
}

func (g *debugging) readUses(ctx context.Context, r *reach, units []*debugUnit) error {
	if len(units) == 0 {
		return nil
	}
	objects := make([]entry, len(units))
	for i, u := range units {
		objects[i] = u.entry
		r.uses[u.entry] = nil
	}
	err := g.read(ctx, debugUsesSQL, objects, func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 5)
		if err != nil {
			return err
		}
		e := entry{owner, row[0], row[1]}
		if _, asked := r.uses[e]; asked && (row[2] != owner || row[3] != row[0]) {
			r.uses[e] = append(r.uses[e], entry{row[2], row[3], row[4]})
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read what the routines use: %w", err)
	}
	return g.readSynonyms(ctx, r)
}

// readSynonyms finds what the synonyms among the uses stand for.
func (g *debugging) readSynonyms(ctx context.Context, r *reach) error {
	var unknown []entry
	for _, uses := range r.uses {
		for _, e := range uses {
			if _, known := r.synonyms[e]; e.kind == "SYNONYM" && !known {
				r.synonyms[e] = nil
				unknown = append(unknown, e)
			}
		}
	}
	_, err := g.follow(ctx, r, unknown)
	return err
}

// follow reads which of the synonyms there are, and what each stands for.
func (g *debugging) follow(ctx context.Context, r *reach, synonyms []entry) (found []entry, err error) {
	behind := map[entry][]entry{}
	err = g.read(ctx, debugSynonymsSQL, synonyms, func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		if err != nil {
			return err
		}
		s, e := entry{owner, row[0], "SYNONYM"}, entry{owner: row[1], name: row[2]}
		found, behind[e] = append(found, s), append(behind[e], s)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the synonyms: %w", err)
	}
	err = g.read(ctx, namedSQL, slices.Collect(maps.Keys(behind)), func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		if err != nil {
			return err
		}
		for _, s := range behind[entry{owner: owner, name: row[0]}] {
			r.synonyms[s] = append(r.synonyms[s], entry{owner, row[0], row[1]})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read what the synonyms stand for: %w", err)
	}
	return found, nil
}

// usesOfStatement finds what the words of a statement name, in the session's schema and the schemas it names.
func (g *debugging) usesOfStatement(ctx context.Context, r *reach, u *debugUnit) error {
	var objects, synonyms []entry
	for i := range u.code.tokens {
		name := u.code.name(i)
		if name == "" {
			continue
		}
		if u.code.mark(i-1, ".") {
			objects = append(objects, entry{owner: u.code.name(i - 2), name: name})
			continue
		}
		objects = append(objects, entry{owner: u.owner, name: name})
		synonyms = append(synonyms, entry{u.owner, name, "SYNONYM"}, entry{"PUBLIC", name, "SYNONYM"})
	}
	objects = slices.DeleteFunc(objects, func(e entry) bool { return e.owner == "" })
	var uses []entry
	named := func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		uses = append(uses, entry{owner, row[0], row[1]})
		return err
	}
	if err := g.read(ctx, namedSQL, objects, named); err != nil {
		return fmt.Errorf("failed to read what the statement uses: %w", err)
	}
	found, err := g.follow(ctx, r, synonyms)
	r.uses[u.entry] = append(uses, found...)
	return err
}

// resolve is the object a name in a unit means, an owner before it or not, of the kinds given.
func (r *reach) resolve(in entry, owner, name string, kinds ...string) (entry, bool) {
	for _, e := range r.uses[in] {
		if e.name == name && (owner == "" && e.owner != "PUBLIC" || e.owner == owner) && slices.Contains(kinds, e.kind) {
			return e, true
		}
	}
	for _, e := range r.uses[in] {
		if e.name != name || owner != "" && e.owner != owner {
			continue
		}
		for _, behind := range r.synonyms[e] {
			if slices.Contains(kinds, behind.kind) {
				return behind, true
			}
		}
	}
	return entry{}, false
}

// scan reads what a part calls, and the tables it writes to or locks.
func (r *reach) scan(p part) (calls []called, tables []*dbselectv1.DebugTable) {
	c, in := p.unit.code, p.unit.entry
	where := "The statement"
	if in.kind != "" {
		where = in.owner + "." + in.name
	}
	at := func(i int) string { return where + ", line " + strconv.Itoa(c.line(i)) }
	onLine := func(i int) string {
		if in.kind == "" {
			return "line " + strconv.Itoa(c.line(i)) + " of the statement"
		}
		return "line " + strconv.Itoa(c.line(i)) + " of " + where
	}
	table := func(i int, verb string) {
		if c.mark(i, "(") {
			// A write to a query is one to its table.
			for depth := c.tokens[i].Depth; i < len(c.tokens) && (!c.mark(i, ")") || c.tokens[i].Depth != depth) && c.word(i-1) != "FROM"; {
				i++
			}
		}
		owner, name, end := "", c.name(i), i+1
		if c.mark(i+1, ".") {
			owner, name, end = name, c.name(i+2), i+3
		}
		if name != "" && c.mark(end, "@") {
			r.note(&r.more, at(i)+" writes to "+name+" in another database.")
			return
		}
		if e, ok := r.resolve(in, owner, name, "TABLE", "VIEW"); ok {
			t := dbselectv1.DebugTable_builder{Schema: proto.String(e.owner), Name: proto.String(e.name), Writes: []string{verb}}
			if in.kind != "" {
				t.Unit = in.debugUnit()
			}
			tables = append(tables, t.Build())
		}
	}
	inserting := false
	from := -1
	for i := p.scope.first; i < p.scope.last; i++ {
		if c.mark(i, ";") {
			inserting, from = false, -1
			continue
		}
		name := c.name(i)
		if name == "" {
			continue
		}
		field := c.mark(i-1, ".") || c.mark(i-1, ":")
		word := c.word(i)
		if field {
			word = ""
		}
		switch word {
		case "INSERT":
			inserting = true
		case "RETURNING", "RETURN":
			inserting = false
		case "INTO":
			if inserting {
				table(i+1, "INSERT")
			} else if c.word(i-1) == "MERGE" {
				table(i+1, "MERGE")
			}
		case "UPDATE":
			if c.word(i-1) == "FOR" {
				if from >= 0 {
					table(from, "SELECT FOR UPDATE")
				}
			} else {
				table(i+1, "UPDATE")
			}
		case "FROM":
			from = i + 1
		case "DELETE":
			if c.word(i+1) == "FROM" {
				table(i+2, "DELETE")
			} else {
				table(i+1, "DELETE")
			}
		case "TABLE":
			if c.word(i-1) == "LOCK" {
				table(i+1, "LOCK")
			}
		case "COMMIT":
			if !c.mark(i+1, "=") && !c.mark(i+1, ":") {
				r.note(&r.kept, "what was written before the COMMIT on "+onLine(i))
			}
		case "AUTONOMOUS_TRANSACTION":
			r.note(&r.kept, "what the autonomous transaction on "+onLine(i)+" writes")
		case "IMMEDIATE":
			if c.word(i-1) == "EXECUTE" {
				r.note(&r.more, at(i)+" runs SQL it builds as it runs, which may write to other tables and may commit.")
				if verb, known := c.commits(i + 1); verb != "" {
					r.note(&r.kept, "what was written before the "+verb+" on "+onLine(i)+", which commits")
				} else if !known {
					r.note(&r.kept, "what the SQL built on "+onLine(i)+" may commit")
				}
			}
		case "DBMS_SQL":
			r.note(&r.more, at(i)+" runs SQL through DBMS_SQL, which may write to other tables and may commit.")
			r.note(&r.kept, "what the SQL run through DBMS_SQL on "+onLine(i)+" may commit")
		}
		if c.word(i) == "NEXTVAL" && field {
			r.note(&r.kept, "the numbers taken from the sequence "+c.name(i-2))
		}
		if slices.Contains(committing, c.word(i)) && c.mark(i+1, ".") {
			r.note(&r.kept, "what "+c.word(i)+" may commit, called on "+onLine(i))
		}
		if found, ok := r.call(p, i, name, field); ok {
			calls = append(calls, found)
		}
	}
	return calls, tables
}

// call is the code the name at token i calls.
func (r *reach) call(p part, i int, name string, field bool) (called, bool) {
	c, in := p.unit.code, p.unit.entry
	if !field && in.kind == packageBodyKind {
		for _, s := range c.root.inner {
			if s.kind == routineScope && s.name == name && s != p.scope {
				return called{entry{in.owner, in.name, packageKind}, name}, true
			}
		}
	}
	owner := ""
	if field {
		if owner = c.name(i - 2); owner == "" || c.mark(i-3, ".") {
			return called{}, false
		}
	}
	e, ok := r.resolve(in, owner, name, "FUNCTION", "PROCEDURE", packageKind, typeKind)
	if !ok {
		return called{}, false
	}
	out := called{entry: e}
	if e.kind == packageKind && c.mark(i+1, ".") {
		out.routine = c.name(i + 2)
	}
	return out, true
}

// addTables adds tables, each once, and returns the triggers that writing to them fires.
func (g *debugging) addTables(ctx context.Context, r *reach, tables []*dbselectv1.DebugTable) ([]called, error) {
	var written []entry
	for _, t := range tables {
		verb := t.GetWrites()[0]
		same := slices.IndexFunc(r.tables, func(o *dbselectv1.DebugTable) bool {
			return o.GetSchema() == t.GetSchema() && o.GetName() == t.GetName()
		})
		switch {
		case same < 0:
			r.tables = append(r.tables, t)
		case slices.Contains(r.tables[same].GetWrites(), verb):
			continue
		default:
			r.tables[same].SetWrites(append(r.tables[same].GetWrites(), verb))
		}
		if verb != "SELECT FOR UPDATE" && verb != "LOCK" {
			written = append(written, entry{t.GetSchema(), t.GetName(), verb})
		}
	}
	var fired []called
	err := g.read(ctx, debugTriggersSQL, written, func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 4)
		if err != nil {
			return err
		}
		for _, t := range written {
			if t.owner == owner && t.name == row[0] && (t.kind == "MERGE" || strings.Contains(row[3], t.kind)) {
				fired = append(fired, called{entry: entry{row[1], row[2], triggerKind}})
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the tables' triggers: %w", err)
	}
	return fired, nil
}
