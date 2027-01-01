package bakfile

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// Database is what a backup holds of its database, as it is once restored.
type Database struct {
	Name          string
	Compatibility int
	// Set is the backup set it is from, the Chosen of Sets from 1.
	Set     *Set
	Sets    []*Set
	Chosen  int
	Tables  []*Table
	Modules []*Module
	// Others are the sequences and the synonyms. A synonym's text is what it stands for.
	Others []*Module

	store *pageStore
	// layers are the backups its pages are from, each laid over the one before: a full one, and maybe a differential one.
	layers     []*backup
	consistent consistency
	catalog    *catalog
	media      []*media
	closed     atomic.Bool
	collation  int32
	version    int
	// versioned is a database under accelerated recovery, whose pages may hold what a rolled back transaction wrote.
	versioned bool
	family    GUID

	columnstores columnGroups
}

// Collation is the database's own.
func (d *Database) Collation() string { return collations()[d.collation].name }

// Paths are the files the backup is read from.
func (d *Database) Paths() []string {
	out := make([]string, len(d.media))
	for i, f := range d.media {
		out[i] = f.path
	}
	return out
}

// The kinds of Module.
const (
	View      = "VIEW"
	Procedure = "PROCEDURE"
	Function  = "FUNCTION"
	Trigger   = "TRIGGER"
	Sequence  = "SEQUENCE"
	Synonym   = "SYNONYM"
)

// Module is code: a view, a procedure, a function, or a trigger.
type Module struct {
	Schema, Name string
	// Kind is one of those above, and On the table a trigger is on, which is of its schema. Disabled is one that does not run.
	Kind, On string
	Disabled bool
	Text     string
	// Unread is why there is no text.
	Unread string
}

// Shown is the module's text, or a comment that says why there is none.
func (m *Module) Shown() string {
	if m.Unread != "" {
		return "-- " + m.Name + " has no text here: " + m.Unread + "."
	}
	return m.Text
}

// Table is one table of the database.
type Table struct {
	Schema, Name string
	Columns      []Column
	// Left are columns whose values are not in the backup, or are not read, each with why.
	Left []LeftColumn
	// Rows is how many the server counted, which its own statistics may have wrong.
	Rows int64
	// Unread is why its rows are not read.
	Unread string
	// Heap is a table with no order of its own.
	Heap  bool
	Key   *Key
	Shape *Shape

	id int32
	// staged is the history of a memory-optimized table, whose latest rows are not on its pages yet.
	staged     bool
	partitions []*partition
	db         *Database
	order      tablePages
	checked    checked
}

// Column is a column of a table, in the order of its Columns.
type Column struct {
	Name string
	// Type is as T-SQL declares it, and Base its name alone.
	Type, Base string
	Kind       ColumnKind
	Nullable   bool
	Collation  string
	Identity   bool
	Computed   bool

	id int32
}

type LeftColumn struct{ Name, Why string }

// Key is a primary key.
type Key struct {
	Name    string
	Columns []string
}

type partition struct {
	number int32
	set    *rowset
	layout *layout
	// at is each of the table's columns' place in the layout.
	at []int
	// columns are a columnstore's, which has no rows of its own but row groups. delta is one of the tables beside it.
	columns *columnstore
	delta   bool
	// long are the columns of a type of any length, which a columnstore holds in a way of its own.
	long []bool
	// units are the allocation units that its values out of their rows are in.
	units [3]uint64
}

// Status bits of a declared column.
const (
	columnNotNull    = 0x1
	columnPadded     = 0x2
	columnIdentity   = 0x4
	columnComputed   = 0x10
	columnFilestream = 0x20
	columnPersisted  = 0x40
	columnHidden     = 0x2000
	// columnUnreplicated is an identity's, NOT FOR REPLICATION.
	columnUnreplicated = 0x10000
	columnSparse       = 0x1000000
	columnSet          = 0x2000000
	columnBegins       = 0x10000000
	columnEnds         = 0x20000000
)

// Status bits of a check, a foreign key, and a trigger.
const (
	objectDisabled     = 0x100
	objectUnreplicated = 0x200
	// These two are of an object's second status.
	objectInMemory   = 0x8
	objectSchemaOnly = 0x40
)

// userSysname is the number of the one type of the server's own that is another beneath.
const userSysname = 256

// locatorColumn is a column of a columnstore that has other indexes beside it, which no declaration names.
const locatorColumn = 0xFFFF

