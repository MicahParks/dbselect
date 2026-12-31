package enginetest

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/schemadoc"
)

// Document documents a schema twice in each format, expecting the same bytes, everything the catalog and each
// relation say of it as text, and every link to land. It returns the page and the Markdown.
func Document(t *testing.T, db engine.DB, schema string) (string, string) {
	t.Helper()
	ctx := t.Context()
	source, ok := db.(schemadoc.Database)
	if !ok {
		t.Fatal("the engine documents no schema")
	}
	write := func() (string, string) {
		doc, err := schemadoc.Read(ctx, source, "Test", []*dbselectv1.SchemaDocumentPart{dbselectv1.SchemaDocumentPart_builder{Schema: new(schema)}.Build()}, func(int, int) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		var page, markdown bytes.Buffer
		if err := doc.HTML(&page); err != nil {
			t.Fatal(err)
		}
		if err := doc.Markdown(&markdown); err != nil {
			t.Fatal(err)
		}
		return page.String(), markdown.String()
	}
	page, markdown := write()
	if again, too := write(); again != page || too != markdown {
		t.Errorf("a second document is not the same bytes: page %v, Markdown %v", again == page, too == markdown)
	}
	wants := described(t, db, schema)
	shown := pageText(t, page)
	written := markdownText(markdown)
	for _, want := range wants {
		want = strings.TrimSpace(strings.ReplaceAll(want, "\r\n", "\n"))
		if !strings.Contains(shown, want) {
			t.Errorf("the page does not say %q", want)
		}
		if !strings.Contains(written, markdownText(want)) {
			t.Errorf("the Markdown does not say %q", want)
		}
	}
	anchors := regexp.MustCompile(`<a id="([^"]+)"></a>`).FindAllStringSubmatch(markdown, -1)
	for _, link := range regexp.MustCompile(`\]\(#([^)]+)\)`).FindAllStringSubmatch(markdown, -1) {
		if !slices.ContainsFunc(anchors, func(a []string) bool { return a[1] == link[1] }) {
			t.Errorf("a link of the Markdown lands nowhere: %s", link[1])
		}
	}
	return page, markdown
}

// described is what a document of the schema must say, as the engine reads it.
func described(t *testing.T, db engine.DB, schema string) []string {
	t.Helper()
	snapshot, err := engine.ReadSchema(t.Context(), db, schema)
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range snapshot.Relations {
		out = append(out, r.GetName(), r.GetComment(), r.GetViewQuery())
		for _, c := range r.GetColumns() {
			out = append(out, c.GetName(), c.GetDataType(), c.GetDefaultValue(), c.GetGenerated(), c.GetIdentity(), c.GetComment())
		}
		for _, c := range r.GetConstraints() {
			out = append(out, c.GetName(), c.GetCheck(), c.GetReferencedTable())
			out = append(out, c.GetColumns()...)
			if action := c.GetOnDelete(); action != "" && action != "NO ACTION" {
				out = append(out, "ON DELETE "+action)
			}
		}
		for _, i := range r.GetIndexes() {
			out = append(out, i.GetName())
		}
		for _, trigger := range r.GetTriggers() {
			out = append(out, trigger.GetName(), trigger.GetDefinition())
		}
	}
	for _, s := range snapshot.Sequences {
		out = append(out, s.GetName(), s.GetIncrement(), s.GetMaxValue())
	}
	for _, s := range schemas {
		if s.GetName() != schema {
			continue
		}
		for _, e := range s.GetEnumTypes() {
			out = append(append(out, e.GetName()), e.GetLabels()...)
		}
		for _, r := range s.GetRoutines() {
			out = append(out, r.GetName(), r.GetReturnType(), r.GetComment())
		}
	}
	return out
}

// pageText is the text a browser shows of the page, which must hold one script, no handler, no address that leaves
// the page, and no id twice.
func pageText(t *testing.T, page string) string {
	t.Helper()
	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	ids := map[string]bool{}
	var links []string
	scripts := 0
	for n := range root.Descendants() {
		if n.Type == html.TextNode && n.Parent.Data != "script" && n.Parent.Data != "style" {
			b.WriteString(n.Data)
		}
		if n.Type != html.ElementNode {
			continue
		}
		switch n.Data {
		case "script":
			scripts++
		case "img", "iframe", "object", "embed", "base", "foreignobject":
			t.Errorf("the page holds a <%s>", n.Data)
		}
		for _, a := range n.Attr {
			switch {
			case strings.HasPrefix(a.Key, "on"), a.Key == "src", a.Key == "style":
				t.Errorf("the page holds %s=%q on <%s>", a.Key, a.Val, n.Data)
			case a.Key == "id":
				if ids[a.Val] {
					t.Errorf("the page holds the id %s twice", a.Val)
				}
				ids[a.Val] = true
			case a.Key == "href":
				links = append(links, a.Val)
			}
		}
	}
	if scripts != 1 {
		t.Errorf("the page holds %d scripts, not its own alone", scripts)
	}
	for _, link := range links {
		if id, ok := strings.CutPrefix(link, "#"); !ok || !ids[id] {
			t.Errorf("a link of the page lands nowhere: %s", link)
		}
	}
	return b.String()
}

var markdownEscape = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")

// markdownText is Markdown with its escapes undone, near enough to look for a text in.
func markdownText(s string) string {
	s = strings.ReplaceAll(s, "<br>", "\n")
	return html.UnescapeString(markdownEscape.ReplaceAllString(s, "$1"))
}
