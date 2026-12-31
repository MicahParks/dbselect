package schemadoc

import (
	"bytes"
	_ "embed"
	"html/template"
	"io"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/htmldoc"
)

//go:embed schemadoc.css
var css string

//go:embed search.js
var script string

//go:embed schemadoc.html
var source string

var body = template.Must(template.New("schemadoc").Funcs(template.FuncMap{
	"number":    number,
	"signature": signature,
	"cached":    cached,
	"first":     func(s string) string { return strings.ToUpper(s[:1]) + s[1:] },
	"kind":      func(k dbselectv1.RoutineKind) string { return routineKinds[k] },
}).Parse(source))

// pageSchema is a schema as the page draws it.
type pageSchema struct {
	*Schema
	// Drawing is the schema's one diagram. Where it has none, Undrawn says why, and each table is drawn alone.
	Drawing   *drawing
	Undrawn   string
	Relations []pageRelation
	// Several is a document of more than one schema, whose parts then say whose they are: Of.
	Several bool
	Of      string
}

type pageRelation struct {
	*Relation
	// Near is the table with the tables one key from it, where the schema's own diagram is not drawn.
	Near *drawing
	// Keys and Checks are the constraints, told apart; KeyCount counts the foreign keys too.
	Keys, Checks []Constraint
	KeyCount     int
	// HasDefaults, HasKeys, and HasComments are the columns of the page's table that say something.
	HasDefaults, HasKeys, HasComments bool
}

type fact struct{ What, Count string }

// HTML writes the document as one page that opens offline.
func (d *Document) HTML(w io.Writer) error {
	places := map[table]string{}
	for _, s := range d.Schemas {
		for _, r := range slices.Concat(s.Tables, s.Views) {
			places[table{s.Name, r.Name}] = r.ID
		}
	}
	link := func(t table) Link { return Link{Text: t.name, ID: places[t]} }
	schemas := make([]pageSchema, len(d.Schemas))
	for i, s := range d.Schemas {
		p := pageSchema{Schema: s, Drawing: d.whole(s, link), Several: len(d.Schemas) > 1}
		if p.Several {
			p.Of = " of " + s.Name
		}
		tables := map[string]*dbselectv1.DiagramTable{}
		if p.Drawing == nil && len(s.diagram.GetForeignKeys()) > 0 {
			p.Undrawn = "Each table's section draws it with the tables it references and those that reference it."
			if n := len(s.diagram.GetTables()); n > drawAll {
				p.Undrawn = "This schema has " + number(n) + " tables, too many to draw as one picture. " + p.Undrawn
			}
			for _, t := range s.diagram.GetTables() {
				tables[t.GetName()] = t
			}
		}
		for _, r := range slices.Concat(s.Tables, s.Views) {
			drawn := pageRelation{
				Relation:    r,
				Near:        r.near(tables[r.Name]),
				HasDefaults: slices.ContainsFunc(r.Columns, func(c Column) bool { return c.Default != "" || c.Identity != "" || c.Generated }),
				HasKeys:     slices.ContainsFunc(r.Columns, func(c Column) bool { return c.PrimaryKey || len(c.References) > 0 }),
				HasComments: slices.ContainsFunc(r.Columns, func(c Column) bool { return c.Comment != "" }),
			}
			for _, c := range r.Constraints {
				if c.Kind == "check" {
					drawn.Checks = append(drawn.Checks, c)
				} else {
					drawn.Keys = append(drawn.Keys, c)
				}
			}
			drawn.KeyCount = len(drawn.Keys) + len(r.ForeignKeys)
			p.Relations = append(p.Relations, drawn)
		}
		schemas[i] = p
	}
	var facts []fact
	for i, n := range d.counts() {
		if n > 0 {
			facts = append(facts, fact{What: words[i][1], Count: number(n)})
		}
	}
	var b bytes.Buffer
	err := body.Execute(&b, struct {
		*Document
		Schemas []pageSchema
		Facts   []fact
	}{d, schemas, facts})
	if err != nil {
		return err
	}
	return htmldoc.Write(w, htmldoc.Page{Title: d.Title(), Body: template.HTML(b.String()), CSS: css, Script: script})
}
