package mongodb

import (
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// args reads a call's arguments by their kinds.
type args struct {
	method string
	// collection is what the method is called on, empty for db's own.
	collection string
	values     []bson.RawValue
}

func (a args) has(i int) bool {
	return i < len(a.values) && a.values[i].Type != bson.TypeUndefined
}

func (a args) doc(i int, what string) (bson.Raw, error) {
	if !a.has(i) {
		return docOf(bson.D{}), nil
	}
	doc, ok := a.values[i].DocumentOK()
	if !ok {
		return nil, consoleError("%s's %s is a document", a.method, what)
	}
	return doc, nil
}

// most refuses an argument past the first n, which would be dropped without a word.
func (a args) most(n int) error {
	for i := n; i < len(a.values); i++ {
		if a.has(i) {
			switch n {
			case 0:
				return consoleError("%s() takes no argument", a.method)
			case 1:
				return consoleError("%s takes one argument at most", a.method)
			}
			return consoleError("%s takes %d arguments at most", a.method, n)
		}
	}
	return nil
}

// options adds the fields of the options at i to a command. One that the method says itself is refused, a filter or a
// limit among them, unless it is one of over.
func (a args) options(i int, cmd bson.D, over ...string) (bson.D, error) {
	opts, err := a.doc(i, "options")
	if err != nil {
		return nil, consoleError("%s takes its options as a document", a.method)
	}
	own := len(cmd)
	elems, _ := opts.Elements()
	for _, e := range elems {
		if has(cmd[:own], e.Key()) && !slices.Contains(over, e.Key()) {
			return nil, consoleError("%s takes no %s in its options", a.method, e.Key())
		}
		cmd = set(cmd, e.Key(), e.Value())
	}
	return cmd, nil
}

// filter is the first argument of a method that writes, which none has without: mongosh refuses one left out, and so
// does not take it for every document, as {} is.
func (a args) filter() (bson.Raw, error) {
	if !a.has(0) {
		return nil, consoleError("%s takes a filter: {} is every document", a.method)
	}
	return a.doc(0, "filter")
}

// change is the second argument of a method that updates, operators or a pipeline, or that replaces, a document
// without operators. The server takes either for the other, and would replace a whole document where a $set was left out.
func (a args) change(replaces bool) (bson.RawValue, error) {
	what := "an update document or pipeline"
	if replaces {
		what = "a document"
	}
	if !a.has(1) {
		return bson.RawValue{}, consoleError("%s takes a filter and %s", a.method, what)
	}
	v := a.values[1]
	if array, ok := v.ArrayOK(); ok && !replaces {
		if stages, _ := array.Values(); len(stages) > 0 {
			return v, nil
		}
		return bson.RawValue{}, consoleError("%s takes a pipeline of one stage at least", a.method)
	}
	doc, ok := v.DocumentOK()
	if !ok {
		return bson.RawValue{}, consoleError("%s takes a filter and %s", a.method, what)
	}
	elems, _ := doc.Elements()
	operators := len(elems) > 0 && strings.HasPrefix(elems[0].Key(), "$")
	switch {
	case replaces && operators:
		return bson.RawValue{}, consoleError("%s takes a whole document: an operator such as %s is an update's", a.method, elems[0].Key())
	case !replaces && !operators:
		return bson.RawValue{}, consoleError("%s takes operators such as $set: a whole document is replaceOne's or findOneAndReplace's", a.method)
	}
	return v, nil
}

func (a args) needDoc(i int, what string) (bson.Raw, error) {
	if !a.has(i) {
		return nil, consoleError("%s takes %s", a.method, what)
	}
	return a.doc(i, what)
}

func (a args) array(i int, what string) (bson.RawValue, error) {
	if !a.has(i) || a.values[i].Type != bson.TypeArray {
		return bson.RawValue{}, consoleError("%s takes %s, an array", a.method, what)
	}
	return a.values[i], nil
}

func (a args) str(i int, what string) (string, error) {
	if !a.has(i) {
		return "", consoleError("%s takes %s", a.method, what)
	}
	s, ok := a.values[i].StringValueOK()
	if !ok {
		return "", consoleError("%s's %s is a string", a.method, what)
	}
	return s, nil
}

func (a args) int(i int, what string) (int64, error) {
	if !a.has(i) {
		return 0, consoleError("%s takes %s", a.method, what)
	}
	n, ok := a.values[i].AsInt64OK()
	if !ok {
		return 0, consoleError("%s's %s is a number", a.method, what)
	}
	return n, nil
}

// scaled is a command of stats(), whose argument is the scale of its sizes, or its options.
func (a args) scaled(cmd bson.D) (bson.D, error) {
	if a.has(0) {
		if _, ok := a.values[0].AsInt64OK(); ok {
			return append(cmd, bson.E{Key: "scale", Value: a.values[0]}), nil
		}
	}
	return a.options(0, cmd)
}
