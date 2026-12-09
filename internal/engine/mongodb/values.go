package mongodb

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// A field's type is BSON's alias for it, as $type names it, and uuid for a binary of subtype 4.
const (
	tDouble        = "double"
	tString        = "string"
	tObject        = "object"
	tArray         = "array"
	tBinary        = "binData"
	tUndefined     = "undefined"
	tObjectID      = "objectId"
	tBool          = "bool"
	tDate          = "date"
	tNull          = "null"
	tRegex         = "regex"
	tDBPointer     = "dbPointer"
	tJavaScript    = "javascript"
	tSymbol        = "symbol"
	tCodeWithScope = "javascriptWithScope"
	tInt           = "int"
	tTimestamp     = "timestamp"
	tLong          = "long"
	tDecimal       = "decimal"
	tMinKey        = "minKey"
	tMaxKey        = "maxKey"
	tUUID          = "uuid"
)

// errValue is text that is not a value of the field's type.
var errValue = errors.New("not a value of the field")

func typeOf(v bson.RawValue) string {
	switch v.Type {
	case bson.TypeDouble:
		return tDouble
	case bson.TypeString:
		return tString
	case bson.TypeEmbeddedDocument:
		return tObject
	case bson.TypeArray:
		return tArray
	case bson.TypeBinary:
		if subtype, data := v.Binary(); subtype == bson.TypeBinaryUUID && len(data) == 16 {
			return tUUID
		}
		return tBinary
	case bson.TypeUndefined:
		return tUndefined
	case bson.TypeObjectID:
		return tObjectID
	case bson.TypeBoolean:
		return tBool
	case bson.TypeDateTime:
		return tDate
	case bson.TypeNull:
		return tNull
	case bson.TypeRegex:
		return tRegex
	case bson.TypeDBPointer:
		return tDBPointer
	case bson.TypeJavaScript:
		return tJavaScript
	case bson.TypeSymbol:
		return tSymbol
	case bson.TypeCodeWithScope:
		return tCodeWithScope
	case bson.TypeInt32:
		return tInt
	case bson.TypeTimestamp:
		return tTimestamp
	case bson.TypeInt64:
		return tLong
	case bson.TypeDecimal128:
		return tDecimal
	case bson.TypeMinKey:
		return tMinKey
	case bson.TypeMaxKey:
		return tMaxKey
	}
	return v.Type.String()
}

func categoryOf(t string) dbselectv1.TypeCategory {
	switch t {
	case tString, tSymbol:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	case tInt, tLong, tDouble, tDecimal:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
	case tBool:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
	case tDate:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
	case tObject, tArray:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_JSON
	case tUUID:
		return dbselectv1.TypeCategory_TYPE_CATEGORY_UUID
	case "":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_UNSPECIFIED
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

func isNumber(t string) bool {
	return t == tInt || t == tLong || t == tDouble || t == tDecimal
}

var (
	nullCell   = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	absentCell = dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()
)

// cellOf is a field's value as a cell shows it: a scalar as its text, which an edit or a filter reads back by the
// field's type, and anything else as Extended JSON.
func cellOf(v bson.RawValue) *dbselectv1.Cell {
	if v.Type == bson.TypeNull || v.Type == bson.TypeUndefined {
		return nullCell
	}
	return dbselectv1.Cell_builder{Text: proto.String(textOf(v))}.Build()
}

func textOf(v bson.RawValue) string {
	switch typeOf(v) {
	case tString:
		return v.StringValue()
	case tSymbol:
		return v.Symbol()
	case tInt:
		return strconv.FormatInt(int64(v.Int32()), 10)
	case tLong:
		return strconv.FormatInt(v.Int64(), 10)
	case tDouble:
		return formatDouble(v.Double())
	case tDecimal:
		return v.Decimal128().String()
	case tBool:
		return strconv.FormatBool(v.Boolean())
	case tDate:
		return formatDate(v.DateTime())
	case tObjectID:
		return v.ObjectID().Hex()
	case tUUID:
		_, data := v.Binary()
		return formatUUID(data)
	}
	return ejson(v)
}

// formatDouble is a double in decimal notation where that is short, else in Go's exponent form, and Extended
// JSON's names for the rest: NaN, Infinity, -Infinity.
func formatDouble(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0 || math.Abs(f) >= 1e-6 && math.Abs(f) < 1e21:
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

const dateLayout = "2006-01-02T15:04:05.000Z07:00"

func formatDate(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(dateLayout)
}

// dateLayouts are what a date is read from: ISO 8601 with a zone, else UTC.
var dateLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05", "2006-01-02"}

func parseDate(text string) (bson.DateTime, bool) {
	text = strings.TrimSpace(text)
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, text); err == nil {
			return bson.NewDateTimeFromTime(t), true
		}
	}
	return 0, false
}

func formatUUID(b []byte) string {
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

var uuidText = regexp.MustCompile(`^[0-9a-fA-F]{8}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{12}$`)

func parseUUID(text string) (bson.Binary, bool) {
	text = strings.TrimSpace(text)
	if !uuidText.MatchString(text) {
		return bson.Binary{}, false
	}
	data, err := hex.DecodeString(strings.ReplaceAll(text, "-", ""))
	if err != nil {
		return bson.Binary{}, false
	}
	return bson.Binary{Subtype: bson.TypeBinaryUUID, Data: data}, true
}

// parseEJSON reads one value of relaxed or canonical Extended JSON.
func parseEJSON(text string) (bson.RawValue, error) {
	if !json.Valid([]byte(text)) {
		return bson.RawValue{}, fmt.Errorf("%w: it is not JSON", errValue)
	}
	var doc bson.Raw
	if err := bson.UnmarshalExtJSON([]byte(`{"v":`+text+`}`), false, &doc); err != nil {
		return bson.RawValue{}, fmt.Errorf("%w: %v", errValue, err)
	}
	return doc.Lookup("v"), nil
}

// valueAs reads text as a value of type t, for a cell's edit.
func valueAs(text, t string) (any, bool) {
	switch t {
	case tString:
		return text, true
	case tSymbol:
		return bson.Symbol(text), true
	case tInt:
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 32)
		return int32(n), err == nil
	case tLong:
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		return n, err == nil
	case tDouble:
		f, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		return f, err == nil
	case tDecimal:
		d, err := bson.ParseDecimal128(strings.TrimSpace(text))
		return d, err == nil
	case tBool:
		b, err := strconv.ParseBool(strings.TrimSpace(text))
		return b, err == nil
	case tDate:
		return parseDate(text)
	case tObjectID:
		id, err := bson.ObjectIDFromHex(strings.TrimSpace(text))
		return id, err == nil
	case tUUID:
		return parseUUID(text)
	case tNull, tUndefined:
		return nil, false
	}
	v, err := parseEJSON(text)
	return v, err == nil && typeOf(v) == t
}

// valueFor reads a cell's text by the first of the field's types it is a value of, most common first. A field of
// no known type takes an object or an array as Extended JSON, and anything else as text.
func valueFor(column string, cell *dbselectv1.Cell, types []string) (any, error) {
	if cell.GetIsNull() {
		return nil, nil
	}
	text := cell.GetText()
	known := false
	for _, t := range types {
		if t == tNull || t == tUndefined {
			continue
		}
		known = true
		if v, ok := valueAs(text, t); ok {
			return v, nil
		}
	}
	if known {
		return nil, fmt.Errorf("%w %s: %q is not %s", errValue, column, text, strings.Join(types, " or "))
	}
	if trimmed := strings.TrimSpace(text); strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if v, err := parseEJSON(trimmed); err == nil {
			return v, nil
		}
	}
	return text, nil
}

