package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dbml"
)

// leftOutNamed is how many of one kind DBML's comment names.
const leftOutNamed = 20

// DBMLText is a schema written as DBML, the tables named or every one where tables is empty: their columns, keys,
// indexes, checks, comments, and enums, and the references among them. listed is the schema as the catalog lists
// it, for its enum types and what DBML has no word for, which the report names and a comment at the head lists.
// The same schema makes the same text.
func DBMLText(s *SchemaSnapshot, listed *dbselectv1.Schema, tables []string, c Comparison, w FileWords) (string, *dbselectv1.DbmlReport, error) {
	d := &dbmlWriter{c: c, w: w, schema: s, listed: listed, kinds: map[string]*dbselectv1.DbmlLeftOut{}, enums: map[string]string{}, owned: map[string]bool{}, tables: map[string]bool{}, own: map[string]bool{}}
	named := map[string]bool{}
	for _, name := range tables {
		named[name] = true
	}
	chosen := slices.DeleteFunc(slices.Clone(s.Relations), func(r *dbselectv1.RelationDetails) bool {
		return !isTable(r) || len(tables) > 0 && !named[r.GetName()]
	})
	slices.SortFunc(chosen, func(a, b *dbselectv1.RelationDetails) int { return strings.Compare(a.GetName(), b.GetName()) })
	for _, r := range chosen {
		d.tables[r.GetName()] = true
	}
	for _, name := range tables {
		if !d.tables[name] {
			return "", nil, fmt.Errorf("%s has no table %s", s.Schema, name)
		}
	}
	for _, q := range s.Sequences {
		d.owned[q.GetOwnedBy()] = true
	}
	for _, r := range chosen {
		d.table(r)
	}
	for _, r := range chosen {
		d.references(r)
	}
	if len(tables) == 0 {
		d.rest()
	}
	var text strings.Builder
	comment := d.comment()
	text.WriteString(comment)
	for _, part := range slices.Concat(d.enumText, d.tableText, []string{strings.Join(d.refText, "")}) {
		if part == "" {
			continue
		}
		if text.Len() > 0 {
			text.WriteString("\n")
		}
		text.WriteString(part)
	}
	d.report.SetTables(uint32(len(chosen)))
	d.report.SetReferences(uint32(len(d.refText)))
	d.report.SetEnums(uint32(len(d.enumText)))
	d.report.SetComment(comment)
	d.report.SetLeftOut(d.leftOut)
	for name := range d.own {
		d.report.SetOwnTypes(append(d.report.GetOwnTypes(), name))
	}
	slices.Sort(d.report.GetOwnTypes())
	return text.String(), &d.report, nil
}

type dbmlWriter struct {
	c      Comparison
	w      FileWords
	schema *SchemaSnapshot
	listed *dbselectv1.Schema
	report dbselectv1.DbmlReport
	// leftOut and kinds are what DBML cannot say, a kind each, by its word for one.
	leftOut []*dbselectv1.DbmlLeftOut
	kinds   map[string]*dbselectv1.DbmlLeftOut
	// tables are those written, enums the names taken by one, to the labels it has, and owned the columns, as
	// schema.table.column, a sequence belongs to.
	tables map[string]bool
	enums  map[string]string
	owned  map[string]bool
	own    map[string]bool

	enumText, tableText, refText []string
}

// omit counts what DBML cannot say.
func (d *dbmlWriter) omit(one, many, name string) {
	kind := d.kinds[one]
	if kind == nil {
		kind = dbselectv1.DbmlLeftOut_builder{One: new(one), Many: new(many)}.Build()
		d.kinds[one] = kind
		d.leftOut = append(d.leftOut, kind)
	}
	kind.SetNames(append(kind.GetNames(), name))
}

