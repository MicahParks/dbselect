package accessfile

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

// Role is what a table is to the one it belongs to.
type Role int

const (
	// Own is a table of the customer's.
	Own Role = iota
	// Attachments are the files of a column of another table, Values the several values of one, and History the ones a
	// column that only appends had before. Unknown are those of a column whose kind is not known.
	Attachments
	Values
	History
	Unknown
)

// Table is a table, or the values one of its columns keeps apart from it.
type Table struct {
	Name    string
	Columns []Column
	Indexes []Index
	Role    Role
	// Of and OfColumn are what a table that is not Own holds the values of, and Link its column that says whose each is:
	// the same number is in the other's.
	Of       *Table
	OfColumn int
	Link     int
	// Hidden is a table Access lists only where hidden ones are shown.
	Hidden bool
	// Declared is how many rows the table says it has, which it can be wrong about.
	Declared int64
	// Description, Rule, and RuleText are the table's own properties.
	Description, Rule, RuleText string

	file *File
	page uint32
	// owned is where the list of the table's pages is.
	ownedRow  int
	ownedPage uint32

	// turn is held by whoever measures the table, and measured says it was: the rest is then as it stays.
	turn     chan struct{}
	measured bool
	err      error
	// starts are the rows before each page of pages, and rows all of them.
	pages  []uint32
	starts []int64
	rows   int64
	// times are the columns of dates that hold times of the day alone.
	times []bool
}

// Column is a column of a table.
type Column struct {
	Name string
	Type Type
	// Size is the most characters or bytes a value has, zero where that is not limited.
	Size             int
	Precision, Scale int
	// Auto is a number, or an ID, that Access gives each row.
	Auto bool
	// Random is an automatic number that is not the one after the last.
	Random     bool
	Calculated bool
	// Hyperlink is a link: its text, its address, and more, between number signs.
	Hyperlink bool
	Required  bool
	// NoEmpty is a text that may not be empty.
	NoEmpty bool
	// Default, Rule, and Expression are in Access's own language.
	Default, Rule, RuleText, Expression, Description, Format string

	number  int
	fixed   bool
	at, nth int
	// stored is the size the file gives the column, in bytes.
	stored  int
	complex uint32
	// owner is a number that says whose a value kept apart is, and attached the bytes of an attached file.
	owner, attached bool
}

// Index is an index of a table, or the part of a relationship on it.
type Index struct {
	Name    string
	Columns []IndexColumn
	Primary bool
	Unique  bool
	// Required is where no column may be null, and IgnoresNulls where a row whose every column is null is left out.
	Required, IgnoresNulls bool
	// Relationship is an index Access keeps for one, which it does not list.
	Relationship bool
}

type IndexColumn struct {
	Column     int
	Descending bool
}

// Bounds on a definition, past any that Access makes.
const (
	maxDefinitionPages = 1024
	maxColumns         = 255
	maxIndexes         = 1024
	indexColumns       = 10
)

const (
	flagFixed     = 0x01
	flagAuto      = 0x04
	flagAutoGUID  = 0x40
	flagHyperlink = 0x80

	moreCalculated = 0xc0
	moreOwner      = 0x08
)

// definition is a table's, whole: it goes on over pages that each name the next.
func (f *File) definition(page uint32) ([]byte, error) {
	first, err := f.pages.typed(page, pageTable, "the table it should be")
	f.defined++
	if err != nil {
		return nil, err
	}
	out := slices.Clone(first)
	for n := 1; ; n++ {
		next := u32(first, nextDefinition)
		if next == 0 {
			return out, nil
		}
		// A page is of one definition alone, so all of them together have no more pages than the file.
		if f.defined++; n > maxDefinitionPages || f.defined > 2*f.pages.count {
			return nil, damaged("a table's definition has no end")
		}
		if first, err = f.pages.typed(next, pageTable, "the rest of a table's definition"); err != nil {
			return nil, err
		}
		out = append(out, first[8:]...)
	}
}

