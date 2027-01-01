package dbml

import (
	"fmt"
	"slices"
	"strings"
)

// public is the schema DBML gives what names none.
const public = "public"

// resolve puts each partial in the tables that take it, and finds the enum of each type and the tables of each
// reference.
func (p *parser) resolve() {
	p.openSchema()
	for _, b := range p.tables {
		if p.stopped() {
			return
		}
		p.inject(b)
	}
	tables := p.byName()
	p.types()
	columns := map[*Table]map[string]bool{}
	find := func(e endpoint) *Table {
		t := tables[key(p.schemaOf(e.schema), e.table)]
		if t == nil && e.schema == "" {
			t = tables[aliasKey(e.table)]
		}
		if t == nil {
			p.fail(e.at, "the file has no table %s", e.table)
			return nil
		}
		if columns[t] == nil {
			columns[t] = map[string]bool{}
			for _, c := range t.Columns {
				columns[t][c.Name] = true
			}
		}
		for _, name := range e.columns {
			if !columns[t][name] {
				p.fail(e.at, "%s has no column %s", t.Name, name)
			}
		}
		return t
	}
	for _, r := range p.refs {
		left, right := find(r.left), find(r.right)
		if p.stopped() {
			return
		}
		p.relate(r, left, right, false)
	}
	for _, t := range p.file.Tables {
		for _, c := range t.Columns {
			for _, r := range c.refs {
				to := find(r.to)
				if p.stopped() {
					return
				}
				own := endpoint{at: r.at, table: t.Name, columns: []string{c.Name}}
				p.relate(reference{ref: &Ref{Line: r.at.line}, operator: r.operator, left: own, right: r.to}, t, to, true)
			}
		}
	}
}

// relate adds a reference, the foreign key on its many side. Of one to one, it is on the second table, but on the
// column that holds one written inline.
func (p *parser) relate(r reference, left, right *Table, inline bool) {
	if len(r.left.columns) != len(r.right.columns) {
		p.fail(r.left.at, "a reference has as many columns on each side")
		return
	}
	ref := r.ref
	ref.Many = r.operator == "<>"
	if r.operator == ">" || ref.Many || r.operator == "-" && inline {
		ref.Table, ref.Columns, ref.To, ref.ToColumns = left, r.left.columns, right, r.right.columns
	} else {
		ref.Table, ref.Columns, ref.To, ref.ToColumns = right, r.right.columns, left, r.left.columns
	}
	p.file.Refs = append(p.file.Refs, ref)
}

func key(schema, name string) string { return schema + "\x00" + name }

func aliasKey(name string) string { return "\x00\x00" + name }

// openSchema gives a table that names no schema the name public where another is in it by name: it is the same.
func (p *parser) openSchema() {
	p.public = slices.ContainsFunc(p.file.Tables, func(t *Table) bool { return t.Schema == public })
	for _, t := range p.file.Tables {
		t.Schema = p.schemaOf(t.Schema)
	}
}

// schemaOf is the schema a name of the file means.
func (p *parser) schemaOf(schema string) string {
	switch {
	case schema == "" && p.public:
		return public
	case schema == public && !p.public:
		return ""
	}
	return schema
}

func (p *parser) byName() map[string]*Table {
	out := make(map[string]*Table, len(p.tables))
	add := func(k string, b *body) {
		if first := out[k]; first != nil && first != b.Table {
			p.fail(token{line: b.Line, column: 1}, "the table %s is already on line %d", b.Name, first.Line)
		}
		out[k] = b.Table
	}
	for _, b := range p.tables {
		add(key(b.Schema, b.Name), b)
		if b.alias != "" {
			add(aliasKey(b.alias), b)
		}
	}
	return out
}

