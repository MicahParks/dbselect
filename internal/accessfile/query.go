package accessfile

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Query is one saved in the file, as the text Access would show.
type Query struct {
	Name string
	// Kind is what it does, as Access calls it.
	Kind string
	// SQL is in Access's own dialect, and empty where Err says why it is not known.
	SQL string
	Err error
}

// The parts of a query, by the Attribute of a row of the table they are in.
const (
	partType = iota + 1
	partParameter
	partFlag
	partRemote
	partTable
	partColumn
	partJoin
	partWhere
	partGroup
	partHaving
	partOrder
)

// The kinds of query, by the flags of the object.
const (
	kindSelect      = 0
	kindCrosstab    = 16
	kindDelete      = 32
	kindUpdate      = 48
	kindAppend      = 64
	kindMakeTable   = 80
	kindDefinition  = 96
	kindPassThrough = 112
	kindUnion       = 128

	kindMask = 0xf0
)

var kindNames = map[int64]string{
	kindSelect: "Select", kindCrosstab: "Crosstab", kindDelete: "Delete", kindUpdate: "Update", kindAppend: "Append",
	kindMakeTable: "Make Table", kindDefinition: "Data Definition", kindPassThrough: "Pass-Through", kindUnion: "Union",
}

// kindByType is what a query's own row says where the object does not.
var kindByType = map[int64]int64{
	1: kindSelect, 2: kindMakeTable, 3: kindAppend, 4: kindUpdate, 5: kindDelete, 6: kindCrosstab, 7: kindDefinition, 8: kindPassThrough, 9: kindUnion,
}

const (
	selectStar        = 0x01
	selectDistinct    = 0x02
	selectOwner       = 0x04
	selectDistinctRow = 0x08
	selectTop         = 0x10
	selectPercent     = 0x20

	unionDistinct  = 0x02
	appendValue    = 0x8000
	crosstabPivot  = 0x01
	crosstabNormal = 0x02
)

var parameterTypes = map[int64]string{
	0: "Value", int64(Boolean): "Bit", int64(ShortText): "Text", int64(Byte): "Byte", int64(Integer): "Short", int64(Long): "Long",
	int64(Currency): "Currency", int64(Single): "IEEESingle", int64(Double): "IEEEDouble", int64(DateTime): "DateTime",
	int64(Binary): "Binary", int64(OLE): "LongBinary", int64(GUID): "Guid",
}

// maxQueryBytes is what the text of all queries may take.
const maxQueryBytes = 64 << 20

// queryRow is a part of a query. A text that is not there is nil.
type queryRow struct {
	part, flag, extra        int64
	expression, name1, name2 *string
}

func (r *queryRow) text() string {
	if r.expression == nil {
		return ""
	}
	return *r.expression
}

