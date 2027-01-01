// Package snapshot is the schema snapshot's file: one schema's structure as JSON, with no row, host, or login. The
// format is a contract with every file written, so its types are its own, and every format is read for good.
package snapshot

import (
	"encoding/json/jsontext"
	"strings"
	"time"
)

const (
	// Format is what Encode writes. A key added, or a word a catalog reader changes, is a new format, and Decode
	// brings an older file up to it.
	Format = 1
	// MaxSize is the largest file read, in bytes.
	MaxSize = 64 << 20
	// Extension ends the name a file is offered under.
	Extension = ".schema.json"
)

// File is one schema. A property that is empty, false, or none is left out of the text.
type File struct {
	// Format is first, and its key is what tells a snapshot from other JSON.
	Format int `json:"dbselect_schema_snapshot"`
	// Engine is the database's word in dbSelect's config file.
	Engine        string `json:"engine"`
	ServerVersion string `json:"server_version,omitempty"`
	Schema        string `json:"schema"`
	// Taken and SavedBy, the app's version, say nothing of the structure: Same passes over both.
	Taken   time.Time `json:"taken"`
	SavedBy string    `json:"saved_by,omitempty"`
	// LeavesOut is for whoever reads the file.
	LeavesOut []string `json:"leaves_out,omitempty"`
	// Unread is what the login could not read, which a compare takes as unknown and never as absent.
	Unread    []Gap      `json:"unread,omitempty"`
	Tables    []Relation `json:"tables,omitempty"`
	Views     []Relation `json:"views,omitempty"`
	Sequences []Sequence `json:"sequences,omitempty"`
	Enums     []Enum     `json:"enums,omitempty"`
	Routines  []Routine  `json:"routines,omitempty"`
}

// Gap is one thing the file does not hold: all of an object, or a part of it.
type Gap struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Part string `json:"part,omitempty"`
}

// Relation is a table or a view.
type Relation struct {
	Name        string       `json:"name"`
	Kind        string       `json:"kind"`
	Comment     Text         `json:"comment,omitempty"`
	Columns     []Column     `json:"columns,omitempty"`
	PrimaryKey  []string     `json:"primary_key,omitempty"`
	Constraints []Constraint `json:"constraints,omitempty"`
	Indexes     []Index      `json:"indexes,omitempty"`
	Triggers    []Trigger    `json:"triggers,omitempty"`
	// Options are what the relation is made with beside its columns and keys, and AccessMethod is PostgreSQL's.
	Options      string `json:"options,omitempty"`
	AccessMethod string `json:"access_method,omitempty"`
	// Query is a view's, and ViewColumns the names it gives its columns apart from it.
	Query       Text     `json:"query,omitempty"`
	ViewColumns []string `json:"view_columns,omitempty"`
	// PartitionOf, Inherits, and HistoryOf are the tables it has its columns from.
	PartitionOf string   `json:"partition_of,omitempty"`
	Inherits    []string `json:"inherits,omitempty"`
	HistoryOf   string   `json:"history_of,omitempty"`
	// Definition is the CREATE statement, where the file's other properties do not say all of it.
	Definition Text `json:"definition,omitempty"`
}

type Column struct {
	Name string `json:"name"`
	// Type is empty for a SQLite column of none.
	Type     string `json:"type,omitempty"`
	Nullable bool   `json:"nullable,omitzero"`
	Default  Text   `json:"default,omitempty"`
	// DefaultName is the constraint that is the default, on SQL Server.
	DefaultName string   `json:"default_name,omitempty"`
	Identity    string   `json:"identity,omitempty"`
	Generated   Text     `json:"generated,omitempty"`
	EnumLabels  []string `json:"enum_labels,omitempty"`
	Comment     Text     `json:"comment,omitempty"`
	// Collation is the clause after the type that gives the column another than its table's or its database's, and Beyond
	// what the column has that nothing else here says.
	Collation string `json:"collation,omitempty"`
	Beyond    string `json:"beyond,omitempty"`
	// Invisible is a column that a SELECT * leaves out, on Oracle.
	Invisible bool `json:"invisible,omitzero"`
}

