package schemadoc

import (
	"fmt"
	"math"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// The size of a box, as the app's own diagram draws one, and the space between two.
const (
	header    = 28
	rowHeight = 20
	inset     = 26
	pad       = 12
	character = 7.4
	minWidth  = 150
	maxWidth  = 360
	apart     = 14
	gutter    = 72
	margin    = 20
	// beside is the most tables a small diagram draws on one side.
	beside = 10
	// farthest is the largest coordinate a plan may place anything at.
	farthest = 200_000
)

// drawing is an ER diagram as the page's SVG: its texts are the database's, and nothing in it is markup of anyone
// else's.
type drawing struct {
	Label         string
	Width, Height string
	Lines         []line
	// Small is a diagram of one table and those a key from it.
	Small bool
	Boxes []box
}

type line struct{ Path, Title string }

type box struct {
	X, Y, Width, Height string
	Name                string
	To                  Link
	// Here is the table a small diagram is of.
	Here bool
	Rows []boxRow
}

type boxRow struct{ Y, Right, Mark, Name, Type, Title, More string }

type point struct{ x, y float64 }

func (p point) String() string { return px(p.x) + "," + px(p.y) }

func px(n float64) string {
	s := fmt.Sprintf("%.1f", n)
	return strings.TrimSuffix(s, ".0")
}

// clip is s in at most n characters, the last an ellipsis where it is cut.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:max(n-1, 1)])) + "…"
}

// whole is the schema's diagram as the window placed it, or nil where the plan is not of every table documented.
func (d *Document) whole(s *Schema, link func(table) Link) *drawing {
	if s.plan == nil || len(s.diagram.GetForeignKeys()) == 0 || !fits(s.plan.GetWidth(), s.plan.GetHeight()) {
		return nil
	}
	tables := map[string]*dbselectv1.DiagramTable{}
	for _, t := range s.diagram.GetTables() {
		tables[t.GetName()] = t
	}
	foreign := foreignColumns(s.diagram)
	out := &drawing{Label: "ER diagram of " + s.Name, Width: px(s.plan.GetWidth()), Height: px(s.plan.GetHeight())}
	for _, b := range s.plan.GetBoxes() {
		if !fits(b.GetX(), b.GetY(), b.GetWidth(), b.GetHeight()) {
			return nil
		}
		at := point{b.GetX(), b.GetY()}
		if b.GetSchema() != "" {
			to := table{b.GetSchema(), b.GetTable()}
			if slices.ContainsFunc(s.diagram.GetForeignKeys(), func(k *dbselectv1.DiagramForeignKey) bool {
				return k.GetReferencedSchema() == to.schema && k.GetReferencedTable() == to.name
			}) {
				out.Boxes = append(out.Boxes, boxOf(nil, nil, qualified(s, link(to), to), at, b.GetWidth(), b.GetHeight()))
			}
			continue
		}
		t := tables[b.GetTable()]
		if t == nil {
			continue
		}
		delete(tables, b.GetTable())
		out.Boxes = append(out.Boxes, boxOf(t, foreign[t.GetName()], link(table{s.Name, t.GetName()}), at, b.GetWidth(), b.GetHeight()))
	}
	if len(tables) > 0 {
		return nil
	}
	for _, l := range s.plan.GetLines() {
		i := slices.IndexFunc(s.diagram.GetForeignKeys(), func(k *dbselectv1.DiagramForeignKey) bool {
			return k.GetTable() == l.GetTable() && k.GetName() == l.GetName() && slices.Equal(k.GetColumns(), l.GetColumns())
		})
		if i < 0 || len(l.GetPoints()) < 2 {
			continue
		}
		points := make([]point, len(l.GetPoints()))
		for j, p := range l.GetPoints() {
			if !fits(p.GetX(), p.GetY()) {
				return nil
			}
			points[j] = point{p.GetX(), p.GetY()}
		}
		k := s.diagram.GetForeignKeys()[i]
		out.Lines = append(out.Lines, line{Path: curve(points, k.GetReferencedSchema() == "" && k.GetReferencedTable() == k.GetTable()), Title: keyTitle(k)})
	}
	return out
}

func fits(numbers ...float64) bool {
	for _, n := range numbers {
		if math.IsNaN(n) || math.Abs(n) > farthest {
			return false
		}
	}
	return true
}

// qualified is a link to a table of another schema, named with it.
func qualified(s *Schema, l Link, t table) Link {
	if t.schema != s.Name {
		l.Text = t.schema + "." + t.name
	}
	return l
}

func foreignColumns(d *dbselectv1.SchemaDiagram) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, k := range d.GetForeignKeys() {
		if out[k.GetTable()] == nil {
			out[k.GetTable()] = map[string]bool{}
		}
		for _, c := range k.GetColumns() {
			out[k.GetTable()][c] = true
		}
	}
	return out
}

func keyTitle(k *dbselectv1.DiagramForeignKey) string {
	to := k.GetReferencedTable()
	if k.GetReferencedSchema() != "" {
		to = k.GetReferencedSchema() + "." + to
	}
	title := fmt.Sprintf("%s (%s) references %s (%s)", k.GetTable(), strings.Join(k.GetColumns(), ", "), to, strings.Join(k.GetReferencedColumns(), ", "))
	if k.GetName() != "" {
		return k.GetName() + ": " + title
	}
	return title
}

