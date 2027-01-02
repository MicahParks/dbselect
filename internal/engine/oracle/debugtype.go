package oracle

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const unlistedFields = "Its fields are not known here. Name one to read it."

// scalars are the types PL/SQL has by itself, as a value of them is set.
var scalars = map[string]dbselectv1.TypeCategory{
	"PLS_INTEGER": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "BINARY_INTEGER": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"SIMPLE_INTEGER": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "NATURAL": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"NATURALN": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "POSITIVE": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"POSITIVEN": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "SIGNTYPE": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"INT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "SMALLINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"DECIMAL": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "DEC": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"NUMERIC": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "REAL": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"DOUBLE": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "SIMPLE_FLOAT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"SIMPLE_DOUBLE": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "STRING": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"CHARACTER": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "INTERVAL": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
}

// builtIn is the shape of a type PL/SQL has by itself.
func builtIn(text string) (valueShape, bool) {
	words := sqlsplit.Words(text, sqlsplit.Oracle, 2)
	if len(words) == 0 {
		return valueShape{}, false
	}
	first := strings.ToUpper(words[0])
	s := valueShape{category: categoryOf(text)}
	if c, ok := scalars[first]; ok {
		s.category = c
		return s, true
	}
	switch first {
	case "NVARCHAR2", "NCHAR", "NATIONAL":
		s.category, s.unshown = dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "Oracle's debugger hands over no text in the national character set."
	case "CLOB", "NCLOB", "BLOB", "BFILE":
		s.lob = true
	case "XMLTYPE", "JSON", "VECTOR", "ANYDATA", "ANYTYPE", "ANYDATASET":
		s.unshown = "Oracle's debugger does not show a value of this type."
	case "SYS_REFCURSOR":
		s.unshown = cursorUnshown
	default:
		if s.category == dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER {
			return valueShape{}, false
		}
	}
	return s, true
}

const cursorUnshown = "A cursor's rows are not shown: reading them would take them from the routine."

// shape finds what a value of the type is made of, from the source of what declares it and from the catalog.
func (r *debugRun) shape(ctx context.Context, t typeRef, depth int) (valueShape, error) {
	unknown := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER, unknown: true}
	if depth > deepest {
		return unknown, nil
	}
	if t.query != "" {
		return r.row(ctx, t, t.query)
	}
	p := parsePLSQL(t.text)
	if len(p.tokens) == 0 || t.unit == nil {
		return unknown, nil
	}
	deeper := func(text string) (valueShape, error) {
		return r.shape(ctx, typeRef{text: text, unit: t.unit, scope: t.scope}, depth+1)
	}
	switch p.word(0) {
	case "RECORD":
		s := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER}
		p.at = 1
		if p.mark(1, "(") {
			for _, f := range p.arguments() {
				s.fields = append(s.fields, field{f.name, typeRef{text: f.dataType, unit: t.unit, scope: t.scope}})
			}
		}
		return s, nil
	case "TABLE", "VARRAY", "VARYING":
		of := slices.IndexFunc(p.tokens, func(k sqlsplit.Token) bool { return strings.EqualFold(k.Text, "OF") })
		if of < 0 {
			return unknown, nil
		}
		s := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY, counted: true}
		index := len(p.tokens)
		for i := of; i < len(p.tokens); i++ {
			if p.word(i) == "INDEX" && p.word(i+1) == "BY" {
				index, s.counted = i, false
				key, err := deeper(p.written(i+2, len(p.tokens)))
				if err != nil {
					return s, err
				}
				s.keyed = key.category != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
			}
		}
		s.element = &typeRef{text: p.written(of+1, p.typeEnd(of+1, index)), unit: t.unit, scope: t.scope}
		return s, nil
	case "REF":
		if p.word(1) == "CURSOR" {
			return valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER, unshown: cursorUnshown}, nil
		}
		return unknown, nil
	}

	var names []string
	i := 0
	for ; i < len(p.tokens) && p.name(i) != ""; i += 2 {
		names = append(names, p.name(i))
		if !p.mark(i+1, ".") {
			i++
			break
		}
	}
	switch {
	case len(names) == 0:
		return unknown, nil
	case p.mark(i, "%") && p.word(i+1) == "ROWTYPE":
		return r.rowType(ctx, t, names, depth)
	case p.mark(i, "%") && p.word(i+1) == "TYPE":
		return r.sameType(ctx, t, names, depth)
	}
	if found, ok, err := r.declaredType(ctx, t, names); err != nil {
		return unknown, err
	} else if ok {
		return r.shape(ctx, found, depth+1)
	}
	if len(names) == 1 {
		if s, ok := builtIn(t.text); ok {
			return s, nil
		}
	}
	return r.schemaType(ctx, t, names)
}

