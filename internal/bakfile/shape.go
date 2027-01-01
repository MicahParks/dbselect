package bakfile

import (
	"cmp"
	"fmt"
	"math"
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
	// History is the table that keeps a system-versioned table's old rows, and HistoryOf the one whose old rows it keeps.
	History, HistoryOf *TableName

	packing string
}

type TableName struct{ Schema, Name string }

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
	// Seed and Step are what an identity column begins at and steps by, both "" where the backup does not say.
	Seed, Step string
	Sparse     bool
	// Mask is the function that a masked column is shown by to who may not see it, as the server writes it.
	Mask string
	// Generated is ROW START or ROW END for a column of a period, "" for any other, and Hidden one that SELECT * leaves out.
	Generated string
	Hidden    bool
	// Unreplicated is an identity that a replication writes as it was.
	Unreplicated bool

	set bool
}

// What Generated is.
const rowStart, rowEnd = "ROW START", "ROW END"

// Clauses are what the column is declared with that no other field of a catalog says, in the order the server's reader
// writes them, with what an identity begins at and steps by where numbered is true.
func (c *Declaration) Clauses(numbered bool) string {
	var out []string
	if c.Persisted {
		out = append(out, "PERSISTED")
	}
	if c.Sparse {
		out = append(out, "SPARSE")
	}
	if c.Mask != "" {
		out = append(out, "MASKED WITH (FUNCTION = '"+c.Mask+"')")
	}
	if numbered && c.Seed != "" && (c.Seed != "1" || c.Step != "1") {
		out = append(out, "("+c.Seed+", "+c.Step+")")
	}
	if c.Unreplicated {
		out = append(out, "NOT FOR REPLICATION")
	}
	if c.Generated != "" {
		out = append(out, "GENERATED ALWAYS AS "+c.Generated)
	}
	if c.Hidden {
		out = append(out, "HIDDEN")
	}
	return strings.Join(out, " ")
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
	// Ignores is a unique one that leaves out a row it has already, and refuses none.
	Ignores bool
	// Primary and Key are the index of a primary and of a unique key.
	Primary, Key, Unique bool
	Columns              []IndexColumn
	Include              []string
	// Order are the columns a columnstore's rows are kept in the order of.
	Order []string
	// Filter is its condition, and Filtered an index that has one.
	Filter   string
	Filtered bool
}

type IndexColumn struct {
	Name       string
	Descending bool
}

type Check struct {
	Name, Condition string
	Limits
}

// Limits are when a check or a foreign key does not hold: never, or for what a replication writes.
type Limits struct{ Disabled, Unreplicated bool }

// Clauses are the limits as the server's own words.
func (l Limits) Clauses() string {
	var out []string
	if l.Disabled {
		out = append(out, "NOCHECK")
	}
	if l.Unreplicated {
		out = append(out, "NOT FOR REPLICATION")
	}
	return strings.Join(out, " ")
}

func limitsOf(o *object) Limits {
	return Limits{Disabled: o.status&objectDisabled != 0, Unreplicated: o.status&objectUnreplicated != 0}
}

