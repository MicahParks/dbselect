package oracle

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// DBMS_DEBUG's answers to a value asked for.
const (
	statusNoDebugInfo    = 2
	statusNoSuchObject   = 3
	statusCollection     = 18
	statusNoName         = 28
	statusTooLong        = 33
	statusNull           = 32
	statusNullCollection = 40
)

const (
	// valuesSQL reads values by name, of a frame or of a package's own variables, and of a collection the number of its
	// elements. An element is asked for no number: an element of it would end the server's process.
	valuesSQL = `
DECLARE
  p SYS.DBMS_DEBUG.PROGRAM_INFO;
  none SYS.DBMS_DEBUG.PROGRAM_INFO;
  e SYS.DBMS_DEBUG.INDEX_TABLE;
  st BINARY_INTEGER;
  c BINARY_INTEGER;
  v VARCHAR2(32767);
  r CLOB;
  dbselect_rows SYS_REFCURSOR;
BEGIN
%[1]s
  FOR n IN (SELECT name FROM JSON_TABLE(:1, '$[*]' COLUMNS (at FOR ORDINALITY, name VARCHAR2(4000) PATH '$')) ORDER BY at) LOOP
    v := NULL;
    c := 0;
    st := SYS.DBMS_DEBUG.GET_VALUE(n.name, %[2]s, v, NULL);
    IF st = 18 AND SUBSTR(n.name, -1) <> ')' AND SYS.DBMS_DEBUG.GET_INDEXES(n.name, %[3]d, p, e) = 0 THEN
      c := e.COUNT;
    END IF;
    r := r || TO_CLOB(st || CHR(31) || c || CHR(31)) || REPLACE(REPLACE(TO_CLOB(v), CHR(27), CHR(27) || '0'), CHR(30), CHR(27) || '1') || CHR(30);
  END LOOP;
  OPEN dbselect_rows FOR SELECT r FROM sys.dual;
  SYS.DBMS_SQL.RETURN_RESULT(dbselect_rows);
END;`

	// ofPackage makes p the package whose variables are asked for.
	ofPackage = `  p.namespace := %d;
  p.owner := %s;
  p.name := %s;`

	// debugIndexesSQL reads which elements a collection has.
	debugIndexesSQL = `
DECLARE
  p SYS.DBMS_DEBUG.PROGRAM_INFO;
  e SYS.DBMS_DEBUG.INDEX_TABLE;
  st BINARY_INTEGER;
  i BINARY_INTEGER;
  n PLS_INTEGER := 0;
  r CLOB;
  dbselect_rows SYS_REFCURSOR;
BEGIN
%[1]s
  st := SYS.DBMS_DEBUG.GET_INDEXES(:1, %[2]d, p, e);
  r := TO_CLOB(st);
  i := e.FIRST;
  WHILE i IS NOT NULL AND n < %[4]d LOOP
    n := n + 1;
    IF n > %[3]d THEN
      r := r || CHR(30) || e(i);
    END IF;
    i := e.NEXT(i);
  END LOOP;
  OPEN dbselect_rows FOR SELECT r FROM sys.dual;
  SYS.DBMS_SQL.RETURN_RESULT(dbselect_rows);
END;`

	setSQL = `
DECLARE
  p SYS.DBMS_DEBUG.PROGRAM_INFO;
  st BINARY_INTEGER;
BEGIN
%s
  st := SYS.DBMS_DEBUG.SET_VALUE(0, :1);
  :2 := st;
END;`

	// describeSQL names the columns of a query, which parsing it reads and does not run.
	describeSQL = `
DECLARE
  c INTEGER := SYS.DBMS_SQL.OPEN_CURSOR;
  n INTEGER;
  d SYS.DBMS_SQL.DESC_TAB2;
  r CLOB;
  dbselect_rows SYS_REFCURSOR;
BEGIN
  BEGIN
    SYS.DBMS_SQL.PARSE(c, :1, SYS.DBMS_SQL.NATIVE, NULL, NULL, FALSE, :2);
    SYS.DBMS_SQL.DESCRIBE_COLUMNS2(c, n, d);
    FOR i IN 1 .. n LOOP
      r := r || d(i).col_name || CHR(31) || d(i).col_type || CHR(31) || d(i).col_charsetform || CHR(30);
    END LOOP;
  EXCEPTION WHEN OTHERS THEN
    r := NULL;
  END;
  SYS.DBMS_SQL.CLOSE_CURSOR(c);
  OPEN dbselect_rows FOR SELECT r FROM sys.dual;
  SYS.DBMS_SQL.RETURN_RESULT(dbselect_rows);
END;`

	debugColumnsSQL = `
SELECT column_name, data_type, data_type_owner FROM sys.all_tab_cols
WHERE owner = :1 AND table_name = :2 AND hidden_column = 'NO'
ORDER BY column_id`

	debugTypeSQL = `
SELECT t.typecode, c.elem_type_owner, c.elem_type_name FROM sys.all_types t
LEFT JOIN sys.all_coll_types c ON c.owner = t.owner AND c.type_name = t.type_name
WHERE t.owner = :1 AND t.type_name = :2`

	debugAttributesSQL = `
SELECT attr_name, attr_type_name, attr_type_owner FROM sys.all_type_attrs
WHERE owner = :1 AND type_name = :2
ORDER BY attr_no`

	debugSynonymSQL = `
SELECT table_owner, table_name, owner FROM sys.all_synonyms
WHERE synonym_name = :1 AND owner IN (:2, 'PUBLIC') AND db_link IS NULL
ORDER BY CASE owner WHEN 'PUBLIC' THEN 1 ELSE 0 END`

	deepest = 12
)