// inject is a table's columns, indexes, and checks with its partials': its own before a partial's, and a later
// partial's before an earlier one's.
func (p *parser) inject(b *body) {
	best := map[string]int{}
	var from []*body
	inherited := ""
	for i, part := range b.parts {
		if part.column != nil {
			continue
		}
		partial := p.partials[part.partial.text]
		if partial == nil {
			p.fail(part.partial, "the file has no partial %s", part.partial.shown())
			return
		}
		from = append(from, partial)
		for _, inner := range partial.parts {
			if inner.column == nil {
				p.fail(inner.partial, "a partial holds no other partial")
				return
			}
			if !p.spend(part.partial, sizeOf(inner.column)) {
				return
			}
			best[inner.column.Name] = i
		}
		if partial.Note != "" {
			inherited = partial.Note
		}
	}
	if b.Note == "" {
		b.Note = inherited
	}
	const own = 1 << 30
	for _, part := range b.parts {
		if c := part.column; c != nil {
			if best[c.Name] == own {
				p.fail(token{line: c.Line, column: 1}, "%s has the column %s twice", b.Name, c.Name)
				return
			}
			best[c.Name] = own
		}
	}
	for i, part := range b.parts {
		if part.column != nil {
			b.Columns = append(b.Columns, part.column)
			continue
		}
		for _, inner := range p.partials[part.partial.text].parts {
			if best[inner.column.Name] == i {
				b.Columns = append(b.Columns, inner.column)
			}
		}
	}
	at := token{line: b.Line, column: 1}
	held := map[string]bool{}
	if len(from) > 0 {
		for _, index := range b.Indexes {
			held[index.key()] = true
		}
	}
	for _, partial := range from {
		for _, index := range partial.Indexes {
			k := index.key()
			if !p.spend(at, 64+len(k)) {
				return
			}
			if !held[k] {
				held[k] = true
				b.Indexes = append(b.Indexes, index)
			}
		}
		for _, c := range partial.Checks {
			if !p.spend(at, 64+len(c.Expression)) {
				return
			}
			b.Checks = append(b.Checks, c)
		}
	}
	if len(b.Columns)+len(b.Indexes)+len(b.Checks) > maxParts {
		p.fail(at, "%s and its partials hold more than dbSelect reads", b.Name)
		return
	}
	if len(b.Columns) == 0 {
		p.fail(token{line: b.Line, column: 1}, "the table %s has no column", b.Name)
		return
	}
	names := make(map[string]bool, len(b.Columns))
	for _, c := range b.Columns {
		names[c.Name] = true
	}
	for _, index := range b.Indexes {
		for _, part := range index.Parts {
			if !part.Expression && !names[part.Text] {
				p.fail(token{line: index.Line, column: 1}, "%s has no column %s to index", b.Name, part.Text)
				return
			}
		}
	}
}

// spend counts what a partial puts in a table, and reports whether the file may hold it.
func (p *parser) spend(at token, size int) bool {
	if p.injected += size; p.injected > maxInjected {
		p.fail(at, "the file's partials hold more than dbSelect reads")
	}
	return p.err == nil
}

func sizeOf(c *Column) int {
	size := 64 + len(c.Name) + len(c.Type.Text) + len(c.Type.Array) + len(c.Note) + 64*len(c.refs)
	if c.Default != nil {
		size += len(c.Default.Text)
	}
	for _, check := range c.Checks {
		size += 64 + len(check.Expression)
	}
	return size
}

// key is the same for two indexes that differ in no more than their name.
func (i *Index) key() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%t %t %q", i.PrimaryKey, i.Unique, i.Method)
	for _, part := range i.Parts {
		fmt.Fprintf(&b, " %t %t %d:%s", part.Expression, part.Descending, len(part.Text), part.Text)
	}
	return b.String()
}

// types finds the enum a column's type names: by its alias, or its schema and name.
func (p *parser) types() {
	enums := map[string]*Enum{}
	for _, e := range p.file.Enums {
		e.Schema = p.schemaOf(e.Schema)
		k := key(e.Schema, e.Name)
		if first := enums[k]; first != nil {
			p.fail(token{line: e.Line, column: 1}, "the enum %s is already on line %d", e.Name, first.Line)
			return
		}
		enums[k] = e
	}
	for _, a := range p.enums {
		enums[aliasKey(a.name)] = a.enum
	}
	if len(enums) == 0 {
		return
	}
	for _, t := range p.file.Tables {
		for _, c := range t.Columns {
			schema, name, found := strings.Cut(c.Type.Text, ".")
			if !found {
				schema, name = "", c.Type.Text
			}
			c.Type.Enum = enums[key(p.schemaOf(schema), name)]
			if c.Type.Enum == nil && !found {
				c.Type.Enum = enums[aliasKey(name)]
			}
		}
	}
}
