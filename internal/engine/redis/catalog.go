package redis

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// table is the one relation of each logical database: its keys.
const table = "keys"

// The table's columns. A key is its row key; ttl is NULL where the key never expires; size is a string's length in
// bytes, or the count of a collection's items; value is a string's text, or a collection as JSON.
const (
	colKey   = "key"
	colType  = "type"
	colTTL   = "ttl"
	colSize  = "size"
	colValue = "value"
)

var columnNames = []string{colKey, colType, colTTL, colSize, colValue}

type column struct {
	name     string
	dataType string
	category dbselectv1.TypeCategory
	nullable bool
	comment  string
	// defaultValue is what an insert that leaves the column out takes, and generated a column no insert or edit
	// sets.
	defaultValue string
	generated    string
}

var columns = []column{
	{colKey, "key", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, false, "the key's name", "", ""},
	{colType, "type", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, false, "string, hash, list, set, zset, stream, or a module's type, as TYPE says", "string", ""},
	{colTTL, "seconds", dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, true, "the seconds until it expires, NULL where it never does", "", ""},
	{colSize, "integer", dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, true, "a string's length in bytes, or a collection's count of items", "", "STRLEN, HLEN, LLEN, SCARD, ZCARD, or XLEN of the value"},
	{colValue, "value", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, true, "a string's text, or a hash, list, set, sorted set, or stream as JSON", "", ""},
}

// schemaIndex reads a schema's name as the logical database it is.
func (d *DB) schemaIndex(schema, name string) (int, error) {
	n, err := strconv.Atoi(schema)
	if err != nil || n < 0 || n >= d.databases || strconv.Itoa(n) != schema || (name != "" && name != table) {
		return 0, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return n, nil
}

// keyspace is INFO keyspace's count of keys in each logical database that holds any.
func (d *DB) keyspace(ctx context.Context) (map[int]float64, error) {
	info, err := d.client(d.index).Info(ctx, "keyspace").Result()
	if err != nil {
		return nil, err
	}
	counts := map[int]float64{}
	for name, value := range infoFields(info) {
		index, ok := strings.CutPrefix(name, "db")
		n, err := strconv.Atoi(index)
		if !ok || err != nil {
			continue
		}
		for part := range strings.SplitSeq(value, ",") {
			if keys, ok := strings.CutPrefix(part, "keys="); ok {
				count, _ := strconv.ParseFloat(keys, 64)
				counts[n] = count
			}
		}
	}
	return counts, nil
}

// Catalog is every logical database as a schema of one table. There are no system schemas.
func (d *DB) Catalog(ctx context.Context, _ bool) ([]*dbselectv1.Schema, error) {
	counts, err := d.keyspace(ctx)
	if err != nil {
		return nil, err
	}
	schemas := make([]*dbselectv1.Schema, d.databases)
	for i := range schemas {
		schemas[i] = dbselectv1.Schema_builder{
			Name: proto.String(strconv.Itoa(i)),
			Relations: []*dbselectv1.Relation{dbselectv1.Relation_builder{
				Name:          proto.String(table),
				Kind:          dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
				EstimatedRows: proto.Float64(counts[i]),
				Columns:       columnNames,
			}.Build()},
		}.Build()
	}
	return schemas, nil
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	index, err := d.schemaIndex(schema, name)
	if err != nil {
		return nil, err
	}
	size, err := d.client(index).DBSize(ctx).Result()
	if err != nil {
		return nil, err
	}
	details := make([]*dbselectv1.ColumnDetails, len(columns))
	for i, c := range columns {
		details[i] = dbselectv1.ColumnDetails_builder{
			Name:         proto.String(c.name),
			Ordinal:      proto.Uint32(uint32(i + 1)),
			DataType:     proto.String(c.dataType),
			Category:     c.category.Enum(),
			Nullable:     proto.Bool(c.nullable),
			PrimaryKey:   proto.Bool(c.name == colKey),
			Comment:      proto.String(c.comment),
			DefaultValue: proto.String(c.defaultValue),
			Generated:    proto.String(c.generated),
		}.Build()
	}
	return dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(table),
		Kind:          dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
		Comment:       proto.String("the keys of logical database " + schema),
		EstimatedRows: proto.Float64(float64(size)),
		Columns:       details,
		PrimaryKey:    []string{colKey},
		RowKey:        []string{colKey},
	}.Build(), nil
}

func resultColumns() []*dbselectv1.ResultColumn {
	out := make([]*dbselectv1.ResultColumn, len(columns))
	for i, c := range columns {
		out[i] = dbselectv1.ResultColumn_builder{
			Name:     proto.String(c.name),
			DataType: proto.String(c.dataType),
			Category: c.category.Enum(),
		}.Build()
	}
	return out
}