// valueShape is what a value of a type is made of.
type valueShape struct {
	category dbselectv1.TypeCategory
	// fields are a record's, an object's, or a row's, and element a collection's.
	fields  []field
	element *typeRef
	// keyed is a collection whose elements are found by text, which the debugger does not list.
	keyed bool
	// counted is a collection whose elements the debugger counts from zero, and PL/SQL from one.
	counted bool
	// unshown says why the debugger shows no value, and it is then not asked.
	unshown string
	// unlisted says why a record's fields are not known.
	unlisted string
	lob      bool
	unknown  bool
}

type field struct {
	name string
	of   typeRef
}

// typeRef is a type as it is written in a scope of a unit.
type typeRef struct {
	text  string
	unit  *debugUnit
	scope *scope
	// query is the query whose row it is.
	query string
}

// asked is a value asked for, and its answer.
type asked struct {
	status, count int
	text          string
}

// askable is all that reaches DBMS_DEBUG as a variable's name: names and single indexes, with a trigger's row as one
// quoted name. Two other forms end the server's process, ORA-07445: a colon outside quotes, and an index after an
// index.
var askable = regexp.MustCompile(`^(?:":[A-Z][A-Z0-9_$#]*\.[^":\x00-\x1f]+"$|` + askedName + askedIndex + `(?:\.` + askedName + askedIndex + `)*$)`)

const (
	askedName  = `(?:[A-Z][A-Z0-9_$#]*|"[^":\x00-\x1f]+")`
	askedIndex = `(?:\((?:-?[0-9]{1,10}|'(?:[^'\x00-\x1f]|'')*')\))?`
	longestAsk = 2000
)

func mayAsk(name string) bool { return len(name) <= longestAsk && askable.MatchString(name) }

// values reads names in the frame DBMS_DEBUG numbers index, or in the package of that kind.
func (r *debugRun) values(index int, pkg entry, names []string) ([]asked, error) {
	if len(names) == 0 {
		return nil, nil
	}
	if slices.ContainsFunc(names, func(name string) bool { return !mayAsk(name) }) {
		return nil, engine.ErrDebugPath
	}
	list, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	of, in := "", strconv.Itoa(index)
	if pkg.name != "" {
		of, in = fmt.Sprintf(ofPackage, pkg.namespace(), engine.Literal(pkg.owner), engine.Literal(pkg.name)), "p"
	}
	out, err := r.askText(fmt.Sprintf(valuesSQL, of, in, index), string(list))
	if err != nil {
		return nil, err
	}
	rows := strings.Split(strings.TrimSuffix(out, rowEnd), rowEnd)
	if len(rows) != len(names) {
		return nil, errors.New("Oracle's debugger answered for other variables than were asked for")
	}
	answers := make([]asked, len(rows))
	for i, row := range rows {
		f := strings.SplitN(row, fieldEnd, 3)
		if len(f) == 3 {
			answers[i] = asked{status: number(f[0]), count: number(f[1]), text: unmarked.Replace(f[2])}
		}
	}
	return answers, nil
}

