package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// SnapshotWords is what a schema snapshot must know of an engine beyond its catalog.
type SnapshotWords struct {
	// Syntax divides the engine's SQL.
	Syntax sqlsplit.Syntax
	// LeavesOut are the kinds of thing its catalog does not give, in words.
	LeavesOut []string
	// Definition is a relation's definition as a file holds it: without what changes when no structure does, or
	// names a login, and empty where the file's other properties say all of it. Nil keeps every one.
	Definition func(r *dbselectv1.RelationDetails) string
	// Major is how many of a version's numbers are its major one: 2 for MySQL's 8.4. 0 is an engine whose versions
	// write SQL alike.
	Major int
}

// Snapshotter is an engine whose schemas are saved to a file and compared with one.
type Snapshotter interface {
	DB
	SchemaComparer
	SnapshotWords() SnapshotWords
}

var (
	relationWords = map[dbselectv1.RelationKind]string{
		dbselectv1.RelationKind_RELATION_KIND_TABLE:             "table",
		dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE: "partitioned_table",
		dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:     "foreign_table",
		dbselectv1.RelationKind_RELATION_KIND_VIEW:              "view",
		dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW: "materialized_view",
	}
	keyWords = map[dbselectv1.ConstraintKind]string{
		dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY: "primary_key",
		dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:      "unique",
		dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:       "check",
		dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY: "foreign_key",
		dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:   "exclusion",
	}
	routineWords = map[dbselectv1.RoutineKind]string{
		dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION:  "function",
		dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE: "procedure",
		dbselectv1.RoutineKind_ROUTINE_KIND_AGGREGATE: "aggregate",
		dbselectv1.RoutineKind_ROUTINE_KIND_WINDOW:    "window",
		dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE:   "package",
	}
	modeWords = map[dbselectv1.ArgumentMode]string{
		dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT:   "out",
		dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT: "inout",
	}
)

// kindOf is the kind a word names.
func kindOf[K comparable](words map[K]string, word string) K {
	for kind, w := range words {
		if w == word {
			return kind
		}
	}
	var none K
	return none
}

