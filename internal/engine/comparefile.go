package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dbml"
)

const (
	byHandEnumValues = "an enum's values are changed by hand"
	byHandLeftOut    = "its primary key has a column that is left out"
)

// FileTarget is the schema a file is compared with, and what a compare must know of its database.
type FileTarget struct {
	Schema *SchemaSnapshot
	// Listed is the schema as the catalog lists it, for its enum types.
	Listed     *dbselectv1.Schema
	Comparison Comparison
	Words      FileWords
	// Comments is an engine that sets them.
	Comments bool
}

// CompareDBML lists what the target needs to have what one of a DBML file's schemas says. The file adds and
// changes, and drops nothing: what the target has and the file does not say is the target's own, named in the
// report where DBML could have said it. A column of a type or a default the engine does not take is left out of
// the compare and named, never guessed at.
func CompareDBML(ctx context.Context, file *dbml.File, schema string, target FileTarget) ([]*dbselectv1.SchemaDifference, *dbselectv1.SchemaFileReport, error) {
	f := &fileReader{
		FileTarget: target, w: target.Words, file: file, schema: schema, report: &dbselectv1.SchemaFileReport{},
		without: map[string][]string{}, byHand: map[string]bool{}, names: map[string]string{}, relations: map[string]*dbselectv1.RelationDetails{},
		owned: map[*dbselectv1.RelationDetails]*ownedKeys{}, built: map[*dbselectv1.RelationDetails]*builtKeys{}, took: map[*dbselectv1.Constraint]bool{}, tookIndex: map[*dbselectv1.Index]bool{}, pointed: map[string]bool{},
	}
	f.k = &comparer{c: target.Comparison, from: target.Schema.Schema, to: target.Schema.Schema, fromQualified: qualifier(target.Schema.Schema), toQualified: qualifier(target.Schema.Schema)}
	f.report.SetSchemas(file.Schemas())
	f.report.SetSchema(schema)
	source, err := f.snapshot(ctx)
	if err != nil {
		return nil, nil, err
	}
	f.k.relations(source.Relations, target.Schema.Relations)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	f.notes()
	out := f.k.ordered()
	for _, d := range out {
		if d.GetAction() != dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD || d.GetPart() != "" {
			continue
		}
		d.SetWithout(f.without[d.GetObject()])
		if f.byHand[d.GetObject()] {
			d.ClearChange()
			d.SetReason(byHandLeftOut)
		}
	}
	return out, f.report, nil
}

type fileReader struct {
	FileTarget
	w      FileWords
	k      *comparer
	file   *dbml.File
	schema string
	report *dbselectv1.SchemaFileReport
	// relations are the target's by name, and names the file's tables to the names they have in the target.
	relations map[string]*dbselectv1.RelationDetails
	names     map[string]string
	// without are the columns left out of each table, and byHand the tables that cannot be made without theirs.
	without map[string][]string
	byHand  map[string]bool
	noted   bool
	// owned and built are what each of the target's tables and each of the file's has, and took what of the target's
	// the file's are.
	owned     map[*dbselectv1.RelationDetails]*ownedKeys
	built     map[*dbselectv1.RelationDetails]*builtKeys
	took      map[*dbselectv1.Constraint]bool
	tookIndex map[*dbselectv1.Index]bool
	// types are those the target's columns have, by how a file says them, and referenced the unique indexes that a
	// foreign key of the file's needs as keys.
	types      map[string]string
	referenced map[string]bool
	// pointed are the tables that a table's columns reference as the file has it, and the target does not.
	pointed map[string]bool
}

func (f *fileReader) note(line int, format string, args ...any) {
	f.report.SetNotes(append(f.report.GetNotes(), dbselectv1.SchemaFileNote_builder{Line: new(uint32(line)), Text: new(fmt.Sprintf(format, args...))}.Build()))
}