func (f *File) queries(ctx context.Context, o *object, listed []*object) error {
	t, err := f.table(o.name, o.page(), nil)
	if err != nil {
		return err
	}
	parts := map[int64][]queryRow{}
	for _, q := range listed {
		parts[q.id] = nil
	}
	total := 0
	var bad error
	err = f.rowsOf(ctx, t, func(get func(string) Value) error {
		id := get("objectid").Whole
		if _, ok := parts[id]; !ok {
			return nil
		}
		text := func(name string) *string {
			v := get(name)
			if v.Kind == Bad {
				bad = v.Err
			}
			if v.Kind != Text {
				return nil
			}
			total += len(v.Bytes)
			s := string(v.Bytes)
			return &s
		}
		r := queryRow{part: get("attribute").Whole, flag: get("flag").Whole, extra: get("lvextra").Whole, expression: text("expression"), name1: text("name1"), name2: text("name2")}
		if bad != nil {
			return bad
		}
		if total > maxQueryBytes {
			return damaged("the text of its queries is larger than any Access writes")
		}
		parts[id] = append(parts[id], r)
		return nil
	})
	if err != nil {
		return err
	}
	for _, o := range listed {
		if strings.HasPrefix(o.name, "~") {
			f.Objects.Hidden++
			continue
		}
		b := &builder{rows: parts[o.id], kind: o.flags & kindMask}
		if b.kind == kindSelect {
			if kind, ok := kindByType[b.one(partType).flag]; ok {
				b.kind = kind
			}
		}
		q := Query{Name: o.name, Kind: kindNames[b.kind]}
		if q.SQL = Redact(b.sql()); b.err != nil {
			q.SQL, q.Err = "", b.err
		}
		f.Queries = append(f.Queries, q)
	}
	slices.SortStableFunc(f.Queries, func(a, b Query) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return nil
}

// builder writes a query's text from its parts.
type builder struct {
	rows []queryRow
	kind int64
	out  strings.Builder
	err  error
}

func (b *builder) fail(format string, args ...any) {
	if b.err == nil {
		b.err = fmt.Errorf(format, args...)
	}
}

func (b *builder) all(part int64, keep func(*queryRow) bool) []*queryRow {
	var out []*queryRow
	for i := range b.rows {
		if r := &b.rows[i]; r.part == part && (keep == nil || keep(r)) {
			out = append(out, r)
		}
	}
	return out
}

func (b *builder) one(part int64) *queryRow { return b.only(b.all(part, nil)) }

func (b *builder) only(rows []*queryRow) *queryRow {
	switch len(rows) {
	case 0:
		return &queryRow{}
	case 1:
	default:
		b.fail("it has a part twice")
	}
	return rows[0]
}

func (b *builder) flag(bit int64) bool { return b.one(partFlag).flag&bit != 0 }

func (b *builder) sql() string {
	switch b.kind {
	case kindPassThrough, kindDefinition:
		return b.one(partType).text()
	}
	if _, ok := kindNames[b.kind]; !ok {
		b.fail("it is of a kind that is not known (%d)", b.kind)
		return ""
	}
	if params := b.all(partParameter, nil); len(params) > 0 {
		b.list("PARAMETERS ", params, func(r *queryRow) string {
			kind, ok := parameterTypes[r.flag]
			if !ok {
				b.fail("it has a parameter of a type that is not known (%d)", r.flag)
			}
			text := deref(r.name1) + " " + kind
			if r.flag == int64(ShortText) && r.extra > 0 {
				text += fmt.Sprintf("(%d)", r.extra)
			}
			return text
		})
		b.out.WriteString(";\n")
	}
	switch b.kind {
	case kindSelect, kindMakeTable:
		b.selects(true)
	case kindDelete:
		b.out.WriteString("DELETE ")
		b.selects(false)
	case kindCrosstab:
		if r := b.only(b.all(partColumn, func(r *queryRow) bool { return r.flag&(crosstabPivot|crosstabNormal) == 0 })); r.expression != nil {
			b.out.WriteString("TRANSFORM " + *r.expression + alias(r.name1) + "\n")
		}
		b.selects(true)
		b.out.WriteString("\nPIVOT " + b.only(b.all(partColumn, func(r *queryRow) bool { return r.flag&crosstabPivot != 0 })).text())
	case kindUpdate:
		b.out.WriteString("UPDATE " + strings.Join(b.tables(), ", "))
		from := b.one(partRemote)
		b.remote(from.name1, from.expression)
		b.list("\nSET ", b.all(partColumn, nil), func(r *queryRow) string { return quotedPath(deref(r.name2)) + " = " + r.text() })
		if where := b.one(partWhere); where.expression != nil {
			b.out.WriteString("\nWHERE " + *where.expression)
		}
	case kindAppend:
		to := b.one(partType)
		b.out.WriteString("INSERT INTO " + quotedPath(deref(to.name1)))
		if columns := b.all(partColumn, func(r *queryRow) bool { return r.name2 != nil }); len(columns) > 0 {
			b.list(" (", columns, func(r *queryRow) string { return quotedPath(*r.name2) })
			b.out.WriteString(")")
		}
		b.remote(to.name2, to.expression)
		b.out.WriteString("\n")
		if values := b.all(partColumn, func(r *queryRow) bool { return r.flag&appendValue != 0 }); len(values) > 0 {
			b.list("VALUES (", values, (*queryRow).text)
			b.out.WriteString(")")
		} else {
			b.selects(true)
		}
	case kindUnion:
		b.out.WriteString(b.half("X7YZ_____1") + "\nUNION ")
		if !b.flag(unionDistinct) {
			b.out.WriteString("ALL ")
		}
		b.out.WriteString(b.half("X7YZ_____2"))
		b.ordered()
	}
	if b.flag(selectOwner) {
		b.out.WriteString("\nWITH OWNERACCESS OPTION")
	}
	b.out.WriteString(";")
	return b.out.String()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (b *builder) list(before string, rows []*queryRow, format func(*queryRow) string) {
	for i, r := range rows {
		if i > 0 {
			before = ", "
		}
		b.out.WriteString(before + format(r))
	}
}

var newLines = regexp.MustCompile(`[\r\n]+`)

func (b *builder) half(name string) string {
	for _, r := range b.all(partTable, nil) {
		if r.name2 != nil && *r.name2 == name {
			return newLines.ReplaceAllString(strings.TrimSpace(r.text()), "\n")
		}
	}
	b.fail("a half of it is not there")
	return ""
}

func (b *builder) selects(whole bool) {
	if whole {
		b.out.WriteString("SELECT ")
		switch {
		case b.flag(selectDistinct):
			b.out.WriteString("DISTINCT ")
		case b.flag(selectDistinctRow):
			b.out.WriteString("DISTINCTROW ")
		case b.flag(selectTop):
			b.out.WriteString("TOP " + deref(b.one(partFlag).name1) + " ")
			if b.flag(selectPercent) {
				b.out.WriteString("PERCENT ")
			}
		}
	}
	columns := b.all(partColumn, func(r *queryRow) bool {
		switch b.kind {
		case kindCrosstab:
			return r.flag&crosstabNormal != 0
		case kindAppend:
			return r.flag&appendValue == 0
		}
		return true
	})
	b.list("", columns, func(r *queryRow) string { return r.text() + alias(r.name1) })
	if b.flag(selectStar) {
		if len(columns) > 0 {
			b.out.WriteString(", ")
		}
		b.out.WriteString("*")
	}
	if b.kind == kindMakeTable {
		to := b.one(partType)
		b.out.WriteString(" INTO " + quotedPath(deref(to.name1)))
		b.remote(to.name2, to.expression)
	}
	if tables := b.tables(); len(tables) > 0 {
		b.out.WriteString("\nFROM " + strings.Join(tables, ", "))
		from := b.one(partRemote)
		b.remote(from.name1, from.expression)
	}
	if where := b.one(partWhere); where.expression != nil {
		b.out.WriteString("\nWHERE " + *where.expression)
	}
	b.list("\nGROUP BY ", b.all(partGroup, func(r *queryRow) bool { return b.kind != kindCrosstab || r.flag&crosstabNormal != 0 }), (*queryRow).text)
	if having := b.one(partHaving); having.expression != nil {
		b.out.WriteString("\nHAVING " + *having.expression)
	}
	b.ordered()
}

func (b *builder) ordered() {
	b.list("\nORDER BY ", b.all(partOrder, nil), func(r *queryRow) string {
		if strings.EqualFold(deref(r.name1), "D") {
			return r.text() + " DESC"
		}
		return r.text()
	})
}

func (b *builder) remote(path, kind *string) {
	if path == nil && kind == nil {
		return
	}
	b.out.WriteString(" IN '" + deref(path) + "'")
	if kind != nil {
		b.out.WriteString(" [" + *kind + "]")
	}
}

// joined is a table of a query, or two of them joined.
type joined struct {
	name, text string
	from, to   *joined
	kind       int64
	on         []string
}

func (j *joined) has(table string) bool {
	if j.from != nil {
		return j.from.has(table) || j.to.has(table)
	}
	return strings.EqualFold(j.name, table)
}

var joins = map[int64]string{1: " INNER JOIN ", 2: " LEFT JOIN ", 3: " RIGHT JOIN "}

func (j *joined) write(out *strings.Builder, top bool) {
	if j.from == nil {
		out.WriteString(j.text)
		return
	}
	if !top {
		out.WriteString("(")
	}
	j.from.write(out, false)
	out.WriteString(joins[j.kind])
	j.to.write(out, false)
	on := strings.Join(j.on, ") AND (")
	if len(j.on) > 1 {
		on = "(" + on + ")"
	}
	out.WriteString(" ON " + on)
	if !top {
		out.WriteString(")")
	}
}

// maxJoins is how many joins a query has at most, more than Access allows.
const maxJoins = 256

func (b *builder) tables() []string {
	var parts []*joined
	for _, r := range b.all(partTable, nil) {
		text := ""
		if r.expression != nil {
			text = quoted(*r.expression) + "."
		}
		if r.name1 != nil {
			text += quotedPath(*r.name1)
		}
		name := r.name2
		if name == nil {
			name = r.name1
		}
		parts = append(parts, &joined{name: deref(name), text: text + alias(r.name2)})
	}
	rows := b.all(partJoin, nil)
	if len(rows) > maxJoins {
		b.fail("it has %d joins", len(rows))
		return nil
	}
	for _, r := range rows {
		find := func(name string) *joined {
			for _, p := range parts {
				if p.has(name) {
					return p
				}
			}
			return &joined{name: name, text: quotedPath(name)}
		}
		from, to := find(deref(r.name1)), find(deref(r.name2))
		if from == to {
			if from.from == nil || from.kind != r.flag {
				b.fail("it joins %s and %s in two ways", deref(r.name1), deref(r.name2))
				return nil
			}
			from.on = append([]string{r.text()}, from.on...)
			continue
		}
		if joins[r.flag] == "" {
			b.fail("it has a join of a kind that is not known (%d)", r.flag)
			return nil
		}
		parts = slices.DeleteFunc(parts, func(p *joined) bool { return p == from || p == to })
		parts = append(parts, &joined{from: from, to: to, kind: r.flag, on: []string{r.text()}})
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		var s strings.Builder
		p.write(&s, true)
		out[i] = s.String()
	}
	return out
}

var notWord = regexp.MustCompile(`\W`)

func quoted(s string) string {
	if len(s) >= 2 && s[0] == '[' && s[len(s)-1] == ']' {
		return s
	}
	return "[" + s + "]"
}

func quotedPart(s string) string {
	if notWord.MatchString(s) {
		return quoted(s)
	}
	return s
}

func quotedPath(s string) string {
	parts := strings.Split(strings.TrimRight(s, "."), ".")
	for i, p := range parts {
		parts[i] = quotedPart(p)
	}
	return strings.Join(parts, ".")
}

func alias(name *string) string {
	if name == nil {
		return ""
	}
	return " AS " + quotedPart(*name)
}