type Constraint struct {
	Name       string     `json:"name,omitempty"`
	Kind       string     `json:"kind"`
	Columns    []string   `json:"columns,omitempty"`
	References *Reference `json:"references,omitempty"`
	OnDelete   string     `json:"on_delete,omitempty"`
	OnUpdate   string     `json:"on_update,omitempty"`
	Check      Text       `json:"check,omitempty"`
	Definition Text       `json:"definition,omitempty"`
	// Beyond are its clauses that only the definition says too.
	Beyond string `json:"beyond,omitempty"`
}

type Reference struct {
	Schema  string   `json:"schema,omitempty"`
	Table   string   `json:"table"`
	Columns []string `json:"columns,omitempty"`
}

type Index struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns,omitempty"`
	Unique     bool     `json:"unique,omitzero"`
	Primary    bool     `json:"primary,omitzero"`
	Method     string   `json:"method,omitempty"`
	Definition Text     `json:"definition,omitempty"`
	Include    []string `json:"include,omitempty"`
	// Settings are what a compare leaves alone and a change that makes the index again keeps: its options as SQL Server's
	// WITH takes each, where it is stored, and DISABLED.
	Settings []string `json:"settings,omitempty"`
}

type Trigger struct {
	Name       string `json:"name"`
	Disabled   bool   `json:"disabled,omitzero"`
	Definition Text   `json:"definition,omitempty"`
}

// Sequence is a sequence's settings, each number as decimal text: they outgrow JSON's.
type Sequence struct {
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Start     string `json:"start,omitempty"`
	Increment string `json:"increment,omitempty"`
	Min       string `json:"min,omitempty"`
	Max       string `json:"max,omitempty"`
	Cache     string `json:"cache,omitempty"`
	Cycle     bool   `json:"cycle,omitzero"`
	// OwnedBy is the column it belongs to, as schema.table.column.
	OwnedBy string `json:"owned_by,omitempty"`
}

type Enum struct {
	Name   string   `json:"name"`
	Labels []string `json:"labels,omitempty"`
}

// Routine is a function, a procedure, or a package.
type Routine struct {
	// ID tells an overload from the others of its name.
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Arguments []Argument `json:"arguments,omitempty"`
	Returns   string     `json:"returns,omitempty"`
	Language  string     `json:"language,omitempty"`
	// Extension is the PostgreSQL extension that made it.
	Extension string `json:"extension,omitempty"`
	Comment   Text   `json:"comment,omitempty"`
	Source    Text   `json:"source,omitempty"`
	// Body is a package's.
	Body Text `json:"body,omitempty"`
}

type Argument struct {
	Name string `json:"name,omitempty"`
	Mode string `json:"mode,omitempty"`
	Type string `json:"type"`
	// Optional is an argument a call may leave out, and Default its default where the database says it.
	Optional bool `json:"optional,omitzero"`
	Default  Text `json:"default,omitempty"`
	Variadic bool `json:"variadic,omitzero"`
}

// Text is text of any length: in the file a string, or the list of its lines where it has more than one.
type Text string

func (t Text) MarshalJSONTo(out *jsontext.Encoder) error {
	if !strings.Contains(string(t), "\n") {
		return out.WriteToken(jsontext.String(string(t)))
	}
	if err := out.WriteToken(jsontext.BeginArray); err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(t), "\n") {
		if err := out.WriteToken(jsontext.String(line)); err != nil {
			return err
		}
	}
	return out.WriteToken(jsontext.EndArray)
}

func (t *Text) UnmarshalJSONFrom(in *jsontext.Decoder) error {
	read := func() (string, error) {
		token, err := in.ReadToken()
		if err != nil {
			return "", err
		}
		if token.Kind() != '"' {
			return "", errText
		}
		return token.String(), nil
	}
	if in.PeekKind() != '[' {
		line, err := read()
		*t = Text(line)
		return err
	}
	if _, err := in.ReadToken(); err != nil {
		return err
	}
	var lines []string
	for in.PeekKind() != ']' {
		line, err := read()
		if err != nil {
			return err
		}
		lines = append(lines, line)
	}
	if _, err := in.ReadToken(); err != nil {
		return err
	}
	*t = Text(strings.Join(lines, "\n"))
	return nil
}
