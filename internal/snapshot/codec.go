package snapshot

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var errText = errors.New("text is a string, or a list of its lines")

// Error is a file that is not read as a snapshot.
type Error struct {
	// Line counts from 1, or is 0 where the problem has no place in the file.
	Line    int
	Message string
	// Newer is a file of a format a later version of the app writes.
	Newer bool
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Message)
	}
	return e.Message
}

// The words of a file's kinds and modes.
var (
	tableKinds      = []string{"table", "partitioned_table", "foreign_table"}
	viewKinds       = []string{"view", "materialized_view"}
	constraintKinds = []string{"primary_key", "unique", "foreign_key", "check", "exclusion"}
	routineKinds    = []string{"function", "procedure", "aggregate", "window", "package"}
	modes           = []string{"", "out", "inout"}
)

// Encode writes f in the order the format keeps: its objects by name, an object's keys, indexes, and triggers by
// kind and name, and its columns as the table has them, one property a line. The same structure is the same bytes.
func Encode(f *File) ([]byte, error) {
	f = f.sorted()
	f.Format = Format
	f.Taken = f.Taken.UTC().Truncate(time.Second)
	if err := f.check(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.MarshalWrite(&out, f, jsontext.Multiline(true), jsontext.WithIndent("  ")); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// Same reports two files of one structure, whenever and by whichever version of the app each was written.
func Same(a, b *File) bool {
	a, b = a.sorted(), b.sorted()
	for _, f := range []*File{a, b} {
		f.Format, f.Taken, f.SavedBy = Format, time.Time{}, ""
	}
	one, err := json.Marshal(a)
	if err != nil {
		return false
	}
	two, err := json.Marshal(b)
	return err == nil && bytes.Equal(one, two)
}

// Decode reads a file of any format up to Format. What is not one whole snapshot is an *Error: text cut short, a key
// the format does not have, a key or a name given twice, a word for a kind it does not know.
func Decode(text []byte) (*File, error) {
	switch {
	case len(text) > MaxSize:
		return nil, &Error{Message: fmt.Sprintf("the file is larger than %d MB", MaxSize>>20)}
	case !utf8.Valid(text):
		return nil, &Error{Message: "the file is not UTF-8 text"}
	}
	text = bytes.TrimPrefix(text, []byte("\uFEFF"))
	// The format is read before the rest: a newer one's other keys mean nothing here.
	var head struct {
		Format *int `json:"dbselect_schema_snapshot"`
	}
	if err := json.Unmarshal(text, &head); err != nil {
		return nil, explained(text, err)
	}
	switch {
	case head.Format == nil:
		return nil, &Error{Message: "it has no dbselect_schema_snapshot key, so it is not a schema snapshot of dbSelect's"}
	case *head.Format > Format:
		return nil, &Error{Newer: true, Message: fmt.Sprintf("it is format %d, and this version reads up to format %d", *head.Format, Format)}
	case *head.Format < 1:
		return nil, &Error{Message: fmt.Sprintf("there is no format %d", *head.Format)}
	}
	f := &File{}
	if err := json.Unmarshal(text, f, json.RejectUnknownMembers(true)); err != nil {
		return nil, explained(text, err)
	}
	if err := f.check(); err != nil {
		return nil, &Error{Message: err.Error()}
	}
	return f, nil
}

// explained is a decoder's error in words, with its line.
func explained(text []byte, err error) error {
	var offset int64
	var at jsontext.Pointer
	message := err.Error()
	var syntactic *jsontext.SyntacticError
	var semantic *json.SemanticError
	switch {
	case errors.As(err, &syntactic):
		offset, at = syntactic.ByteOffset, syntactic.JSONPointer
		message = syntactic.Err.Error()
	case errors.As(err, &semantic):
		offset, at = semantic.ByteOffset, semantic.JSONPointer
		if semantic.Err != nil {
			message = semantic.Err.Error()
		} else {
			message = "a value of another kind is expected"
		}
	}
	key := at.LastToken()
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return &Error{Message: "the file is cut short"}
	case errors.Is(err, json.ErrUnknownName):
		message = "unknown key " + key
	case errors.Is(err, jsontext.ErrDuplicateName):
		message = "the key " + key + " is given twice"
	case semantic != nil && key != "":
		message = key + ": " + message
	}
	offset = min(max(offset, 0), int64(len(text)))
	// An unmarshaler's offset is before the white space its value follows.
	for offset < int64(len(text)) && strings.IndexByte(" \t\r\n,:", text[offset]) >= 0 {
		offset++
	}
	return &Error{Line: 1 + bytes.Count(text[:offset], []byte("\n")), Message: message}
}

func (f *File) sorted() *File {
	out := *f
	relations := func(in []Relation) []Relation {
		in = slices.Clone(in)
		for i := range in {
			in[i].Constraints = slices.Clone(in[i].Constraints)
			slices.SortStableFunc(in[i].Constraints, func(a, b Constraint) int {
				return compare(slices.Index(constraintKinds, a.Kind)-slices.Index(constraintKinds, b.Kind), a.Name, b.Name, string(a.Definition), string(b.Definition))
			})
			in[i].Indexes = slices.Clone(in[i].Indexes)
			slices.SortStableFunc(in[i].Indexes, func(a, b Index) int { return strings.Compare(a.Name, b.Name) })
			in[i].Triggers = slices.Clone(in[i].Triggers)
			slices.SortStableFunc(in[i].Triggers, func(a, b Trigger) int { return strings.Compare(a.Name, b.Name) })
		}
		slices.SortStableFunc(in, func(a, b Relation) int { return strings.Compare(a.Name, b.Name) })
		return in
	}
	out.Tables, out.Views = relations(f.Tables), relations(f.Views)
	out.Unread = slices.Clone(f.Unread)
	slices.SortStableFunc(out.Unread, func(a, b Gap) int { return compare(0, a.Kind, b.Kind, a.Name, b.Name, a.Part, b.Part) })
	out.Sequences = slices.Clone(f.Sequences)
	slices.SortStableFunc(out.Sequences, func(a, b Sequence) int { return strings.Compare(a.Name, b.Name) })
	out.Enums = slices.Clone(f.Enums)
	slices.SortStableFunc(out.Enums, func(a, b Enum) int { return strings.Compare(a.Name, b.Name) })
	out.Routines = slices.Clone(f.Routines)
	slices.SortStableFunc(out.Routines, func(a, b Routine) int { return compare(0, a.Name, b.Name, a.Kind, b.Kind, a.ID, b.ID) })
	return &out
}

// compare is first where it is not zero, else the first pair of texts that differs.
func compare(first int, pairs ...string) int {
	for i := 0; first == 0 && i < len(pairs); i += 2 {
		first = strings.Compare(pairs[i], pairs[i+1])
	}
	return first
}

// check is what the types cannot say of a snapshot: every object has a name and a kind the format knows, and no two
// of a kind share a name.
func (f *File) check() error {
	if f.Engine == "" {
		return errors.New("it does not say which database it is of")
	}
	if f.Schema == "" {
		return errors.New("it does not name its schema")
	}
	if f.Taken.IsZero() {
		return errors.New("it does not say when it was taken")
	}
	seen := map[string]bool{}
	once := func(space, name, what string) error {
		if name == "" {
			return fmt.Errorf("%s has no name", what)
		}
		if seen[space+"\x00"+name] {
			return fmt.Errorf("%s %s is in it twice", what, name)
		}
		seen[space+"\x00"+name] = true
		return nil
	}
	for _, list := range []struct {
		what      string
		kinds     []string
		relations []Relation
	}{{"a table", tableKinds, f.Tables}, {"a view", viewKinds, f.Views}} {
		for i := range list.relations {
			r := &list.relations[i]
			if err := once("relation", r.Name, list.what); err != nil {
				return err
			}
			if !slices.Contains(list.kinds, r.Kind) {
				return fmt.Errorf("%s %s is of no kind the format has: %q", list.what, r.Name, r.Kind)
			}
			if err := r.check(); err != nil {
				return fmt.Errorf("%s: %w", r.Name, err)
			}
		}
	}
	for _, s := range f.Sequences {
		if err := once("sequence", s.Name, "a sequence"); err != nil {
			return err
		}
	}
	for _, e := range f.Enums {
		if err := once("enum", e.Name, "an enum type"); err != nil {
			return err
		}
	}
	for _, r := range f.Routines {
		if r.Name == "" {
			return errors.New("a routine has no name")
		}
		if err := once("routine", r.ID, "a routine"); err != nil {
			return err
		}
		if !slices.Contains(routineKinds, r.Kind) {
			return fmt.Errorf("the routine %s is of no kind the format has: %q", r.Name, r.Kind)
		}
		for _, a := range r.Arguments {
			if !slices.Contains(modes, a.Mode) {
				return fmt.Errorf("the routine %s has an argument of no mode the format has: %q", r.Name, a.Mode)
			}
		}
	}
	for _, g := range f.Unread {
		if g.Kind == "" || g.Name == "" {
			return errors.New("a thing it could not read has no kind or no name")
		}
	}
	return nil
}

func (r *Relation) check() error {
	columns := map[string]bool{}
	for _, c := range r.Columns {
		switch {
		case c.Name == "":
			return errors.New("a column has no name")
		case columns[c.Name]:
			return fmt.Errorf("the column %s is in it twice", c.Name)
		}
		columns[c.Name] = true
	}
	for _, c := range r.Constraints {
		if !slices.Contains(constraintKinds, c.Kind) {
			return fmt.Errorf("the constraint %s is of no kind the format has: %q", c.Name, c.Kind)
		}
		if (c.Kind == "foreign_key") != (c.References != nil) {
			return fmt.Errorf("a foreign key, and nothing else, has references: %s", c.Name)
		}
	}
	for _, i := range r.Indexes {
		if i.Name == "" && !i.Primary {
			return errors.New("an index has no name")
		}
	}
	for _, t := range r.Triggers {
		if t.Name == "" {
			return errors.New("a trigger has no name")
		}
	}
	return nil
}