var typeNames = map[byte]string{
	typeImage: "image", typeText: "text", typeGUID: "uniqueidentifier", typeDate: "date", typeTime: "time", typeDatetime2: "datetime2",
	typeDatetimeOffset: "datetimeoffset", typeTinyint: "tinyint", typeSmallint: "smallint", typeInt: "int", typeSmalldatetime: "smalldatetime",
	typeReal: "real", typeMoney: "money", typeDatetime: "datetime", typeFloat: "float", typeVariant: "sql_variant", typeNtext: "ntext",
	typeBit: "bit", typeDecimal: "decimal", typeNumeric: "numeric", typeSmallmoney: "smallmoney", typeBigint: "bigint",
	typeVarbinary: "varbinary", typeVarchar: "varchar", typeBinary: "binary", typeChar: "char", typeRowversion: "timestamp",
	typeNvarchar: "nvarchar", typeNchar: "nchar", typeXML: "xml", typeJSON: "json", typeVector: "vector",
}

var typeCLRNames = map[int32]string{128: "hierarchyid", 129: "geometry", 130: "geography"}

func (d *declared) typeName() (name, base string) {
	base = typeNames[d.kind]
	if d.kind == typeCLR {
		base = typeCLRNames[d.user]
		return base, base
	}
	size := func(per int) string {
		if d.length < 0 {
			return "(max)"
		}
		return fmt.Sprintf("(%d)", d.length/per)
	}
	switch d.kind {
	case typeVarchar, typeChar, typeVarbinary, typeBinary:
		if d.user == typeVector {
			return fmt.Sprintf("vector(%d)", (d.length-8)/4), "vector"
		}
		return base + size(1), base
	case typeNvarchar, typeNchar:
		return base + size(2), base
	case typeDecimal, typeNumeric:
		return fmt.Sprintf("%s(%d,%d)", base, d.precision, d.scale), base
	case typeTime, typeDatetime2, typeDatetimeOffset:
		return fmt.Sprintf("%s(%d)", base, d.scale), base
	}
	return base, base
}

func openDatabase(ctx context.Context, store *pageStore) (*Database, error) {
	d := &Database{store: store, consistent: consistency{done: make(chan struct{})}}
	c := &catalog{ctx: ctx, store: store, reads: new(sync.Map)}
	if err := c.readBoot(d); err != nil {
		return nil, err
	}
	if err := c.readSystem(); err != nil {
		return nil, err
	}
	d.catalog = c
	if err := d.describe(c); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Database) describe(c *catalog) error {
	c.schemas = map[int32]string{}
	err := c.table("sysclsobjs", func(r *systemRow) error {
		if r.number("class") == 50 {
			c.schemas[int32(r.number("id"))] = r.text("name")
		}
		return nil
	})
	if err != nil {
		return err
	}
	x, err := c.readExtras()
	if err != nil {
		return err
	}
	for _, id := range c.order {
		o := c.objects[id]
		if o.status&1 != 0 {
			continue
		}
		switch o.kind {
		case "U":
			t, err := d.table(c, x, o, c.schema(o.schema))
			if err != nil {
				return err
			}
			d.Tables = append(d.Tables, t)
		case "V", "P", "FN", "TF", "IF", "TR", "PC", "FS", "FT", "AF", "TA":
			d.Modules = append(d.Modules, x.module(c, o, c.schema(o.schema)))
		case "SO", "SN":
			d.Others = append(d.Others, x.module(c, o, c.schema(o.schema)))
		}
	}
	slices.SortFunc(d.Tables, func(a, b *Table) int {
		return cmp.Or(strings.Compare(a.Schema, b.Schema), strings.Compare(a.Name, b.Name))
	})
	for _, modules := range [][]*Module{d.Modules, d.Others} {
		slices.SortFunc(modules, func(a, b *Module) int {
			return cmp.Or(strings.Compare(a.Schema, b.Schema), strings.Compare(a.Name, b.Name))
		})
	}
	return nil
}

