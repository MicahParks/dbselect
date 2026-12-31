package toolconn

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

const (
	maxDepth    = 64
	maxElements = 1_000_000
)

// errXML says nothing of the file's text, which may hold a secret.
var errXML = errors.New("the file is not the XML the tool writes")

// element is one element of an XML file.
type element struct {
	name     string
	attrs    map[string]string
	text     string
	children []*element
}

// parseXML reads a document. The decoder resolves no entity but XML's own five and fetches nothing; a document type
// that declares any is refused, so none can grow in memory.
func parseXML(data []byte) (*element, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	root := &element{}
	stack := []*element{root}
	for count := 0; ; {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errXML
		}
		switch t := token.(type) {
		case xml.Directive:
			if bytes.ContainsAny(t, "[") || bytes.Contains(bytes.ToUpper(t), []byte("ENTITY")) {
				return nil, errXML
			}
		case xml.StartElement:
			if count++; count > maxElements || len(stack) > maxDepth {
				return nil, errXML
			}
			e := &element{name: t.Name.Local, attrs: make(map[string]string, len(t.Attr))}
			for _, a := range t.Attr {
				e.attrs[a.Name.Local] = a.Value
			}
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, e)
			stack = append(stack, e)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			stack[len(stack)-1].text += string(t)
		}
	}
	if len(root.children) == 0 {
		return nil, errXML
	}
	return root.children[0], nil
}

func (e *element) child(name string) *element {
	if e != nil {
		for _, c := range e.children {
			if c.name == name {
				return c
			}
		}
	}
	return nil
}

// value is a child's text, or the attribute of that name.
func (e *element) value(name string) string {
	if e == nil {
		return ""
	}
	if c := e.child(name); c != nil {
		return strings.TrimSpace(c.text)
	}
	return strings.TrimSpace(e.attrs[name])
}

// each calls f for every element called name under e.
func (e *element) each(name string, f func(*element)) {
	if e == nil {
		return
	}
	if e.name == name {
		f(e)
	}
	for _, c := range e.children {
		c.each(name, f)
	}
}
