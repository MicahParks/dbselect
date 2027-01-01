package bakfile

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type addedKey struct {
	rowset int64
	column int32
}

type tableIndex struct {
	id, status int32
	name       string
	kind       byte
	columns    []indexColumn
}

type indexColumn struct {
	column   int32
	order    int
	down     bool
	included bool
}

type foreignKey struct {
	target  int32
	columns [][3]int32
}

// extras are what the catalog says beside where the rows are.
type extras struct {
	indexes map[[2]int32]*tableIndex
	byTable map[int32][]*tableIndex
	// texts are what is written in T-SQL: a module's by its number and 0, a default's and a check's alike, and a computed
	// column's by its table's and its own.
	texts, computed, filters map[[2]int32]string
	encrypted                map[[2]int32]bool
	added                    map[addedKey][]byte
	foreign                  map[int32]*foreignKey
	defaults                 map[[2]int32]int32
	identity                 map[[2]int32][]byte
	aliases                  map[int32]string
	synonyms                 map[int32]string
	children                 map[int32][]*object
}

func (c *catalog) readExtras() (*extras, error) {
	x := &extras{
		indexes: map[[2]int32]*tableIndex{}, byTable: map[int32][]*tableIndex{}, texts: map[[2]int32]string{}, computed: map[[2]int32]string{},
		filters: map[[2]int32]string{}, encrypted: map[[2]int32]bool{}, added: map[addedKey][]byte{}, foreign: map[int32]*foreignKey{},
		defaults: map[[2]int32]int32{}, identity: map[[2]int32][]byte{}, aliases: map[int32]string{}, synonyms: map[int32]string{},
		children: map[int32][]*object{},
	}
	for _, id := range c.order {
		if o := c.objects[id]; o.parent != 0 {
			x.children[o.parent] = append(x.children[o.parent], o)
		}
	}
	pair := func(r *systemRow, a, b string) [2]int32 { return [2]int32{int32(r.number(a)), int32(r.number(b))} }
	own := func(id int32) bool { o := c.objects[id]; return o != nil && o.status&1 == 0 }
	err := c.table("sysidxstats", func(r *systemRow) error {
		at := pair(r, "id", "indid")
		index := &tableIndex{id: at[1], status: int32(r.number("status")), kind: byte(r.number("type"))}
		if index.status&1 == 0 || index.status&0x04000100 != 0 || !own(at[0]) {
			return nil
		}
		index.name = r.text("name")
		x.indexes[at] = index
		x.byTable[at[0]] = append(x.byTable[at[0]], index)
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = c.table("sysiscols", func(r *systemRow) error {
		status := r.number("status")
		index := x.indexes[pair(r, "idmajor", "idminor")]
		if index == nil || status&2 == 0 {
			return nil
		}
		index.columns = append(index.columns, indexColumn{int32(r.number("intprop")), int(r.number("tinyprop1")), status&4 != 0, status&0x10 != 0})
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, index := range x.indexes {
		slices.SortStableFunc(index.columns, func(a, b indexColumn) int { return cmp.Compare(a.order, b.order) })
	}
	err = c.table("sysobjvalues", func(r *systemRow) error {
		at := pair(r, "objid", "subobjid")
		class := r.number("valclass")
		if !own(at[0]) {
			return nil
		}
		into := map[int64]map[[2]int32]string{1: x.texts, 2: x.computed, 7: x.filters}[class]
		switch {
		case class == 115 && r.number("valnum") == 0:
			x.encrypted[at] = true
		case class == 4 && r.number("valnum") == 0:
			if of, v, err := variant(r.bytes("value")); err == nil && of.kind == typeNvarchar {
				x.synonyms[at[0]] = wide(v)
			}
		case into != nil && r.number("valnum") <= 1:
			text, err := moduleText(r.bytes("value"), r.bytes("imageval"))
			if err != nil {
				return err
			}
			into[at] = text
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = c.table("sysseobjvalues", func(r *systemRow) error {
		if r.number("valclass") == 1 && r.number("valnum") == 0 {
			if v := r.bytes("value"); v != nil {
				x.added[addedKey{r.number("id"), int32(r.number("subid"))}] = slices.Clone(v)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = c.table("syssingleobjrefs", func(r *systemRow) error {
		class := r.number("class")
		if class != 28 && class != 29 {
			return nil
		}
		at, to := pair(r, "depid", "depsubid"), pair(r, "indepid", "indepsubid")
		f := x.foreign[at[0]]
		if f == nil {
			f = &foreignKey{}
			x.foreign[at[0]] = f
		}
		i := slices.IndexFunc(f.columns, func(c [3]int32) bool { return c[0] == at[1] })
		if i < 0 {
			i = len(f.columns)
			f.columns = append(f.columns, [3]int32{at[1]})
		}
		if class == 29 {
			f.target = to[0]
		}
		f.columns[i][class-27] = to[1]
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, f := range x.foreign {
		slices.SortFunc(f.columns, func(a, b [3]int32) int { return cmp.Compare(a[0], b[0]) })
	}
	err = c.table("syscolpars", func(r *systemRow) error {
		at := pair(r, "id", "colid")
		if r.number("number") != 0 || !own(at[0]) {
			return nil
		}
		if d := int32(r.number("dflt")); d != 0 {
			x.defaults[at] = d
		}
		if r.number("status")&columnIdentity != 0 {
			x.identity[at] = slices.Clone(r.bytes("idtval"))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return x, c.table("sysscalartypes", func(r *systemRow) error {
		if id := int32(r.number("id")); id > 256 {
			x.aliases[id] = r.text("name")
		}
		return nil
	})
}

// moduleText is code as it is stored: in one byte a letter where it can be, and else in two.
func moduleText(flags, b []byte) (string, error) {
	if len(flags) > 0 {
		c, v, err := variant(flags)
		if err != nil {
			return "", err
		}
		if c.kind == typeInt && len(v) == 4 && u32(v, 0)&2 != 0 {
			out := make([]rune, len(b))
			for i, letter := range b {
				out[i] = rune(letter)
			}
			return string(out), nil
		}
	}
	return string(appendWide(nil, b)), nil
}

func (x *extras) module(c *catalog, o *object, schema string) *Module {
	m := &Module{Schema: schema, Name: o.name, Text: x.texts[[2]int32{o.id, 0}]}
	switch o.kind {
	case "V":
		m.Kind = View
	case "P":
		m.Kind = Procedure
		// A procedure is one of a group by its number, which is 1.
		m.Text = cmp.Or(m.Text, x.texts[[2]int32{o.id, 1}])
	case "TR":
		m.Kind = Trigger
		if on := c.objects[o.parent]; on != nil {
			m.On = on.name
		}
	default:
		m.Kind = Function
	}
	switch {
	case o.status&0x10000 != 0:
		m.Text, m.Unread = "", "it was made WITH ENCRYPTION"
	case m.Text == "":
		m.Unread = "its text is not in the backup"
	}
	return m
}

func bracketed(name string) string { return "[" + strings.ReplaceAll(name, "]", "]]") + "]" }

func (x *extras) columnList(c *catalog, table int32, columns []indexColumn, included bool) string {
	var out []string
	for _, column := range columns {
		if column.included != included {
			continue
		}
		name := bracketed(c.columnName(table, column.column))
		if column.down {
			name += " DESC"
		}
		out = append(out, name)
	}
	return strings.Join(out, ", ")
}

func (c *catalog) columnName(table, id int32) string {
	for _, d := range c.columns[table] {
		if d.id == id {
			return d.name
		}
	}
	return ""
}

// identityOf is what an identity column begins at and steps by. The column's last value, its step, and its first are
// held in the column's own type.
func identityOf(d *declared, b []byte) string {
	size := map[byte]int{typeTinyint: 1, typeSmallint: 2, typeInt: 4, typeBigint: 8}[d.kind]
	if size == 0 || len(b) < 3*size {
		return "IDENTITY"
	}
	number := func(at int) string {
		var v uint64
		for i := range size {
			v |= uint64(b[at+i]) << (8 * i)
		}
		if d.kind == typeTinyint {
			return strconv.FormatUint(v, 10)
		}
		return strconv.FormatInt(int64(v<<(64-8*size))>>(64-8*size), 10)
	}
	return "IDENTITY(" + number(2*size) + "," + number(size) + ")"
}

// describe writes the statements that make a table, and finds its primary key.
func (x *extras) describe(c *catalog, t *Table, o *object) {
	full := bracketed(t.Schema) + "." + bracketed(t.Name)
	var lines, after []string
	for _, d := range c.columns[o.id] {
		at := [2]int32{o.id, d.id}
		line := bracketed(d.name) + " "
		if d.status&columnComputed != 0 {
			line += "AS " + x.computed[at]
			if d.status&columnPersisted != 0 {
				line += " PERSISTED"
			}
			lines = append(lines, line)
			continue
		}
		name, _ := d.typeName()
		if alias := x.aliases[d.user]; alias != "" {
			name = bracketed(alias)
		}
		line += name
		if d.status&columnSet != 0 {
			line += " COLUMN_SET FOR ALL_SPARSE_COLUMNS"
		}
		if of, ok := collations()[d.collation]; ok && d.collation != 0 {
			line += " COLLATE " + of.name
		}
		if d.status&columnSparse != 0 {
			line += " SPARSE"
		}
		if d.status&columnIdentity != 0 {
			line += " " + identityOf(d, x.identity[at])
		}
		if d.status&columnNotNull != 0 {
			line += " NOT NULL"
		} else {
			line += " NULL"
		}
		if id := x.defaults[at]; id != 0 {
			if of := c.objects[id]; of != nil && x.texts[[2]int32{id, 0}] != "" {
				line += " CONSTRAINT " + bracketed(of.name) + " DEFAULT " + x.texts[[2]int32{id, 0}]
			}
		}
		lines = append(lines, line)
	}
	indexes := slices.Clone(x.byTable[o.id])
	slices.SortFunc(indexes, func(a, b *tableIndex) int { return cmp.Compare(a.id, b.id) })
	for _, index := range indexes {
		if index.kind == 0 {
			continue
		}
		columns := x.columnList(c, o.id, index.columns, false)
		form := map[byte]string{1: "CLUSTERED", 2: "NONCLUSTERED"}[index.kind]
		switch {
		case index.status&0x20 != 0:
			lines = append(lines, "CONSTRAINT "+bracketed(index.name)+" PRIMARY KEY "+form+" ("+columns+")")
			t.Key = &Key{Name: index.name}
			for _, column := range index.columns {
				t.Key.Columns = append(t.Key.Columns, c.columnName(o.id, column.column))
			}
		case index.status&0x40 != 0:
			lines = append(lines, "CONSTRAINT "+bracketed(index.name)+" UNIQUE "+form+" ("+columns+")")
		case index.kind == 5:
			after = append(after, "CREATE CLUSTERED COLUMNSTORE INDEX "+bracketed(index.name)+" ON "+full)
		case index.kind == 6:
			after = append(after, "CREATE NONCLUSTERED COLUMNSTORE INDEX "+bracketed(index.name)+" ON "+full+" ("+x.columnList(c, o.id, index.columns, true)+")")
		case form != "":
			line := "CREATE "
			if index.status&8 != 0 {
				line += "UNIQUE "
			}
			line += form + " INDEX " + bracketed(index.name) + " ON " + full + " (" + columns + ")"
			if included := x.columnList(c, o.id, index.columns, true); included != "" {
				line += " INCLUDE (" + included + ")"
			}
			if filter := x.filters[[2]int32{o.id, index.id}]; filter != "" {
				line += " WHERE " + filter
			}
			after = append(after, line)
		}
	}
	for _, child := range x.children[o.id] {
		switch child.kind {
		case "C":
			lines = append(lines, "CONSTRAINT "+bracketed(child.name)+" CHECK "+x.texts[[2]int32{child.id, 0}])
		case "F":
			f := x.foreign[child.id]
			if f == nil || c.objects[f.target] == nil {
				continue
			}
			var from, to []string
			for _, column := range f.columns {
				from = append(from, bracketed(c.columnName(o.id, column[1])))
				to = append(to, bracketed(c.columnName(f.target, column[2])))
			}
			target := c.objects[f.target]
			after = append(after, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s.%s (%s)", full, bracketed(child.name),
				strings.Join(from, ", "), bracketed(c.schema(target.schema)), bracketed(target.name), strings.Join(to, ", ")))
		}
	}
	var b strings.Builder
	b.WriteString("CREATE TABLE " + full + " (\n    " + strings.Join(lines, ",\n    ") + "\n)")
	for _, s := range c.base[o.id] {
		if s.index <= 1 && s.owner == 1 && (s.packed == 1 || s.packed == 2) {
			b.WriteString(" WITH (DATA_COMPRESSION = " + [...]string{"", "ROW", "PAGE"}[s.packed] + ")")
			break
		}
	}
	b.WriteString(";\n")
	for _, line := range after {
		b.WriteString("\n" + line + ";\n")
	}
	t.Definition = b.String()
}
