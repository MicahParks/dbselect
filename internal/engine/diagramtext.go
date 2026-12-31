package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// DiagramText is d written in format: the tables named, every one where tables is empty, and the keys among them
// and out of the schema. A name not a table of d is an error.
func DiagramText(d *dbselectv1.SchemaDiagram, schema string, tables []string, format dbselectv1.DiagramFormat) (string, error) {
	chosen, keys, err := diagramPart(d, schema, tables)
	if err != nil {
		return "", err
	}
	switch format {
	case dbselectv1.DiagramFormat_DIAGRAM_FORMAT_MERMAID:
		return mermaid(schema, chosen, keys), nil
	case dbselectv1.DiagramFormat_DIAGRAM_FORMAT_PLANTUML:
		return plantUML(schema, chosen, keys), nil
	default:
		return "", fmt.Errorf("an ER diagram is written as Mermaid or PlantUML, not %s", format)
	}
}

// diagramPart is d's tables named, in d's order, and the keys of theirs that reach one of them or another schema.
func diagramPart(d *dbselectv1.SchemaDiagram, schema string, tables []string) ([]*dbselectv1.DiagramTable, []*dbselectv1.DiagramForeignKey, error) {
	chosen := d.GetTables()
	if len(tables) > 0 {
		named := map[string]bool{}
		for _, name := range tables {
			named[name] = true
		}
		chosen = nil
		for _, t := range d.GetTables() {
			if named[t.GetName()] {
				chosen = append(chosen, t)
				delete(named, t.GetName())
			}
		}
		for _, name := range tables {
			if named[name] {
				return nil, nil, fmt.Errorf("%s has no table %s", schema, name)
			}
		}
	}
	in := map[string]bool{}
	for _, t := range chosen {
		in[t.GetName()] = true
	}
	var keys []*dbselectv1.DiagramForeignKey
	for _, k := range d.GetForeignKeys() {
		if in[k.GetTable()] && (k.GetReferencedSchema() != "" || in[k.GetReferencedTable()]) {
			keys = append(keys, k)
		}
	}
	return chosen, keys, nil
}

// keyTarget is the box a key ends at: a table of the schema by its name, another schema's as schema.table.
func keyTarget(k *dbselectv1.DiagramForeignKey) string {
	if k.GetReferencedSchema() == "" {
		return k.GetReferencedTable()
	}
	return k.GetReferencedSchema() + "." + k.GetReferencedTable()
}

// optional is a key one of whose columns may be NULL: its row may reference nothing.
func optional(k *dbselectv1.DiagramForeignKey, tables []*dbselectv1.DiagramTable) bool {
	for _, t := range tables {
		if t.GetName() != k.GetTable() {
			continue
		}
		for _, c := range t.GetColumns() {
			if c.GetNullable() && slices.Contains(k.GetColumns(), c.GetName()) {
				return true
			}
		}
	}
	return false
}

// foreign is the columns of t that a key of t holds.
func foreign(t *dbselectv1.DiagramTable, keys []*dbselectv1.DiagramForeignKey) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		if k.GetTable() == t.GetName() {
			for _, c := range k.GetColumns() {
				out[c] = true
			}
		}
	}
	return out
}

var (
	mermaidName    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	mermaidWord    = regexp.MustCompile(`^[A-Za-z_\x{00C0}-\x{FFFF}][A-Za-z0-9_\-\[\]()\x{00C0}-\x{FFFF}]*$`)
	mermaidRefused = regexp.MustCompile(`[^A-Za-z0-9_\-\[\]()\x{00C0}-\x{FFFF}]+`)
	mermaidTitle   = regexp.MustCompile(`^[A-Za-z0-9_.\-]+$`)
)

// mermaidEntity is a table's name as an entity: bare where Mermaid's grammar takes it, else quoted.
func mermaidEntity(name string) string {
	if mermaidName.MatchString(name) {
		return name
	}
	return `"` + diagramQuoted.Replace(name) + `"`
}

// diagramQuoted is a name between double quotes, which neither language escapes, on the one line each gives it.
var diagramQuoted = strings.NewReplacer(`"`, `'`, "\r\n", " ", "\n", " ", "\r", " ")

// mermaidAttribute is a column's name or type as one of Mermaid's attribute words, which take letters past
// U+00BF as Mermaid 11's grammar does: a comma a hyphen, since older grammars refuse one, and every other character
// refused an underscore, with one before a first character it refuses.
func mermaidAttribute(s string) string {
	if mermaidWord.MatchString(s) {
		return s
	}
	s = mermaidRefused.ReplaceAllStringFunc(strings.ReplaceAll(s, ",", "-"), func(string) string { return "_" })
	if s == "" || !mermaidWord.MatchString(s) {
		s = "_" + s
	}
	return s
}