// candidate is a value text may be, with the type it stands for: any number matches any of BSON's numbers.
type candidate struct {
	value any
	kind  string
}

const kindNumber = "number"

// candidates are every value text reads as: itself, and a number, an ObjectId, a date, a boolean, a UUID, or
// Extended JSON's object or array where it is one. Those of the field's types are kept, where any is one.
func candidates(text string, types []string) []any {
	all := []candidate{{text, tString}}
	trimmed := strings.TrimSpace(text)
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		all = append(all, candidate{n, kindNumber})
	} else if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
		all = append(all, candidate{f, kindNumber})
		if d, err := bson.ParseDecimal128(trimmed); err == nil {
			all = append(all, candidate{d, kindNumber})
		}
	}
	if id, err := bson.ObjectIDFromHex(trimmed); err == nil {
		all = append(all, candidate{id, tObjectID})
	}
	if d, ok := parseDate(trimmed); ok {
		all = append(all, candidate{d, tDate})
	}
	if b, err := strconv.ParseBool(trimmed); err == nil && (trimmed == "true" || trimmed == "false") {
		all = append(all, candidate{b, tBool})
	}
	if u, ok := parseUUID(trimmed); ok {
		all = append(all, candidate{u, tUUID})
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if v, err := parseEJSON(trimmed); err == nil {
			all = append(all, candidate{v, typeOf(v)})
		}
	}
	var kept, every []any
	for _, c := range all {
		every = append(every, c.value)
		for _, t := range types {
			if c.kind == t || c.kind == kindNumber && isNumber(t) || c.kind == tString && t == tSymbol {
				kept = append(kept, c.value)
				break
			}
		}
	}
	if len(kept) > 0 {
		return kept
	}
	return every
}

// ejson is a value as relaxed Extended JSON, but for a long, which is canonical so that it reads back as a long.
func ejson(v bson.RawValue) string {
	var b strings.Builder
	writeValue(&b, v, false)
	return b.String()
}

// shell is a value as an operation shows it: mongosh's constructors, names bare where they may be, which the
// console reads back.
func shell(v bson.RawValue) string {
	var b strings.Builder
	writeValue(&b, v, true)
	return b.String()
}

func shellDoc(d bson.Raw) string {
	return shell(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: d})
}

var bareKey = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