// TakeSnapshot reads a schema for a file: its tables, views, sequences, enum types, and routines, all the catalog
// gives of each. What the database refuses the login is named in Unread, and any other failure is the error.
func TakeSnapshot(ctx context.Context, db Snapshotter, schema string, taken time.Time, savedBy string) (*snapshot.File, error) {
	info, words := db.Info(), db.SnapshotWords()
	schemas, err := db.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(schemas, func(s *dbselectv1.Schema) bool { return s.GetName() == schema })
	if i < 0 {
		return nil, fmt.Errorf("%w: %s", ErrSchemaNotFound, schema)
	}
	listed := schemas[i]
	f := &snapshot.File{
		Format: snapshot.Format, Engine: Name(info.Engine), ServerVersion: info.ServerVersion, Schema: schema,
		Taken: taken, SavedBy: savedBy, LeavesOut: words.LeavesOut,
	}
	var mu sync.Mutex
	unread := func(err error, kind, name, part string) error {
		if err != nil && (ctx.Err() != nil || db.Describe(err) == nil) {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		f.Unread = append(f.Unread, snapshot.Gap{Kind: kind, Name: name, Part: part})
		return nil
	}
	kinds := map[string]string{}
	for _, r := range listed.GetRelations() {
		kinds[r.GetName()] = strings.ReplaceAll(relationWords[r.GetKind()], "_", " ")
	}
	read, err := ReadListed(ctx, db, listed, func(name string, err error) error {
		if err == nil {
			return nil
		}
		return unread(err, cmp.Or(kinds[name], "sequence"), name, "")
	})
	if err != nil {
		return nil, err
	}
	printed(db, read)
	g, gctx := crash.WithContext(ctx)
	g.SetLimit(readers)
	for _, r := range read.Relations {
		if !r.GetDefinitionDeferred() {
			continue
		}
		g.Go(func() error {
			definition, err := Definition(gctx, db, schema, r.GetName())
			if err != nil || definition == "" {
				return unread(err, kinds[r.GetName()], r.GetName(), "definition")
			}
			r.SetDefinition(definition)
			return nil
		})
	}
	var routines []*dbselectv1.RoutineDetails
	if reader, ok := db.(RoutineReader); ok {
		g.Go(func() (err error) {
			if routines, err = reader.Routines(gctx, schema); err != nil {
				return unread(err, "routines of", schema, "")
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for _, r := range read.Relations {
		saved := relationFile(r, words)
		kind := kinds[r.GetName()]
		switch {
		case r.GetUnreadable() != "":
			_ = unread(nil, kind, r.GetName(), "")
			continue
		case isTable(r):
			f.Tables = append(f.Tables, saved)
		case saved.Query == "" && saved.Definition == "":
			_ = unread(nil, kind, r.GetName(), "query")
			fallthrough
		default:
			f.Views = append(f.Views, saved)
		}
		for _, t := range r.GetTriggers() {
			if strings.TrimSpace(t.GetDefinition()) == "" {
				_ = unread(nil, "trigger", r.GetName()+"."+t.GetName(), "definition")
			}
		}
	}
	for _, s := range read.Sequences {
		f.Sequences = append(f.Sequences, snapshot.Sequence{
			Name: s.GetName(), Type: s.GetDataType(), Start: s.GetStartValue(), Increment: s.GetIncrement(),
			Min: s.GetMinValue(), Max: s.GetMaxValue(), Cache: s.GetCache(), Cycle: s.GetCycle(), OwnedBy: s.GetOwnedBy(),
		})
	}
	for _, e := range listed.GetEnumTypes() {
		f.Enums = append(f.Enums, snapshot.Enum{Name: e.GetName(), Labels: e.GetLabels()})
	}
	for _, r := range routines {
		saved := routineFile(r)
		// No login reads an aggregate's: it is among what LeavesOut says.
		if saved.Source == "" && r.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_AGGREGATE {
			_ = unread(nil, saved.Kind, r.GetId(), "source")
		}
		if hiddenBody(r) != "" {
			_ = unread(nil, saved.Kind, r.GetId(), "body")
		}
		f.Routines = append(f.Routines, saved)
	}
	return f, nil
}

func relationFile(r *dbselectv1.RelationDetails, words SnapshotWords) snapshot.Relation {
	definition := r.GetDefinition()
	if words.Definition != nil {
		definition = words.Definition(r)
	}
	out := snapshot.Relation{
		Name: r.GetName(), Kind: relationWords[r.GetKind()], Comment: snapshot.Text(r.GetComment()), PrimaryKey: r.GetPrimaryKey(),
		Options: r.GetOptions(), AccessMethod: r.GetAccessMethod(), Query: snapshot.Text(r.GetViewQuery()), Definition: snapshot.Text(definition),
		ViewColumns: r.GetViewColumns(), PartitionOf: r.GetPartitionOf(), Inherits: r.GetInherits(), HistoryOf: r.GetHistoryOf(),
	}
	for _, c := range r.GetColumns() {
		out.Columns = append(out.Columns, snapshot.Column{
			Name: c.GetName(), Type: c.GetDataType(), Nullable: c.GetNullable(), Default: snapshot.Text(c.GetDefaultValue()), DefaultName: c.GetDefaultName(),
			Identity: c.GetIdentity(), Generated: snapshot.Text(c.GetGenerated()), EnumLabels: c.GetEnumLabels(), Comment: snapshot.Text(c.GetComment()),
			Collation: c.GetCollation(), Beyond: c.GetBeyond(), Invisible: c.GetInvisible(),
		})
	}
	for _, c := range r.GetConstraints() {
		saved := snapshot.Constraint{
			Name: c.GetName(), Kind: keyWords[c.GetKind()], Columns: c.GetColumns(), OnDelete: c.GetOnDelete(), OnUpdate: c.GetOnUpdate(),
			Check: snapshot.Text(c.GetCheck()), Definition: snapshot.Text(c.GetDefinition()), Beyond: c.GetBeyond(),
		}
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			saved.References = &snapshot.Reference{Schema: c.GetReferencedSchema(), Table: c.GetReferencedTable(), Columns: c.GetReferencedColumns()}
		}
		out.Constraints = append(out.Constraints, saved)
	}
	for _, i := range r.GetIndexes() {
		out.Indexes = append(out.Indexes, snapshot.Index{
			Name: i.GetName(), Columns: i.GetColumns(), Unique: i.GetUnique(), Primary: i.GetPrimary(), Method: i.GetMethod(), Definition: snapshot.Text(i.GetDefinition()), Include: i.GetInclude(),
			Settings: i.GetSettings(),
		})
	}
	for _, t := range r.GetTriggers() {
		out.Triggers = append(out.Triggers, snapshot.Trigger{Name: t.GetName(), Disabled: !t.GetEnabled(), Definition: snapshot.Text(t.GetDefinition())})
	}
	return out
}

func routineFile(r *dbselectv1.RoutineDetails) snapshot.Routine {
	out := snapshot.Routine{
		ID: r.GetId(), Name: r.GetName(), Kind: routineWords[r.GetKind()], Returns: r.GetReturnType(), Language: r.GetLanguage(), Extension: r.GetExtension(),
		Comment: snapshot.Text(r.GetComment()), Source: snapshot.Text(r.GetSource()), Body: snapshot.Text(r.GetBody()),
	}
	for _, a := range r.GetArguments() {
		out.Arguments = append(out.Arguments, snapshot.Argument{
			Name: a.GetName(), Mode: modeWords[a.GetMode()], Type: a.GetDataType(), Optional: a.GetHasDefault(), Default: snapshot.Text(a.GetDefaultValue()), Variadic: a.GetVariadic(),
		})
	}
	return out
}

// ReadSnapshot is a file's schema as a compare reads a database's.
func ReadSnapshot(f *snapshot.File) *SchemaSnapshot {
	out := &SchemaSnapshot{Schema: f.Schema}
	for _, r := range slices.Concat(f.Tables, f.Views) {
		out.Relations = append(out.Relations, relationOf(f.Schema, r))
	}
	for _, s := range f.Sequences {
		out.Sequences = append(out.Sequences, dbselectv1.SequenceDetails_builder{
			Schema: new(f.Schema), Name: new(s.Name), DataType: new(s.Type), StartValue: new(s.Start), Increment: new(s.Increment),
			MinValue: new(s.Min), MaxValue: new(s.Max), Cache: new(s.Cache), Cycle: new(s.Cycle), OwnedBy: new(s.OwnedBy),
		}.Build())
	}
	for _, e := range f.Enums {
		out.Enums = append(out.Enums, dbselectv1.EnumType_builder{Name: new(e.Name), Labels: e.Labels}.Build())
	}
	for _, r := range f.Routines {
		out.Routines = append(out.Routines, routineOf(f, r))
	}
	return out
}

func routineOf(f *snapshot.File, r snapshot.Routine) *dbselectv1.RoutineDetails {
	out := dbselectv1.RoutineDetails_builder{
		Id: new(r.ID), Schema: new(f.Schema), Name: new(r.Name), Kind: kindOf(routineWords, r.Kind).Enum(), ReturnType: new(r.Returns), Language: new(r.Language),
		Extension: new(r.Extension), Comment: new(string(r.Comment)), Source: new(string(r.Source)), Body: new(string(r.Body)),
	}.Build()
	for _, a := range r.Arguments {
		mode := dbselectv1.ArgumentMode_ARGUMENT_MODE_IN
		if a.Mode != "" {
			mode = kindOf(modeWords, a.Mode)
		}
		out.SetArguments(append(out.GetArguments(), dbselectv1.RoutineArgument_builder{
			Name: new(a.Name), Mode: mode.Enum(), DataType: new(a.Type), HasDefault: new(a.Optional), DefaultValue: new(string(a.Default)), Variadic: new(a.Variadic),
		}.Build()))
	}
	unread := func(part string) string {
		if slices.ContainsFunc(f.Unread, func(g snapshot.Gap) bool { return g.Kind == r.Kind && g.Name == r.ID && g.Part == part }) {
			return "it was not read when the snapshot was taken"
		}
		return ""
	}
	out.SetUnreadable(unread("source"))
	if out.SetBodyUnreadable(unread("body")); out.GetBodyUnreadable() == "" && out.GetBody() == "" {
		out.SetBodyUnreadable(NoPackageBody)
	}
	return out
}

func relationOf(schema string, r snapshot.Relation) *dbselectv1.RelationDetails {
	out := dbselectv1.RelationDetails_builder{
		Schema: new(schema), Name: new(r.Name), Kind: kindOf(relationWords, r.Kind).Enum(), Comment: new(string(r.Comment)), PrimaryKey: r.PrimaryKey,
		Options: new(r.Options), AccessMethod: new(r.AccessMethod), ViewQuery: new(string(r.Query)), Definition: new(string(r.Definition)),
		ViewColumns: r.ViewColumns, PartitionOf: new(r.PartitionOf), Inherits: r.Inherits, HistoryOf: new(r.HistoryOf),
	}.Build()
	for i, c := range r.Columns {
		out.SetColumns(append(out.GetColumns(), dbselectv1.ColumnDetails_builder{
			Name: new(c.Name), Ordinal: new(uint32(i + 1)), DataType: new(c.Type), Nullable: new(c.Nullable), DefaultValue: new(string(c.Default)), DefaultName: new(c.DefaultName),
			Identity: new(c.Identity), Generated: new(string(c.Generated)), EnumLabels: c.EnumLabels, Comment: new(string(c.Comment)), PrimaryKey: new(slices.Contains(r.PrimaryKey, c.Name)),
			Collation: new(c.Collation), Beyond: new(c.Beyond), Invisible: new(c.Invisible),
		}.Build()))
	}
	for _, c := range r.Constraints {
		made := dbselectv1.Constraint_builder{
			Name: new(c.Name), Kind: kindOf(keyWords, c.Kind).Enum(), Columns: c.Columns, OnDelete: new(c.OnDelete), OnUpdate: new(c.OnUpdate),
			Check: new(string(c.Check)), Definition: new(string(c.Definition)), Beyond: new(c.Beyond),
		}.Build()
		if c.References != nil {
			made.SetReferencedSchema(c.References.Schema)
			made.SetReferencedTable(c.References.Table)
			made.SetReferencedColumns(c.References.Columns)
		}
		out.SetConstraints(append(out.GetConstraints(), made))
	}
	for _, i := range r.Indexes {
		out.SetIndexes(append(out.GetIndexes(), dbselectv1.Index_builder{
			Name: new(i.Name), Columns: i.Columns, Unique: new(i.Unique), Primary: new(i.Primary), Method: new(i.Method), Definition: new(string(i.Definition)), Include: i.Include,
			Settings: i.Settings,
		}.Build()))
	}
	for _, t := range r.Triggers {
		out.SetTriggers(append(out.GetTriggers(), dbselectv1.Trigger_builder{Name: new(t.Name), Enabled: new(!t.Disabled), Definition: new(string(t.Definition))}.Build()))
	}
	return out
}

// Contents counts what a snapshot holds.
func Contents(f *snapshot.File) *dbselectv1.SnapshotContents {
	var keys, indexes, triggers int
	for _, r := range slices.Concat(f.Tables, f.Views) {
		details := relationOf(f.Schema, r)
		for _, c := range r.Constraints {
			if c.Kind == "primary_key" || c.Kind == "unique" || c.Kind == "foreign_key" {
				keys++
			}
		}
		indexes += len((&comparer{}).indexes(details))
		triggers += len(r.Triggers)
	}
	return dbselectv1.SnapshotContents_builder{
		Tables: new(uint32(len(f.Tables))), Views: new(uint32(len(f.Views))), Keys: new(uint32(keys)), Indexes: new(uint32(indexes)), Triggers: new(uint32(triggers)),
		Sequences: new(uint32(len(f.Sequences))), Enums: new(uint32(len(f.Enums))), Routines: new(uint32(len(f.Routines))), Unread: gaps(f), LeavesOut: f.LeavesOut,
	}.Build()
}

func gaps(f *snapshot.File) []*dbselectv1.SnapshotGap {
	out := make([]*dbselectv1.SnapshotGap, len(f.Unread))
	for i, g := range f.Unread {
		out[i] = dbselectv1.SnapshotGap_builder{Kind: new(g.Kind), Name: new(g.Name), Part: new(g.Part)}.Build()
	}
	return out
}

// SnapshotHead is what a snapshot says of itself, beside a schema of version's server.
func SnapshotHead(f *snapshot.File, engineName, version string, words SnapshotWords) *dbselectv1.SnapshotHead {
	other := words.Major > 0 && f.ServerVersion != "" && version != "" && VersionNumbers(f.ServerVersion, words.Major) != VersionNumbers(version, words.Major)
	database, _ := ByName(f.Engine)
	return dbselectv1.SnapshotHead_builder{
		Engine: new(engineName), Database: database.Enum(), ServerVersion: new(f.ServerVersion), Schema: new(f.Schema), TakenTime: timestamppb.New(f.Taken), OtherVersion: new(other), Unread: gaps(f),
	}.Build()
}

var versionNumber = regexp.MustCompile(`\d+`)

// VersionNumbers is the first numbers of a version.
func VersionNumbers(version string, numbers int) string {
	return strings.Join(versionNumber.FindAllString(version, numbers), ".")
}

// CompareSnapshot compares a file's schema with a database's, the file the source. What the file says it did not read
// is taken out of both, never a difference, and named where the target has it. SQL the file supplies is held to the
// place it stands in: a change that would run more than that is left to be made by hand.
func CompareSnapshot(source *snapshot.File, target *SchemaSnapshot, c Comparison, words SnapshotWords, held FileWords) (differences []*dbselectv1.SchemaDifference, absent []*dbselectv1.SchemaFileAbsence, uncompared []*dbselectv1.UncomparedRoutine) {
	from, to := ReadSnapshot(source), cloneSchema(target)
	absent = unread(source, from, to)
	return compareHeld(from, to, c, words, held), absent, UncomparedRoutines(from, to)
}

// CompareSnapshots compares two files' schemas as CompareSnapshot does. What either did not read is taken out of both,
// and named by the side whose file lacks it.
func CompareSnapshots(source, target *snapshot.File, c Comparison, words SnapshotWords, held FileWords) *SnapshotsCompared {
	out := &SnapshotsCompared{Source: ReadSnapshot(source), Target: ReadSnapshot(target)}
	out.SourceAbsent = unread(source, out.Source, out.Target)
	out.TargetAbsent = unread(target, out.Target, out.Source)
	out.Differences = compareHeld(out.Source, out.Target, c, words, held)
	out.Uncompared = UncomparedRoutines(out.Source, out.Target)
	return out
}

// SnapshotsCompared are two files' schemas without what either did not read, and their differences.
type SnapshotsCompared struct {
	Source, Target             *SchemaSnapshot
	Differences                []*dbselectv1.SchemaDifference
	SourceAbsent, TargetAbsent []*dbselectv1.SchemaFileAbsence
	Uncompared                 []*dbselectv1.UncomparedRoutine
}

// compareHeld is Compare with each change held to what the source's text may be.
func compareHeld(from, to *SchemaSnapshot, c Comparison, words SnapshotWords, held FileWords) []*dbselectv1.SchemaDifference {
	differences := Compare(from, to, c)
	relations := map[string]*dbselectv1.RelationDetails{}
	for _, r := range from.Relations {
		relations[r.GetName()] = r
	}
	h := holder{syntax: words.Syntax, words: held, schema: to.Schema}
	for _, d := range differences {
		if !d.HasChange() {
			continue
		}
		if err := h.change(d.GetChange(), relations); err != nil {
			d.ClearChange()
			d.SetReason(err.Error() + ", so it is made by hand")
		}
	}
	return differences
}

func cloneSchema(s *SchemaSnapshot) *SchemaSnapshot {
	return &SchemaSnapshot{Schema: s.Schema, Relations: slices.Clone(s.Relations), Sequences: slices.Clone(s.Sequences), Enums: s.Enums, Routines: s.Routines}
}

// unread takes what a file did not read out of its own schema and the other's, and names what the other has of it.
func unread(f *snapshot.File, own, other *SchemaSnapshot) []*dbselectv1.SchemaFileAbsence {
	var absent []*dbselectv1.SchemaFileAbsence
	blank := func(s *SchemaSnapshot, name string, blank func(*dbselectv1.RelationDetails) bool) bool {
		i := slices.IndexFunc(s.Relations, func(r *dbselectv1.RelationDetails) bool { return r.GetName() == name })
		if i < 0 {
			return false
		}
		s.Relations[i] = proto.CloneOf(s.Relations[i])
		return blank(s.Relations[i])
	}
	for _, g := range f.Unread {
		found := false
		switch {
		case g.Kind == "sequence":
			for _, s := range []*SchemaSnapshot{own, other} {
				s.Sequences = slices.DeleteFunc(s.Sequences, func(q *dbselectv1.SequenceDetails) bool {
					gone := q.GetName() == g.Name
					found = found || gone
					return gone
				})
			}
		case g.Kind == "trigger":
			i := strings.LastIndex(g.Name, ".")
			for _, r := range own.Relations {
				for _, t := range r.GetTriggers() {
					if r.GetName()+"."+t.GetName() == g.Name {
						i = len(r.GetName())
					}
				}
			}
			if i < 0 {
				continue
			}
			clear := func(r *dbselectv1.RelationDetails) bool {
				for _, t := range r.GetTriggers() {
					if t.GetName() == g.Name[i+1:] {
						t.SetDefinition("")
						return true
					}
				}
				return false
			}
			blank(own, g.Name[:i], clear)
			found = blank(other, g.Name[:i], clear)
		case slices.Contains(slices.Collect(maps.Values(routineWords)), g.Kind):
			// ReadSnapshot says it of the routine.
		case g.Part != "":
			clear := func(r *dbselectv1.RelationDetails) bool {
				had := r.GetViewQuery() != "" || !isTable(r) && r.GetDefinition() != ""
				if !isTable(r) {
					r.SetViewQuery("")
					r.SetDefinition("")
				}
				return had
			}
			blank(own, g.Name, clear)
			found = blank(other, g.Name, clear)
		case g.Kind == "routines of":
			if len(other.Routines) > 0 {
				absent = append(absent, dbselectv1.SchemaFileAbsence_builder{Kind: dbselectv1.SchemaFileAbsenceKind_SCHEMA_FILE_ABSENCE_KIND_OTHER.Enum(), Name: new("every function and procedure")}.Build())
			}
			own.Routines, other.Routines = nil, nil
		default:
			for _, s := range []*SchemaSnapshot{own, other} {
				s.Relations = slices.DeleteFunc(s.Relations, func(r *dbselectv1.RelationDetails) bool {
					gone := r.GetName() == g.Name
					found = found || gone
					return gone
				})
			}
		}
		if found {
			name := g.Kind + " " + g.Name
			if g.Part != "" {
				name += "'s " + g.Part
			}
			absent = append(absent, dbselectv1.SchemaFileAbsence_builder{Kind: dbselectv1.SchemaFileAbsenceKind_SCHEMA_FILE_ABSENCE_KIND_OTHER.Enum(), Name: new(name)}.Build())
		}
	}
	return absent
}

// holder keeps the SQL a file supplies to its place: a type is a type, a default and a check one expression, a view
// one query, a trigger one statement, a routine the one statement that makes the routine it is said to be. A query, a
// trigger, and a routine may still say anything one can.
type holder struct {
	syntax sqlsplit.Syntax
	words  FileWords
	// schema is the target's.
	schema string
}

func (h holder) change(c *dbselectv1.SchemaChange, relations map[string]*dbselectv1.RelationDetails) error {
	switch c.WhichChange() {
	case dbselectv1.SchemaChange_CreateTable_case:
		create := c.GetCreateTable()
		for _, column := range relations[create.GetName()].GetColumns() {
			if err := h.column(column.GetName(), column.GetDataType(), column.GetDefaultValue()); err != nil {
				return err
			}
		}
		for _, then := range create.GetThen() {
			if err := h.table(then, relations[create.GetName()]); err != nil {
				return err
			}
		}
	case dbselectv1.SchemaChange_AlterTable_case:
		for _, change := range c.GetAlterTable().GetChanges() {
			if err := h.table(change, relations[c.GetAlterTable().GetName()]); err != nil {
				return err
			}
		}
	case dbselectv1.SchemaChange_CreateView_case:
		return h.query(c.GetCreateView().GetQuery())
	case dbselectv1.SchemaChange_CreateRoutine_case, dbselectv1.SchemaChange_ReplaceRoutine_case:
		return h.routine(changedRoutine(c))
	case dbselectv1.SchemaChange_CreateSequence_case:
		if err := h.dataType(c.GetCreateSequence().GetSequence().GetDataType()); err != nil {
			return fmt.Errorf("its type is %w", err)
		}
	}
	return nil
}

func (h holder) table(c *dbselectv1.TableChange, source *dbselectv1.RelationDetails) error {
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		add := c.GetAddColumn()
		// What a change has after the type is a clause newType and Identity know.
		return h.column(add.GetName(), ColumnOf(source, add.GetName()).GetDataType(), add.GetDefaultValue())
	case dbselectv1.TableChange_AlterColumn_case:
		alter := c.GetAlterColumn()
		return h.column(alter.GetName(), alter.GetDataType(), alter.GetDefaultValue())
	case dbselectv1.TableChange_AddConstraint_case:
		add := c.GetAddConstraint()
		for _, action := range []string{add.GetOnDelete(), add.GetOnUpdate()} {
			if !slices.Contains([]string{"", "NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"}, strings.ToUpper(collapse(action))) {
				return fmt.Errorf("%q is not what a foreign key does", action)
			}
		}
		if add.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
			// A check stands in parentheses, which only one that it does not open could end.
			if _, err := h.closed(add.GetCheck()); err != nil {
				return fmt.Errorf("its condition is not one expression: %w", err)
			}
		}
	case dbselectv1.TableChange_AddTrigger_case:
		return h.trigger(c.GetAddTrigger())
	case dbselectv1.TableChange_ReplaceTrigger_case:
		return h.trigger(c.GetReplaceTrigger().GetDefinition())
	case dbselectv1.TableChange_SetViewQuery_case:
		return h.query(c.GetSetViewQuery())
	}
	return nil
}

func (h holder) column(name, dataType, value string) error {
	if err := h.dataType(dataType); err != nil {
		return fmt.Errorf("the type of %s is %w", name, err)
	}
	if strings.TrimSpace(value) == "" {
		return nil
	}
	if err := h.expression(value); err != nil {
		return fmt.Errorf("the default of %s is not one expression: %w", name, err)
	}
	return nil
}

var (
	errNotType  = errors.New("not one")
	errPlace    = errors.New("it ends its own place in the statement")
	errComment  = errors.New("it has a comment")
	errUnclosed = errors.New("a quote or a parenthesis in it is never closed")
)

// closed are the tokens of a piece of SQL that ends where it seems to: no comment, every quote and parenthesis
// closed, and none closed that it did not open.
func (h holder) closed(text string) ([]sqlsplit.Token, error) {
	const end = "dbselect_end"
	tokens := sqlsplit.Tokens(text+" "+end, h.syntax)
	last := len(tokens) - 1
	if last < 0 || tokens[last].Text != end || tokens[last].Kind != sqlsplit.Word || tokens[last].Depth != 0 {
		// What swallowed the end is a comment to the end of the line, or a quote.
		return nil, errUnclosed
	}
	tokens = tokens[:last]
	runes := []rune(text)
	at, depth, square := 0, 0, 0
	for _, t := range tokens {
		if strings.TrimSpace(string(runes[at:t.Offset])) != "" {
			return nil, errComment
		}
		at = t.End
		if t.Kind != sqlsplit.Mark {
			continue
		}
		switch t.Text {
		case "(":
			depth++
		case ")":
			depth--
		case "[":
			square++
		case "]":
			square--
		case ";":
			return nil, errPlace
		}
		if depth < 0 || square < 0 {
			return nil, errPlace
		}
	}
	if strings.TrimSpace(string(runes[at:])) != "" {
		return nil, errComment
	}
	if depth != 0 || square != 0 {
		return nil, errUnclosed
	}
	return tokens, nil
}

// Closed is an error for a piece of SQL that does not end where it seems to: a file's, before it is spliced into a
// statement.
func Closed(text string, syntax sqlsplit.Syntax) error {
	_, err := holder{syntax: syntax}.closed(text)
	return err
}

// placeWords end a column's default: what follows is another clause of the column's, or of the statement.
var placeWords = []string{"constraint", "references", "check", "unique", "primary", "foreign", "generated", "default", "identity", "auto_increment", "autoincrement", "comment", "on", "for", "using"}

func (h holder) dataType(text string) error {
	tokens, err := h.closed(text)
	if err != nil || h.syntax.GoBatches && !oneName(tokens) {
		return errNotType
	}
	for i, t := range tokens {
		switch t.Kind {
		case sqlsplit.Word:
			if t.Depth == 0 && slices.Contains(clauseWords, strings.ToLower(t.Text)) {
				return errNotType
			}
			// A parenthesis within one is a call's, which no type has.
			if t.Depth > 0 && i+1 < len(tokens) && tokens[i+1].Text == "(" {
				return errNotType
			}
		case sqlsplit.Literal:
			if t.Depth == 0 && (i == 0 || tokens[i-1].Text != "[") {
				return errNotType
			}
		case sqlsplit.Mark:
			if t.Text == "," && t.Depth == 0 || !strings.Contains("(),.[]-*", t.Text) {
				return errNotType
			}
		}
	}
	return nil
}

// oneName reports a name, its parts divided by points, and at most one pair of parentheses after it. Where a statement
// needs no semicolon before it, a second word could begin one.
func oneName(tokens []sqlsplit.Token) bool {
	named := false
	for i, t := range tokens {
		switch {
		case t.Text == "(" && t.Kind == sqlsplit.Mark:
			return named && inParentheses(tokens[i:])
		case t.Text == "." && t.Kind == sqlsplit.Mark:
			named = false
		case named:
			return false
		default:
			named = true
		}
	}
	return true
}

// inParentheses reports tokens that begin with a parenthesis the last of them closes.
func inParentheses(tokens []sqlsplit.Token) bool {
	depth := 0
	for i, t := range tokens {
		if t.Kind == sqlsplit.Mark && t.Text == "(" {
			depth++
		}
		if t.Kind == sqlsplit.Mark && t.Text == ")" {
			depth--
		}
		if depth == 0 {
			return i > 0 && i == len(tokens)-1
		}
	}
	return false
}

// expression is an error for a default that is more than one expression. One the app can read is checked word by
// word; one only the database can is held to its place: no comma, clause, or statement after it.
func (h holder) expression(text string) error {
	if h.words.expression(text) == nil {
		return nil
	}
	tokens, err := h.closed(text)
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		return errors.New("it is empty")
	}
	// SQL Server's catalog holds every default in parentheses, and a statement after one needs no semicolon there.
	if h.syntax.GoBatches && !inParentheses(tokens) {
		return errPlace
	}
	square := 0
	for _, t := range tokens {
		switch {
		case t.Text == "[" && t.Kind == sqlsplit.Mark:
			square++
		case t.Text == "]" && t.Kind == sqlsplit.Mark:
			square--
		case t.Depth > 0 || square > 0:
		case t.Text == "," && t.Kind == sqlsplit.Mark, t.Kind == sqlsplit.Word && slices.Contains(placeWords, strings.ToLower(t.Text)):
			return errPlace
		}
	}
	return nil
}

// one is an error for text that is not one statement.
func (h holder) one(text string) error {
	stmts, err := sqlsplit.Split(text, h.syntax)
	if err != nil {
		return err
	}
	if len(stmts) != 1 {
		return fmt.Errorf("it holds %d statements", len(stmts))
	}
	return nil
}

func (h holder) query(text string) error {
	if err := h.one(text); err != nil {
		return fmt.Errorf("the view's text is not one query: %w", err)
	}
	first := sqlsplit.Words(text, h.syntax, 1)
	if len(first) == 0 || !slices.Contains([]string{"SELECT", "WITH", "VALUES", "TABLE"}, strings.ToUpper(first[0])) {
		return errors.New("the view's text is not one query")
	}
	return nil
}

// routine holds each part of a routine to one CREATE of the routine it is of, in the target's schema, that names no
// login to run it as: a snapshot holds none.
func (h holder) routine(c *dbselectv1.RoutineChange) error {
	named := dbselectv1.RoutineDetails_builder{Schema: new(h.schema), Name: new(c.GetName()), Kind: c.GetKind().Enum()}.Build()
	for part, text := range map[dbselectv1.RoutinePart]string{
		dbselectv1.RoutinePart_ROUTINE_PART_SOURCE: c.GetSource(), dbselectv1.RoutinePart_ROUTINE_PART_BODY: c.GetBody(),
	} {
		if text == "" {
			continue
		}
		if err := h.one(text); err != nil {
			return fmt.Errorf("the routine's text is not one statement: %w", err)
		}
		p, err := ParseRoutine(text, h.syntax)
		if err == nil {
			err = p.SameRoutine(named, part, func(n sqlsplit.Name, want string) bool { return strings.EqualFold(n.Text, want) })
		}
		if err != nil {
			return fmt.Errorf("the routine's text does not create it: %w", err)
		}
		for _, word := range sqlsplit.Words(p.head, h.syntax, 8) {
			if !slices.Contains(routineHead, strings.ToUpper(word)) {
				return fmt.Errorf("the routine's text has %s before its name", word)
			}
		}
	}
	return nil
}

// routineHead stand between CREATE and a routine's name.
var routineHead = []string{"FUNCTION", "PROCEDURE", "PROC", "PACKAGE", "BODY", "AGGREGATE", "EDITIONABLE", "NONEDITIONABLE"}

func (h holder) trigger(text string) error {
	if err := h.one(text); err != nil {
		return fmt.Errorf("the trigger's text is not one statement: %w", err)
	}
	for i, word := range sqlsplit.Words(text, h.syntax, 8) {
		switch word = strings.ToUpper(word); {
		case i == 0 && word == "CREATE":
		case i > 0 && word == "TRIGGER":
			return nil
		case i > 0 && slices.Contains(triggerWords, word):
		default:
			return errors.New("the trigger's text does not create one")
		}
	}
	return errors.New("the trigger's text does not create one")
}

// triggerWords stand between CREATE and TRIGGER.
var triggerWords = []string{"OR", "REPLACE", "ALTER", "CONSTRAINT", "TEMP", "TEMPORARY", "EDITIONABLE", "NONEDITIONABLE"}