// known is a variable before its value is read.
type known struct {
	// path is the client's, and asks what DBMS_DEBUG calls it, in pkg where it is a package's own.
	path, asks, name string
	pkg              entry
	scope            dbselectv1.DebugVariableScope
	line             int
	of               typeRef
	constant         bool
	// hidden says why another variable of its name is read in its place.
	hidden string
}

// frameAt is a frame the client named, with the number DBMS_DEBUG asks for it by.
func (r *debugRun) frameAt(i uint32) (frame, int, error) {
	if int(i) >= len(r.frames) {
		return frame{}, 0, engine.ErrDebugPath
	}
	f := r.frames[i]
	if f.undebuggable != "" {
		return f, 0, fmt.Errorf("%w: %s", engine.ErrDebugPath, f.undebuggable)
	}
	if i == 0 {
		return f, 0, nil
	}
	return f, f.index, nil
}

// written is a name as PL/SQL writes it.
func written(name string) string {
	if plainName.MatchString(name) {
		return name
	}
	return quote(name)
}

var plainName = regexp.MustCompile(`^[A-Z][A-Z0-9_$#]*$`)

// variables are the names that hold where the frame stands, its own first, then its package's, then a trigger's row.
func (r *debugRun) variables(ctx context.Context, f frame, innermost bool) ([]known, error) {
	var out []known
	u := f.unit
	at := u.code.within(f.routine, f.line)
	var scopes []*scope
	for s := at; s != nil; s = s.outer {
		if s.kind == unitScope && u.kind != triggerKind {
			break
		}
		scopes = append(scopes, s)
		if s.kind == routineScope {
			break
		}
	}
	seen := map[string]int{}
	for _, s := range slices.Backward(scopes) {
		for _, v := range s.variables {
			k := known{path: written(v.name), asks: written(v.name), name: v.name, scope: dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_LOCAL, line: v.line, constant: v.constant}
			if v.argument {
				k.scope = dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_ARGUMENT
			}
			k.of = typeRef{text: v.dataType, unit: u, scope: s, query: v.query}
			if v.cursor != "" {
				k.of.text = v.cursor + "%ROWTYPE"
			}
			if before, twice := seen[v.name]; twice {
				outer := &out[before]
				outer.path += "@" + strconv.Itoa(outer.line)
				outer.hidden = "the variable of this name of an inner block hides it here"
				if !innermost {
					k.hidden = "two variables have this name here, and Oracle's debugger does not tell them apart in a routine that waits for another"
					outer.hidden = k.hidden
				}
			}
			seen[v.name] = len(out)
			out = append(out, k)
		}
	}
	switch u.kind {
	case packageBodyKind, packageKind:
		for _, kind := range []string{packageBodyKind, packageKind} {
			p := r.units[entry{u.owner, u.name, kind}]
			if p == nil {
				continue
			}
			for _, v := range p.code.root.variables {
				k := known{
					path:     written(u.name) + "." + written(v.name),
					asks:     written(v.name),
					name:     v.name,
					pkg:      p.entry,
					scope:    dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_PACKAGE,
					line:     v.line,
					of:       typeRef{text: v.dataType, unit: p, scope: p.code.root},
					constant: v.constant,
				}
				if why, _ := r.undebuggable(p); why != "" {
					k.hidden = why
				}
				out = append(out, k)
			}
		}
	case triggerKind:
		rows, err := r.rowOf(ctx, u)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

var (
	eachRow     = regexp.MustCompile(`(?i)\bEACH\s+ROW\b`)
	referencing = regexp.MustCompile(`(?i)\b(NEW|OLD)\s+AS\s+("[^"]+"|\S+)`)
)

// rowOf are the columns of a row trigger's row, before and after.
func (r *debugRun) rowOf(ctx context.Context, u *debugUnit) ([]known, error) {
	var owner, table, event, kind string
	var names sql.NullString
	err := r.db.QueryRowContext(ctx, "SELECT table_owner, NVL(table_name, ' '), triggering_event, trigger_type, referencing_names FROM sys.all_triggers WHERE owner = :1 AND trigger_name = :2", u.owner, u.name).
		Scan(&owner, &table, &event, &kind, &names)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !eachRow.MatchString(kind) && kind != "INSTEAD OF" && kind != "COMPOUND" {
		return nil, nil
	}
	columns, err := r.relation(ctx, owner, table)
	if err != nil {
		return nil, err
	}
	called := map[string]string{"NEW": "NEW", "OLD": "OLD"}
	for _, m := range referencing.FindAllStringSubmatch(names.String, -1) {
		called[strings.ToUpper(m[1])] = strings.Trim(m[2], `"`)
	}
	var out []known
	for _, row := range []string{"NEW", "OLD"} {
		if row == "OLD" && event == "INSERT" || row == "NEW" && event == "DELETE" {
			continue
		}
		for _, c := range columns {
			name := ":" + called[row] + "." + c.name
			out = append(out, known{
				path:     ":" + called[row] + "." + written(c.name),
				asks:     quote(name),
				name:     name,
				scope:    dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_ROW,
				of:       c.of,
				constant: row == "OLD",
			})
		}
	}
	return out, nil
}

func (r *debugRun) Variables(ctx context.Context, i uint32, path string, skip, limit int) (engine.DebugVariables, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, index, err := r.frameAt(i)
	if err != nil {
		return engine.DebugVariables{}, err
	}
	var page engine.DebugVariables
	all, err := r.variables(ctx, f, i == 0)
	if err != nil {
		return page, err
	}
	if path != "" {
		v, err := find(all, path)
		if err != nil {
			return page, err
		}
		if v, err = r.walk(ctx, v, path); err != nil {
			return page, err
		}
		shape, err := r.shape(ctx, v.of, 0)
		if err != nil {
			return page, err
		}
		if shape.element != nil {
			return r.elements(ctx, index, v, shape, skip, limit)
		}
		all = nil
		for _, c := range shape.fields {
			part := v
			part.name, part.of = c.name, c.of
			part.path, part.asks = v.path+"."+written(c.name), v.asks+"."+written(c.name)
			all = append(all, part)
		}
		page.Incomplete = shape.unlisted
	}
	all = all[min(skip, len(all)):]
	page.More = len(all) > limit
	page.Variables, err = r.describe(ctx, index, all[:min(limit, len(all))])
	return page, err
}

// elements are those of a collection.
func (r *debugRun) elements(ctx context.Context, index int, v known, shape valueShape, skip, limit int) (engine.DebugVariables, error) {
	var page engine.DebugVariables
	switch {
	case strings.HasSuffix(v.asks, ")"):
		page.Incomplete = "Oracle's debugger does not read the elements of a collection that is itself an element."
		return page, nil
	case shape.keyed:
		page.Incomplete = "Oracle's debugger does not list the keys of a collection indexed by text. Name an element to read it, as in " + v.path + "('a key')."
		return page, nil
	}
	of := ""
	if v.pkg.name != "" {
		of = fmt.Sprintf(ofPackage, v.pkg.namespace(), engine.Literal(v.pkg.owner), engine.Literal(v.pkg.name))
	}
	if !mayAsk(v.asks) {
		return page, engine.ErrDebugPath
	}
	out, err := r.askText(fmt.Sprintf(debugIndexesSQL, of, index, skip, skip+limit+1), v.asks)
	if err != nil {
		return page, err
	}
	rows := strings.Split(out, rowEnd)
	if rows[0] != "0" {
		page.Incomplete = "Oracle's debugger does not list what this collection holds."
		return page, nil
	}
	rows = rows[1:]
	page.More = len(rows) > limit
	var parts []known
	for _, row := range rows[:min(limit, len(rows))] {
		at := number(row)
		if shape.counted {
			at++
		}
		part := v
		part.name, part.of = "("+strconv.Itoa(at)+")", *shape.element
		part.path, part.asks = v.path+part.name, v.asks+part.name
		parts = append(parts, part)
	}
	page.Variables, err = r.describe(ctx, index, parts)
	return page, err
}

// describe reads the values of variables, all those of one place at once.
func (r *debugRun) describe(ctx context.Context, index int, variables []known) ([]*dbselectv1.DebugVariable, error) {
	out := make([]*dbselectv1.DebugVariable, len(variables))
	shapes := make([]valueShape, len(variables))
	ask := map[entry][]int{}
	for i, v := range variables {
		shape, err := r.shape(ctx, v.of, 0)
		if err != nil {
			return nil, err
		}
		shapes[i] = shape
		out[i] = dbselectv1.DebugVariable_builder{
			Path:         proto.String(v.path),
			Name:         proto.String(v.name),
			Scope:        v.scope.Enum(),
			DeclaredLine: proto.Uint32(uint32(v.line)),
			DataType:     proto.String(declaredAs(v.of)),
			Category:     shape.category.Enum(),
			Unshown:      proto.String(shape.unshown),
		}.Build()
		switch {
		case v.hidden != "":
			out[i].SetUnshown(upperFirst(v.hidden) + ".")
			out[i].SetUnsettable("its value is not to be read here")
		case shape.fields != nil || shape.unlisted != "":
			out[i].SetExpandable(true)
			out[i].SetUnsettable("one field is set at a time")
		case shape.unshown != "":
			out[i].SetUnsettable("its value is not to be read here")
		case !mayAsk(v.asks):
			out[i].SetUnshown("Oracle's debugger has no name for it.")
			out[i].SetUnsettable("Oracle's debugger has no name for it")
		default:
			ask[v.pkg] = append(ask[v.pkg], i)
		}
		if out[i].GetUnsettable() == "" && v.constant {
			out[i].SetUnsettable("the code sets it once")
		}
	}
	for pkg, of := range ask {
		names := make([]string, len(of))
		for n, i := range of {
			names[n] = variables[i].asks
		}
		answers, err := r.values(index, pkg, names)
		if err != nil {
			return nil, err
		}
		for n, i := range of {
			answers[n].show(out[i], shapes[i])
		}
	}
	return out, nil
}

// declaredAs is a type as its declaration has it, on one line.
func declaredAs(t typeRef) string {
	if t.query != "" {
		return "a row of its query"
	}
	return strings.Join(strings.Fields(t.text), " ")
}

var lobText = regexp.MustCompile(`(?s)^open=\w, temp=\w, length=(\d+), chunksize=\d+, data=(.*)$`)

// show puts an answer into a variable.
func (a asked) show(v *dbselectv1.DebugVariable, shape valueShape) {
	null := func() { v.SetValue(dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()) }
	switch a.status {
	case statusOK:
		text := a.text
		if m := lobText.FindStringSubmatch(text); m != nil && (shape.lob || shape.unknown) {
			if v.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
				v.SetUnshown(m[1] + " bytes: Oracle's debugger shows none of them.")
				v.SetUnsettable("Oracle's debugger sets no BLOB")
				return
			}
			text = m[2]
			v.SetCut(len([]rune(text)) < number(m[1]))
			v.SetUnsettable("Oracle's debugger sets no CLOB")
		}
		if v.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL {
			text = strings.ToLower(text)
		}
		if v.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
			// As a result shows it.
			text = `\x` + strings.ToLower(text)
		}
		v.SetValue(dbselectv1.Cell_builder{Text: proto.String(text)}.Build())
	case statusNull:
		null()
	case statusNullCollection:
		null()
		v.SetUnsettable("one element is set at a time")
	case statusCollection:
		v.SetUnsettable("one element is set at a time")
		if strings.HasSuffix(v.GetPath(), ")") {
			v.SetUnshown("Oracle's debugger does not read the elements of a collection that is itself an element.")
			return
		}
		v.SetExpandable(true)
		if !shape.keyed {
			v.SetCount(uint32(a.count))
		}
	case statusTooLong:
		v.SetUnshown("It is longer than the 999 bytes Oracle's debugger hands over.")
	case statusNoDebugInfo, statusNoSuchObject:
		v.SetUnshown("It has no value here.")
		switch {
		case v.GetScope() == dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_ROW:
			v.SetUnshown("The trigger does not use this column, and is compiled without what shows it all the same.")
		case shape.unknown:
			v.SetUnshown("It has no value of its own here: where it is a record, name a field of it, as in " + v.GetPath() + ".ID.")
		}
		v.SetUnsettable("it has no value here")
	case statusNoName:
		v.SetUnshown("Oracle's debugger does not read a name with a blank in it.")
		v.SetUnsettable("Oracle's debugger does not read a name with a blank in it")
	default:
		v.SetUnshown("Oracle's debugger does not show a value of this type.")
		v.SetUnsettable("Oracle's debugger does not show a value of this type")
	}
}

