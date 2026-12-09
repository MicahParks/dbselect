package dynamodb

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// The DynamoDB types an attribute value has, as AWS names them.
const (
	kindS    = "S"
	kindN    = "N"
	kindB    = "B"
	kindBool = "BOOL"
	kindNull = "NULL"
	kindM    = "M"
	kindL    = "L"
	kindSS   = "SS"
	kindNS   = "NS"
	kindBS   = "BS"
)

func kindOf(v types.AttributeValue) string {
	switch v.(type) {
	case *types.AttributeValueMemberS:
		return kindS
	case *types.AttributeValueMemberN:
		return kindN
	case *types.AttributeValueMemberB:
		return kindB
	case *types.AttributeValueMemberBOOL:
		return kindBool
	case *types.AttributeValueMemberNULL:
		return kindNull
	case *types.AttributeValueMemberM:
		return kindM
	case *types.AttributeValueMemberL:
		return kindL
	case *types.AttributeValueMemberSS:
		return kindSS
	case *types.AttributeValueMemberNS:
		return kindNS
	case *types.AttributeValueMemberBS:
		return kindBS
	}
	return ""
}

// categoryOf is how the grid draws a column of these kinds: a map, a list, and a set as JSON.
func categoryOf(kinds []string) dbselectv1.TypeCategory {
	if len(kinds) == 0 {
		return dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	}
	documents := true
	for _, k := range kinds {
		documents = documents && slices.Contains([]string{kindM, kindL, kindSS, kindNS, kindBS}, k)
	}
	switch {
	case documents:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_JSON
	case len(kinds) > 1:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
	}
	switch kinds[0] {
	case kindN:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
	case kindB:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
	case kindBool:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
}

// typeName is a column's kinds as the grid names its type: N, or N | S where items differ.
func typeName(kinds []string) string {
	return strings.Join(kinds, " | ")
}

var absentCell = dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()

// cellOf is a value as the grid shows it: a string, a number, and a boolean as their text, a binary as base64, a
// NULL as NULL, and a map, a list, and a set as JSON. A missing attribute is absent.
func cellOf(v types.AttributeValue) *dbselectv1.Cell {
	switch v := v.(type) {
	case nil:
		return absentCell
	case *types.AttributeValueMemberNULL:
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	case *types.AttributeValueMemberS:
		return dbselectv1.Cell_builder{Text: proto.String(v.Value)}.Build()
	case *types.AttributeValueMemberN:
		return dbselectv1.Cell_builder{Text: proto.String(v.Value)}.Build()
	case *types.AttributeValueMemberB:
		return dbselectv1.Cell_builder{Text: proto.String(base64.StdEncoding.EncodeToString(v.Value))}.Build()
	case *types.AttributeValueMemberBOOL:
		return dbselectv1.Cell_builder{Text: proto.String(fmt.Sprint(v.Value))}.Build()
	}
	b, _ := json.Marshal(plain(v))
	return dbselectv1.Cell_builder{Text: proto.String(string(b))}.Build()
}

// plain is a value as JSON holds it: a number as its digits, a binary as base64, a set as an array, a map's keys
// in order.
func plain(v types.AttributeValue) any {
	switch v := v.(type) {
	case *types.AttributeValueMemberS:
		return v.Value
	case *types.AttributeValueMemberN:
		if json.Valid([]byte(v.Value)) {
			return json.RawMessage(v.Value)
		}
		return v.Value
	case *types.AttributeValueMemberB:
		return base64.StdEncoding.EncodeToString(v.Value)
	case *types.AttributeValueMemberBOOL:
		return v.Value
	case *types.AttributeValueMemberM:
		out := make(map[string]any, len(v.Value))
		for k, item := range v.Value {
			out[k] = plain(item)
		}
		return out
	case *types.AttributeValueMemberL:
		out := make([]any, len(v.Value))
		for i, item := range v.Value {
			out[i] = plain(item)
		}
		return out
	case *types.AttributeValueMemberSS:
		return v.Value
	case *types.AttributeValueMemberNS:
		out := make([]any, len(v.Value))
		for i, n := range v.Value {
			out[i] = plain(&types.AttributeValueMemberN{Value: n})
		}
		return out
	case *types.AttributeValueMemberBS:
		out := make([]string, len(v.Value))
		for i, b := range v.Value {
			out[i] = base64.StdEncoding.EncodeToString(b)
		}
		return out
	}
	return nil
}

// number is DynamoDB's number: digits, a fraction, and an exponent.
var number = regexp.MustCompile(`^[-+]?(\d+\.?\d*|\.\d+)([eE][-+]?\d+)?$`)

// valueOf reads a cell as a value of the column's kinds, nil where it is absent: the first kind that reads its
// text, else a string, so a column whose items differ keeps each kind it can.
func valueOf(kinds []string, c *dbselectv1.Cell) (types.AttributeValue, error) {
	switch {
	case c.GetAbsent():
		return nil, nil
	case c.GetIsNull():
		return &types.AttributeValueMemberNULL{Value: true}, nil
	}
	text := c.GetText()
	if len(kinds) == 1 && kinds[0] != kindNull {
		return parse(kinds[0], text)
	}
	for _, k := range kinds {
		if k == kindNull || k == kindS {
			continue
		}
		if v, err := parse(k, text); err == nil {
			return v, nil
		}
	}
	if strings.HasPrefix(strings.TrimSpace(text), "{") || strings.HasPrefix(strings.TrimSpace(text), "[") {
		if v, err := fromJSON(text); err == nil {
			return v, nil
		}
	}
	return &types.AttributeValueMemberS{Value: text}, nil
}

// parse reads text as a value of one kind.
func parse(kind, text string) (types.AttributeValue, error) {
	switch kind {
	case kindS:
		return &types.AttributeValueMemberS{Value: text}, nil
	case kindN:
		if !number.MatchString(text) {
			return nil, fmt.Errorf("%w: %q is not a number", errInvalid, text)
		}
		return &types.AttributeValueMemberN{Value: text}, nil
	case kindB:
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, fmt.Errorf("%w: a binary value is base64, and %q is not", errInvalid, text)
		}
		return &types.AttributeValueMemberB{Value: b}, nil
	case kindBool:
		switch strings.ToLower(text) {
		case "true":
			return &types.AttributeValueMemberBOOL{Value: true}, nil
		case "false":
			return &types.AttributeValueMemberBOOL{Value: false}, nil
		}
		return nil, fmt.Errorf("%w: a boolean is true or false, not %q", errInvalid, text)
	case kindM, kindL:
		v, err := fromJSON(text)
		if err != nil {
			return nil, err
		}
		if kindOf(v) != kind {
			return nil, fmt.Errorf("%w: a %s is a JSON %s", errInvalid, map[string]string{kindM: "map", kindL: "list"}[kind], map[string]string{kindM: "object", kindL: "array"}[kind])
		}
		return v, nil
	case kindSS, kindNS, kindBS:
		return parseSet(kind, text)
	}
	return &types.AttributeValueMemberS{Value: text}, nil
}