// declaredType is the declaration of a type by name: in the scopes around, in the package's specification, or in
// another package.
func (r *debugRun) declaredType(ctx context.Context, t typeRef, names []string) (typeRef, bool, error) {
	name := names[len(names)-1]
	if len(names) == 1 {
		for s := t.scope; s != nil; s = s.outer {
			if text, ok := s.types[name]; ok {
				return typeRef{text: text, unit: t.unit, scope: s}, true, nil
			}
		}
		spec := r.specification(t.unit)
		if spec == nil {
			return typeRef{}, false, nil
		}
		text, ok := spec.code.root.types[name]
		return typeRef{text: text, unit: spec, scope: spec.code.root}, ok, nil
	}
	spec, err := r.packageOf(ctx, t, names[:len(names)-1])
	if err != nil || spec == nil {
		return typeRef{}, false, err
	}
	text, ok := spec.code.root.types[name]
	return typeRef{text: text, unit: spec, scope: spec.code.root}, ok, nil
}

// specification is that of the package a body belongs to.
func (r *debugRun) specification(u *debugUnit) *debugUnit {
	if u == nil || u.kind != packageBodyKind {
		return nil
	}
	return r.units[entry{u.owner, u.name, packageKind}]
}

// packageOf is the specification of a package by its name, with its owner or without.
func (r *debugRun) packageOf(ctx context.Context, t typeRef, names []string) (*debugUnit, error) {
	e, err := r.object(ctx, t, names, func(e entry) (bool, error) {
		err := r.load(ctx, []entry{e})
		return r.units[entry{e.owner, e.name, packageKind}] != nil, err
	})
	if err != nil || e.name == "" {
		return nil, err
	}
	return r.units[entry{e.owner, e.name, packageKind}], nil
}

// object finds an object by name as the code of t's unit does: in its owner's schema, then behind a synonym.
func (r *debugRun) object(ctx context.Context, t typeRef, names []string, there func(entry) (bool, error)) (entry, error) {
	owner := r.info.DefaultSchema
	if t.unit != nil && t.unit.owner != "" {
		owner = t.unit.owner
	}
	if len(names) > 2 || len(names) == 0 {
		return entry{}, nil
	}
	e := entry{owner: owner, name: names[len(names)-1]}
	if len(names) == 2 {
		e.owner = names[0]
	}
	if ok, err := there(e); ok || err != nil {
		return e, err
	}
	if len(names) == 2 {
		return entry{}, nil
	}
	key := owner + "\x1f" + e.name
	behind, known := r.synonyms[key]
	if !known {
		var of string
		err := r.db.QueryRowContext(ctx, debugSynonymSQL, e.name, owner).Scan(&behind.owner, &behind.name, &of)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return entry{}, err
		}
		r.synonyms[key] = behind
	}
	if behind.name == "" {
		return entry{}, nil
	}
	ok, err := there(behind)
	if !ok {
		behind = entry{}
	}
	return behind, err
}

// relation are the columns of a table or a view, none where there is no such one.
func (r *debugRun) relation(ctx context.Context, owner, name string) ([]field, error) {
	key := owner + "\x1f" + name
	if fields, ok := r.relations[key]; ok {
		return fields, nil
	}
	var fields []field
	err := r.each(ctx, debugColumnsSQL, []any{owner, name}, func(rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		fields = append(fields, field{row[0], catalogType(row[1], row[2])})
		return err
	})
	if err == nil {
		r.relations[key] = fields
	}
	return fields, err
}

// catalogType is a type as the catalog names it, which a scope knows nothing of.
func catalogType(name, owner string) typeRef {
	text := name
	if owner != "" {
		text = quote(owner, name)
	}
	return typeRef{text: text, unit: &debugUnit{code: parsePLSQL("")}}
}

