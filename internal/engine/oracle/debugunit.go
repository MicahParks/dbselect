package oracle

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	goora "github.com/sijms/go-ora/v3"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	debugSourcesSQL = `
SELECT name, type, JSON_ARRAYAGG(text ORDER BY line NULL ON NULL RETURNING CLOB) FROM sys.all_source
WHERE owner = :1 AND name IN (%s)
GROUP BY name, type`

	debugSettingsSQL = `
SELECT name, type, plsql_optimize_level, plsql_debug, plsql_ccflags FROM sys.all_plsql_object_settings
WHERE owner = :1 AND name IN (%s)`

	debugObjectsSQL = `
SELECT object_name, object_type, status FROM sys.all_objects
WHERE owner = :1 AND object_name IN (%s) AND object_type IN ('FUNCTION', 'PROCEDURE', 'PACKAGE', 'PACKAGE BODY', 'TRIGGER', 'TYPE', 'TYPE BODY')`

	debugGrantsSQL = `SELECT table_name, 'x', 'x' FROM sys.all_tab_privs WHERE table_schema = :1 AND table_name IN (%s) AND privilege = 'DEBUG'`

	// A right of a role counts, as it does for DBMS_DEBUG.
	debugRightsSQL = `
SELECT privilege FROM sys.session_privs
WHERE privilege IN ('DEBUG CONNECT SESSION', 'DEBUG ANY PROCEDURE', 'ALTER ANY PROCEDURE', 'ALTER ANY TRIGGER', 'ALTER ANY TYPE')`

	// lineMapSQL returns the lines a breakpoint may stand on as bits. It needs no session to debug.
	lineMapSQL = `
DECLARE
  p SYS.DBMS_DEBUG.program_info;
  st BINARY_INTEGER;
  most BINARY_INTEGER;
  entries BINARY_INTEGER;
  bits RAW(32767);
BEGIN
  p.namespace := %d;
  p.owner := :1;
  p.name := :2;
  st := SYS.DBMS_DEBUG.GET_LINE_MAP(p, most, entries, bits);
  :3 := st || ' ' || RAWTOHEX(bits);
END;`
)

// preparedFlag is the PL/SQL conditional compilation flag a unit compiled for debugging keeps its former optimize level
// in: Oracle keeps a unit's flags with the unit, so any app can put it back.
const preparedFlag = "dbselect_optimize_level"

var preparedFlags = regexp.MustCompile(`(?i)(?:^|,)\s*` + preparedFlag + `:(\d)\s*(,|$)`)

// Kinds of dictionary objects that hold code.
const (
	packageKind     = "PACKAGE"
	packageBodyKind = "PACKAGE BODY"
	triggerKind     = "TRIGGER"
	typeKind        = "TYPE"
	typeBodyKind    = "TYPE BODY"
)

// debugUnit is a unit of code as the debugger finds it.
type debugUnit struct {
	entry
	code *program
	// statement is the text the client counts lines in, and unreadable why there is none.
	statement, unreadable string
	invalid               bool
	level                 int
	debug                 bool
	flags                 string
	// granted is DEBUG on the unit itself.
	granted bool
}

