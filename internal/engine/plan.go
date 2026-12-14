package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Field is one key of a JSON object read in order: an engine's plan lists its facts in the order it means them.
type Field struct {
	Key   string
	Value any
}

// Object is a JSON object's fields in order.
type Object []Field

// Get is the value under key, nil where there is none.
func (o Object) Get(key string) any {
	for _, f := range o {
		if f.Key == key {
			return f.Value
		}
	}
	return nil
}

// Number is the number under key, if there is one.
func (o Object) Number(key string) (float64, bool) {
	n, ok := o.Get(key).(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

// String is the text under key, empty where there is none.
func (o Object) String(key string) string {
	s, _ := o.Get(key).(string)
	return s
}

// DecodeOrdered reads a plan's JSON with each object as an Object, each array as []any, and each number as a
// json.Number.
func DecodeOrdered(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, fmt.Errorf("failed to read the JSON: %w", err)
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		var o Object
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			name, ok := key.(string)
			if !ok {
				return nil, errors.New("an object key is not a string")
			}
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			o = append(o, Field{Key: name, Value: v})
		}
		_, err := dec.Token()
		return o, err
	case json.Delim('['):
		a := []any{}
		for dec.More() {
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		_, err := dec.Token()
		return a, err
	}
	return tok, nil
}

// PlanText is a JSON value as one line of a plan property: an array's items by commas, an object's fields as
// "key: value" by semicolons.
func PlanText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = PlanText(item)
		}
		return strings.Join(parts, ", ")
	case Object:
		parts := make([]string, len(v))
		for i, f := range v {
			parts[i] = f.Key + ": " + PlanText(f.Value)
		}
		return strings.Join(parts, "; ")
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Property is a plan node's fact.
func Property(name, value string) *dbselectv1.PlanProperty {
	return dbselectv1.PlanProperty_builder{Name: proto.String(name), Value: proto.String(value)}.Build()
}

// PerLoop divides a total over loops into what one loop took, as PlanNode's actual_millis and actual_rows are.
func PerLoop(total, loops float64) float64 {
	if loops <= 0 {
		return total
	}
	return total / loops
}

// The measures engines share a name for, so a plan reads alike on each of them.
const (
	// MeasureRead is what a node read from tables and indexes, from the cache or from disk.
	MeasureRead = "Read"
	// MeasureDiskRead is the part of MeasureRead that missed the cache.
	MeasureDiskRead = "Read from disk"
	// MeasureMemory is the working memory a sort, hash, or aggregate used.
	MeasureMemory = "Memory"
	// MeasureDisk is what a sort, hash, or aggregate wrote to temporary files.
	MeasureDisk = "Disk"
)

// diskReadFloor keeps a few cold pages from marking a node: a megabyte read from disk is worth a look.
const diskReadFloor = 1 << 20

// Measure is a node's own number.
func Measure(name string, unit dbselectv1.PlanUnit, value float64) *dbselectv1.PlanMeasure {
	return dbselectv1.PlanMeasure_builder{Name: proto.String(name), Unit: unit.Enum(), Value: proto.Float64(value)}.Build()
}

// Inclusive is a node's number as an engine reports it with the node's children counted in. OwnMeasures makes
// it the node's own.
func Inclusive(name string, unit dbselectv1.PlanUnit, total float64) *dbselectv1.PlanMeasure {
	return dbselectv1.PlanMeasure_builder{Name: proto.String(name), Unit: unit.Enum(), Total: proto.Float64(total)}.Build()
}

// OwnMeasures sets each measure that has a total, through the tree, to what its node did itself: the total less
// the children's totals of that name, never under zero.
func OwnMeasures(n *dbselectv1.PlanNode) {
	for _, m := range n.GetMeasures() {
		if !m.HasTotal() {
			continue
		}
		own := m.GetTotal()
		for _, child := range n.GetChildren() {
			if cm := MeasureOf(child, m.GetName()); cm != nil && cm.HasTotal() {
				own -= cm.GetTotal()
			}
		}
		m.SetValue(max(own, 0))
	}
	for _, child := range n.GetChildren() {
		OwnMeasures(child)
	}
}

// MeasureOf is the node's measure of that name, nil where it has none.
func MeasureOf(n *dbselectv1.PlanNode, name string) *dbselectv1.PlanMeasure {
	for _, m := range n.GetMeasures() {
		if m.GetName() == name {
			return m
		}
	}
	return nil
}

// Warn marks the node, once.
func Warn(n *dbselectv1.PlanNode, w dbselectv1.PlanWarning) {
	if !slices.Contains(n.GetWarnings(), w) {
		n.SetWarnings(append(n.GetWarnings(), w))
	}
}

// WarnReads marks, through the tree, each node that spilled, whose own MeasureDisk is above zero, and each whose
// own reads mostly missed the cache: more than half of its MeasureRead is MeasureDiskRead, a megabyte or more.
func WarnReads(n *dbselectv1.PlanNode) {
	if n.GetLoops() > 0 || !n.HasLoops() {
		if MeasureOf(n, MeasureDisk).GetValue() > 0 {
			Warn(n, dbselectv1.PlanWarning_PLAN_WARNING_SPILL)
		}
		if disk := MeasureOf(n, MeasureDiskRead).GetValue(); disk >= diskReadFloor && disk*2 > MeasureOf(n, MeasureRead).GetValue() {
			Warn(n, dbselectv1.PlanWarning_PLAN_WARNING_DISK_READ)
		}
	}
	for _, child := range n.GetChildren() {
		WarnReads(child)
	}
}

// Flow is how a node hands its rows on, which decides whether a LIMIT above it cut its input short.
type Flow int

const (
	// Streams hands a row on as it reads one, so a LIMIT above it stops its input too.
	Streams Flow = iota
	// Limits stops its input once it has the rows it wants.
	Limits
	// Blocks reads all of its input before its first row, whatever stops it later.
	Blocks
)

// misestimate is how far apart an estimate and the rows a node returned are before the node is marked.
const misestimate = 10

// WarnMisestimates marks, through the tree, each node whose actual rows are ten times or more off its estimate.
// A LIMIT's cut is excepted: a node that returned fewer rows than estimated is not marked while a LIMIT that got
// its rows is above it with no node between them that reads all of its input.
func WarnMisestimates(n *dbselectv1.PlanNode, flow func(*dbselectv1.PlanNode) Flow) {
	warnMisestimates(n, flow, false)
}

func warnMisestimates(n *dbselectv1.PlanNode, flow func(*dbselectv1.PlanNode) Flow, cut bool) {
	ran := n.HasEstimatedRows() && n.HasActualRows() && (n.GetLoops() > 0 || !n.HasLoops())
	if ran {
		estimated, actual := max(n.GetEstimatedRows(), 1), max(n.GetActualRows(), 1)
		if actual/estimated >= misestimate || estimated/actual >= misestimate && !cut {
			Warn(n, dbselectv1.PlanWarning_PLAN_WARNING_MISESTIMATE)
		}
	}
	switch flow(n) {
	case Limits:
		// A LIMIT that ran out of input before its count cut nothing short.
		cut = cut || ran && n.GetActualRows() >= n.GetEstimatedRows()
	case Blocks:
		cut = false
	}
	for _, child := range n.GetChildren() {
		warnMisestimates(child, flow, cut)
	}
}