func (r *debugRun) table(ctx context.Context, t typeRef, names []string) ([]field, error) {
	var fields []field
	_, err := r.object(ctx, t, names, func(e entry) (bool, error) {
		var err error
		fields, err = r.relation(ctx, e.owner, e.name)
		return len(fields) > 0, err
	})
	return fields, err
}

// cursorOf is the query of a cursor by name.
func (r *debugRun) cursorOf(ctx context.Context, t typeRef, names []string) (typeRef, error) {
	name := names[len(names)-1]
	if len(names) == 1 {
		for s := t.scope; s != nil; s = s.outer {
			if query, ok := s.cursors[name]; ok {
				return typeRef{query: query, unit: t.unit, scope: s}, nil
			}
		}
		if spec := r.specification(t.unit); spec != nil {
			return typeRef{query: spec.code.root.cursors[name], unit: spec, scope: spec.code.root}, nil
		}
		return typeRef{}, nil
	}
	spec, err := r.packageOf(ctx, t, names[:len(names)-1])
	if err != nil || spec == nil {
		return typeRef{}, err
	}
	return typeRef{query: spec.code.root.cursors[name], unit: spec, scope: spec.code.root}, nil
}

func (r *debugRun) rowType(ctx context.Context, t typeRef, names []string, depth int) (valueShape, error) {
	row := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER}
	cursor, err := r.cursorOf(ctx, t, names)
	if err != nil {
		return row, err
	}
	if cursor.query != "" {
		return r.row(ctx, cursor, cursor.query)
	}
	if row.fields, err = r.table(ctx, t, names); err == nil && len(row.fields) == 0 {
		row.unlisted = unlistedFields
	}
	return row, err
}

// sameType is the type of a variable, of a field of one, of a column, or of a package's variable.
func (r *debugRun) sameType(ctx context.Context, t typeRef, names []string, depth int) (valueShape, error) {
	in := func(s *scope, unit *debugUnit) (typeRef, bool) {
		for ; s != nil; s = s.outer {
			for _, v := range s.variables {
				if v.name == names[0] {
					return typeRef{text: v.dataType, unit: unit, scope: s, query: v.query}, true
				}
			}
		}
		return typeRef{}, false
	}
	field := func(fields []field) (valueShape, bool, error) {
		for _, f := range fields {
			if f.name == names[len(names)-1] {
				s, err := r.shape(ctx, f.of, depth+1)
				return s, true, err
			}
		}
		return valueShape{}, false, nil
	}
	found, ok := in(t.scope, t.unit)
	if spec := r.specification(t.unit); !ok && spec != nil {
		found, ok = in(spec.code.root, spec)
	}
	if ok {
		s, err := r.shape(ctx, found, depth+1)
		if err != nil || len(names) == 1 {
			return s, err
		}
		if s, ok, err := field(s.fields); ok || err != nil {
			return s, err
		}
	}
	unknown := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER, unknown: true}
	if len(names) < 2 {
		return unknown, nil
	}
	columns, err := r.table(ctx, t, names[:len(names)-1])
	if err != nil {
		return unknown, err
	}
	if s, ok, err := field(columns); ok || err != nil {
		return s, err
	}
	spec, err := r.packageOf(ctx, t, names[:len(names)-1])
	if err != nil || spec == nil {
		return unknown, err
	}
	for _, v := range spec.code.root.variables {
		if v.name == names[len(names)-1] {
			return r.shape(ctx, typeRef{text: v.dataType, unit: spec, scope: spec.code.root}, depth+1)
		}
	}
	return unknown, nil
}

// schemaType is an object type's or a collection type's of a schema.
func (r *debugRun) schemaType(ctx context.Context, t typeRef, names []string) (valueShape, error) {
	out := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER, unknown: true}
	_, err := r.object(ctx, t, names, func(e entry) (bool, error) {
		key := e.owner + "\x1f" + e.name
		if s, ok := r.types[key]; ok {
			out = s
			return !s.unknown, nil
		}
		var code string
		var owner, element sql.NullString
		err := r.db.QueryRowContext(ctx, debugTypeSQL, e.owner, e.name).Scan(&code, &owner, &element)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		s := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER}
		switch {
		case e.owner == "SYS" && code != "COLLECTION":
			s.unshown = "Oracle's debugger does not show a value of this type."
		case code == "COLLECTION":
			of := catalogType(element.String, owner.String)
			s.category, s.element, s.counted = dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY, &of, true
		default:
			err = r.each(ctx, debugAttributesSQL, []any{e.owner, e.name}, func(rows *sql.Rows) error {
				row, err := scanNames(rows, 3)
				s.fields = append(s.fields, field{row[0], catalogType(row[1], row[2])})
				return err
			})
		}
		if err == nil {
			r.types[key], out = s, s
		}
		return true, err
	})
	return out, err
}

