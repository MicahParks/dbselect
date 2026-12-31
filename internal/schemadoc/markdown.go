package schemadoc

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// GitHub draws no Mermaid past either.
const (
	mermaidText  = 50_000
	mermaidEdges = 500
)

// Markdown writes the document as GitHub's and GitLab's Markdown. Every table is written without padding, so a
// longer name changes its own line alone.
func (d *Document) Markdown(w io.Writer) error {
	m := &markdown{}
	m.line("# %s", text(d.Title()))
	m.line("%s", text(d.Summary()))
	for _, s := range d.Schemas {
		m.schema(d, s)
	}
	if len(d.LeftOut) > 0 {
		m.line("## Left out")
		var items []string
		for _, l := range d.LeftOut {
			item := fmt.Sprintf("- %s %s", number(l.Count), text(l.What))
			if len(l.Names) > 0 {
				item += ": " + codes(l.Names)
			}
			items = append(items, item)
		}
		m.line("%s", strings.Join(items, "\n"))
	}
	_, err := io.WriteString(w, strings.TrimRight(m.b.String(), "\n")+"\n")
	return err
}

type markdown struct{ b strings.Builder }

// line writes a block and the blank line that ends it.
func (m *markdown) line(format string, args ...any) {
	fmt.Fprintf(&m.b, format, args...)
	m.b.WriteString("\n\n")
}

// table writes rows under head, less each column no row says anything in but the first.
func (m *markdown) table(head []string, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	var kept []int
	for i := range head {
		if i == 0 || slices.ContainsFunc(rows, func(row []string) bool { return row[i] != "" }) {
			kept = append(kept, i)
		}
	}
	write := func(cells []string) {
		for _, i := range kept {
			m.b.WriteString("| " + cells[i] + " ")
		}
		m.b.WriteString("|\n")
	}
	write(head)
	m.b.WriteString(strings.Repeat("| --- ", len(kept)) + "|\n")
	for _, row := range rows {
		write(row)
	}
	m.b.WriteString("\n")
}

func (m *markdown) schema(d *Document, s *Schema) {
	if len(d.Schemas) > 1 {
		m.line("<a id=\"%s\"></a>", s.ID)
		m.line("## Schema %s", code(s.Name))
		m.line("%s", text(s.Summary()))
	}
	for _, list := range []struct {
		title string
		of    []*Relation
	}{{"Tables", s.Tables}, {"Views", s.Views}} {
		if len(list.of) == 0 {
			continue
		}
		m.line("## %s", d.under(s, list.title))
		rows := make([][]string, len(list.of))
		for i, r := range list.of {
			rows[i] = []string{fmt.Sprintf("[%s](#%s)", mono(r.Name), r.ID), number(len(r.Columns)), text(r.Comment)}
		}
		m.table([]string{"Name", "Columns", "Comment"}, rows)
	}
	m.diagram(d, s)
	for _, r := range slices.Concat(s.Tables, s.Views) {
		m.relation(r)
	}
	if len(s.Sequences) > 0 {
		m.line("## %s", d.under(s, "Sequences"))
		rows := make([][]string, len(s.Sequences))
		for i, q := range s.Sequences {
			rows[i] = []string{mono(q.GetName()), mono(q.GetDataType()), q.GetStartValue(), q.GetIncrement(), q.GetMinValue(), q.GetMaxValue(), cached(q), yes(q.GetCycle()), mono(q.GetOwnedBy())}
		}
		m.table([]string{"Name", "Type", "Start", "Increment", "Minimum", "Maximum", "Cache", "Cycles", "Owned by"}, rows)
	}
	if len(s.Enums) > 0 {
		m.line("## %s", d.under(s, "Enum types"))
		rows := make([][]string, len(s.Enums))
		for i, e := range s.Enums {
			rows[i] = []string{mono(e.GetName()), monos(e.GetLabels())}
		}
		m.table([]string{"Name", "Labels"}, rows)
	}
	if len(s.Routines) > 0 {
		m.line("## %s", d.under(s, "Routines"))
		m.routines(s.Routines)
	}
	if len(s.Packages) > 0 {
		m.line("## %s", d.under(s, "Packages"))
		for _, p := range s.Packages {
			m.line("### %s", code(p.GetName()))
			m.routines(p.GetRoutines())
		}
	}
}