// comment lists what was left out, a line a kind: empty where nothing was.
func (d *dbmlWriter) comment() string {
	if len(d.leftOut) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("// DBML cannot say these, so they are left out:\n")
	for _, kind := range d.leftOut {
		all := kind.GetNames()
		word := kind.GetMany()
		if len(all) == 1 {
			word = kind.GetOne()
		}
		shown := strings.Join(all[:min(len(all), leftOutNamed)], ", ")
		if more := len(all) - leftOutNamed; more > 0 {
			shown += fmt.Sprintf(", and %d more", more)
		}
		// A name's own line break would end the comment.
		fmt.Fprintf(&b, "//   %d %s: %s\n", len(all), word, strings.Map(func(r rune) rune {
			if r < ' ' || r == '\u2028' || r == '\u2029' {
				return ' '
			}
			return r
		}, shown))
	}
	return b.String()
}

var (
	dbmlWord = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	dbmlType = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\(\d+(, ?\d+)*\))?(\[\])*$`)
	// dbmlKeywords start something else where a name may be.
	dbmlKeywords = []string{"note", "indexes", "checks", "records", "as", "null", "true", "false", "not", "pk", "primary", "unique"}
)

// dbmlName is a name as DBML has it, in double quotes unless it is a plain word.
func dbmlName(name string) string {
	if dbmlWord.MatchString(name) && !slices.Contains(dbmlKeywords, strings.ToLower(name)) {
		return name
	}
	return dbmlQuoted(name, `"`)
}

func dbmlText(text string) string { return dbmlQuoted(text, "'") }