func (f *fileReader) absent(kind dbselectv1.SchemaFileAbsenceKind, name string) {
	f.report.SetAbsent(append(f.report.GetAbsent(), dbselectv1.SchemaFileAbsence_builder{Kind: kind.Enum(), Name: new(name)}.Build()))
}

func (f *fileReader) other(name string) {
	f.absent(dbselectv1.SchemaFileAbsenceKind_SCHEMA_FILE_ABSENCE_KIND_OTHER, name)
}

// named is the name among names a file's name means: its own, else on an engine that folds case the only one that
// differs from it by case alone, else the name the engine makes of it.
func (f *fileReader) named(name string, names []string) (string, bool) {
	if slices.Contains(names, name) {
		return name, true
	}
	found := ""
	if f.w.Folds {
		for _, n := range names {
			if strings.EqualFold(n, name) {
				if found != "" {
					return name, false
				}
				found = n
			}
		}
	}
	if found != "" {
		return found, true
	}
	return f.w.fold(name), false
}

func columnNames(r *dbselectv1.RelationDetails) []string {
	names := make([]string, len(r.GetColumns()))
	for i, c := range r.GetColumns() {
		names[i] = c.GetName()
	}
	return names
}

// snapshot is the target as the file would have it.
func (f *fileReader) snapshot(ctx context.Context) (*SchemaSnapshot, error) {
	names := make([]string, len(f.Schema.Relations))
	for i, r := range f.Schema.Relations {
		names[i] = r.GetName()
		f.relations[r.GetName()] = r
	}
	var tables []*dbml.Table
	said := map[string]bool{}
	for _, t := range f.file.Tables {
		if t.Schema != f.schema {
			continue
		}
		name, _ := f.named(t.Name, names)
		if said[name] {
			f.note(t.Line, "the table %s is %s here, which the file already names", t.Name, name)
			continue
		}
		said[name] = true
		f.names[t.Name] = name
		tables = append(tables, t)
	}
	f.enums(tables)
	out := &SchemaSnapshot{Schema: f.Schema.Schema}
	made := make(map[string]*dbselectv1.RelationDetails, len(tables))
	for _, t := range tables {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := f.table(t, f.names[t.Name])
		made[r.GetName()] = r
		out.Relations = append(out.Relations, r)
	}
	if err := f.references(ctx, made); err != nil {
		return nil, err
	}
	for _, t := range tables {
		name := f.names[t.Name]
		if old := f.relations[name]; old != nil && isTable(old) {
			f.kept(made[name], old)
		}
	}
	for _, r := range f.Schema.Relations {
		if said[r.GetName()] {
			continue
		}
		out.Relations = append(out.Relations, r)
		if isTable(r) {
			f.absent(dbselectv1.SchemaFileAbsenceKind_SCHEMA_FILE_ABSENCE_KIND_TABLE, r.GetName())
		}
	}
	return out, nil
}

