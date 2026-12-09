package mongodb

import (
	"math"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func decimal(s string) bson.Decimal128 {
	d, _ := bson.ParseDecimal128(s)
	return d
}

var oid = bson.ObjectID{0x65, 0xa1, 0xb2, 0xc3, 0xd4, 0xe5, 0xf6, 0x07, 0x18, 0x29, 0x3a, 0x4b}

func TestCells(t *testing.T) {
	at := bson.NewDateTimeFromTime(time.Date(2026, 11, 26, 10, 0, 0, 500_000_000, time.UTC))
	tests := map[string]struct {
		value    any
		text     string
		t        string
		category dbselectv1.TypeCategory
	}{
		"a string":       {"shipped", "shipped", tString, dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
		"an int":         {int32(7), "7", tInt, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
		"a long":         {int64(5_000_000_000), "5000000000", tLong, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
		"a whole double": {2.0, "2", tDouble, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
		"a tiny double":  {2.5e-9, "2.5e-09", tDouble, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
		"infinity":       {math.Inf(-1), "-Infinity", tDouble, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
		"a decimal":      {decimal("0.110"), "0.110", tDecimal, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
		"a date":         {at, "2026-11-26T10:00:00.500Z", tDate, dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
		"an ObjectId":    {oid, "65a1b2c3d4e5f60718293a4b", tObjectID, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
		"a UUID":         {bson.Binary{Subtype: 4, Data: []byte{0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}}, "6ba7b810-9dad-11d1-80b4-00c04fd430c8", tUUID, dbselectv1.TypeCategory_TYPE_CATEGORY_UUID},
		"a document":     {bson.D{{Key: "n", Value: int64(1)}, {Key: "at", Value: at}, {Key: "id", Value: oid}}, `{"n": {"$numberLong": "1"}, "at": {"$date": "2026-11-26T10:00:00.500Z"}, "id": {"$oid": "65a1b2c3d4e5f60718293a4b"}}`, tObject, dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
		"an array":       {bson.A{int32(1), "two", 3.0, nil}, `[1, "two", 3.0, null]`, tArray, dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
		"a binary":       {bson.Binary{Subtype: 0, Data: []byte("hi")}, `{"$binary": {"base64": "aGk=", "subType": "00"}}`, tBinary, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
		"a regex":        {bson.Regex{Pattern: "^a", Options: "i"}, `{"$regularExpression": {"pattern": "^a", "options": "i"}}`, tRegex, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
		"a bool":         {true, "true", tBool, dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL},
		"a timestamp":    {bson.Timestamp{T: 5, I: 1}, `{"$timestamp": {"t": 5, "i": 1}}`, tTimestamp, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			v := rawOf(tt.value)
			if got := cellOf(v); got.GetText() != tt.text || got.GetIsNull() {
				t.Errorf("cell %q, want %q", got.GetText(), tt.text)
			}
			if typeOf(v) != tt.t || categoryOf(tt.t) != tt.category {
				t.Errorf("type %s %s", typeOf(v), categoryOf(tt.t))
			}
			back, ok := valueAs(tt.text, tt.t)
			if !ok {
				t.Fatalf("%q does not read back as %s", tt.text, tt.t)
			}
			if got := rawOf(back); !got.Equal(v) && !(tt.t == tDouble && got.Double() == v.Double()) {
				t.Errorf("read back as %s, not %s", ejson(got), ejson(v))
			}
		})
	}
	if !cellOf(rawOf(nil)).GetIsNull() {
		t.Error("null is not NULL")
	}
}

func TestValueFor(t *testing.T) {
	cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
	tests := map[string]struct {
		text  string
		types []string
		want  string
		err   bool
	}{
		"the first type it is":    {"42", []string{tInt, tString}, "42", false},
		"else the next":           {"forty", []string{tInt, tString}, `"forty"`, false},
		"none of them":            {"forty", []string{tInt, tDate}, "", true},
		"a long stays a long":     {"7", []string{tLong}, `{"$numberLong": "7"}`, false},
		"an object of no type":    {`{"a": 1}`, nil, `{"a": 1}`, false},
		"text of no type":         {"42", []string{tNull}, `"42"`, false},
		"Extended JSON's object":  {`{"n": {"$numberLong": "3"}}`, []string{tObject}, `{"n": {"$numberLong": "3"}}`, false},
		"an array not an object":  {`[1]`, []string{tObject}, "", true},
		"a date by its day alone": {"2026-11-26", []string{tDate}, `{"$date": "2026-11-26T00:00:00.000Z"}`, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			v, err := valueFor("f", cell(tt.text), tt.types)
			if (err != nil) != tt.err {
				t.Fatalf("err %v", err)
			}
			if err == nil && ejson(rawOf(v)) != tt.want {
				t.Errorf("got %s, want %s", ejson(rawOf(v)), tt.want)
			}
		})
	}
}

func TestCandidates(t *testing.T) {
	tests := map[string]struct {
		text  string
		types []string
		want  string
	}{
		"an ObjectId's hex":            {"65a1b2c3d4e5f60718293a4b", []string{tObjectID}, `[{"$oid": "65a1b2c3d4e5f60718293a4b"}]`},
		"a number of a mixed field":    {"42", []string{tInt, tString}, `["42", {"$numberLong": "42"}]`},
		"a type the field has none of": {"42", []string{tDate}, `["42", {"$numberLong": "42"}]`},
		"a decimal text":               {"1.5", []string{tDecimal}, `[1.5, {"$numberDecimal": "1.5"}]`},
		"text alone":                   {"shipped", []string{tString}, `["shipped"]`},
		"a boolean":                    {"true", []string{tBool}, `[true]`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := ejson(rawOf(bson.A(candidates(tt.text, tt.types)))); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestShell(t *testing.T) {
	doc := bson.D{{Key: "_id", Value: oid}, {Key: "$set", Value: bson.D{{Key: "n", Value: int64(2)}, {Key: "a b", Value: 1.0}, {Key: "at", Value: bson.DateTime(0)}}}}
	want := `{_id: ObjectId("65a1b2c3d4e5f60718293a4b"), $set: {n: NumberLong("2"), "a b": 1.0, at: ISODate("1970-01-01T00:00:00.000Z")}}`
	if got := shell(rawOf(doc)); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	p := &parser{runes: []rune(want)}
	v, err := p.value()
	if err != nil {
		t.Fatal(err)
	}
	back, err := toDocument(v)
	if err != nil {
		t.Fatal(err)
	}
	if !bson.Raw(docOf(doc)).Lookup("$set").Equal(back.Lookup("$set")) || !back.Lookup("_id").Equal(rawOf(oid)) {
		t.Errorf("the console reads it back as %s", ejson(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: back}))
	}
}