func mermaid(schema string, tables []*dbselectv1.DiagramTable, keys []*dbselectv1.DiagramForeignKey) string {
	var b strings.Builder
	title := schema
	if !mermaidTitle.MatchString(title) {
		title = fmt.Sprintf("%q", schema)
	}
	fmt.Fprintf(&b, "---\ntitle: %s\n---\nerDiagram\n", title)
	for _, t := range tables {
		fks := foreign(t, keys)
		if len(t.GetColumns()) == 0 {
			fmt.Fprintf(&b, "  %s\n", mermaidEntity(t.GetName()))
			continue
		}
		fmt.Fprintf(&b, "  %s {\n", mermaidEntity(t.GetName()))
		for _, c := range t.GetColumns() {
			typ := c.GetDataType()
			if typ == "" {
				typ = "untyped"
			}
			line := mermaidAttribute(typ) + " " + mermaidAttribute(c.GetName())
			var marks []string
			if c.GetPrimaryKey() {
				marks = append(marks, "PK")
			}
			if fks[c.GetName()] {
				marks = append(marks, "FK")
			}
			if len(marks) > 0 {
				line += " " + strings.Join(marks, ", ")
			}
			if mermaidAttribute(c.GetName()) != c.GetName() {
				line += ` "` + diagramQuoted.Replace(c.GetName()) + `"`
			}
			fmt.Fprintf(&b, "    %s\n", line)
		}
		b.WriteString("  }\n")
	}
	for _, k := range keys {
		one := "||"
		if optional(k, tables) {
			one = "o|"
		}
		fmt.Fprintf(&b, "  %s }o--%s %s : \"%s\"\n", mermaidEntity(k.GetTable()), one, mermaidEntity(keyTarget(k)), diagramQuoted.Replace(k.GetName()))
	}
	return b.String()
}

func plantUML(schema string, tables []*dbselectv1.DiagramTable, keys []*dbselectv1.DiagramForeignKey) string {
	var b strings.Builder
	fmt.Fprintf(&b, "@startuml\ntitle %s\nhide circle\nskinparam linetype ortho\n\n", schema)
	alias := map[string]string{}
	entity := func(name string) string {
		if a, ok := alias[name]; ok {
			return a
		}
		a := fmt.Sprintf("e%d", len(alias)+1)
		alias[name] = a
		return a
	}
	quoted := func(s string) string { return `"` + diagramQuoted.Replace(s) + `"` }
	for _, t := range tables {
		fks := foreign(t, keys)
		fmt.Fprintf(&b, "entity %s as %s {\n", quoted(t.GetName()), entity(t.GetName()))
		var key, rest []string
		for _, c := range t.GetColumns() {
			line := c.GetName()
			if c.GetDataType() != "" {
				line += " : " + c.GetDataType()
			}
			if !c.GetNullable() || c.GetPrimaryKey() {
				line = "* " + line
			}
			if c.GetPrimaryKey() {
				line += " <<PK>>"
			}
			if fks[c.GetName()] {
				line += " <<FK>>"
			}
			if c.GetPrimaryKey() {
				key = append(key, line)
			} else {
				rest = append(rest, line)
			}
		}
		for _, line := range key {
			fmt.Fprintf(&b, "  %s\n", line)
		}
		if len(key) > 0 && len(rest) > 0 {
			b.WriteString("  --\n")
		}
		for _, line := range rest {
			fmt.Fprintf(&b, "  %s\n", line)
		}
		b.WriteString("}\n")
	}
	for _, k := range keys {
		if to := keyTarget(k); k.GetReferencedSchema() != "" {
			if _, ok := alias[to]; !ok {
				fmt.Fprintf(&b, "entity %s as %s\n", quoted(to), entity(to))
			}
		}
	}
	if len(keys) > 0 {
		b.WriteString("\n")
	}
	for _, k := range keys {
		one := "||"
		if optional(k, tables) {
			one = "o|"
		}
		line := fmt.Sprintf("%s }o--%s %s", entity(k.GetTable()), one, entity(keyTarget(k)))
		if k.GetName() != "" {
			line += " : " + k.GetName()
		}
		fmt.Fprintf(&b, "%s\n", line)
	}
	b.WriteString("@enduml\n")
	return b.String()
}