// table reads a table's definition. props are its properties, by the names in them.
func (f *File) table(name string, page uint32, props properties) (*Table, error) {
	b, err := f.definition(page)
	if err != nil {
		return nil, err
	}
	l := f.layout
	t := &Table{Name: name, file: f, page: page, turn: make(chan struct{}, 1), Declared: int64(int32(u32(b, l.rowCount)))}
	own := props.of("")
	t.Description, t.Rule, t.RuleText = own.text("Description"), own.text("ValidationRule"), own.text("ValidationText")
	columns, slots, indexes := u16(b, l.columns), u32(b, l.indexSlots), u32(b, l.indexes)
	if columns > maxColumns || slots > maxIndexes || indexes > maxIndexes {
		return nil, damaged("the table %s says it has %d columns and %d indexes", name, columns, max(slots, indexes))
	}
	t.ownedRow, t.ownedPage = pointer(b[l.ownedPages:])
	block := l.indexBlock + int(indexes)*l.indexSize
	r := &reader{b: b}
	r.skip(block + columns*l.columnSize)
	names := make([]string, columns)
	for i := range names {
		names[i] = f.readName(r)
	}
	if r.err != nil {
		return nil, r.err
	}
	numbers := map[int]int{}
	for i, name := range names {
		c, err := f.column(b[block+i*l.columnSize:], name, props.of(name))
		if err != nil {
			return nil, err
		}
		if _, ok := numbers[c.number]; ok {
			return nil, damaged("the table %s has two columns of one number", t.Name)
		}
		numbers[c.number] = i
		t.Columns = append(t.Columns, c)
	}
	keys := make([]Index, indexes)
	for i := range keys {
		r.skip(l.beforeIndex)
		for range indexColumns {
			number, flags := r.u16(), r.u8()
			if number == 0xffff || r.err != nil {
				continue
			}
			column, ok := numbers[number]
			if !ok {
				return nil, damaged("an index of the table %s is on a column it does not have", t.Name)
			}
			keys[i].Columns = append(keys[i].Columns, IndexColumn{Column: column, Descending: flags&1 == 0})
		}
		r.skip(4 + 4 + l.beforeIndexFlags)
		flags := r.u8()
		keys[i].Unique, keys[i].IgnoresNulls, keys[i].Required = flags&1 != 0, flags&2 != 0, flags&8 != 0
		r.skip(l.afterIndexFlags)
	}
	numbered := make([]int, slots)
	t.Indexes = make([]Index, slots)
	for i := range t.Indexes {
		r.skip(l.beforeSlot)
		numbered[i] = int(int32(r.u32()))
		data := r.u32()
		r.skip(1 + 4 + 4 + 1 + 1)
		kind := r.u8()
		r.skip(l.afterSlot)
		if r.err != nil {
			return nil, r.err
		}
		if data >= indexes {
			return nil, damaged("an index of the table %s is not there", t.Name)
		}
		t.Indexes[i] = keys[data]
		t.Indexes[i].Primary, t.Indexes[i].Relationship = kind == 1, kind == 2
		t.Indexes[i].Unique = t.Indexes[i].Unique || kind == 1
	}
	for i := range t.Indexes {
		t.Indexes[i].Name = f.readName(r)
	}
	if r.err != nil {
		return nil, r.err
	}
	order := make([]int, slots)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(numbered[a], numbered[b]) })
	sorted := make([]Index, slots)
	for i, at := range order {
		sorted[i] = t.Indexes[at]
	}
	t.Indexes = sorted
	return t, nil
}

func (f *File) readName(r *reader) string {
	n := 0
	if f.layout.nameSize == 1 {
		n = r.u8()
	} else {
		n = r.u16()
	}
	return f.name(r.bytes(n))
}

func (f *File) column(b []byte, name string, props propertyMap) (Column, error) {
	l := f.layout
	flags := b[l.columnFlags]
	c := Column{
		Name: name, Type: Type(b[0]), number: u16(b, l.columnNumber), fixed: flags&flagFixed != 0, nth: u16(b, l.columnVar), at: u16(b, l.columnFixed),
		Size: u16(b, l.columnLength), stored: u16(b, l.columnLength), Auto: flags&(flagAuto|flagAutoGUID) != 0,
	}
	more := byte(0)
	if l.columnMore >= 0 {
		more = b[l.columnMore]
	}
	c.Calculated, c.owner = more&moreCalculated != 0, more&moreOwner != 0
	if c.Calculated {
		if n, ok := props.number("ResultType"); ok {
			c.Type = Type(n)
		}
		c.Expression = props.text("Expression")
	}
	if c.Type == Decimal {
		c.Precision, c.Scale = int(b[l.columnPrecision]), int(b[l.columnScale])
		if c.Scale > 38 {
			return c, damaged("the column %s has a scale of %d", name, c.Scale)
		}
	}
	c.Hyperlink = c.Type == LongText && flags&flagHyperlink != 0
	if c.Type == Complex && l.columnComplex >= 0 {
		c.complex = u32(b, l.columnComplex)
	}
	switch {
	case c.Type == ShortText && c.Calculated:
		c.Size = max(c.Size-calculatedExtra, 0)
		fallthrough
	case c.Type == ShortText:
		if f.encoding == nil {
			c.Size /= 2
		}
	case c.Type == Binary:
	default:
		c.Size = 0
	}
	c.Required = props.yes("Required")
	if empty, ok := props.boolean("AllowZeroLength"); ok && !empty && (c.Type == ShortText || c.Type == LongText) {
		c.NoEmpty = true
	}
	c.Default, c.Rule, c.RuleText = props.text("DefaultValue"), props.text("ValidationRule"), props.text("ValidationText")
	c.Description, c.Format = props.text("Description"), props.text("Format")
	if c.Auto && c.Type == Long && strings.EqualFold(strings.TrimSpace(c.Default), "GenUniqueID()") {
		c.Random = true
	}
	if c.Auto {
		c.Default = ""
	}
	return c, nil
}

// Short says that fewer rows were found than the table says it has, once Ready has returned, and is empty where not.
func (t *Table) Short() string {
	if t.rows >= t.Declared {
		return ""
	}
	return fmt.Sprintf("The table %s says it has %d rows, and %d are in it.", t.Name, t.Declared, t.rows)
}

// Key is the primary key's columns, by their places.
func (t *Table) Key() []int {
	for _, i := range t.Indexes {
		if i.Primary {
			out := make([]int, len(i.Columns))
			for n, c := range i.Columns {
				out[n] = c.Column
			}
			return out
		}
	}
	return nil
}

// Ready reads the table's pages once, to know how many rows are in each, or says why they cannot be read.
func (t *Table) Ready(ctx context.Context) error {
	select {
	case t.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-t.turn }()
	if t.measured {
		return t.err
	}
	err := t.measure(ctx)
	if ctx.Err() != nil {
		// Whoever asks next begins again.
		return ctx.Err()
	}
	t.measured, t.err = true, err
	return err
}
