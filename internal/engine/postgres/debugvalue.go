package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// plVariable is a variable of a frame.
type plVariable struct {
	name, dataType string
	// line is where it is declared in the routine's body, 0 for an argument.
	line     int
	argument bool
	constant bool
	notNull  bool
	text     string
	null     bool
	cut      bool
	category dbselectv1.TypeCategory
	// unshown says why there is no value.
	unshown string
}

func (v plVariable) path() string { return fmt.Sprintf("%s@%d", v.name, v.line) }

// unsettable says why pldbgapi cannot be asked to set v.
func (v plVariable) unsettable() string {
	switch {
	case v.unshown != "":
		return v.unshown
	case v.constant:
		return "it is a constant"
	case strings.ContainsAny(v.name, ".="):
		return "the debugger cannot name a variable with a dot or an equals sign in its name"
	}
	return ""
}

const (
	plUnshownRecord  = "PostgreSQL's debugger does not show a record or a row: read a field of it into a variable of its own"
	plUnshownTrigger = "PostgreSQL's debugger does not show what a trigger is given"
)

// unreadable says why a frame's variables cannot be read.
func (r *plRun) unreadable(frame int) string {
	u := r.unitIn(frame)
	switch {
	case !r.known(frame):
		return "the run has not stopped in this call, and PostgreSQL's debugger reads the variables of one it has stopped in: put a breakpoint in it, or step from it into the routine it calls"
	case frame > 0 && r.at.frames[frame].line == 0:
		return "the call is at its very end, where PostgreSQL's debugger no longer reads its variables"
	case u != nil && u.colon():
		return "a variable here has a colon in its name, which PostgreSQL's debugger cannot pass on"
	}
	return ""
}

// plVariablesSQL reads the variables of the frame that is selected, each value cut at a length: %s is the call, and %s
// a condition.
const plVariablesSQL = `SELECT v.name, v.varclass::text, v.linenumber, v.isconst, v.isnotnull, COALESCE(pg_catalog.format_type(v.dtype, NULL), ''),
  COALESCE(t.typcategory::text, ''), COALESCE(t.typname::text, ''), pg_catalog.left(v.value, %d), pg_catalog.length(v.value) > %d
FROM %s WITH ORDINALITY v LEFT JOIN pg_catalog.pg_type t ON t.oid = v.dtype %s ORDER BY v.ordinality`

// read reads a frame's variables from the server, or the one called name and declared on line.
func (r *plRun) read(ctx context.Context, frame, limit int, one *plVariable) ([]plVariable, error) {
	where := ""
	if one != nil {
		where = fmt.Sprintf("WHERE v.name = %s AND v.linenumber = %d", literal(one.name), one.line)
	}
	sql := fmt.Sprintf(plVariablesSQL, limit, limit, r.s.call("get_variables", ""), where)
	if frame > 0 {
		sql = fmt.Sprintf("SELECT FROM %s;\n%s;\nSELECT FROM %s", r.s.call("select_frame", fmt.Sprint(frame)), sql, r.s.call("select_frame", "0"))
	}
	rows, err := r.s.command(ctx, sql)
	if err != nil {
		return nil, err
	}
	var out []plVariable
	for _, row := range rows {
		if len(row) != 10 {
			continue
		}
		yes := func(i int) bool { return string(row[i]) == "t" }
		v := plVariable{
			name: string(row[0]), argument: string(row[1]) == "A", line: plInt(row[2]), constant: yes(3), notNull: yes(4), dataType: string(row[5]),
			category: category(string(row[6]), string(row[7])), text: string(row[8]), cut: yes(9),
		}
		// pldbgapi writes the word for no value, and a text that is that word alike.
		if v.text == "NULL" {
			v.text, v.null = "", true
		}
		// It lists what a trigger is told, and every value of it as NULL.
		if strings.HasPrefix(v.name, "tg_") && v.line == 0 && v.null {
			v.unshown = plUnshownTrigger
		}
		out = append(out, v)
	}
	return out, nil
}

// list is a frame's variables: those the server lists, and those it leaves out, as the source declares them.
func (r *plRun) list(ctx context.Context, frame uint32) ([]plVariable, error) {
	if r.over {
		return nil, engine.ErrDebugEnded
	}
	if int(frame) >= len(r.at.frames) {
		return nil, engine.ErrDebugPath
	}
	if why := r.unreadable(int(frame)); why != "" {
		return nil, errors.New(why)
	}
	if vars, ok := r.variables[frame]; ok {
		return vars, nil
	}
	vars, err := r.read(ctx, int(frame), plShown, nil)
	if err != nil {
		return nil, err
	}
	if u := r.unitIn(int(frame)); u != nil {
		has := func(name string, line int) bool {
			return slices.ContainsFunc(vars, func(v plVariable) bool { return v.name == name && v.line == line })
		}
		for _, a := range u.arguments {
			if a != "" && !has(a, 0) {
				vars = append(vars, plVariable{name: a, argument: true, unshown: plUnshownRecord})
			}
		}
		for _, d := range u.body.declared {
			if !has(d.name, d.line) {
				vars = append(vars, plVariable{name: d.name, dataType: d.dataType, line: d.line, unshown: plUnshownRecord})
			}
		}
		if u.trigger {
			for _, row := range []string{"new", "old"} {
				vars = append(vars, plVariable{name: row, dataType: "record", unshown: plUnshownTrigger})
			}
		}
	}
	slices.SortStableFunc(vars, func(a, b plVariable) int { return a.line - b.line })
	r.variables[frame] = vars
	return vars, nil
}