// table is a file's table as the target would have it, all but its foreign keys.
func (f *fileReader) table(t *dbml.Table, name string) *dbselectv1.RelationDetails {
	old := f.relations[name]
	if old != nil && !isTable(old) {
		old = nil
	}
	r := dbselectv1.RelationDetails_builder{Schema: new(f.Schema.Schema), Name: new(name), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum()}.Build()
	if old != nil {
		r.SetKind(old.GetKind())
		r.SetTriggers(old.GetTriggers())
		r.SetOptions(old.GetOptions())
		r.SetAccessMethod(old.GetAccessMethod())
	}
	r.SetComment(f.comment(t.Note, old.GetComment(), "comment on "+name))
	oldColumns := columnNames(old)
	names := make(map[string]string, len(t.Columns))
	columns := map[string]*dbselectv1.ColumnDetails{}
	var key []string
	for _, c := range t.Columns {
		if c.PrimaryKey {
			key = append(key, c.Name)
		}
	}
	for _, i := range t.Indexes {
		if i.PrimaryKey {
			key = nil
			for _, part := range i.Parts {
				key = append(key, part.Text)
			}
		}
	}
	for _, c := range t.Columns {
		column, exists := f.named(c.Name, oldColumns)
		names[c.Name] = column
		if columns[column] != nil {
			f.note(c.Line, "the column %s of %s is %s here, which the table already has", c.Name, t.Name, column)
			continue
		}
		var before *dbselectv1.ColumnDetails
		if exists {
			before = old.GetColumns()[slices.Index(oldColumns, column)]
		}
		made := f.column(c, name, column, before, slices.Contains(key, c.Name), len(key) == 1)
		if made == nil {
			continue
		}
		columns[column] = made
		r.SetColumns(append(r.GetColumns(), made))
	}
	resolve := func(line int, what string, from []string) []string {
		out := make([]string, len(from))
		for i, c := range from {
			if out[i] = names[c]; columns[out[i]] == nil {
				if out[i] == "" {
					out[i] = c
				}
				f.note(line, "%s of %s is left out with its column %s", what, name, out[i])
				return nil
			}
		}
		return out
	}
	if len(key) > 0 {
		primary := make([]string, 0, len(key))
		for _, c := range key {
			primary = append(primary, names[c])
			if columns[names[c]] == nil {
				f.byHand[name] = true
			}
		}
		f.primary(r, old, primary)
	}
	for _, c := range t.Columns {
		if c.Unique && !slices.Equal(key, []string{c.Name}) {
			if on := resolve(c.Line, "the unique key", []string{c.Name}); on != nil {
				f.unique(r, old, on, "")
			}
		}
		for _, check := range c.Checks {
			f.check(r, old, check)
		}
	}
	for _, i := range t.Indexes {
		if !i.PrimaryKey {
			f.index(r, old, i, resolve)
		}
	}
	for _, check := range t.Checks {
		f.check(r, old, check)
	}
	return r
}

// comment is a file's note where there is one, else the target's own.
func (f *fileReader) comment(note, before, what string) string {
	switch {
	case note == "":
		if before != "" {
			f.other(what)
		}
		return before
	case !f.Comments:
		if !f.noted {
			f.noted = true
			f.note(0, "%s has no comments: the file's notes are not compared", f.w.Engine)
		}
		return before
	}
	return note
}

// leaveOut names a column that is not compared.
func (f *fileReader) leaveOut(c *dbml.Column, table, column, text, reason string, isDefault bool) {
	f.report.SetLeftOut(append(f.report.GetLeftOut(), dbselectv1.SchemaFileColumn_builder{
		Table: new(table), Column: new(column), Text: new(text), Reason: new(reason), Line: new(uint32(c.Line)), Default: new(isDefault),
	}.Build()))
	f.without[table] = append(f.without[table], column)
}

