package bakfile

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Shape is what a table is made of beside its rows. Its code is T-SQL.
type Shape struct {
	Comment string
	// Columns are each one the table declares, those whose values are not read too.
	Columns []Declaration
	// Indexes are by their names, the primary key's first and the other keys' among them.
	Indexes     []Index
	Checks      []Check
	ForeignKeys []ForeignKey

	packing string
}

// Declaration is a column as the table declares it.
type Declaration struct {
	Name string
	// Type is as T-SQL declares it, and Alias the name of a type the database's owner made for it.
	Type, Alias string
	Comment     string
	Nullable    bool
	Identity    bool
	// Period is a column of a system-versioned table that the server writes the time of a change in.
	Period               bool
	Default, DefaultName string
	// Computed is the expression it is computed by, and Persisted one whose values are kept.
	Computed  string
	Persisted bool
	Collation string

	numbered    string
	sparse, set bool
}

// The kinds of Index, as the server names them.
const (
	Clustered            = "clustered"
	Nonclustered         = "nonclustered"
	ClusteredColumnstore = "clustered columnstore"
	Columnstore          = "nonclustered columnstore"
)

var indexKinds = map[byte]string{
	1: Clustered, 2: Nonclustered, 3: "xml", 4: "spatial", 5: ClusteredColumnstore, 6: Columnstore, 7: "nonclustered hash",
}

// Index is an index, or the one beneath a key.
type Index struct {
	Name, Kind string
	// Primary and Key are the index of a primary and of a unique key.
	Primary, Key, Unique bool
	Columns              []IndexColumn
	Include              []string
	// Filter is its condition, and Filtered an index that has one.
	Filter   string
	Filtered bool
}

type IndexColumn struct {
	Name       string
	Descending bool
}

type Check struct{ Name, Condition string }

// ForeignKey is a key into another table.
type ForeignKey struct {
	Name               string
	Columns            []string
	Schema, Table      string
	To                 []string
	OnDelete, OnUpdate string
}

// Actions of a foreign key, by two bits of its status for each.
var actions = [4]string{"NO ACTION", "CASCADE", "SET NULL", "SET DEFAULT"}