// prepared is a unit compiled for debugging by PlanPrepareDebug, and the optimize level it had.
func (u *debugUnit) prepared() (level string, ok bool) {
	m := preparedFlags.FindStringSubmatch(u.flags)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// shown is the unit as a sentence names it.
func (u *debugUnit) shown() string {
	name := u.owner + "." + u.name
	switch u.kind {
	case packageKind:
		return "the specification of " + name
	case packageBodyKind:
		return "the body of " + name
	case typeBodyKind:
		return "the body of the type " + name
	case triggerKind:
		return "the trigger " + name
	}
	return name
}

func upperFirst(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

func (e entry) debugUnit() *dbselectv1.DebugUnit {
	kind, part := dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE, dbselectv1.RoutinePart_ROUTINE_PART_SOURCE
	switch e.kind {
	case triggerKind:
		kind = dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_TRIGGER
	case typeBodyKind, typeKind:
		kind = dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_TYPE
	case packageBodyKind:
		part = dbselectv1.RoutinePart_ROUTINE_PART_BODY
	}
	return dbselectv1.DebugUnit_builder{
		Kind:   kind.Enum(),
		Schema: proto.String(e.owner),
		Id:     proto.String(e.name),
		Part:   part.Enum(),
		Name:   proto.String(e.name),
	}.Build()
}

// namespace is DBMS_DEBUG's of the unit.
func (e entry) namespace() int {
	switch e.kind {
	case packageBodyKind, typeBodyKind:
		return 2
	case triggerKind:
		return 3
	}
	return 1
}

// debugging reads units for one request, or for one run.
type debugging struct {
	*DB
	units  map[entry]*debugUnit
	rights map[string]bool
}

func (d *DB) debugging() *debugging {
	return &debugging{DB: d, units: map[entry]*debugUnit{}}
}

func (g *debugging) read(ctx context.Context, query string, objects []entry, fn func(owner string, rows *sql.Rows) error) error {
	return dictionary{DB: g.DB}.of(ctx, query, nil, objects, fn)
}

// load reads the named units, each kind of them, into g.units.
func (g *debugging) load(ctx context.Context, objects []entry) error {
	objects = slices.DeleteFunc(slices.Clone(objects), func(e entry) bool {
		_, read := g.units[entry{owner: e.owner, name: e.name}]
		return read
	})
	if len(objects) == 0 {
		return nil
	}
	err := g.read(ctx, debugObjectsSQL, objects, func(owner string, rows *sql.Rows) error {
		var name, kind, status string
		if err := rows.Scan(&name, &kind, &status); err != nil {
			return err
		}
		e := entry{owner, name, kind}
		g.units[e] = &debugUnit{entry: e, invalid: status == "INVALID", code: parsePLSQL("")}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read the units: %w", err)
	}
	err = g.read(ctx, debugSourcesSQL, objects, func(owner string, rows *sql.Rows) error {
		var name, kind, lines string
		if err := rows.Scan(&name, &kind, &lines); err != nil {
			return err
		}
		u := g.units[entry{owner, name, kind}]
		if u == nil {
			return nil
		}
		var text []string
		if err := json.Unmarshal([]byte(lines), &text); err != nil {
			return err
		}
		source := strings.Join(text, "")
		u.code = parsePLSQL(source)
		if kind == triggerKind || kind == typeBodyKind || kind == typeKind {
			if u.statement = sourceHead + source; wrapped(source) {
				u.statement, u.unreadable = "", "Oracle holds it wrapped, so its source cannot be read"
			}
			return nil
		}
		var d declared
		d, u.unreadable = readable(source)
		u.statement = d.statement
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read the units' source: %w", err)
	}
	err = g.read(ctx, debugSettingsSQL, objects, func(owner string, rows *sql.Rows) error {
		var name, kind string
		var level sql.NullInt64
		var debug, flags sql.NullString
		if err := rows.Scan(&name, &kind, &level, &debug, &flags); err != nil {
			return err
		}
		if u := g.units[entry{owner, name, kind}]; u != nil {
			u.level, u.debug, u.flags = int(level.Int64), debug.String == "TRUE", flags.String
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read how the units were compiled: %w", err)
	}
	others := slices.DeleteFunc(slices.Clone(objects), func(e entry) bool { return e.owner == g.info.Username })
	err = g.read(ctx, debugGrantsSQL, others, func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		if err != nil {
			return err
		}
		for e, u := range g.units {
			if e.owner == owner && e.name == row[0] {
				u.granted = true
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read the grants of DEBUG: %w", err)
	}
	for _, o := range objects {
		g.units[entry{owner: o.owner, name: o.name}] = nil
	}
	return nil
}

func (g *debugging) readRights(ctx context.Context) error {
	if g.rights != nil {
		return nil
	}
	rights := map[string]bool{}
	err := g.each(ctx, debugRightsSQL, nil, func(rows *sql.Rows) error {
		var right string
		err := rows.Scan(&right)
		rights[right] = true
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to read the login's privileges: %w", err)
	}
	g.rights = rights
	return nil
}

// undebuggable says why no breakpoint in the unit stops and no variable of it shows: DBMS_DEBUG itself takes the
// breakpoint and says nothing. preparable is a unit that compiling it again puts right.
func (g *debugging) undebuggable(u *debugUnit) (why string, preparable bool) {
	switch {
	case u.unreadable != "":
		return u.unreadable, false
	case u.owner != g.info.Username && !g.rights["DEBUG ANY PROCEDURE"] && !u.granted:
		return "this login may run " + u.shown() + ", and not debug it", false
	case u.level > 1 && !u.debug:
		return upperFirst(u.shown()) + " is not compiled for debugging", g.compiles(u)
	}
	return "", false
}

// compiles reports a unit the login may compile.
func (g *debugging) compiles(u *debugUnit) bool {
	right := "ALTER ANY PROCEDURE"
	switch u.kind {
	case triggerKind:
		right = "ALTER ANY TRIGGER"
	case typeBodyKind, typeKind:
		right = "ALTER ANY TYPE"
	}
	return !g.info.ReadOnly && (u.owner == g.info.Username || g.rights[right])
}

// compile is the statement that compiles the unit at an optimize level, with flags, and with all else as it was.
func (u *debugUnit) compile(level, flags string) string {
	kind, body := u.kind, ""
	switch u.kind {
	case packageBodyKind:
		kind, body = packageKind, "BODY "
	case packageKind:
		body = "SPECIFICATION "
	case typeBodyKind:
		kind, body = typeKind, "BODY "
	}
	debug := ""
	if u.kind == triggerKind {
		// At level 1 alone, only the columns the trigger itself uses are shown of its row. What was compiled so before
		// is not prepared.
		debug = " PLSQL_DEBUG = " + strings.ToUpper(strconv.FormatBool(level == "1"))
	}
	return "ALTER " + kind + " " + quote(u.owner, u.name) + " COMPILE " + body +
		"PLSQL_OPTIMIZE_LEVEL = " + level + debug + " PLSQL_CCFLAGS = " + engine.Literal(flags) + " REUSE SETTINGS"
}

// prepare is the statement that compiles the unit for debugging, and putBack the one that undoes it.
func (u *debugUnit) prepare() string {
	flag := preparedFlag + ":" + strconv.Itoa(u.level)
	if u.flags != "" {
		flag = u.flags + "," + flag
	}
	return u.compile("1", flag)
}

func (u *debugUnit) putBack() string {
	level, _ := u.prepared()
	return u.compile(level, strings.Trim(preparedFlags.ReplaceAllString(u.flags, "$2"), ", "))
}

// unitOf is the unit a request names: a packaged routine's is its package's body.
func (g *debugging) unitOf(ctx context.Context, unit *dbselectv1.DebugUnit) (*debugUnit, error) {
	objects := []entry{}
	for _, name := range objectsOf(unit.GetId()) {
		objects = append(objects, entry{owner: unit.GetSchema(), name: name})
	}
	if err := g.readRights(ctx); err != nil {
		return nil, err
	}
	if err := g.load(ctx, objects); err != nil {
		return nil, err
	}
	for _, o := range slices.Backward(objects) {
		kinds := []string{"PROCEDURE", "FUNCTION"}
		switch {
		case unit.GetKind() == dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_TRIGGER:
			kinds = []string{triggerKind}
		case unit.GetKind() == dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_TYPE:
			kinds = []string{typeBodyKind}
		case unit.GetPart() == dbselectv1.RoutinePart_ROUTINE_PART_BODY, o.name != unit.GetId():
			kinds = []string{packageBodyKind}
		default:
			kinds = append(kinds, packageKind)
		}
		for _, kind := range kinds {
			if u := g.units[entry{o.owner, o.name, kind}]; u != nil {
				return u, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, unit.GetSchema(), unit.GetId())
}

// breakable are the source's lines a breakpoint may stand on.
func (g *debugging) breakable(ctx context.Context, u *debugUnit) ([]uint32, error) {
	var out string
	_, err := g.db.ExecContext(ctx, unplanted(fmt.Sprintf(lineMapSQL, u.namespace())), u.owner, u.name, goora.Out{Dest: &out, Size: 32767})
	if err != nil {
		return nil, fmt.Errorf("failed to read the lines a breakpoint may stand on: %w", err)
	}
	status, bits, _ := strings.Cut(out, " ")
	if status != "0" {
		return nil, nil
	}
	return linesOf(bits, u.code.body-1)
}

// linesOf are the lines a map in hex has a bit for, line n at bit n of it, each further by offset.
func linesOf(bits string, offset int) ([]uint32, error) {
	raw, err := hex.DecodeString(bits)
	if err != nil {
		return nil, err
	}
	var out []uint32
	for i, b := range raw {
		for n := range 8 {
			if line := i*8 + n; b&(1<<n) != 0 && line > 0 {
				out = append(out, uint32(line+offset))
			}
		}
	}
	return out, nil
}

func (d *DB) DebugSource(ctx context.Context, unit *dbselectv1.DebugUnit) (*dbselectv1.DebugSource, error) {
	g := d.debugging()
	u, err := g.unitOf(ctx, unit)
	if err != nil {
		return nil, err
	}
	return g.source(ctx, u)
}

func (g *debugging) source(ctx context.Context, u *debugUnit) (*dbselectv1.DebugSource, error) {
	lines, err := g.breakable(ctx, u)
	if err != nil {
		return nil, err
	}
	why, preparable := g.undebuggable(u)
	return dbselectv1.DebugSource_builder{
		Unit:         u.debugUnit(),
		Source:       proto.String(u.statement),
		Version:      proto.String(engine.DebugVersion(u.statement)),
		Unreadable:   proto.String(u.unreadable),
		Lines:        lines,
		Undebuggable: proto.String(why),
		Preparable:   proto.Bool(preparable),
	}.Build(), nil
}

// dependentsSQL are the objects that use the named ones, which Oracle may compile again after them.
const dependentsSQL = `
SELECT DISTINCT owner || '.' || name FROM sys.all_dependencies
WHERE referenced_owner = :1 AND referenced_name = :2 AND referenced_type = :3 AND NOT (owner = :4 AND name = :5)
ORDER BY 1`

// PlanPrepareDebug compiles the units for debugging, or puts them back: those that need neither are left out.
func (d *DB) PlanPrepareDebug(ctx context.Context, units []*dbselectv1.DebugUnit, putBack bool) (engine.DebugPreparation, error) {
	g := d.debugging()
	var out engine.DebugPreparation
	var changed []*debugUnit
	for _, unit := range units {
		u, err := g.unitOf(ctx, unit)
		if err != nil {
			return out, err
		}
		if slices.Contains(changed, u) {
			continue
		}
		_, prepared := u.prepared()
		_, preparable := g.undebuggable(u)
		switch {
		case !g.compiles(u):
			return out, errors.New("this login may not compile " + u.shown())
		case putBack && prepared:
			out.Statements = append(out.Statements, engine.DDL(u.putBack()))
		case !putBack && preparable:
			out.Statements = append(out.Statements, engine.DDL(u.prepare()))
		default:
			continue
		}
		changed = append(changed, u)
	}
	if len(changed) == 0 {
		return out, nil
	}
	again := "Oracle compiles each of them again"
	if len(changed) == 1 {
		again = "Oracle compiles it again"
	}
	if putBack {
		out.Effects = append(out.Effects, again+" with the settings it had before.")
	} else {
		out.Effects = append(out.Effects, again+" with PLSQL_OPTIMIZE_LEVEL = 1: it does the same as before, and runs slower until it is put back.")
	}
	out.Effects = append(out.Effects, "Its LAST_DDL_TIME changes. The statement waits for the sessions that are running it, and others that call it meanwhile wait too.")
	for _, u := range changed {
		if u.kind == packageBodyKind || u.kind == packageKind {
			out.Effects = append(out.Effects, "Every session that has used the package "+u.owner+"."+u.name+" loses the values of its variables, and may get ORA-04068 at its next call.")
		}
		if u.kind != "PROCEDURE" && u.kind != "FUNCTION" && u.kind != packageKind {
			continue
		}
		var users []string
		err := g.each(ctx, dependentsSQL, []any{u.owner, u.name, u.kind, u.owner, u.name}, func(rows *sql.Rows) error {
			var name string
			err := rows.Scan(&name)
			users = append(users, name)
			return err
		})
		if err != nil {
			return out, fmt.Errorf("failed to read what uses %s: %w", u.shown(), err)
		}
		if len(users) > 0 {
			out.Effects = append(out.Effects, "What uses "+u.shown()+" may be marked invalid, and Oracle then compiles it at its next use: "+firstOf(users, 10)+".")
		}
	}
	return out, nil
}

// firstOf lists the first names, and counts the rest.
func firstOf(names []string, most int) string {
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:most], ", ") + ", and " + strconv.Itoa(len(names)-most) + " more"
}