// parseSet reads a set as the JSON array the grid shows it as: strings, numbers, or base64.
func parseSet(kind, text string) (types.AttributeValue, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var items []any
	if err := dec.Decode(&items); err != nil || len(items) == 0 {
		return nil, fmt.Errorf("%w: a set is a JSON array of one or more members", errInvalid)
	}
	var ss []string
	var bs [][]byte
	for _, item := range items {
		s, isString := item.(string)
		n, isNumber := item.(json.Number)
		switch {
		case kind == kindNS && isNumber:
			ss = append(ss, n.String())
		case kind == kindSS && isString:
			ss = append(ss, s)
		case kind == kindBS && isString:
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return nil, fmt.Errorf("%w: a binary set's members are base64, and %q is not", errInvalid, s)
			}
			bs = append(bs, b)
		default:
			return nil, fmt.Errorf("%w: every member of a %s is a %s", errInvalid, kind, map[string]string{kindSS: "string", kindNS: "number", kindBS: "base64 string"}[kind])
		}
	}
	switch kind {
	case kindSS:
		return &types.AttributeValueMemberSS{Value: ss}, nil
	case kindNS:
		return &types.AttributeValueMemberNS{Value: ss}, nil
	}
	return &types.AttributeValueMemberBS{Value: bs}, nil
}

// fromJSON reads JSON as DynamoDB's values: an object a map, an array a list, a number N, and a string S.
func fromJSON(text string) (types.AttributeValue, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("%w: the value is not JSON: %v", errInvalid, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%w: the value holds more than one JSON value", errInvalid)
	}
	return fromPlain(v), nil
}

func fromPlain(v any) types.AttributeValue {
	switch v := v.(type) {
	case string:
		return &types.AttributeValueMemberS{Value: v}
	case json.Number:
		return &types.AttributeValueMemberN{Value: v.String()}
	case bool:
		return &types.AttributeValueMemberBOOL{Value: v}
	case map[string]any:
		m := make(map[string]types.AttributeValue, len(v))
		for k, item := range v {
			m[k] = fromPlain(item)
		}
		return &types.AttributeValueMemberM{Value: m}
	case []any:
		l := make([]types.AttributeValue, len(v))
		for i, item := range v {
			l[i] = fromPlain(item)
		}
		return &types.AttributeValueMemberL{Value: l}
	}
	return &types.AttributeValueMemberNULL{Value: true}
}

