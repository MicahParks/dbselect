package elasticsearch

import (
	"bytes"
	"encoding/json"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// textOf is a value of an answer as a cell: a string as itself, a number as the server wrote it, so a long and an
// unsigned_long keep every digit, a boolean as true or false, and an object or an array as its JSON, compacted.
func textOf(v json.RawMessage) *dbselectv1.Cell {
	v = bytes.TrimSpace(v)
	switch {
	case len(v) == 0 || string(v) == "null":
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	case v[0] == '"':
		var s string
		if json.Unmarshal(v, &s) == nil {
			return dbselectv1.Cell_builder{Text: proto.String(s)}.Build()
		}
	case v[0] == '{' || v[0] == '[':
		var b bytes.Buffer
		if json.Compact(&b, v) == nil {
			return dbselectv1.Cell_builder{Text: proto.String(b.String())}.Build()
		}
	}
	return dbselectv1.Cell_builder{Text: proto.String(string(v))}.Build()
}

// valuesOf is a field's values as the fields API returns them, always a list: one value as itself, several as their
// JSON list, none as NULL.
func valuesOf(values []json.RawMessage) *dbselectv1.Cell {
	switch len(values) {
	case 0:
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	case 1:
		return textOf(values[0])
	}
	list, _ := json.Marshal(values)
	return textOf(list)
}

// categoryOf is how the client shows a type of either SQL's results or a mapping: Elasticsearch's SQL names a
// mapping's types (datetime for a date), OpenSearch's its own (timestamp, string, struct).
func categoryOf(typeName string) dbselectv1.TypeCategory {
	switch strings.ToLower(typeName) {
	case "byte", "short", "integer", "long", "unsigned_long", "float", "half_float", "scaled_float", "double",
		"tinyint", "smallint", "bigint", "real", "token_count":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
	case "boolean":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
	case "date", "date_nanos", "datetime", "timestamp", "time":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
	case "object", "nested", "flattened", "flat_object", "struct", "array":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_JSON
	case "keyword", "text", "match_only_text", "wildcard", "constant_keyword", "ip", "version", "string",
		"varchar", "binary", "geo_point", "geo_shape", "shape", "point":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

func resultColumn(name, typeName string) *dbselectv1.ResultColumn {
	return dbselectv1.ResultColumn_builder{
		Name:     proto.String(name),
		DataType: proto.String(typeName),
		Category: categoryOf(typeName).Enum(),
	}.Build()
}