// curve is points as a smooth line that begins and ends on the boxes, as the app draws one. A key to its own table
// keeps its corners.
func curve(points []point, own bool) string {
	var b strings.Builder
	b.WriteString("M" + points[0].String())
	if own || len(points) < 3 {
		for _, p := range points[1:] {
			b.WriteString(" L" + p.String())
		}
		return b.String()
	}
	for i := 1; i < len(points)-1; i++ {
		to := points[len(points)-1]
		if i < len(points)-2 {
			to = point{(points[i].x + points[i+1].x) / 2, (points[i].y + points[i+1].y) / 2}
		}
		b.WriteString(" Q" + points[i].String() + " " + to.String())
	}
	return b.String()
}

// boxOf is a table's box: its name, its key columns, and a count of the rest. t is nil for a name alone.
func boxOf(t *dbselectv1.DiagramTable, foreign map[string]bool, to Link, at point, width, height float64) box {
	out := box{
		X: px(at.x), Y: px(at.y), Width: px(width), Height: px(height),
		Name: clip(to.Text, int((width-2*pad)/character)), To: to,
	}
	if t == nil {
		return out
	}
	room := int((width - inset - 10) / character)
	others, i := 0, 0
	y := func() string {
		i++
		return px(header + float64(i-1)*rowHeight + rowHeight/2 + 2)
	}
	for _, c := range t.GetColumns() {
		mark := ""
		switch {
		case c.GetPrimaryKey():
			mark = "PK"
		case foreign[c.GetName()]:
			mark = "FK"
		default:
			others++
			continue
		}
		name := clip(c.GetName(), room)
		declared := ""
		if left := room - len([]rune(name)) - 2; left > 2 {
			declared = clip(c.GetDataType(), left)
		}
		out.Rows = append(out.Rows, boxRow{Y: y(), Right: px(width - 10), Mark: mark, Name: name, Type: declared, Title: strings.TrimSpace(c.GetName() + " " + c.GetDataType())})
	}
	switch {
	case others > 0:
		out.Rows = append(out.Rows, boxRow{Y: y(), More: "+" + counted(others, "column", "columns")})
	case len(out.Rows) == 0:
		out.Rows = append(out.Rows, boxRow{Y: y(), More: "no columns"})
	}
	return out
}

// widthOf is the width of a box of texts.
func widthOf(texts ...string) float64 {
	most := 0
	for _, s := range texts {
		most = max(most, len([]rune(s)))
	}
	return math.Ceil(min(maxWidth, max(minWidth, 2*pad+float64(most)*character)))
}

// near is a small diagram of a table: what references it on its left, and what it references on its right.
func (r *Relation) near(t *dbselectv1.DiagramTable) *drawing {
	if t == nil || len(r.ForeignKeys)+len(r.ReferencedBy) == 0 {
		return nil
	}
	foreign := map[string]bool{}
	var left, right []Link
	add := func(to []Link, l Link) []Link {
		if l.ID == r.ID || slices.Contains(to, l) {
			return to
		}
		return append(to, l)
	}
	for _, k := range r.ReferencedBy {
		left = add(left, k.From)
	}
	for _, k := range r.ForeignKeys {
		right = add(right, k.To)
		for _, c := range k.Columns {
			foreign[c] = true
		}
	}
	if len(left)+len(right) == 0 {
		return nil
	}
	texts := []string{r.Name}
	rows := 1
	for _, c := range t.GetColumns() {
		if c.GetPrimaryKey() || foreign[c.GetName()] {
			texts = append(texts, c.GetName()+"  "+c.GetDataType()+"   ")
			rows++
		}
	}
	middle := point{widthOf(texts...), header + float64(rows)*rowHeight + pad/2}
	side := func(links []Link) ([]Link, float64) {
		if len(links) > beside {
			links = append(slices.Clone(links[:beside]), Link{Text: "+" + counted(len(links)-beside, "table", "tables")})
		}
		var names []string
		for _, l := range links {
			names = append(names, l.Text)
		}
		if len(names) == 0 {
			return nil, 0
		}
		return links, widthOf(names...)
	}
	left, leftWidth := side(left)
	right, rightWidth := side(right)
	tall := func(links []Link) float64 { return float64(len(links))*(header+apart) - apart }
	height := max(middle.y, tall(left), tall(right)) + 2*margin
	x := float64(margin)
	if len(left) > 0 {
		x += leftWidth + gutter
	}
	at := point{x, (height - middle.y) / 2}
	out := &drawing{Label: "Tables one key from " + r.Name, Small: true, Height: px(height)}
	here := boxOf(t, foreign, Link{Text: r.Name, ID: r.ID}, at, middle.x, middle.y)
	here.Here = true
	out.Boxes = append(out.Boxes, here)
	place := func(links []Link, x, width float64, line2 func(y float64) []point) {
		y := (height - tall(links)) / 2
		for _, l := range links {
			out.Boxes = append(out.Boxes, boxOf(nil, nil, l, point{x, y}, width, header))
			points := line2(y + header/2)
			from, to := points[0], points[1]
			half := (from.x + to.x) / 2
			out.Lines = append(out.Lines, line{Path: fmt.Sprintf("M%s C%s %s %s", from, point{half, from.y}, point{half, to.y}, to)})
			y += header + apart
		}
	}
	centre := at.y + middle.y/2
	place(left, margin, leftWidth, func(y float64) []point {
		return []point{{margin + leftWidth, y}, {at.x, centre}}
	})
	place(right, at.x+middle.x+gutter, rightWidth, func(y float64) []point {
		return []point{{at.x + middle.x, centre}, {at.x + middle.x + gutter, y}}
	})
	width := at.x + middle.x + margin
	if len(right) > 0 {
		width += gutter + rightWidth
	}
	out.Width = px(width)
	return out
}