func writeValue(b *strings.Builder, v bson.RawValue, sh bool) {
	constructor := func(name, arg string) {
		b.WriteString(name + "(" + jsonString(arg) + ")")
	}
	switch typeOf(v) {
	case tDouble:
		f := v.Double()
		switch {
		case math.IsNaN(f) || math.IsInf(f, 0):
			if sh {
				b.WriteString(formatDouble(f))
				return
			}
			b.WriteString(`{"$numberDouble": ` + jsonString(formatDouble(f)) + `}`)
		case f == math.Trunc(f) && math.Abs(f) < 1e15:
			b.WriteString(strconv.FormatFloat(f, 'f', -1, 64) + ".0")
		default:
			b.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
		}
	case tString:
		b.WriteString(jsonString(v.StringValue()))
	case tObject:
		elems, _ := v.Document().Elements()
		b.WriteString("{")
		for i, e := range elems {
			if i > 0 {
				b.WriteString(", ")
			}
			if key := e.Key(); sh && bareKey.MatchString(key) {
				b.WriteString(key)
			} else {
				b.WriteString(jsonString(key))
			}
			b.WriteString(": ")
			writeValue(b, e.Value(), sh)
		}
		b.WriteString("}")
	case tArray:
		values, _ := v.Array().Values()
		b.WriteString("[")
		for i, item := range values {
			if i > 0 {
				b.WriteString(", ")
			}
			writeValue(b, item, sh)
		}
		b.WriteString("]")
	case tUUID:
		_, data := v.Binary()
		if sh {
			constructor("UUID", formatUUID(data))
			return
		}
		b.WriteString(`{"$binary": {"base64": ` + jsonString(base64.StdEncoding.EncodeToString(data)) + `, "subType": "04"}}`)
	case tBinary:
		subtype, data := v.Binary()
		if sh {
			fmt.Fprintf(b, "BinData(%d, %s)", subtype, jsonString(base64.StdEncoding.EncodeToString(data)))
			return
		}
		fmt.Fprintf(b, `{"$binary": {"base64": %s, "subType": "%02x"}}`, jsonString(base64.StdEncoding.EncodeToString(data)), subtype)
	case tUndefined:
		if sh {
			b.WriteString("undefined")
			return
		}
		b.WriteString(`{"$undefined": true}`)
	case tObjectID:
		if sh {
			constructor("ObjectId", v.ObjectID().Hex())
			return
		}
		b.WriteString(`{"$oid": "` + v.ObjectID().Hex() + `"}`)
	case tBool:
		b.WriteString(strconv.FormatBool(v.Boolean()))
	case tDate:
		ms := v.DateTime()
		switch year := time.UnixMilli(ms).UTC().Year(); {
		case sh && year >= 0 && year <= 9999:
			constructor("ISODate", formatDate(ms))
		case sh:
			b.WriteString("new Date(" + strconv.FormatInt(ms, 10) + ")")
		case year >= 1970 && year <= 9999:
			b.WriteString(`{"$date": "` + formatDate(ms) + `"}`)
		default:
			b.WriteString(`{"$date": {"$numberLong": "` + strconv.FormatInt(ms, 10) + `"}}`)
		}
	case tNull:
		b.WriteString("null")
	case tRegex:
		pattern, options := v.Regex()
		b.WriteString(`{"$regularExpression": {"pattern": ` + jsonString(pattern) + `, "options": ` + jsonString(options) + `}}`)
	case tDBPointer:
		ns, id := v.DBPointer()
		b.WriteString(`{"$dbPointer": {"$ref": ` + jsonString(ns) + `, "$id": {"$oid": "` + id.Hex() + `"}}}`)
	case tJavaScript:
		b.WriteString(`{"$code": ` + jsonString(v.JavaScript()) + `}`)
	case tSymbol:
		b.WriteString(`{"$symbol": ` + jsonString(v.Symbol()) + `}`)
	case tCodeWithScope:
		code, scope := v.CodeWithScope()
		b.WriteString(`{"$code": ` + jsonString(code) + `, "$scope": `)
		writeValue(b, bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: scope}, sh)
		b.WriteString("}")
	case tInt:
		b.WriteString(strconv.FormatInt(int64(v.Int32()), 10))
	case tTimestamp:
		t, i := v.Timestamp()
		if sh {
			fmt.Fprintf(b, "Timestamp({t: %d, i: %d})", t, i)
			return
		}
		fmt.Fprintf(b, `{"$timestamp": {"t": %d, "i": %d}}`, t, i)
	case tLong:
		n := strconv.FormatInt(v.Int64(), 10)
		if sh {
			constructor("NumberLong", n)
			return
		}
		b.WriteString(`{"$numberLong": "` + n + `"}`)
	case tDecimal:
		if sh {
			constructor("NumberDecimal", v.Decimal128().String())
			return
		}
		b.WriteString(`{"$numberDecimal": "` + v.Decimal128().String() + `"}`)
	case tMinKey:
		if sh {
			b.WriteString("MinKey()")
			return
		}
		b.WriteString(`{"$minKey": 1}`)
	case tMaxKey:
		if sh {
			b.WriteString("MaxKey()")
			return
		}
		b.WriteString(`{"$maxKey": 1}`)
	default:
		b.WriteString("null")
	}
}

// jsonString is s as a JSON string, with no HTML escaped.
func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x2028 || r == 0x2029 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