func (r *plRun) find(ctx context.Context, frame uint32, path string) (plVariable, error) {
	vars, err := r.list(ctx, frame)
	if err != nil {
		return plVariable{}, err
	}
	i := slices.IndexFunc(vars, func(v plVariable) bool { return v.path() == path })
	if i < 0 {
		return plVariable{}, engine.ErrDebugPath
	}
	return vars[i], nil
}

// shown is v as the client has it.
func (r *plRun) shown(frame uint32, v plVariable) *dbselectv1.DebugVariable {
	out := dbselectv1.DebugVariable_builder{
		Path: proto.String(v.path()), Name: proto.String(v.name), DataType: proto.String(v.dataType),
		Scope: dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_LOCAL.Enum(), Category: v.category.Enum(),
		Unshown: proto.String(v.unshown), Cut: proto.Bool(v.cut), Unsettable: proto.String(v.unsettable()),
	}.Build()
	u := r.unitIn(int(frame))
	switch {
	case v.unshown == plUnshownTrigger:
		out.SetScope(dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_ROW)
	case v.argument:
		out.SetScope(dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_ARGUMENT)
	}
	if u != nil && v.line > 0 {
		out.SetDeclaredLine(uint32(v.line + u.offset))
	}
	if frame > 0 && out.GetUnsettable() == "" {
		out.SetUnsettable("only the innermost frame's variables can be set")
	}
	if v.unshown == "" {
		cell := dbselectv1.Cell_builder{IsNull: proto.Bool(v.null)}
		if !v.null {
			cell = dbselectv1.Cell_builder{Text: proto.String(v.text)}
		}
		out.SetValue(cell.Build())
	}
	return out
}

func (r *plRun) Variables(ctx context.Context, frame uint32, path string, skip, limit int) (engine.DebugVariables, error) {
	if path != "" {
		return engine.DebugVariables{}, engine.ErrDebugPath
	}
	vars, err := r.list(ctx, frame)
	if err != nil {
		return engine.DebugVariables{}, err
	}
	page := engine.DebugVariables{}
	vars = vars[min(skip, len(vars)):]
	if len(vars) > limit {
		vars, page.More = vars[:limit], true
	}
	for _, v := range vars {
		page.Variables = append(page.Variables, r.shown(frame, v))
	}
	if r.unitIn(int(frame)) == nil {
		page.Incomplete = "a record or a row would be missing: the source of this code cannot be read"
	}
	return page, nil
}

func (r *plRun) Variable(ctx context.Context, frame uint32, path string) (*dbselectv1.DebugVariable, error) {
	v, err := r.find(ctx, frame, path)
	if err != nil {
		return nil, err
	}
	if v.cut {
		whole, err := r.read(ctx, int(frame), plWhole, &v)
		if err != nil {
			return nil, err
		}
		if len(whole) == 0 {
			return nil, engine.ErrDebugPath
		}
		v = whole[0]
	}
	return r.shown(frame, v), nil
}

// quiet takes off the breakpoints that the next Resume sets again, but for one the target has to stand on (plRun.stand).
// A domain's check is the customer's code, and one that stopped as a value is set would answer in the value's place.
func (r *plRun) quiet(ctx context.Context) error {
	if !r.s.traps {
		return nil
	}
	at := r.stood()
	var drop []plPlace
	for p := range r.s.armed {
		if p != at || r.transaction() {
			drop = append(drop, p)
		}
	}
	if len(drop) == 0 {
		return nil
	}
	if _, err := r.s.command(ctx, r.s.each("drop_breakpoint", drop)); err != nil {
		return err
	}
	for _, p := range drop {
		delete(r.s.armed, p)
	}
	return nil
}

// SetVariable deposits the value as a literal. Anything else in its place is run as an expression, in which a name
// ends PostgreSQL 18 and later. The comment keeps pldbgapi from storing a refused value's own quotes with it.
func (r *plRun) SetVariable(ctx context.Context, frame uint32, path string, value *dbselectv1.Cell) (*dbselectv1.DebugVariable, error) {
	v, err := r.find(ctx, frame, path)
	if err != nil {
		return nil, err
	}
	if why := r.shown(frame, v).GetUnsettable(); why != "" {
		return nil, errors.New(why)
	}
	to := "NULL"
	if !value.GetIsNull() {
		to = "E" + engine.Literal(strings.ReplaceAll(value.GetText(), `\`, `\\`))
	} else if v.notNull {
		return nil, fmt.Errorf("%w: it is declared NOT NULL", engine.ErrDebugValue)
	}
	line := v.line
	if line == 0 {
		line = -1
	}
	delete(r.variables, frame)
	if err := r.quiet(ctx); err != nil {
		return nil, err
	}
	rows, err := r.s.command(ctx, "SELECT "+r.s.call("deposit_value", fmt.Sprintf("%s, %d, %s", literal(v.name), line, literal("/*'*/"+to))))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || string(rows[0][0]) != "t" {
		// The cast says why, where the value is what is wrong.
		if _, err := r.s.ask(ctx, fmt.Sprintf("SELECT CAST(%s AS %s)", to, v.dataType)); err != nil {
			if qe := describe(err); qe != nil && qe.GetCode() != "" {
				return nil, fmt.Errorf("%w: it is not a %s", engine.ErrDebugValue, v.dataType)
			}
			return nil, err
		}
		return nil, engine.ErrDebugValue
	}
	after, err := r.read(ctx, int(frame), plShown, &v)
	if err != nil {
		return nil, err
	}
	if len(after) == 0 {
		return nil, engine.ErrDebugPath
	}
	return r.shown(frame, after[0]), nil
}