// under is a heading of a schema's, which names the schema where the document holds several.
func (d *Document) under(s *Schema, title string) string {
	if len(d.Schemas) == 1 {
		return title
	}
	return title + " of " + code(s.Name)
}

func (m *markdown) diagram(d *Document, s *Schema) {
	if len(s.diagram.GetForeignKeys()) == 0 {
		return
	}
	m.line("## %s", d.under(s, "Diagram"))
	n := len(s.diagram.GetTables())
	if n > drawAll || len(s.diagram.GetForeignKeys()) > mermaidEdges {
		m.line("The diagram is left out: %s tables and %s keys are more than one picture shows. Each table lists its keys both ways.", number(n), number(len(s.diagram.GetForeignKeys())))
		return
	}
	drawn, err := engine.DiagramText(s.diagram, s.Name, nil, dbselectv1.DiagramFormat_DIAGRAM_FORMAT_MERMAID)
	if err != nil || len(drawn) > mermaidText {
		m.line("The diagram is left out: its text is longer than Mermaid takes. Each table lists its keys both ways.")
		return
	}
	m.fence("mermaid", drawn)
}

func (m *markdown) relation(r *Relation) {
	m.line("<a id=\"%s\"></a>", r.ID)
	m.line("## %s", code(r.Name))
	if r.Kind != "table" {
		m.line("*%s*", text(strings.ToUpper(r.Kind[:1])+r.Kind[1:]))
	}
	if r.Comment != "" {
		m.line("%s", text(r.Comment))
	}
	if r.PartitionKey != "" {
		m.line("Partitioned by %s.", code(r.PartitionKey))
	}
	columns := make([][]string, len(r.Columns))
	for i, c := range r.Columns {
		typed := mono(c.Type)
		if len(c.Labels) > 0 {
			typed += "<br>" + monos(c.Labels)
		}
		var keys []string
		if c.PrimaryKey {
			keys = append(keys, "primary key")
		}
		for _, to := range c.References {
			keys = append(keys, linked(to))
		}
		columns[i] = []string{mono(c.Name), typed, nullable(c), value(c), strings.Join(keys, "<br>"), text(c.Comment)}
	}
	m.titled("Columns", []string{"Column", "Type", "Null", "Default", "Key", "Comment"}, columns)

	constraints := make([][]string, len(r.Constraints))
	for i, c := range r.Constraints {
		constraints[i] = []string{mono(c.Name), text(c.Kind), monos(c.Columns), mono(c.Text)}
	}
	m.titled("Keys and checks", []string{"Name", "Kind", "Columns", "Definition"}, constraints)

	foreign := make([][]string, len(r.ForeignKeys))
	for i, k := range r.ForeignKeys {
		foreign[i] = []string{mono(k.Name), monos(k.Columns), references(k.To, k.Referred), mono(k.Rules)}
	}
	m.titled("Foreign keys", []string{"Name", "Columns", "References", "Rules"}, foreign)

	incoming := make([][]string, len(r.ReferencedBy))
	for i, k := range r.ReferencedBy {
		incoming[i] = []string{references(k.From, k.Columns), monos(k.Referred), mono(k.Name)}
	}
	m.titled("Referenced by", []string{"Table", "Columns here", "Key"}, incoming)

	indexes := make([][]string, len(r.Indexes))
	for i, x := range r.Indexes {
		indexes[i] = []string{mono(x.Name), monos(x.Columns), yes(x.Unique), text(x.Method), mono(x.Definition)}
	}
	m.titled("Indexes", []string{"Name", "Columns", "Unique", "Method", "Definition"}, indexes)

	if len(r.Triggers) > 0 {
		m.line("### Triggers")
		for _, t := range r.Triggers {
			name := code(t.GetName())
			if !t.GetEnabled() {
				name += ", disabled"
			}
			m.line("%s", name)
			m.fence("sql", lines(t.GetDefinition()))
		}
	}
	if r.Query != "" {
		m.line("### Query")
		m.fence("sql", r.Query)
	}
}