// column is a file's column as the target would have it, before being the target's own: nil for one left out that
// the target has not.
func (f *fileReader) column(c *dbml.Column, table, name string, before *dbselectv1.ColumnDetails, key, alone bool) *dbselectv1.ColumnDetails {
	what := table + "." + name
	dataType, serial, reason := f.dataType(c.Type, before)
	if reason != "" {
		f.leaveOut(c, table, name, c.Type.Text+c.Type.Array, reason, false)
		return before
	}
	out := dbselectv1.ColumnDetails_builder{Name: new(name), DataType: new(dataType), Nullable: new(!c.NotNull && !key)}.Build()
	increment := c.Increment || serial
	if before != nil {
		out = proto.CloneOf(before)
		if f.w.typeKey(before.GetDataType()) != f.w.typeKey(dataType) {
			out.SetDataType(dataType)
		}
		switch {
		case c.NotNull:
			out.SetNullable(false)
		case key:
		case c.Null:
			out.SetNullable(true)
		case !before.GetNullable():
			f.other("NOT NULL on " + what)
		}
	}
	out.SetComment(f.comment(c.Note, before.GetComment(), "comment on "+what))
	switch {
	case before.GetGenerated() != "":
		return out
	case increment:
		if before.GetIdentity() != "" || strings.HasPrefix(before.GetDefaultValue(), "nextval(") {
			return out
		}
		switch {
		case f.w.RowID && key && alone:
			if before == nil {
				out.SetDataType("INTEGER")
			}
			if !strings.EqualFold(out.GetDataType(), "INTEGER") {
				f.note(c.Line, "%s numbers itself only as an INTEGER on %s", what, f.w.Engine)
				return out
			}
		case f.w.RowID || f.w.Identity == "":
			f.note(c.Line, "%s numbers itself in the file, which %s does only for an INTEGER that is the whole primary key", what, f.w.Engine)
			return out
		}
		out.SetIdentity(f.w.Identity)
		out.SetDefaultValue("")
		return out
	case before.GetIdentity() != "":
		f.other("identity of " + what)
		return out
	case c.Default == nil:
		if f.w.defaultOf(before.GetDefaultValue(), before.GetCategory()) != nil {
			f.other("default of " + what)
		}
		return out
	}
	said := c.Default
	switch said.Kind {
	case dbml.DefaultNull:
		said = nil
	case dbml.DefaultExpression:
		said = f.w.defaultOf(said.Text, before.GetCategory())
	}
	if have := f.w.defaultOf(before.GetDefaultValue(), before.GetCategory()); before != nil && f.w.sameDefault(said, have) {
		if said != nil && said.Kind == dbml.DefaultExpression {
			f.noteCasts(c.Line, "the default of "+what, said.Text, have.Text)
		}
		return out
	}
	value, err := f.w.defaultSQL(said, out.GetDataType())
	if err != nil {
		f.leaveOut(c, table, name, c.Default.Text, "its default is not one expression: "+err.Error(), true)
		return before
	}
	out.SetDefaultValue(value)
	return out
}

// dataType is a file's type in the target engine's words: an enum by its name or its values, a type the engine
// has, or one the target's own tables use, such as an extension's. serial is one that numbers itself.
func (f *fileReader) dataType(t dbml.Type, before *dbselectv1.ColumnDetails) (dataType string, serial bool, reason string) {
	text := t.Text + t.Array
	if t.Enum != nil {
		switch {
		case f.w.InlineEnum && t.Array == "":
			labels := make([]string, len(t.Enum.Labels))
			for i, label := range t.Enum.Labels {
				labels[i] = f.w.literal(label)
			}
			if len(labels) == 0 {
				return "", false, "an enum of no values"
			}
			return "enum(" + strings.Join(labels, ",") + ")", false, ""
		case f.w.Enums:
			if before != nil && enumNamed(f.Listed, f.Schema.Schema, strings.TrimSuffix(before.GetDataType(), t.Array)).GetName() == t.Enum.Name {
				return before.GetDataType(), false, ""
			}
			return `"` + strings.ReplaceAll(f.Schema.Schema, `"`, `""`) + `"."` + strings.ReplaceAll(t.Enum.Name, `"`, `""`) + `"` + t.Array, false, ""
		}
		return "", false, "an enum of the file, and " + f.w.Engine + " has no enum types"
	}
	canonical, serial, reason := f.w.typeOf(text)
	if reason == "" {
		return canonical, serial, ""
	}
	key := strings.ToLower(collapse(text))
	if before != nil {
		own := strings.ToLower(collapse(before.GetDataType()))
		// A type the engine has only with a length says nothing of the length the target's has.
		if words, groups, ok := typeParts(own, f.w.Backslash); own == key || ok && len(groups) > 0 && f.w.Types[key].Min > 0 && f.sameWords(words, key) {
			return before.GetDataType(), false, ""
		}
	}
	if f.types == nil {
		f.types = map[string]string{}
		for _, r := range f.Schema.Relations {
			for _, c := range r.GetColumns() {
				said := strings.ToLower(collapse(c.GetDataType()))
				f.types[said] = cmp.Or(f.types[said], c.GetDataType())
			}
		}
	}
	if own := f.types[key]; own != "" {
		return own, false, ""
	}
	return "", false, reason
}