var queryStart = regexp.MustCompile(`(?i)^\s*(SELECT|WITH)\b`)

// row is a row of a query of the code's. Parsing a query names its columns and runs nothing of it, and only what
// begins as a query is parsed.
func (r *debugRun) row(ctx context.Context, t typeRef, query string) (valueShape, error) {
	s := valueShape{category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER, unlisted: unlistedFields}
	if !queryStart.MatchString(query) {
		return s, nil
	}
	owner := r.info.DefaultSchema
	if t.unit != nil && t.unit.owner != "" {
		owner = t.unit.owner
	}
	key := "query\x1f" + owner + "\x1f" + query
	if known, ok := r.types[key]; ok {
		return known, nil
	}
	for _, text := range []string{query, r.bound(t, query)} {
		out, err := r.describeQuery(ctx, text, owner)
		if err != nil {
			return s, err
		}
		if len(out) > 0 {
			s.fields, s.unlisted = out, ""
			break
		}
	}
	r.types[key] = s
	return s, nil
}

// bound is the query with each variable of the code in it a parameter, as PL/SQL makes them: a column of the same name
// would win, and was tried first.
func (r *debugRun) bound(t typeRef, query string) string {
	names := map[string]bool{}
	for s := t.scope; s != nil; s = s.outer {
		for _, v := range s.variables {
			names[v.name] = true
		}
	}
	if spec := r.specification(t.unit); spec != nil {
		for _, v := range spec.code.root.variables {
			names[v.name] = true
		}
	}
	p := parsePLSQL(query)
	var out strings.Builder
	at, n := 0, 0
	for i := 0; i < len(p.tokens); i++ {
		name := p.name(i)
		if name == "" || !names[name] || p.mark(i-1, ".") || p.mark(i+1, "(") {
			continue
		}
		last := i
		for p.mark(last+1, ".") && p.name(last+2) != "" {
			last += 2
		}
		n++
		out.WriteString(string(p.text[at:p.tokens[i].Offset]) + ":b" + strconv.Itoa(n))
		at, i = p.tokens[last].End, last
	}
	out.WriteString(string(p.text[at:]))
	return out.String()
}

// columnTypes are DBMS_SQL's numbers of types.
var columnTypes = map[string]string{
	"1": "VARCHAR2", "96": "CHAR", "2": "NUMBER", "12": "DATE", "23": "RAW", "100": "BINARY_FLOAT", "101": "BINARY_DOUBLE",
	"112": "CLOB", "113": "BLOB", "180": "TIMESTAMP", "181": "TIMESTAMP WITH TIME ZONE", "231": "TIMESTAMP WITH LOCAL TIME ZONE",
	"182": "INTERVAL YEAR TO MONTH", "183": "INTERVAL DAY TO SECOND", "11": "ROWID", "208": "UROWID", "8": "LONG", "119": "JSON", "252": "BOOLEAN",
}

func (r *debugRun) describeQuery(ctx context.Context, query, owner string) ([]field, error) {
	var text sql.NullString
	rows, err := r.db.QueryContext(ctx, unplanted(describeSQL), query, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for {
		columns, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		if len(columns) > 0 {
			break
		}
		if !rows.NextResultSet() {
			return nil, rows.Err()
		}
	}
	for rows.Next() {
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
	}
	var out []field
	for _, row := range strings.Split(strings.TrimSuffix(text.String, rowEnd), rowEnd) {
		f := strings.Split(row, fieldEnd)
		if len(f) != 3 {
			continue
		}
		of := columnTypes[f[1]]
		if f[2] == "2" && of != "" {
			of = "N" + of
		}
		out = append(out, field{f[0], catalogType(of, "")})
	}
	return out, rows.Err()
}