// literal is a value as PartiQL writes it, for the statement shown: a binary, which PartiQL has no literal for,
// as a marker with its base64.
func literal(v types.AttributeValue) string {
	switch v := v.(type) {
	case *types.AttributeValueMemberS:
		return stringLiteral(v.Value)
	case *types.AttributeValueMemberN:
		return v.Value
	case *types.AttributeValueMemberB:
		return "?/* binary " + base64.StdEncoding.EncodeToString(v.Value) + " */"
	case *types.AttributeValueMemberBOOL:
		return fmt.Sprint(v.Value)
	case *types.AttributeValueMemberNULL:
		return "NULL"
	case *types.AttributeValueMemberM:
		parts := make([]string, 0, len(v.Value))
		for _, k := range slices.Sorted(maps.Keys(v.Value)) {
			parts = append(parts, stringLiteral(k)+": "+literal(v.Value[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case *types.AttributeValueMemberL:
		parts := make([]string, len(v.Value))
		for i, item := range v.Value {
			parts[i] = literal(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *types.AttributeValueMemberSS:
		parts := make([]string, len(v.Value))
		for i, s := range v.Value {
			parts[i] = stringLiteral(s)
		}
		return "<<" + strings.Join(parts, ", ") + ">>"
	case *types.AttributeValueMemberNS:
		return "<<" + strings.Join(v.Value, ", ") + ">>"
	case *types.AttributeValueMemberBS:
		parts := make([]string, len(v.Value))
		for i, b := range v.Value {
			parts[i] = literal(&types.AttributeValueMemberB{Value: b})
		}
		return "<<" + strings.Join(parts, ", ") + ">>"
	}
	return "MISSING"
}

func stringLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// quote is a name as PartiQL quotes it: in double quotes, a double quote doubled.
func quote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// wire is a value as DynamoDB's JSON writes it, {"S": "text"}, which a planned statement's argument carries to
// Apply exactly, its kind included.
func wire(v types.AttributeValue) json.RawMessage {
	var out any
	switch v := v.(type) {
	case *types.AttributeValueMemberS:
		out = map[string]string{kindS: v.Value}
	case *types.AttributeValueMemberN:
		out = map[string]string{kindN: v.Value}
	case *types.AttributeValueMemberB:
		out = map[string][]byte{kindB: v.Value}
	case *types.AttributeValueMemberBOOL:
		out = map[string]bool{kindBool: v.Value}
	case *types.AttributeValueMemberNULL:
		out = map[string]bool{kindNull: true}
	case *types.AttributeValueMemberM:
		m := make(map[string]json.RawMessage, len(v.Value))
		for k, item := range v.Value {
			m[k] = wire(item)
		}
		out = map[string]any{kindM: m}
	case *types.AttributeValueMemberL:
		l := make([]json.RawMessage, len(v.Value))
		for i, item := range v.Value {
			l[i] = wire(item)
		}
		out = map[string]any{kindL: l}
	case *types.AttributeValueMemberSS:
		out = map[string][]string{kindSS: v.Value}
	case *types.AttributeValueMemberNS:
		out = map[string][]string{kindNS: v.Value}
	case *types.AttributeValueMemberBS:
		out = map[string][][]byte{kindBS: v.Value}
	}
	b, _ := json.Marshal(out)
	return b
}

var errWire = errors.New("a planned statement's argument is not DynamoDB's JSON")

// unwire reads what wire wrote.
func unwire(b []byte) (types.AttributeValue, error) {
	var typed map[string]json.RawMessage
	if err := json.Unmarshal(b, &typed); err != nil || len(typed) != 1 {
		return nil, errWire
	}
	for kind, raw := range typed {
		switch kind {
		case kindS, kindN:
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return nil, errWire
			}
			if kind == kindS {
				return &types.AttributeValueMemberS{Value: s}, nil
			}
			return &types.AttributeValueMemberN{Value: s}, nil
		case kindB:
			var data []byte
			if err := json.Unmarshal(raw, &data); err != nil {
				return nil, errWire
			}
			return &types.AttributeValueMemberB{Value: data}, nil
		case kindBool:
			var v bool
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, errWire
			}
			return &types.AttributeValueMemberBOOL{Value: v}, nil
		case kindNull:
			return &types.AttributeValueMemberNULL{Value: true}, nil
		case kindM:
			var m map[string]json.RawMessage
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, errWire
			}
			out := make(map[string]types.AttributeValue, len(m))
			for k, item := range m {
				v, err := unwire(item)
				if err != nil {
					return nil, err
				}
				out[k] = v
			}
			return &types.AttributeValueMemberM{Value: out}, nil
		case kindL:
			var l []json.RawMessage
			if err := json.Unmarshal(raw, &l); err != nil {
				return nil, errWire
			}
			out := make([]types.AttributeValue, len(l))
			for i, item := range l {
				v, err := unwire(item)
				if err != nil {
					return nil, err
				}
				out[i] = v
			}
			return &types.AttributeValueMemberL{Value: out}, nil
		case kindSS, kindNS:
			var ss []string
			if err := json.Unmarshal(raw, &ss); err != nil {
				return nil, errWire
			}
			if kind == kindSS {
				return &types.AttributeValueMemberSS{Value: ss}, nil
			}
			return &types.AttributeValueMemberNS{Value: ss}, nil
		case kindBS:
			var bs [][]byte
			if err := json.Unmarshal(raw, &bs); err != nil {
				return nil, errWire
			}
			return &types.AttributeValueMemberBS{Value: bs}, nil
		}
	}
	return nil, errWire
}
