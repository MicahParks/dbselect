// Package testdata makes rows a schema accepts and adds them to its tables, all of them or none. Every value comes from
// fixed code over this package's own word lists: the same recipe gives the same rows, and no address, telephone number,
// or card number in one is anyone's.
package testdata

import (
	"fmt"
	"slices"
)

// Kind is what a column's values are, which says the generators that suit it.
type Kind int

const (
	KindText Kind = iota + 1
	KindNumber
	KindBoolean
	KindDate
	KindTime
	KindMoment
	KindUUID
	KindJSON
	KindBytes
	KindOwn
)

type Spread int

const (
	SpreadEven Spread = iota + 1
	SpreadSkewed
)

// Parents is which of a parent's rows a foreign key points at.
type Parents int

const (
	ParentsBoth Parents = iota + 1
	ParentsNew
	ParentsHeld
)

// Recipe is the tables, their counts, and their generators. Its seed and its day give the same rows again.
type Recipe struct {
	Seed, Today string
	Tables      []TableSpec
}

type TableSpec struct {
	Table string
	// LeftOut keeps what was chosen for a table that is not filled.
	LeftOut   bool
	Rows      *uint64
	PerParent *PerParent
	Columns   []ColumnSpec
}

// PerParent counts a table's rows by those of the table a foreign key references.
type PerParent struct {
	ForeignKey string
	From, To   uint32
}

// ColumnSpec is what was chosen for a column; what is nil is the plan's to guess.
type ColumnSpec struct {
	Column    string
	Generator *Generator
	Null      *uint32
}

// Generator makes one column's values. What is empty is the plan's to set.
type Generator struct {
	ID    string
	Value string
	// Choices are a list's values, each with how often it comes up beside the others.
	Choices []Choice
	// From and To end a range, both in it. LastDays is one of dates that ends on the recipe's day in their place.
	From, To string
	LastDays uint32
	Spread   Spread
	// Start and Step number a sequence; an empty Start goes on from the highest value there.
	Start, Step        string
	Pattern            string
	MinWords, MaxWords uint32
	// Table and Column are where values are picked from.
	Table, Column string
	Parents       Parents
	// Follows are the columns of the row the value is made from.
	Follows []string
}

type Choice struct {
	Value  string
	Weight uint32
}

// Settings is which of a generator's fields it reads.
type Settings int

const (
	SettingsNone Settings = iota
	SettingsValue
	SettingsChoices
	SettingsNumbers
	SettingsDates
	SettingsSequence
	SettingsPattern
	SettingsWords
	SettingsColumn
	SettingsParents
)

// Info is a generator as the customer picks it.
type Info struct {
	ID, Label string
	Kinds     []Kind
	Settings  Settings
	// Version goes up when the values a seed gives change.
	Version uint32
}

const (
	genDefault  = "default"
	genNull     = "null"
	genFixed    = "fixed"
	genList     = "list"
	genNumber   = "number"
	genSequence = "sequence"
	genPosition = "position"
	genDate     = "date"
	genMoment   = "moment"
	genTime     = "time"
	genLater    = "later"
	genPattern  = "pattern"
	genWords    = "words"
	genTitle    = "title"
	genColumn   = "column"
	genKey      = "key"
	genBoolean  = "boolean"
	genUUID     = "uuid"
	genJSON     = "json"
	genBytes    = "bytes"
	genOwn      = "own"
	genPrice    = "price"
	genEmail    = "email"
	genUsername = "username"
	genFullName = "full_name"
	genPassword = "password_hash"
	genSlug     = "slug"
)

var every = []Kind{KindText, KindNumber, KindBoolean, KindDate, KindTime, KindMoment, KindUUID, KindJSON, KindBytes, KindOwn}

// Generators are every one there is, in the order a list of them has.
var Generators = generators()