// step is one piece of a path: a name, a field's, or an index as it is written.
type step struct {
	name  string
	index string
}

// steps divide a path a person may have typed, and refuse what would end the server's process: an element of an
// element. It takes names and single indexes alone, so nothing else reaches DBMS_DEBUG.
func steps(path string) ([]step, error) {
	path = strings.TrimSpace(path)
	row := ""
	if rest, ok := strings.CutPrefix(path, ":"); ok {
		var found bool
		if row, path, found = strings.Cut(rest, "."); !found {
			return nil, engine.ErrDebugPath
		}
	}
	tokens := sqlsplit.Tokens(path, sqlsplit.Oracle)
	var out []step
	for i := 0; i < len(tokens); {
		t := tokens[i]
		if t.Kind != sqlsplit.Word && t.Kind != sqlsplit.Quoted {
			return nil, engine.ErrDebugPath
		}
		name := folded(t.Name(sqlsplit.Oracle))
		if name == "" || strings.ContainsAny(name, "\":\x1e\x1f") {
			return nil, engine.ErrDebugPath
		}
		out = append(out, step{name: name})
		i++
		if i < len(tokens) && tokens[i].Text == "@" && i+1 < len(tokens) {
			out[len(out)-1].name += "@" + tokens[i+1].Text
			i += 2
		}
		if i < len(tokens) && tokens[i].Text == "(" {
			i++
			sign := ""
			if i < len(tokens) && tokens[i].Text == "-" {
				sign = "-"
				i++
			}
			if i+1 >= len(tokens) || tokens[i].Kind != sqlsplit.Literal || tokens[i+1].Text != ")" {
				return nil, fmt.Errorf("%w: an index is a number or a text in quotes", engine.ErrDebugPath)
			}
			index := tokens[i].Text
			if _, err := strconv.Atoi(index); err != nil && (index[0] != '\'' || sign != "" || strings.ContainsAny(index, "\x1e\x1f")) {
				return nil, fmt.Errorf("%w: an index is a number or a text in quotes", engine.ErrDebugPath)
			}
			out = append(out, step{index: sign + index})
			i += 2
			if i < len(tokens) && tokens[i].Text == "(" {
				return nil, fmt.Errorf("%w: Oracle's debugger does not read the elements of a collection that is itself an element", engine.ErrDebugPath)
			}
		}
		if i < len(tokens) {
			if tokens[i].Text != "." || i+1 == len(tokens) {
				return nil, engine.ErrDebugPath
			}
			i++
		}
	}
	if len(out) == 0 || row != "" && (len(out) != 1 || !plainName.MatchString(strings.ToUpper(row))) {
		return nil, engine.ErrDebugPath
	}
	if row != "" {
		out[0].name = ":" + strings.ToUpper(row) + "." + out[0].name
	}
	return out, nil
}

