package parquetfile

import (
	"bytes"
	"encoding/json"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/deprecated"
	"github.com/parquet-go/parquet-go/format"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

type shape int

const (
	shapeLeaf shape = iota
	shapeGroup
	shapeList
	shapeMap
)

// node is a column of a file's schema as its values are put back together: from each leaf's own list of them, whose
// levels say where a list goes on and which of a value's parents are NULL.
type node struct {
	name     string
	shape    shape
	optional bool
	repeated bool
	def, rep int
	leaf     leafType
	children []*node
	// leaves are the leaves below it, in the file's order.
	leaves []leaf
}

// leaf is a leaf's place among a file's, and which levels its pages hold beside its values.
type leaf struct {
	index              int
	repeated, optional bool
}

func nodeOf(c *parquet.Column) (*node, error) {
	n := &node{
		name: c.Name(), optional: c.Optional(), repeated: c.Repeated(),
		def: c.MaxDefinitionLevel(), rep: c.MaxRepetitionLevel(),
	}
	if c.Leaf() {
		described, err := describeLeaf(c)
		if err != nil {
			return nil, err
		}
		n.leaf, n.leaves = described, []leaf{{index: c.Index(), repeated: n.rep > 0, optional: n.def > 0}}
		return n, nil
	}
	n.shape = shapeGroup
	for _, child := range c.Columns() {
		below, err := nodeOf(child)
		if err != nil {
			return nil, err
		}
		n.children = append(n.children, below)
		n.leaves = append(n.leaves, below.leaves...)
	}
	single := len(n.children) == 1 && n.children[0].repeated
	list, isMap := annotation(c)
	switch {
	case list && single:
		n.shape = shapeList
	case isMap && single && len(n.children[0].children) == 2:
		n.shape = shapeMap
	}
	return n, nil
}

func annotation(c *parquet.Column) (list, isMap bool) {
	t := c.Type()
	if lt := t.LogicalType(); lt != nil {
		switch lt.Value.(type) {
		case *format.ListType:
			return true, false
		case *format.MapType:
			return false, true
		}
	}
	if ct := t.ConvertedType(); ct != nil {
		return *ct == deprecated.List, *ct == deprecated.Map || *ct == deprecated.MapKeyValue
	}
	return false, false
}

// column is a top-level node as an import offers it.
func (n *node) column(c *parquet.Column) Column {
	if n.shape == shapeLeaf && !n.repeated {
		return n.leaf.Column
	}
	out := Column{Name: n.name, Kind: kindJSON, Nested: true, Required: !n.optional}
	switch {
	case n.repeated || n.shape == shapeList:
		out.Type = "LIST"
	case n.shape == shapeMap:
		out.Type = "MAP"
	default:
		out.Type = "STRUCT"
		if lt := c.Type().LogicalType(); lt != nil {
			if _, ok := lt.Value.(*format.VariantType); ok {
				out.Type, out.Unknown = "VARIANT", true
			}
		}
	}
	return out
}

// json writes the value of n that values hold, a list for each of its leaves.
func (n *node) json(b *bytes.Buffer, values [][]parquet.Value) error {
	// The names of a struct's fields are written again for every one of a list.
	if b.Len() > maxRow {
		return &TooLargeError{Limit: maxRow, What: "one row of it"}
	}
	if n.repeated {
		return n.list(b, values, n.present)
	}
	if n.optional && values[0][0].DefinitionLevel() < n.def {
		b.WriteString("null")
		return nil
	}
	return n.present(b, values)
}

// present writes a value of n that is not NULL.
func (n *node) present(b *bytes.Buffer, values [][]parquet.Value) error {
	switch n.shape {
	case shapeLeaf:
		return n.leafJSON(b, values[0][0])
	case shapeList:
		items := n.children[0]
		element := items.present
		// Three levels are a list's own way; two are how older files write one, their one field the element.
		if len(items.children) == 1 && items.name != "array" && items.name != n.name+"_tuple" {
			element = items.children[0].json
		}
		return items.list(b, values, element)
	case shapeMap:
		return n.object(b, values)
	}
	b.WriteByte('{')
	at := 0
	for i, child := range n.children {
		if i > 0 {
			b.WriteByte(',')
		}
		jsonString(b, child.name)
		b.WriteByte(':')
		if err := child.json(b, values[at:at+len(child.leaves)]); err != nil {
			return err
		}
		at += len(child.leaves)
	}
	b.WriteByte('}')
	return nil
}

func (n *node) list(b *bytes.Buffer, values [][]parquet.Value, element func(*bytes.Buffer, [][]parquet.Value) error) error {
	b.WriteByte('[')
	err := n.each(values, func(i int, one [][]parquet.Value) error {
		if i > 0 {
			b.WriteByte(',')
		}
		return element(b, one)
	})
	b.WriteByte(']')
	return err
}

func (n *node) object(b *bytes.Buffer, values [][]parquet.Value) error {
	entries := n.children[0]
	key, value := entries.children[0], entries.children[1]
	b.WriteByte('{')
	err := entries.each(values, func(i int, one [][]parquet.Value) error {
		if i > 0 {
			b.WriteByte(',')
		}
		var k bytes.Buffer
		if err := key.json(&k, one[:len(key.leaves)]); err != nil {
			return err
		}
		name := k.String()
		if text := ""; json.Unmarshal(k.Bytes(), &text) == nil {
			name = text
		}
		jsonString(b, name)
		b.WriteByte(':')
		return value.json(b, one[len(key.leaves):])
	})
	b.WriteByte('}')
	return err
}

// each gives fn every element of a repeated node: a value whose repetition level is n's own or less begins one.
func (n *node) each(values [][]parquet.Value, fn func(i int, one [][]parquet.Value) error) error {
	if values[0][0].DefinitionLevel() < n.def {
		return nil
	}
	at := make([]int, len(values))
	one := make([][]parquet.Value, len(values))
	for i := 0; at[0] < len(values[0]); i++ {
		for l, leaf := range values {
			from := at[l]
			if from >= len(leaf) {
				return damaged("the columns of " + n.name + " hold lists of different lengths")
			}
			to := from + 1
			for to < len(leaf) && leaf[to].RepetitionLevel() > n.rep {
				to++
			}
			one[l], at[l] = leaf[from:to], to
		}
		if err := fn(i, one); err != nil {
			return err
		}
	}
	return nil
}

func (n *node) leafJSON(b *bytes.Buffer, v parquet.Value) error {
	if v.IsNull() {
		b.WriteString("null")
		return nil
	}
	text, err := n.leaf.text(v)
	if err != nil {
		return err
	}
	switch n.leaf.Kind {
	case kindInteger, kindDecimal, kindBoolean:
		b.WriteString(text)
		return nil
	case kindDouble:
		if json.Valid([]byte(text)) {
			b.WriteString(text)
			return nil
		}
	case kindJSON:
		if json.Valid([]byte(text)) {
			b.WriteString(text)
			return nil
		}
	case dbselectv1.ParquetKind_PARQUET_KIND_INSTANT:
		text += offset
	}
	jsonString(b, text)
	return nil
}

func jsonString(b *bytes.Buffer, text string) {
	e := json.NewEncoder(b)
	e.SetEscapeHTML(false)
	_ = e.Encode(text)
	b.Truncate(b.Len() - 1)
}
