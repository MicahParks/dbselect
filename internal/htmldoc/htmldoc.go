// Package htmldoc writes the HTML files a customer sends to someone without dbSelect: one file that opens offline
// and loads nothing, which its Content-Security-Policy holds it to.
package htmldoc

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"html/template"
	"io"
)

//go:embed document.css
var stylesheet string

//go:embed document.html
var document string

var page = template.Must(template.New("document").Parse(document))

// Page is a document's parts. Body is a template's own output, so every value in it is escaped already.
type Page struct {
	Title string
	Body  template.HTML
	// CSS is what this kind of document adds to the shared stylesheet.
	CSS string
	// Script is the document's one script, or empty: a document must read whole without it.
	Script string
}

// Write writes p as one HTML file.
func Write(w io.Writer, p Page) error {
	css := stylesheet + p.CSS
	policy := "default-src 'none'; img-src data:; style-src " + hash(css)
	if p.Script != "" {
		policy += "; script-src " + hash(p.Script)
	}
	return page.Execute(w, struct {
		Title, Policy string
		CSS           template.CSS
		Body          template.HTML
		Script        template.JS
	}{p.Title, policy, template.CSS(css), p.Body, template.JS(p.Script)})
}

// hash is the source that allows one inline element, by its text. An attribute that styles is refused with the rest.
func hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}