// find is the variable a path begins with, among those of a frame.
func find(all []known, path string) (known, error) {
	parts, err := steps(path)
	if err != nil {
		return known{}, err
	}
	first := parts[0].name
	for _, v := range slices.Backward(all) {
		if v.pkg.name == "" && (v.name == first && !strings.Contains(v.path, "@") || v.path == first) {
			return v, nil
		}
	}
	for _, v := range all {
		if v.pkg.name != "" && (v.name == first || v.pkg.name == first && len(parts) > 1 && parts[1].name == v.name) {
			return v, nil
		}
	}
	return known{}, engine.ErrDebugPath
}

// walk follows a path from the variable it begins with to the part it names.
func (r *debugRun) walk(ctx context.Context, v known, path string) (known, error) {
	parts, err := steps(path)
	if err != nil {
		return v, err
	}
	if v.pkg.name != "" && parts[0].name != v.name {
		parts = parts[1:]
	}
	for _, p := range parts[1:] {
		if v.hidden != "" {
			return v, engine.ErrDebugPath
		}
		shape, err := r.shape(ctx, v.of, 0)
		if err != nil {
			return v, err
		}
		// A type that is not known is the database's to check.
		of := typeRef{unit: v.of.unit, scope: v.of.scope}
		if p.index != "" {
			if shape.element != nil {
				of = *shape.element
			} else if !shape.unknown {
				return v, engine.ErrDebugPath
			}
			v.name = "(" + p.index + ")"
			v.path, v.asks = v.path+v.name, v.asks+v.name
		} else {
			i := slices.IndexFunc(shape.fields, func(f field) bool { return f.name == p.name })
			if i >= 0 {
				of = shape.fields[i].of
			} else if !shape.unknown && shape.unlisted == "" {
				return v, engine.ErrDebugPath
			}
			v.name = p.name
			v.path, v.asks = v.path+"."+written(p.name), v.asks+"."+written(p.name)
		}
		v.of = of
	}
	return v, nil
}

