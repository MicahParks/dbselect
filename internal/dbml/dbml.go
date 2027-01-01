// Package dbml reads DBML, dbdiagram.io's text language for a schema, as its specification gives it
// (dbml.dbdiagram.io/docs): what a file says of tables, their columns, keys, indexes, checks, and notes, of enums, and
// of the references between them. What only a drawing has, such as a color or a group, is passed over.
package dbml

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// The most a file may hold. A file is untrusted: a partial of many columns in many tables grows a small one.
const (
	MaxSize = 4 << 20
	// maxDepth is how deep brackets nest, and an array.
	maxDepth = 32
	// maxPath is a name's parts, a point between each two.
	maxPath = 4
	// maxTables is a file's tables, and maxParts one table's columns, and its keys, indexes, and checks, and one list's
	// settings.
	maxTables = 10_000
	maxParts  = 5_000
	// maxInjected is what a file's partials come to in the tables that take them: 64 a thing and its text.
	maxInjected = 32 << 20
)

// ErrTooLarge is a file of more than MaxSize bytes.
var ErrTooLarge = errors.New("a DBML file of more than 4 MB is not read")

// Error is why a file is not DBML, and where.
type Error struct {
	Line, Column int
	Message      string
}

func (e *Error) Error() string {
	return fmt.Sprintf("line %d, column %d: %s", e.Line, e.Column, e.Message)
}

// File is what a file says of a schema.
type File struct {
	// DatabaseType is what the file's Project says its database is, empty where it says nothing.
	DatabaseType string
	Tables       []*Table
	Enums        []*Enum
	Refs         []*Ref
	// Passed are the lines of blocks a schema has no place for that hold more than a drawing: Records.
	Passed []Passed
}

// Passed is a block of the file that is not read.
type Passed struct {
	Line int
	What string
}

// Table is a table with its partials' columns, indexes, and checks among its own.
type Table struct {
	Line int
	// Schema is empty where the file names none.
	Schema  string
	Name    string
	Note    string
	Columns []*Column
	Indexes []*Index
	Checks  []*Check
}

// Column finds a column by its name.
func (t *Table) Column(name string) *Column {
	for _, c := range t.Columns {
		if c.Name == name {
			return c
		}
	}
	return nil
}

type Column struct {
	Line       int
	Name       string
	Type       Type
	PrimaryKey bool
	Unique     bool
	// NotNull and Null are what the file says; neither is a column it does not say of.
	NotNull, Null bool
	Increment     bool
	Default       *Default
	Note          string
	Checks        []*Check

	refs []inline
}

// Type is a column's type: the words as the file has them, and the enum of the file they name.
type Type struct {
	Text string
	// Array is the brackets after the type, "[]" each.
	Array string
	Enum  *Enum
}

type DefaultKind int

const (
	DefaultNumber DefaultKind = iota
	DefaultString
	DefaultBoolean
	DefaultNull
	DefaultExpression
)

// Default is a column's default: a number as it is written, a string's text, true or false, or an expression's SQL.
type Default struct {
	Kind DefaultKind
	Text string
}

type Index struct {
	Line       int
	Name       string
	Parts      []IndexPart
	PrimaryKey bool
	Unique     bool
	// Method is the index's type, in lower case; empty where the file names none.
	Method string
}

// IndexPart is a column, or an expression.
type IndexPart struct {
	Text       string
	Expression bool
	Descending bool
}

type Check struct {
	Line       int
	Name       string
	Expression string
}

type Enum struct {
	Line   int
	Schema string
	Name   string
	Labels []string
}

// Ref is a reference: Table's Columns hold the foreign key to To's.
type Ref struct {
	Line      int
	Name      string
	Table     *Table
	Columns   []string
	To        *Table
	ToColumns []string
	// OnDelete and OnUpdate are the actions as SQL writes them, empty where the file says none.
	OnDelete, OnUpdate string
	// Many is many to many, which no foreign key is.
	Many bool
}

// Schemas are the schemas the file's tables are in, in its order: an empty name for those that name none.
func (f *File) Schemas() []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range f.Tables {
		if !seen[t.Schema] {
			seen[t.Schema] = true
			out = append(out, t.Schema)
		}
	}
	return out
}

// Parse reads a file's text. What is not DBML is an *Error, the first there is.
func Parse(ctx context.Context, text string) (*File, error) {
	if len(text) > MaxSize {
		return nil, ErrTooLarge
	}
	if i := strings.IndexByte(text, 0); i >= 0 {
		return nil, &Error{Line: 1 + strings.Count(text[:i], "\n"), Column: 1, Message: "the file is not text"}
	}
	p := &parser{ctx: ctx, lexer: newLexer(text), file: &File{}, partials: map[string]*body{}}
	for p.err == nil && p.peek(0).kind != kindEOF {
		p.element()
	}
	if p.err == nil {
		p.resolve()
	}
	if p.err != nil {
		return nil, p.err
	}
	return p.file, nil
}