func generators() []Info {
	text := []Kind{KindText}
	out := []Info{
		{ID: genFixed, Label: "Fixed value", Kinds: every, Settings: SettingsValue},
		{ID: genList, Label: "One of a list", Kinds: every, Settings: SettingsChoices},
		{ID: genNumber, Label: "Number in a range", Kinds: []Kind{KindNumber, KindText}, Settings: SettingsNumbers},
		{ID: genPrice, Label: "Price", Kinds: []Kind{KindNumber, KindText}, Settings: SettingsNumbers},
		{ID: genSequence, Label: "Sequence", Kinds: []Kind{KindNumber, KindText}, Settings: SettingsSequence},
		{ID: genPosition, Label: "Position in its parent: 1, 2, 3", Kinds: []Kind{KindNumber}},
		{ID: genBoolean, Label: "True or false", Kinds: []Kind{KindBoolean, KindNumber}},
		{ID: genDate, Label: "Date in a range", Kinds: []Kind{KindDate, KindMoment, KindText}, Settings: SettingsDates},
		{ID: genMoment, Label: "Date and time in a range", Kinds: []Kind{KindMoment, KindText, KindNumber}, Settings: SettingsDates},
		{ID: genTime, Label: "Time of day", Kinds: []Kind{KindTime, KindText}, Settings: SettingsDates},
		{ID: genLater, Label: "After another column", Kinds: []Kind{KindDate, KindMoment, KindNumber}},
		{ID: genPattern, Label: "Pattern", Kinds: text, Settings: SettingsPattern},
		{ID: genWords, Label: "Text", Kinds: text, Settings: SettingsWords},
		{ID: genTitle, Label: "Title", Kinds: text},
		{ID: genColumn, Label: "A column of another table", Kinds: every, Settings: SettingsColumn},
		{ID: genKey, Label: "Rows of the parent", Kinds: every, Settings: SettingsParents},
		{ID: genUUID, Label: "UUID", Kinds: []Kind{KindUUID, KindText, KindBytes}},
		{ID: genJSON, Label: "JSON", Kinds: []Kind{KindJSON, KindText}},
		{ID: genBytes, Label: "Random bytes", Kinds: []Kind{KindBytes}},
		{ID: genOwn, Label: "A value of its type", Kinds: []Kind{KindOwn}},
		{ID: "latitude", Label: "Latitude", Kinds: []Kind{KindNumber, KindText}},
		{ID: "longitude", Label: "Longitude", Kinds: []Kind{KindNumber, KindText}},
	}
	for _, id := range textOrder {
		out = append(out, Info{ID: id, Label: textLabels[id], Kinds: text})
	}
	out = append(out,
		Info{ID: genDefault, Label: "The column's default", Kinds: every},
		Info{ID: genNull, Label: "NULL", Kinds: every},
	)
	for i := range out {
		out[i].Version = 1
	}
	return out
}

func infoOf(id string) (Info, bool) {
	i := slices.IndexFunc(Generators, func(g Info) bool { return g.ID == id })
	if i < 0 {
		return Info{}, false
	}
	return Generators[i], true
}

// Problem is why a column or a count cannot be filled as it is planned, and the ways on.
type Problem struct {
	Message string
	// Setting names the generator's field the message is of.
	Setting string
	// Most is the count that would do, zero where no other does.
	Most uint64
	// AddTable is a parent that would do once it is filled too.
	AddTable string
	// Generators would do in its place.
	Generators []string
}

func (p *Problem) Error() string { return p.Message }

func setting(name, format string, args ...any) *Problem {
	return &Problem{Setting: name, Message: fmt.Sprintf(format, args...)}
}

func problem(format string, args ...any) *Problem {
	return &Problem{Message: fmt.Sprintf(format, args...)}
}

// Error is a recipe no plan can be made of.
type Error struct{ reason string }

func (e *Error) Error() string { return e.reason }

func planError(format string, args ...any) error { return &Error{reason: fmt.Sprintf(format, args...)} }