func (r *debugRun) Variable(ctx context.Context, i uint32, path string) (*dbselectv1.DebugVariable, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, out, _, err := r.variable(ctx, i, path)
	return out, err
}

func (r *debugRun) variable(ctx context.Context, i uint32, path string) (known, *dbselectv1.DebugVariable, int, error) {
	f, index, err := r.frameAt(i)
	if err != nil {
		return known{}, nil, 0, err
	}
	all, err := r.variables(ctx, f, i == 0)
	if err != nil {
		return known{}, nil, 0, err
	}
	v, err := find(all, path)
	if err != nil {
		return v, nil, 0, err
	}
	if v, err = r.walk(ctx, v, path); err != nil {
		return v, nil, 0, err
	}
	out, err := r.describe(ctx, index, []known{v})
	if err != nil {
		return v, nil, 0, err
	}
	return v, out[0], index, nil
}

func (r *debugRun) SetVariable(ctx context.Context, i uint32, path string, value *dbselectv1.Cell) (*dbselectv1.DebugVariable, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, now, index, err := r.variable(ctx, i, path)
	if err != nil {
		return nil, err
	}
	if why := now.GetUnsettable(); why != "" {
		return nil, fmt.Errorf("%w: %s", engine.ErrDebugValue, why)
	}
	literals, err := literalsOf(now.GetCategory(), value)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf(setSQL, "")
	query = strings.Replace(query, "SET_VALUE(0,", "SET_VALUE("+strconv.Itoa(index)+",", 1)
	if v.pkg.name != "" {
		query = fmt.Sprintf(setSQL, fmt.Sprintf(ofPackage, v.pkg.namespace(), engine.Literal(v.pkg.owner), engine.Literal(v.pkg.name)))
		query = strings.Replace(query, "SET_VALUE(0,", "SET_VALUE(p,", 1)
	}
	if !mayAsk(v.asks) {
		return nil, engine.ErrDebugPath
	}
	for _, literal := range literals {
		status, err := r.ask(query, v.asks+" := "+literal+";")
		if err != nil {
			return nil, err
		}
		if status == "0" {
			_, now, _, err = r.variable(ctx, i, path)
			return now, err
		}
	}
	if v.scope == dbselectv1.DebugVariableScope_DEBUG_VARIABLE_SCOPE_ROW {
		return nil, fmt.Errorf("%w: Oracle's debugger sets only a column that the trigger itself sets", engine.ErrDebugValue)
	}
	return nil, engine.ErrDebugValue
}