// shape is what the catalog says of a table.
func (x *extras) shape(c *catalog, o *object) *Shape {
	out := &Shape{Comment: x.comments[[2]int32{o.id, 0}]}
	for _, d := range c.columns[o.id] {
		at := [2]int32{o.id, d.id}
		column := Declaration{
			Name: d.name, Comment: x.comments[at], Nullable: d.status&columnNotNull == 0, Identity: d.status&columnIdentity != 0,
			Period: d.status&(columnBegins|columnEnds) != 0, Persisted: d.status&columnPersisted != 0,
			sparse: d.status&columnSparse != 0, set: d.status&columnSet != 0, Alias: x.aliases[d.user],
		}
		column.Type, _ = d.typeName()
		if d.user == userSysname && d.kind == typeNvarchar {
			column.Type = "sysname"
		}
		if d.status&columnComputed != 0 {
			column.Computed = cmp.Or(x.computed[at], "computed")
		}
		if of, ok := collations()[d.collation]; ok && d.collation != 0 {
			column.Collation = of.name
		}
		if column.Identity {
			column.numbered = identityOf(d, x.identity[at])
		}
		if id := x.defaults[at]; id != 0 {
			if of := c.objects[id]; of != nil && x.texts[[2]int32{id, 0}] != "" {
				column.Default, column.DefaultName = x.texts[[2]int32{id, 0}], of.name
			}
		}
		out.Columns = append(out.Columns, column)
	}
	for _, index := range x.byTable[o.id] {
		kind := indexKinds[index.kind]
		if kind == "" {
			continue
		}
		made := Index{
			Name: index.name, Kind: kind, Primary: index.status&0x20 != 0, Key: index.status&0x40 != 0, Unique: index.status&8 != 0,
			Filter: x.filters[[2]int32{o.id, index.id}], Filtered: index.status&0x20000 != 0,
		}
		for _, column := range index.columns {
			name := c.columnName(o.id, column.column)
			switch {
			case kind == ClusteredColumnstore:
				// It is every column's.
			case column.included && kind != Columnstore:
				made.Include = append(made.Include, name)
			default:
				made.Columns = append(made.Columns, IndexColumn{name, column.down})
			}
		}
		out.Indexes = append(out.Indexes, made)
	}
	slices.SortFunc(out.Indexes, func(a, b Index) int {
		if a.Primary != b.Primary {
			return map[bool]int{true: -1, false: 1}[a.Primary]
		}
		return strings.Compare(a.Name, b.Name)
	})
	for _, child := range x.children[o.id] {
		switch child.kind {
		case "C":
			out.Checks = append(out.Checks, Check{child.name, x.texts[[2]int32{child.id, 0}]})
		case "F":
			f := x.foreign[child.id]
			if f == nil || c.objects[f.target] == nil {
				continue
			}
			target := c.objects[f.target]
			key := ForeignKey{
				Name: child.name, Schema: c.schema(target.schema), Table: target.name, OnUpdate: actions[child.status>>12&3], OnDelete: actions[child.status>>14&3],
			}
			for _, column := range f.columns {
				key.Columns = append(key.Columns, c.columnName(o.id, column[1]))
				key.To = append(key.To, c.columnName(f.target, column[2]))
			}
			out.ForeignKeys = append(out.ForeignKeys, key)
		}
	}
	slices.SortFunc(out.Checks, func(a, b Check) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(out.ForeignKeys, func(a, b ForeignKey) int { return strings.Compare(a.Name, b.Name) })
	for _, s := range c.base[o.id] {
		if s.index <= 1 && s.owner == 1 && (s.packed == 1 || s.packed == 2) {
			out.packing = [...]string{"", "ROW", "PAGE"}[s.packed]
			break
		}
	}
	return out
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

func bracketed(name string) string { return "[" + strings.ReplaceAll(name, "]", "]]") + "]" }

func bracketedList(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = bracketed(name)
	}
	return strings.Join(out, ", ")
}

func (c *Declaration) written() string {
	line := bracketed(c.Name) + " "
	if c.Computed != "" {
		line += "AS " + c.Computed
		if c.Persisted {
			line += " PERSISTED"
		}
		return line
	}
	switch {
	case c.Alias != "":
		line += bracketed(c.Alias)
	default:
		line += cmp.Or(c.Type, "varbinary(max)")
	}
	if c.set {
		line += " COLUMN_SET FOR ALL_SPARSE_COLUMNS"
	}
	if c.Collation != "" {
		line += " COLLATE " + c.Collation
	}
	if c.sparse {
		line += " SPARSE"
	}
	if c.Identity {
		line += " " + c.numbered
	}
	if c.Nullable {
		line += " NULL"
	} else {
		line += " NOT NULL"
	}
	if c.Default != "" {
		line += " CONSTRAINT " + bracketed(c.DefaultName) + " DEFAULT " + c.Default
	}
	return line
}

func (i *Index) columnList() string {
	var out []string
	for _, column := range i.Columns {
		name := bracketed(column.Name)
		if column.Descending {
			name += " DESC"
		}
		out = append(out, name)
	}
	return strings.Join(out, ", ")
}

// Definition is the statements that make the table, its keys, and its indexes, in T-SQL.
func (t *Table) Definition() string {
	s, full := t.Shape, bracketed(t.Schema)+"."+bracketed(t.Name)
	var lines, after []string
	for i := range s.Columns {
		lines = append(lines, s.Columns[i].written())
	}
	for _, i := range s.Indexes {
		kind := strings.ToUpper(i.Kind)
		switch {
		case i.Primary:
			lines = append(lines, "CONSTRAINT "+bracketed(i.Name)+" PRIMARY KEY "+kind+" ("+i.columnList()+")")
		case i.Key:
			lines = append(lines, "CONSTRAINT "+bracketed(i.Name)+" UNIQUE "+kind+" ("+i.columnList()+")")
		case i.Kind == ClusteredColumnstore:
			after = append(after, "CREATE "+kind+" INDEX "+bracketed(i.Name)+" ON "+full)
		case i.Kind == Clustered, i.Kind == Nonclustered, i.Kind == Columnstore:
			line := "CREATE "
			if i.Unique {
				line += "UNIQUE "
			}
			line += kind + " INDEX " + bracketed(i.Name) + " ON " + full + " (" + i.columnList() + ")"
			if len(i.Include) > 0 {
				line += " INCLUDE (" + bracketedList(i.Include) + ")"
			}
			if i.Filter != "" {
				line += " WHERE " + i.Filter
			}
			after = append(after, line)
		}
	}
	for _, check := range s.Checks {
		lines = append(lines, "CONSTRAINT "+bracketed(check.Name)+" CHECK "+check.Condition)
	}
	for _, key := range s.ForeignKeys {
		line := fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s.%s (%s)", full, bracketed(key.Name),
			bracketedList(key.Columns), bracketed(key.Schema), bracketed(key.Table), bracketedList(key.To))
		if key.OnDelete != actions[0] {
			line += " ON DELETE " + key.OnDelete
		}
		if key.OnUpdate != actions[0] {
			line += " ON UPDATE " + key.OnUpdate
		}
		after = append(after, line)
	}
	out := "CREATE TABLE " + full + " (\n    " + strings.Join(lines, ",\n    ") + "\n)"
	if s.packing != "" {
		out += " WITH (DATA_COMPRESSION = " + s.packing + ")"
	}
	out += ";\n"
	for _, line := range after {
		out += "\n" + line + ";\n"
	}
	return out
}