func (f *fileReader) sameWords(a, b string) bool {
	return a == b || f.w.Types[a].Name != "" && f.w.Types[a].Name == f.w.Types[b].Name
}

// enums are the enum types the tables' columns name: made where the target's engine has them and the schema has
// not, and by hand elsewhere.
func (f *fileReader) enums(tables []*dbml.Table) {
	if f.w.InlineEnum {
		return
	}
	seen := map[*dbml.Enum]bool{}
	for _, t := range tables {
		for _, c := range t.Columns {
			e := c.Type.Enum
			if e == nil || seen[e] {
				continue
			}
			seen[e] = true
			d := difference{kind: dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_ENUM, object: e.Name, id: "enum:" + e.Name,
				action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, source: strings.Join(e.Labels, ", "), phase: phaseSequences}
			listed, ok := firstOf(f.Listed.GetEnumTypes(), named[*dbselectv1.EnumType](e.Name))
			switch {
			case !f.w.Enums:
				d.reason = f.w.Engine + " has no enum type to create: give the column a type of its own"
			case !ok:
				d.change = dbselectv1.SchemaChange_builder{CreateEnum: dbselectv1.NewEnum_builder{Name: new(e.Name), Labels: e.Labels}.Build()}.Build()
			case !slices.Equal(listed.GetLabels(), e.Labels):
				d.action, d.target, d.reason = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, strings.Join(listed.GetLabels(), ", "), byHandEnumValues
			default:
				continue
			}
			f.k.add(d)
		}
	}
}

// renamedTo is the target's constraint, under the name the file gives it where it gives one.
func (f *fileReader) renamedTo(c *dbselectv1.Constraint, name string) *dbselectv1.Constraint {
	if name == "" || f.k.generated(name) || c.GetName() == name || f.w.Folds && strings.EqualFold(c.GetName(), name) {
		return c
	}
	c = proto.CloneOf(c)
	c.SetName(name)
	return c
}

func (f *fileReader) primary(r, old *dbselectv1.RelationDetails, columns []string) {
	r.SetPrimaryKey(columns)
	kind := dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
	made := dbselectv1.Constraint_builder{Kind: kind.Enum(), Columns: columns, Definition: new("PRIMARY KEY (" + strings.Join(columns, ", ") + ")")}.Build()
	switch c := f.constraintLike(r, old, made); {
	case c == nil:
		f.add(r, made)
	case slices.Equal(c.GetColumns(), columns):
		f.add(r, c)
	default:
		c = proto.CloneOf(c)
		c.SetColumns(columns)
		c.SetDefinition(made.GetDefinition())
		f.add(r, c)
	}
}