var numberText = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

// literalsOf are the forms of a value to try in turn, each one literal: SET_VALUE takes no expression, and the
// customer's text is never any other part of it.
func literalsOf(category dbselectv1.TypeCategory, value *dbselectv1.Cell) ([]string, error) {
	if value.GetIsNull() {
		return []string{"NULL"}, nil
	}
	text := value.GetText()
	quoted := engine.Literal(text)
	isNumber := numberText.MatchString(strings.TrimSpace(text))
	switch category {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
		// A NUMBER past its most is taken as infinity, and nothing is said.
		if n, err := strconv.ParseFloat(strings.TrimSpace(text), 64); !isNumber || err != nil || math.Abs(n) >= 1e126 {
			return nil, engine.ErrDebugValue
		}
		return []string{strings.TrimSpace(text)}, nil
	case dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL:
		b, err := plsqlType{declare: "BOOLEAN"}.param(text)
		if err != nil {
			return nil, engine.ErrDebugValue
		}
		if b == "1" {
			return []string{"TRUE"}, nil
		}
		return []string{"FALSE"}, nil
	case dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY:
		digits := strings.TrimPrefix(text, `\x`)
		if _, err := hex.DecodeString(digits); err != nil {
			return nil, engine.ErrDebugValue
		}
		return []string{engine.Literal(digits)}, nil
	case dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER:
		if isNumber {
			return []string{quoted, strings.TrimSpace(text)}, nil
		}
	}
	return []string{quoted}, nil
}