func (d *Database) table(c *catalog, x *extras, o *object, schema string) (*Table, error) {
	t := &Table{Schema: schema, Name: o.name, id: o.id, db: d}
	stored := map[int32]*declared{}
	for _, column := range c.columns[o.id] {
		out := Column{
			Name: column.name, Nullable: column.status&columnNotNull == 0, Identity: column.status&columnIdentity != 0,
			Computed: column.status&columnComputed != 0, id: column.id,
		}
		out.Type, out.Base = column.typeName()
		kind := column.kind
		if column.user == typeVector && column.kind == typeVarbinary {
			kind = typeVector
		}
		if column.collation != 0 {
			out.Collation = collations()[column.collation].name
		}
		known := false
		if out.Kind, known = kindOf(kind); !known {
			t.Left = append(t.Left, LeftColumn{column.name, fmt.Sprintf("its type is not one dbSelect reads (%d)", column.kind)})
			continue
		}
		switch {
		case column.status&columnComputed != 0 && column.status&columnPersisted == 0:
			t.Left = append(t.Left, LeftColumn{column.name, "it is computed from other columns, and not stored"})
			continue
		case column.status&columnSet != 0:
			t.Left = append(t.Left, LeftColumn{column.name, "it is the set of the sparse columns, which are there each"})
			continue
		case column.status&columnFilestream != 0:
			t.Left = append(t.Left, LeftColumn{column.name, "it is FILESTREAM data, which the server keeps in files outside the database. Restore the backup to read it"})
			continue
		case x.encrypted[[2]int32{o.id, column.id}]:
			t.Left = append(t.Left, LeftColumn{column.name, "it is encrypted by a key that is not in the backup (Always Encrypted)"})
			continue
		}
		if out.Type == "" {
			out.Type, out.Base = "varbinary(max)", "varbinary"
		}
		stored[column.id] = column
		t.Columns = append(t.Columns, out)
	}
	var sets []*rowset
	t.Heap = true
	index := x.indexes[[2]int32{o.id, 1}]
	columnar := index != nil && index.kind == 5
	deleted, whole := map[int32]*rowset{}, map[int32]*rowset{}
	for _, s := range c.base[o.id] {
		if s.index > 1 {
			continue
		}
		if columnar && s.owner == ownerDeleted {
			deleted[s.number] = s
			t.Rows -= s.rows
			continue
		}
		if s.owner != 1 && (!columnar || s.owner != ownerDelta) {
			continue
		}
		if s.owner == ownerDelta && d.columnstores.load(c.ctx, d) == nil && !d.columnstores.deltas[s.id] {
			// Its rows are in a row group by now, and it keeps the columns it had then.
			continue
		}
		if s.index == 1 {
			t.Heap = false
		}
		if s.owner == 1 {
			whole[s.number] = s
		}
		sets = append(sets, s)
		t.Rows += s.rows
	}
	t.Shape = x.shape(c, o)
	if of := c.objects[x.historyOf[o.id]]; of != nil {
		t.staged = of.status2&objectInMemory != 0
	}
	for _, index := range t.Shape.Indexes {
		if index.Primary {
			t.Key = &Key{Name: index.Name}
			for _, column := range index.Columns {
				t.Key.Columns = append(t.Key.Columns, column.Name)
			}
		}
	}
	switch {
	case o.status2&objectInMemory != 0:
		// The rows since the last checkpoint of its files are in the log alone, which for a small table is all of them.
		t.Unread = "it is a memory-optimized table, whose rows are in the log and in files of their own that dbSelect does not read. Restore the backup to a SQL Server to read it"
		if o.status2&objectSchemaOnly != 0 {
			t.Unread = "it is a memory-optimized table of DURABILITY = SCHEMA_ONLY, whose rows are in no backup: a restore makes it empty"
		}
	case len(sets) == 0:
		t.Unread = "it has no rows of its own in the database: an external table's are elsewhere"
	case len(t.Columns) == 0:
		t.Unread = "it has no column that can be read"
	}
	if t.Unread != "" {
		return t, nil
	}
	for _, s := range sets {
		p, err := c.partition(t, x, s, stored)
		if err != nil {
			t.Unread = err.Error()
			return t, nil //nolint:nilerr // The table says why, and the others are read.
		}
		if !p.delta {
			if slices.ContainsFunc(t.partitions, func(other *partition) bool { return !other.delta && other.number == p.number }) {
				t.Unread = "it was made anew while the backup was taken, and has its rows twice"
				return t, nil
			}
		}
		if p.columns != nil {
			p.columns.deleted = deleted[p.number]
		}
		if of := whole[p.number]; p.delta && of != nil && of.lob != nil {
			// The long values of the rows beside a columnstore are among its own.
			p.units[2] = of.lob.id
		}
		t.partitions = append(t.partitions, p)
	}
	return t, nil
}