// unique is a unique key on columns: the target's, or a unique index of the target's on them, which DBML writes
// the same way.
func (f *fileReader) unique(r, old *dbselectv1.RelationDetails, columns []string, name string) {
	if !f.uniqueLike(r, old, columns, name) {
		f.add(r, dbselectv1.Constraint_builder{
			Name: new(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: columns,
			Definition: new("UNIQUE (" + strings.Join(columns, ", ") + ")"),
		}.Build())
	}
}

// uniqueLike gives r the target's unique key or unique index on columns, if it has one.
func (f *fileReader) uniqueLike(r, old *dbselectv1.RelationDetails, columns []string, name string) bool {
	like := dbselectv1.Constraint_builder{Name: new(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: columns}.Build()
	if c := f.constraintLike(r, old, like); c != nil {
		f.add(r, f.renamedTo(c, name))
		return true
	}
	i := f.indexLike(r, f.ownedBy(old).indexes[strings.Join(columns, "\x00")], name, func(i *dbselectv1.Index) bool { return i.GetUnique() && predicate(i) == "" })
	if i != nil {
		f.addIndex(r, i, name)
	}
	return i != nil
}

// addIndex adds the target's index, under the name the file gives it where it gives one.
func (f *fileReader) addIndex(r *dbselectv1.RelationDetails, i *dbselectv1.Index, name string) {
	if name != "" && name != i.GetName() && (!f.w.Folds || !strings.EqualFold(name, i.GetName())) {
		f.tookIndex[i] = true
		i = proto.CloneOf(i)
		i.SetName(name)
	}
	f.putIndex(r, i)
}

func (f *fileReader) putIndex(r *dbselectv1.RelationDetails, i *dbselectv1.Index) {
	f.tookIndex[i], f.builtOf(r).indexes[i.GetName()] = true, true
	r.SetIndexes(append(r.GetIndexes(), i))
}

func (f *fileReader) index(r, old *dbselectv1.RelationDetails, i *dbml.Index, resolve func(int, string, []string) []string) {
	what := "the index " + i.Name
	if i.Name == "" {
		what = "an index"
	}
	parts := make([]string, len(i.Parts))
	expression := false
	for n, part := range i.Parts {
		if part.Expression {
			parts[n], expression = part.Text, true
			if part.Descending {
				f.note(i.Line, "%s of %s is descending, which is not compared", what, r.GetName())
			}
			continue
		}
		column := resolve(i.Line, what, []string{part.Text})
		if column == nil {
			return
		}
		if part.Descending {
			f.note(i.Line, "%s of %s is descending, which is not compared", what, r.GetName())
		}
		parts[n] = column[0]
	}
	method := i.Method
	if method == "btree" && !strings.EqualFold(f.Comparison.IndexMethod, method) {
		method = ""
	}
	if i.Unique && !expression && method == "" && f.uniqueLike(r, old, parts, i.Name) {
		return
	}
	// A foreign key references a key: not every engine takes an index for one.
	if f.referenced == nil {
		f.referenced = map[string]bool{}
		for _, ref := range f.file.Refs {
			if ref.To.Schema == f.schema {
				f.referenced[f.names[ref.To.Name]+"\x00"+strings.ToLower(strings.Join(ref.ToColumns, "\x00"))] = true
			}
		}
	}
	if i.Unique && !expression && f.referenced[r.GetName()+"\x00"+strings.ToLower(strings.Join(parts, "\x00"))] {
		f.unique(r, old, parts, i.Name)
		return
	}
	like := f.ownedBy(old).indexes[strings.Join(parts, "\x00")]
	if expression && len(like) == 0 {
		like = f.ownedBy(old).loose[f.looseParts(parts)]
	}
	if have := f.indexLike(r, like, i.Name, func(have *dbselectv1.Index) bool {
		return have.GetUnique() == i.Unique && predicate(have) == "" && f.sameMethod(method, have.GetMethod())
	}); have != nil {
		for n, part := range have.GetColumns() {
			if i.Parts[n].Expression {
				f.noteCasts(i.Line, "the index "+have.GetName()+" of "+r.GetName(), parts[n], part)
			}
		}
		f.addIndex(r, have, i.Name)
		return
	}
	name := i.Name
	if name == "" {
		plain := strings.Map(func(c rune) rune {
			if c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
				return c
			}
			return '_'
		}, r.GetName()+"_"+strings.Join(parts, "_"))
		name = f.w.fold(strings.ToLower(plain[:min(len(plain), 56)]) + "_idx")
	}
	if method == "" {
		method = f.Comparison.IndexMethod
	}
	definition := "INDEX (" + strings.Join(parts, ", ") + ")"
	if i.Unique {
		definition = "UNIQUE " + definition
	}
	if method != f.Comparison.IndexMethod {
		definition += " USING " + method
	}
	f.putIndex(r, dbselectv1.Index_builder{Name: new(name), Columns: parts, Unique: new(i.Unique), Method: new(method), Definition: new(definition)}.Build())
}

// sameMethod reports a file's index method as an index's own, the engine's usual one where the file names none.
func (f *fileReader) sameMethod(method, have string) bool {
	if method != "" {
		return strings.EqualFold(method, have)
	}
	return have == "" || strings.EqualFold(have, f.Comparison.IndexMethod) || strings.EqualFold(have, functionBased)
}

// check is a check of the file's: the target's where it says the same, else its own expression where that is one.
func (f *fileReader) check(r, old *dbselectv1.RelationDetails, check *dbml.Check) {
	made := dbselectv1.Constraint_builder{Name: new(check.Name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
		Check: new(check.Expression), Definition: new("CHECK (" + check.Expression + ")")}.Build()
	if c := f.constraintLike(r, old, made); c != nil {
		f.noteCasts(check.Line, strings.TrimSpace("the check "+c.GetName())+" of "+r.GetName(), check.Expression, checkOf(c))
		f.add(r, f.renamedTo(c, check.Name))
		return
	}
	if err := f.w.expression(check.Expression); err != nil {
		f.note(check.Line, "a check of %s is left out, since it is not one expression: %s", r.GetName(), err)
		return
	}
	f.add(r, made)
}

// references are the foreign keys of the file's references between tables.
func (f *fileReader) references(ctx context.Context, made map[string]*dbselectv1.RelationDetails) error {
	for _, ref := range f.file.Refs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ref.Table.Schema != f.schema {
			continue
		}
		if ref.Many {
			f.note(ref.Line, "%s and %s reference each other many to many, which takes a table between them", ref.Table.Name, ref.To.Name)
			continue
		}
		r := made[f.names[ref.Table.Name]]
		if r == nil {
			continue
		}
		columns, left := f.resolved(r, ref.Columns)
		schema, table, toColumns := f.Schema.Schema, "", ref.ToColumns
		if ref.To.Schema == f.schema {
			table = f.names[ref.To.Name]
			var gone string
			if toColumns, gone = f.resolved(made[table], ref.ToColumns); left == "" {
				left = gone
			}
		} else {
			schema, table = ref.To.Schema, ref.To.Name
		}
		if left != "" {
			f.note(ref.Line, "the reference of %s to %s is left out with the column %s", r.GetName(), table, left)
			continue
		}
		f.reference(r, ref, columns, schema, table, toColumns)
	}
	return nil
}

// resolved are a table's columns by the names they have in the target, and the first that is left out.
func (f *fileReader) resolved(r *dbselectv1.RelationDetails, columns []string) (out []string, left string) {
	names := columnNames(r)
	for _, c := range columns {
		name, ok := f.named(c, names)
		if !ok && !slices.Contains(names, name) {
			return nil, c
		}
		out = append(out, name)
	}
	return out, ""
}

func (f *fileReader) reference(r *dbselectv1.RelationDetails, ref *dbml.Ref, columns []string, schema, table string, toColumns []string) {
	kind := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
	plain := func(action string) string {
		if action == "" || action == "RESTRICT" && !f.w.Restricts {
			return "NO ACTION"
		}
		return action
	}
	onUpdate := ref.OnUpdate
	if f.w.NoUpdate && plain(onUpdate) != "NO ACTION" {
		f.note(ref.Line, "%s has no ON UPDATE: the reference of %s to %s is compared without it", f.w.Engine, r.GetName(), table)
		onUpdate = ""
	}
	old := f.relations[r.GetName()]
	made := dbselectv1.Constraint_builder{Name: new(ref.Name), Kind: kind.Enum(), Columns: columns, ReferencedSchema: new(schema), ReferencedTable: new(table),
		ReferencedColumns: toColumns, OnDelete: new(plain(ref.OnDelete)), OnUpdate: new(plain(onUpdate))}.Build()
	have := f.constraintLike(r, old, made)
	clause := func(c *dbselectv1.Constraint) string {
		text := "FOREIGN KEY (" + strings.Join(columns, ", ") + ") REFERENCES " + table + " (" + strings.Join(toColumns, ", ") + ")"
		if action := onDeleteOf(c); action != "NO ACTION" {
			text += " ON DELETE " + action
		}
		return text + OnUpdate(c.GetOnUpdate())
	}
	if have == nil {
		made.SetDefinition(clause(made))
		f.add(r, made)
		f.pointed[pointing(r, made)] = true
		return
	}
	next := have
	for _, action := range []struct {
		said, has, word string
		set             func(*dbselectv1.Constraint, string)
	}{
		{ref.OnDelete, onDeleteOf(have), "ON DELETE ", (*dbselectv1.Constraint).SetOnDelete},
		{onUpdate, onUpdateOf(have), "ON UPDATE ", (*dbselectv1.Constraint).SetOnUpdate},
	} {
		switch {
		case action.said == "":
			if plain(action.has) != "NO ACTION" {
				f.other(action.word + action.has + " of " + have.GetName() + " on " + r.GetName())
			}
		case plain(action.said) != plain(action.has):
			next = proto.CloneOf(next)
			action.set(next, plain(action.said))
			next.SetDefinition(clause(next))
		}
	}
	// One whose action changes keeps its name: a rename beside a change would be a drop and an add.
	if next == have {
		next = f.renamedTo(have, ref.Name)
	}
	f.add(r, next)
}

// kept gives a table what the target's has and the file does not say, and names what of it DBML could have.
func (f *fileReader) kept(r, old *dbselectv1.RelationDetails) {
	table := r.GetName()
	names := columnNames(r)
	for _, c := range old.GetColumns() {
		if !slices.Contains(names, c.GetName()) {
			r.SetColumns(append(r.GetColumns(), c))
			f.absent(dbselectv1.SchemaFileAbsenceKind_SCHEMA_FILE_ABSENCE_KIND_COLUMN, table+"."+c.GetName())
		}
	}
	has := f.builtOf(r)
	for _, c := range old.GetConstraints() {
		// One the file says in other words: under a name of its own, or as a reference to other columns of that table.
		if f.took[c] || has.constraints[kindAndName(c)] || f.pointed[pointing(r, c)] {
			continue
		}
		r.SetConstraints(append(r.GetConstraints(), c))
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
			r.SetPrimaryKey(old.GetPrimaryKey())
		}
		if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION {
			f.other(constraintPart(c) + " on " + table)
		}
	}
	own := map[*dbselectv1.Index]bool{}
	for _, i := range f.ownedBy(old).all {
		own[i] = true
	}
	for _, i := range old.GetIndexes() {
		if !own[i] {
			r.SetIndexes(append(r.GetIndexes(), i))
			continue
		}
		if f.tookIndex[i] || has.indexes[i.GetName()] {
			continue
		}
		r.SetIndexes(append(r.GetIndexes(), i))
		if predicate(i) == "" && !slices.Contains(i.GetColumns(), unnamedExpression) && (f.sameMethod("", i.GetMethod()) || i.GetMethod() == "hash") {
			f.other("index " + i.GetName() + " on " + table)
		}
	}
}

// notes are what else of the file a compare passes over.
func (f *fileReader) notes() {
	for _, passed := range f.file.Passed {
		f.note(passed.Line, "the file's %s are not read: a compare changes no row", passed.What)
	}
	if said := f.file.DatabaseType; said != "" && f.w.Engine != "" {
		same := func(s string) string {
			s = strings.ToLower(strings.ReplaceAll(s, " ", ""))
			return strings.TrimSuffix(strings.TrimSuffix(s, "sql"), "db")
		}
		if !strings.HasPrefix(same(said), same(f.w.Engine)) && !strings.HasPrefix(same(f.w.Engine), same(said)) {
			f.note(0, "the file says its database is %s, and this one is %s", said, f.w.Engine)
		}
	}
	slices.SortStableFunc(f.report.GetNotes(), func(a, b *dbselectv1.SchemaFileNote) int { return int(a.GetLine()) - int(b.GetLine()) })
}
