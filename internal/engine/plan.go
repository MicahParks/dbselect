package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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

// PlanText is a JSON scalar, or an array of scalars, as one line of a plan property.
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