// dbmlQuoted is text on one line in quotes, what would end it or the line escaped.
func dbmlQuoted(text, quote string) string {
	escaped := strings.NewReplacer(`\`, `\\`, quote, `\`+quote, "\n", `\n`, "\r", `\r`, "\t", `\t`, "\x00", `\0`).Replace(text)
	return quote + escaped + quote
}

// expressible is SQL that fits between backticks.
func expressible(sql string) bool { return sql != "" && !strings.Contains(sql, "`") }

var backticked = regexp.MustCompile("`([A-Za-z_][A-Za-z0-9_]*)`")

// expressionText is SQL as DBML's `expression` holds it: MySQL's quotes taken off the names that need none. false
// is one that keeps a backtick, or a text that holds one.
func (d *dbmlWriter) expressionText(sql string) (string, bool) {
	sql = strings.TrimSpace(d.w.plain(sql))
	if expressible(sql) {
		return sql, true
	}
	if tokens, err := d.w.exprTokens(sql); err == nil && !slices.ContainsFunc(tokens, func(t exprToken) bool { return t.kind == exprText && strings.Contains(t.text, "`") }) {
		sql = backticked.ReplaceAllStringFunc(sql, func(name string) string {
			if slices.Contains(refusedWords, strings.ToLower(strings.Trim(name, "`"))) {
				return name
			}
			return strings.Trim(name, "`")
		})
	}
	return sql, expressible(sql)
}

// table writes a table with all it holds but its foreign keys.
func (d *dbmlWriter) table(r *dbselectv1.RelationDetails) {
	table := r.GetName()
	switch r.GetKind() {
	case dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE:
		d.omit("table's partitions", "tables' partitions", table)
	case dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:
		d.omit("foreign table's server", "foreign tables' servers", table)
	}
	unique := map[string]bool{}
	var indexes, checks []string
	for _, c := range r.GetConstraints() {
		switch c.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
			if len(c.GetColumns()) == 1 && !unique[c.GetColumns()[0]] && d.usual(table, c) {
				unique[c.GetColumns()[0]] = true
				continue
			}
			indexes = append(indexes, d.index(c.GetColumns(), "unique", c.GetName()))
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
			check, ok := d.expressionText(checkOf(c))
			if !ok {
				d.omit("check", "checks", c.GetName()+" on "+table)
				continue
			}
			line := "    `" + check + "`"
			if name := d.kept(c.GetName()); name != "" {
				line += " [name: " + dbmlText(name) + "]"
			}
			checks = append(checks, line+"\n")
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:
			d.omit("exclusion constraint", "exclusion constraints", c.GetName()+" on "+table)
		}
	}
	k := &comparer{c: d.c}
	for _, i := range k.indexes(r) {
		if line, ok := d.indexLine(table, i); ok {
			indexes = append(indexes, line)
		}
	}
	d.report.SetIndexes(d.report.GetIndexes() + uint32(len(indexes)))
	for _, t := range r.GetTriggers() {
		d.omit("trigger", "triggers", t.GetName()+" on "+table)
	}

	var b strings.Builder
	b.WriteString("Table " + dbmlName(table) + " {\n")
	key := r.GetPrimaryKey()
	for _, c := range r.GetColumns() {
		settings := d.column(r, c, len(key) == 1 && key[0] == c.GetName(), unique[c.GetName()])
		b.WriteString("  " + dbmlName(c.GetName()) + " " + d.dataType(table, c))
		if len(settings) > 0 {
			b.WriteString(" [" + strings.Join(settings, ", ") + "]")
		}
		b.WriteString("\n")
	}
	if len(key) > 1 {
		indexes = append([]string{d.index(key, "pk", "")}, indexes...)
	}
	block := func(name string, lines []string) {
		if len(lines) > 0 {
			b.WriteString("\n  " + name + " {\n" + strings.Join(lines, "") + "  }\n")
		}
	}
	block("indexes", indexes)
	block("checks", checks)
	if r.GetComment() != "" {
		d.report.SetNotes(d.report.GetNotes() + 1)
		b.WriteString("\n  Note: " + dbmlText(r.GetComment()) + "\n")
	}
	b.WriteString("}\n")
	d.tableText = append(d.tableText, b.String())
}

// kept is a constraint's name, empty for one the database gave it.
func (d *dbmlWriter) kept(name string) string {
	if d.c.Generated != nil && d.c.Generated(name) {
		return ""
	}
	return name
}

// usual is a unique key of one column under the name a database gives it, which needs none in the file.
func (d *dbmlWriter) usual(table string, c *dbselectv1.Constraint) bool {
	name, column := d.kept(c.GetName()), c.GetColumns()[0]
	return name == "" || name == column || name == table+"_"+column+"_key"
}

// column is a column's settings.
func (d *dbmlWriter) column(r *dbselectv1.RelationDetails, c *dbselectv1.ColumnDetails, key, unique bool) []string {
	var out []string
	name := c.GetName() + " of " + r.GetName()
	if key {
		out = append(out, "pk")
	}
	numbered := c.GetIdentity() != "" || strings.HasPrefix(c.GetDefaultValue(), "nextval(") && d.owned[r.GetSchema()+"."+r.GetName()+"."+c.GetName()]
	if numbered {
		out = append(out, "increment")
	}
	if !c.GetNullable() && !key {
		out = append(out, "not null")
	}
	if unique {
		out = append(out, "unique")
	}
	if c.GetGenerated() != "" {
		d.omit("generated column's expression", "generated columns' expressions", name)
	} else if value := d.w.defaultOf(c.GetDefaultValue(), c.GetCategory()); value != nil && !numbered {
		text, ok := value.Text, true
		switch value.Kind {
		case dbml.DefaultString:
			text = dbmlText(text)
		case dbml.DefaultExpression:
			text, ok = d.expressionText(text)
			text = "`" + text + "`"
		}
		if ok {
			out = append(out, "default: "+text)
		} else {
			d.omit("default", "defaults", name)
		}
	}
	if c.GetComment() != "" {
		d.report.SetNotes(d.report.GetNotes() + 1)
		out = append(out, "note: "+dbmlText(c.GetComment()))
	}
	return out
}

// sharedTypes are the types most databases have, by their first words.
var sharedTypes = []string{
	"int", "integer", "smallint", "bigint", "tinyint", "decimal", "numeric", "number", "float", "real", "double", "double precision", "char", "character", "varchar",
	"character varying", "varchar2", "nvarchar", "nchar", "text", "clob", "blob", "binary", "varbinary", "bytea", "date", "time", "timestamp", "timestamptz", "datetime",
	"boolean", "bool", "bit", "json", "uuid", "serial", "bigserial",
}

// dataType is a column's type: an enum of the schema's, or of the column's own values, by its name.
func (d *dbmlWriter) dataType(table string, c *dbselectv1.ColumnDetails) string {
	dataType := c.GetDataType()
	if d.w.InlineEnum {
		if words, groups, ok := typeParts(dataType, d.w.Backslash); ok && words == "enum" && len(groups) == 1 {
			labels := make([]string, 0, len(groups[0]))
			for _, label := range groups[0] {
				if text, ok := d.w.textOf(label); ok {
					labels = append(labels, text)
				}
			}
			return dbmlName(d.enum(table+"_"+c.GetName(), labels))
		}
	}
	array := arrayEnd.FindString(dataType)
	base := strings.TrimSuffix(dataType, array)
	array = strings.ReplaceAll(array, " ", "")
	if e := enumNamed(d.listed, d.schema.Schema, base); e != nil && len(e.GetLabels()) > 0 {
		return dbmlName(d.enum(e.GetName(), e.GetLabels())) + array
	}
	if d.w.Short != nil {
		base = d.w.Short(base)
	}
	if words, _, _ := typeParts(base, d.w.Backslash); !slices.Contains(sharedTypes, words) && base != "" {
		if words == "" {
			words = base
		}
		d.own[words] = true
		d.report.SetOwnTypeColumns(d.report.GetOwnTypeColumns() + 1)
	}
	switch {
	case base == "":
		// SQLite's column without a type, which DBML has no word for.
		return `"any"`
	case dbmlType.MatchString(base):
		return base + array
	case array != "":
		return dbmlQuoted(base+array, `"`)
	}
	return dbmlQuoted(base, `"`)
}

// enumNamed is the schema's enum type a column's type names, with or without its schema and quotes.
func enumNamed(listed *dbselectv1.Schema, schema, dataType string) *dbselectv1.EnumType {
	name := qualifier(schema).ReplaceAllString(dataType, "${1}")
	name = unquoted(name)
	for _, e := range listed.GetEnumTypes() {
		if e.GetName() == name {
			return e
		}
	}
	return nil
}

// enum writes an enum once, and is its name: another where one of other values has it.
func (d *dbmlWriter) enum(name string, labels []string) string {
	values := strings.Join(labels, "\x00")
	base := name
	for n := 2; ; n++ {
		taken, ok := d.enums[name]
		if ok && taken == values {
			return name
		}
		if !ok {
			break
		}
		name = fmt.Sprintf("%s_%d", base, n)
	}
	d.enums[name] = values
	var b strings.Builder
	b.WriteString("Enum " + dbmlName(name) + " {\n")
	for _, label := range labels {
		b.WriteString("  " + dbmlName(label) + "\n")
	}
	b.WriteString("}\n")
	d.enumText = append(d.enumText, b.String())
	return name
}

// index is a key or an index of columns as the indexes block has it.
func (d *dbmlWriter) index(columns []string, kind, name string) string {
	parts := make([]string, len(columns))
	for i, c := range columns {
		parts[i] = dbmlName(c)
	}
	return d.indexText(parts, kind, name, "")
}

func (d *dbmlWriter) indexText(parts []string, kind, name, method string) string {
	line := "    " + parts[0]
	if len(parts) > 1 || strings.Contains(parts[0], " [") {
		line = "    (" + strings.Join(parts, ", ") + ")"
	}
	var settings []string
	if kind != "" {
		settings = append(settings, kind)
	}
	if name := d.kept(name); name != "" {
		settings = append(settings, "name: "+dbmlText(name))
	}
	if method != "" {
		settings = append(settings, "type: "+method)
	}
	if len(settings) > 0 {
		line += " [" + strings.Join(settings, ", ") + "]"
	}
	return line + "\n"
}

// unnamedExpression is an index's expression where the catalog has none of its text, SQLite's.
const unnamedExpression = "(expression)"

// functionBased is the usual method of Oracle's index on an expression.
const functionBased = "function-based normal"

var descendingEnd = regexp.MustCompile(`(?i)\bDESC\b`)

// indexLine is an index in DBML, false for one it has no word for.
func (d *dbmlWriter) indexLine(table string, i *dbselectv1.Index) (string, bool) {
	name := i.GetName() + " on " + table
	method := strings.ToLower(i.GetMethod())
	switch {
	case predicate(i) != "":
		d.omit("partial index", "partial indexes", name)
		return "", false
	case method == "hash", method == "btree" && !strings.EqualFold(d.c.IndexMethod, method):
	case method == "", strings.EqualFold(method, d.c.IndexMethod), method == functionBased:
		method = ""
	default:
		d.omit("index of a method of the database's own", "indexes of a method of the database's own", name)
		return "", false
	}
	parts := make([]string, len(i.GetColumns()))
	r := d.relation(table)
	for n, c := range i.GetColumns() {
		column := unquoted(c)
		if slices.ContainsFunc(r.GetColumns(), func(rc *dbselectv1.ColumnDetails) bool { return rc.GetName() == column }) {
			parts[n] = dbmlName(column)
			continue
		}
		sql, ok := d.expressionText(c)
		if !ok || c == unnamedExpression {
			d.omit("index on an expression", "indexes on expressions", name)
			return "", false
		}
		parts[n] = "`" + sql + "`"
	}
	if len(parts) == 0 {
		d.omit("index on an expression", "indexes on expressions", name)
		return "", false
	}
	if descendingEnd.MatchString(i.GetDefinition()) {
		d.omit("index's descendingEnd order", "indexes' descendingEnd order", name)
	}
	if len(i.GetInclude()) > 0 {
		d.omit("index's included columns", "indexes' included columns", name)
	}
	kind := ""
	if i.GetUnique() {
		kind = "unique"
	}
	return d.indexText(parts, kind, i.GetName(), method), true
}

func (d *dbmlWriter) relation(name string) *dbselectv1.RelationDetails {
	i := slices.IndexFunc(d.schema.Relations, func(r *dbselectv1.RelationDetails) bool { return r.GetName() == name })
	return d.schema.Relations[i]
}

// references writes a table's foreign keys, but one to a table that is not written: DBML has none without it.
func (d *dbmlWriter) references(r *dbselectv1.RelationDetails) {
	columns := func(table string, columns []string) string {
		names := make([]string, len(columns))
		for i, c := range columns {
			names[i] = dbmlName(c)
		}
		if len(names) == 1 {
			return dbmlName(table) + "." + names[0]
		}
		return dbmlName(table) + ".(" + strings.Join(names, ", ") + ")"
	}
	for _, c := range r.GetConstraints() {
		if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			continue
		}
		elsewhere := c.GetReferencedSchema() != "" && c.GetReferencedSchema() != d.schema.Schema
		if elsewhere || !d.tables[c.GetReferencedTable()] || len(c.GetColumns()) != len(c.GetReferencedColumns()) || len(c.GetColumns()) == 0 {
			if elsewhere {
				d.omit("reference to another schema", "references to another schema", strings.TrimSpace(c.GetName()+" on "+r.GetName()))
			}
			continue
		}
		line := "Ref"
		if name := d.kept(c.GetName()); name != "" {
			line += " " + dbmlName(name)
		}
		line += ": " + columns(r.GetName(), c.GetColumns()) + " > " + columns(c.GetReferencedTable(), c.GetReferencedColumns())
		var actions []string
		if action := onDeleteOf(c); action != "NO ACTION" {
			actions = append(actions, "delete: "+strings.ToLower(action))
		}
		if action := onUpdateOf(c); action != "NO ACTION" {
			actions = append(actions, "update: "+strings.ToLower(action))
		}
		if len(actions) > 0 {
			line += " [" + strings.Join(actions, ", ") + "]"
		}
		d.refText = append(d.refText, line+"\n")
	}
}

// rest counts the schema's objects that are no table.
func (d *dbmlWriter) rest() {
	for _, r := range d.listed.GetRelations() {
		switch r.GetKind() {
		case dbselectv1.RelationKind_RELATION_KIND_VIEW:
			d.omit("view", "views", r.GetName())
		case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
			d.omit("materialized view", "materialized views", r.GetName())
		}
	}
	for _, r := range d.listed.GetRoutines() {
		d.omit("function or procedure", "functions and procedures", r.GetName())
	}
	for _, p := range d.listed.GetPackages() {
		d.omit("package", "packages", p.GetName())
	}
	for _, q := range d.schema.Sequences {
		if q.GetOwnedBy() == "" {
			d.omit("sequence", "sequences", q.GetName())
		}
	}
	for _, e := range d.listed.GetEnumTypes() {
		if len(e.GetLabels()) > 0 {
			d.enum(e.GetName(), e.GetLabels())
		}
	}
}