func (m *markdown) titled(title string, head []string, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	m.line("### %s", title)
	m.table(head, rows)
}

func (m *markdown) routines(routines []*dbselectv1.Routine) {
	rows := make([][]string, len(routines))
	for i, r := range routines {
		rows[i] = []string{mono(signature(r)), text(routineKinds[r.GetKind()]), mono(r.GetReturnType()), text(r.GetLanguage()), text(r.GetComment())}
	}
	m.table([]string{"Name", "Kind", "Returns", "Language", "Comment"}, rows)
}

// fence writes a block of code between more backticks than any run of them in it.
func (m *markdown) fence(language, body string) {
	if body == "" {
		return
	}
	mark := strings.Repeat("`", max(3, longest(body)+1))
	m.line("%s%s\n%s\n%s", mark, language, strings.TrimRight(body, "\n"), mark)
}

// longest is the longest run of backticks in s.
func longest(s string) int {
	most, run := 0, 0
	for _, c := range s {
		if c != '`' {
			run = 0
			continue
		}
		run++
		most = max(most, run)
	}
	return most
}

// textEscapes are the marks Markdown, its extensions, and HTML read, as the characters they are. A line break is
// HTML's, so a text stays the one line a cell and a paragraph take.
var textEscapes = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", `\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`, "|", `\|`,
	"#", `\#`, "~", `\~`, "$", `\$`, "!", `\!`, "\n", "<br>", "\x00", "\uFFFD",
)

// text is s as a text no reader takes for a mark: a comment, whoever wrote it.
func text(s string) string {
	s = lines(s)
	if s == "" {
		return ""
	}
	out := textEscapes.Replace(s)
	// Only at a line's start do these begin a list, a rule, or a heading's underline.
	digits := strings.TrimLeft(out, "0123456789")
	switch {
	case strings.ContainsRune("+-=", rune(out[0])):
		return `\` + out
	case len(digits) < len(out) && digits != "" && (digits[0] == '.' || digits[0] == ')'):
		return out[:len(out)-len(digits)] + `\` + digits
	}
	return out
}

// code is s between more backticks than any run in it, or a text where it holds a line break, which code loses.
func code(s string) string {
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return text(s)
	}
	mark := strings.Repeat("`", longest(s)+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || strings.TrimSpace(s) != s {
		s = " " + s + " "
	}
	return mark + s + mark
}

func codes(list []string) string { return each(list, code) }

func each(list []string, write func(string) string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = cmp.Or(write(s), "(empty)")
	}
	return strings.Join(out, ", ")
}

// mono is code as a table's cell takes it, where a pipe ends the cell inside code too unless it is escaped. A
// backslash before a pipe is written as a text, since readers differ on which of the two it escapes.
func mono(s string) string {
	if strings.Contains(s, `\|`) || strings.ContainsAny(s, "\r\n\x00") {
		return text(s)
	}
	return strings.ReplaceAll(code(s), "|", `\|`)
}

func monos(list []string) string { return each(list, mono) }

func linked(l Link) string {
	if l.ID == "" {
		return mono(l.Text)
	}
	return "[" + mono(l.Text) + "](#" + l.ID + ")"
}

func references(to Link, columns []string) string {
	if len(columns) == 0 {
		return linked(to)
	}
	return linked(to) + " (" + monos(columns) + ")"
}

func value(c Column) string {
	var out []string
	if c.Identity != "" {
		out = append(out, "identity: "+text(c.Identity))
	}
	if c.Default != "" {
		if c.Generated {
			out = append(out, "generated: "+mono(c.Default))
		} else {
			out = append(out, mono(c.Default))
		}
	}
	return strings.Join(out, "<br>")
}