// ForeignKey is a key into another table.
type ForeignKey struct {
	Limits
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
	named := func(id int32) *TableName {
		if of := c.objects[id]; of != nil {
			return &TableName{c.schema(of.schema), of.name}
		}
		return nil
	}
	out := &Shape{Comment: x.comments[[2]int32{o.id, 0}], History: named(x.history[o.id]), HistoryOf: named(x.historyOf[o.id])}
	for _, d := range c.columns[o.id] {
		at := [2]int32{o.id, d.id}
		column := Declaration{
			Name: d.name, Comment: x.comments[at], Nullable: d.status&columnNotNull == 0, Identity: d.status&columnIdentity != 0,
			Period: d.status&(columnBegins|columnEnds) != 0, Persisted: d.status&columnPersisted != 0,
			Sparse: d.status&columnSparse != 0, set: d.status&columnSet != 0, Alias: x.aliases[d.user], Hidden: d.status&columnHidden != 0,
			Unreplicated: d.status&columnIdentity != 0 && d.status&columnUnreplicated != 0, Mask: x.masks[at].written(d),
		}
		switch {
		case d.status&columnBegins != 0:
			column.Generated = rowStart
		case d.status&columnEnds != 0:
			column.Generated = rowEnd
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
			column.Seed, column.Step = identityOf(d, x.identity[at])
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
			Filter: x.filters[[2]int32{o.id, index.id}], Filtered: index.status&0x20000 != 0, Ignores: index.status&4 != 0,
		}
		for _, column := range index.columns {
			name := c.columnName(o.id, column.column)
			switch {
			case (kind == Clustered || kind == Nonclustered) && column.order == 0 && !column.included:
				// The column its table is partitioned by, which the server adds to the index unasked.
			case kind == ClusteredColumnstore:
				// It is every column's.
			case column.included && kind != Columnstore:
				made.Include = append(made.Include, name)
			default:
				made.Columns = append(made.Columns, IndexColumn{name, column.down})
			}
		}
		if kind == ClusteredColumnstore || kind == Columnstore {
			sorts := slices.DeleteFunc(slices.Clone(index.columns), func(c indexColumn) bool { return c.sorts == 0 })
			slices.SortFunc(sorts, func(a, b indexColumn) int { return cmp.Compare(a.sorts, b.sorts) })
			for _, column := range sorts {
				made.Order = append(made.Order, c.columnName(o.id, column.column))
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
			out.Checks = append(out.Checks, Check{child.name, x.texts[[2]int32{child.id, 0}], limitsOf(child)})
		case "F":
			f := x.foreign[child.id]
			if f == nil || c.objects[f.target] == nil {
				continue
			}
			target := c.objects[f.target]
			key := ForeignKey{
				Name: child.name, Schema: c.schema(target.schema), Table: target.name, OnUpdate: actions[child.status>>12&3], OnDelete: actions[child.status>>14&3],
				Limits: limitsOf(child),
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
// held in the column's own type, and a number of many digits each in 20 bytes: how many it takes, its precision and its
// scale, its sign, and its digits.
func identityOf(d *declared, b []byte) (seed, step string) {
	const decimals = 20
	if d.kind == typeDecimal || d.kind == typeNumeric {
		if len(b) < 3*decimals {
			return "", ""
		}
		number := func(b []byte) string {
			b = b[3:decimals]
			if b[0] > 1 {
				return ""
			}
			return string(appendDecimal(nil, b, 0))
		}
		if seed, step = number(b[2*decimals:]), number(b[decimals:]); seed == "" || step == "" {
			return "", ""
		}
		return seed, step
	}
	size := map[byte]int{typeTinyint: 1, typeSmallint: 2, typeInt: 4, typeBigint: 8}[d.kind]
	if size == 0 || len(b) < 3*size {
		return "", ""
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
	return number(2 * size), number(size)
}

// mask is a mask as the catalog has it: which function, and its arguments.
type mask struct {
	function  int64
	arguments [3]argument
}

// argument is a value and its type, in few bytes.
type argument struct {
	kind  byte
	value []byte
}

// written is the mask of a column as the server writes it, "" for none.
func (m *mask) written(d *declared) string {
	if m == nil {
		return ""
	}
	known := true
	value := func(at int) string {
		switch a := m.arguments[at]; {
		case a.kind == typeNvarchar:
			return `"` + strings.NewReplacer(`"`, `""`, `'`, `''`).Replace(wide(a.value)) + `"`
		case a.kind == typeFloat && len(a.value) == 8:
			return strconv.FormatFloat(math.Float64frombits(u64(a.value, 0)), 'g', 6, 64)
		case a.kind == typeBigint && len(a.value) == 8 && m.function == 4 && (d.kind == typeMoney || d.kind == typeSmallmoney):
			// Held as its ten thousandths, and written as a FLOAT is.
			return strconv.FormatFloat(float64(i64(a.value, 0))/10000, 'g', 6, 64)
		case a.kind == typeBigint && len(a.value) == 8:
			return strconv.FormatInt(i64(a.value, 0), 10)
		case (a.kind == typeDecimal || a.kind == typeNumeric) && len(a.value) > 1 && len(a.value) <= 17 && d.scale <= 38:
			return string(appendDecimal(nil, a.value, d.scale))
		}
		known = false
		return ""
	}
	out := ""
	switch m.function {
	case 1:
		out = "default()"
	case 2:
		out = "email()"
	case 3:
		out = "partial(" + value(0) + ", " + value(1) + ", " + value(2) + ")"
	case 4:
		out = "random(" + value(0) + ", " + value(1) + ")"
	case 5:
		out = "datetime(" + value(0) + ")"
	}
	if !known || out == "" {
		return "one that dbSelect does not know"
	}
	return out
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
			if !c.Nullable {
				line += " NOT NULL"
			}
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
	if c.Sparse {
		line += " SPARSE"
	}
	if c.Mask != "" {
		line += " MASKED WITH (FUNCTION = '" + c.Mask + "')"
	}
	if c.Identity {
		line += " IDENTITY"
		if c.Seed != "" {
			line += "(" + c.Seed + "," + c.Step + ")"
		}
		if c.Unreplicated {
			line += " NOT FOR REPLICATION"
		}
	}
	if c.Generated != "" {
		line += " GENERATED ALWAYS AS " + c.Generated
		if c.Hidden {
			line += " HIDDEN"
		}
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

func (i *Index) orderClause() string {
	if len(i.Order) == 0 {
		return ""
	}
	return " ORDER (" + bracketedList(i.Order) + ")"
}

// Definition is the statements that make the table, its keys, and its indexes, in T-SQL.
func (t *Table) Definition() string {
	s, full := t.Shape, bracketed(t.Schema)+"."+bracketed(t.Name)
	var lines, after []string
	for i := range s.Columns {
		lines = append(lines, s.Columns[i].written())
	}
	for _, i := range s.Indexes {
		kind, ignores := strings.ToUpper(i.Kind), ""
		if i.Ignores {
			ignores = " WITH (IGNORE_DUP_KEY = ON)"
		}
		switch {
		case i.Primary:
			lines = append(lines, "CONSTRAINT "+bracketed(i.Name)+" PRIMARY KEY "+kind+" ("+i.columnList()+")"+ignores)
		case i.Key:
			lines = append(lines, "CONSTRAINT "+bracketed(i.Name)+" UNIQUE "+kind+" ("+i.columnList()+")"+ignores)
		case i.Kind == ClusteredColumnstore:
			after = append(after, "CREATE "+kind+" INDEX "+bracketed(i.Name)+" ON "+full+i.orderClause())
		case i.Kind == Clustered, i.Kind == Nonclustered, i.Kind == Columnstore:
			line := "CREATE "
			if i.Unique {
				line += "UNIQUE "
			}
			line += kind + " INDEX " + bracketed(i.Name) + " ON " + full + " (" + i.columnList() + ")"
			if len(i.Include) > 0 {
				line += " INCLUDE (" + bracketedList(i.Include) + ")"
			}
			line += i.orderClause()
			if i.Filter != "" {
				line += " WHERE " + i.Filter
			}
			after = append(after, line+ignores)
		}
	}
	for _, check := range s.Checks {
		line := "CONSTRAINT " + bracketed(check.Name) + " CHECK "
		if check.Unreplicated {
			line += "NOT FOR REPLICATION "
		}
		lines = append(lines, line+check.Condition)
		if check.Disabled {
			after = append(after, "ALTER TABLE "+full+" NOCHECK CONSTRAINT "+bracketed(check.Name))
		}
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
		if key.Unreplicated {
			line += " NOT FOR REPLICATION"
		}
		after = append(after, line)
		if key.Disabled {
			after = append(after, "ALTER TABLE "+full+" NOCHECK CONSTRAINT "+bracketed(key.Name))
		}
	}
	begins := slices.IndexFunc(s.Columns, func(c Declaration) bool { return c.Generated == rowStart })
	ends := slices.IndexFunc(s.Columns, func(c Declaration) bool { return c.Generated == rowEnd })
	if begins >= 0 && ends >= 0 {
		lines = append(lines, "PERIOD FOR SYSTEM_TIME ("+bracketed(s.Columns[begins].Name)+", "+bracketed(s.Columns[ends].Name)+")")
	}
	out := "CREATE TABLE " + full + " (\n    " + strings.Join(lines, ",\n    ") + "\n)"
	var with []string
	if s.packing != "" {
		with = append(with, "DATA_COMPRESSION = "+s.packing)
	}
	if s.History != nil {
		with = append(with, "SYSTEM_VERSIONING = ON (HISTORY_TABLE = "+bracketed(s.History.Schema)+"."+bracketed(s.History.Name)+")")
	}
	if len(with) > 0 {
		out += " WITH (" + strings.Join(with, ", ") + ")"
	}
	out += ";\n"
	for _, line := range after {
		out += "\n" + line + ";\n"
	}
	return out
}