func (c *catalog) partition(t *Table, x *extras, s *rowset, stored map[int32]*declared) (*partition, error) {
	if s.inRow == nil {
		return nil, unread("it was being dropped when the backup was taken")
	}
	p := &partition{number: s.number, set: s, at: make([]int, len(t.Columns)), delta: s.owner == ownerDelta, long: make([]bool, len(t.Columns)), units: s.units()}
	if s.packed == 3 || s.packed == 4 {
		p.columns = &columnstore{}
	} else if s.packed > 2 {
		return nil, unread("it is kept in a form dbSelect does not know (compression %d)", s.packed)
	}
	name := t.Schema + "." + t.Name
	l := &layout{table: name, columns: slices.Clone(c.stored[s.id]), packed: s.packed != 0}
	p.layout = l
	for i := range p.at {
		p.at[i] = -1
	}
	for i := range l.columns {
		column := &l.columns[i]
		if column.dropped() || column.uniquifier() || (p.delta || p.columns != nil) && (column.id == 0 || column.id == locatorColumn) {
			// A columnstore's own, by which it and the indexes beside it find a row.
			continue
		}
		of := stored[column.id]
		if of == nil {
			for _, d := range c.columns[t.id] {
				if d.id == column.id {
					column.name = d.name
				}
			}
			if column.name == "" {
				return nil, damaged("it has a column that is not declared")
			}
			continue
		}
		column.name = of.name
		if err := column.check(of, l.packed); err != nil {
			return nil, err
		}
		if column.status&0x200 != 0 && p.columns == nil {
			v, ok := x.added[addedKey{s.id, column.stored}]
			if !ok {
				column.noAdded = "the column " + of.name + " was added later, and what older rows have in it is not in the backup"
			} else if err := column.setAdded(v); err != nil {
				return nil, err
			}
		}
		at := slices.IndexFunc(t.Columns, func(c Column) bool { return c.id == column.id })
		p.at[at] = i
		p.long[at] = (p.delta || p.columns != nil) && (of.length < 0 || of.kind == typeJSON)
	}
	if at := slices.Index(p.at, -1); at >= 0 {
		return nil, damaged("its column %s is not in its rows", t.Columns[at].Name)
	}
	if p.columns != nil {
		return p, nil
	}
	return p, l.prepare()
}

// check holds what the rows say of a column against its declaration, so that one is not read as another's.
func (c *physical) check(of *declared, packed bool) error {
	wrong := func() error { return damaged("its column %s is stored as another type than it is declared", of.name) }
	kind := of.kind
	if kind == typeCLR && (c.kind == typeVarbinary || c.kind == typeBinary) {
		kind = c.kind
	}
	scaled := c.kind == typeTime || c.kind == typeDatetime2 || c.kind == typeDatetimeOffset
	number := c.kind == typeDecimal || c.kind == typeNumeric
	if c.kind != kind || (scaled || number) && c.scale != of.scale || number && c.precision != of.precision {
		return wrong()
	}
	padded := c.kind == typeChar || c.kind == typeBinary || c.kind == typeNchar
	if padded && c.length != of.length {
		return wrong()
	}
	if (c.kind == typeChar || c.kind == typeBinary) && of.kind != typeCLR && of.status&(columnNotNull|columnPadded) == 0 {
		c.unpadded = true
	}
	if !packed && !c.sparse() && c.offset < 0 {
		if number {
			return unread("it keeps its column %s in the vardecimal format, which dbSelect does not read", of.name)
		}
		if padded {
			// Stored at the length each value has.
			c.unpadded = true
		} else if c.width() > 0 {
			return wrong()
		}
	}
	if of.collation != 0 {
		c.collation = of.collation
	}
	if of.user == typeVector && c.kind == typeVarbinary {
		c.kind, c.unpadded = typeVector, of.status&columnPadded == 0
	}
	return nil
}

// setAdded reads what rows from before a column have in it.
func (c *physical) setAdded(b []byte) error {
	if c.kind == typeVariant {
		c.added = raw{inline, slices.Clone(b)}
		return nil
	}
	of, v, err := variant(b)
	if err != nil {
		return err
	}
	number := c.kind == typeDecimal || c.kind == typeNumeric
	if of.kind != c.kind || number && (of.precision != c.precision || of.scale != c.scale) || c.width() > 0 && len(v) != c.width() {
		c.noAdded = "the column " + c.name + " was added later, and what older rows have in it is kept in a form dbSelect does not know"
		return nil
	}
	if v = slices.Clone(v); c.kind == typeVarchar || c.kind == typeVarbinary {
		// The server leaves out the blanks or zeros at its end, whatever ANSI_PADDING was.
		v = unpadded(c.kind, v)
	}
	c.added = raw{inline, v}
	return nil
}
