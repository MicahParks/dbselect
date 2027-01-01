package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	relationSQL = `
SELECT engine, comment, coalesce(toInt64(total_rows), -1), coalesce(total_bytes, 0), primary_key, sorting_key,
       partition_key, create_table_query
FROM system.tables
WHERE database = ? AND name = ?`

	// partitionsSQL lists one more than shown, to tell a list that stopped. It needs SELECT on system.parts.
	partitionsSQL = `
SELECT partition, sum(rows), count(), sum(bytes_on_disk), sum(data_uncompressed_bytes)
FROM system.parts
WHERE database = ? AND table = ? AND active
GROUP BY partition
ORDER BY sum(bytes_on_disk) DESC, partition
LIMIT ?`

	columnsSQL = `
SELECT name, position, type, default_kind, default_expression, comment, is_in_primary_key, data_compressed_bytes
FROM system.columns
WHERE database = ? AND table = ?
ORDER BY position`
)

// maxPartitions bounds the partitions a relation lists.
const maxPartitions = 1000

// accessDenied is ClickHouse's refusal of a login that lacks a grant.
const accessDenied = 497

// merging is a table engine that merges a table's rows after they are written, which FINAL reads as merged: the
// family's own, and their Replicated and Shared forms.
var merging = regexp.MustCompile(`(Replacing|Summing|Aggregating|Collapsing|Coalescing|Graphite)MergeTree$`)

// table is what system.tables says of one.
type table struct {
	engine, comment, primaryKey, sortingKey, partitionKey, createQuery string
	rows                                                               float64
	bytes                                                              uint64
}

func (d *DB) table(ctx context.Context, schema, name string) (table, error) {
	var t table
	err := d.db.QueryRowContext(ctx, relationSQL, schema, name).
		Scan(&t.engine, &t.comment, &t.rows, &t.bytes, &t.primaryKey, &t.sortingKey, &t.partitionKey, &t.createQuery)
	if errors.Is(err, sql.ErrNoRows) {
		return t, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return t, fmt.Errorf("failed to look up the relation: %w", err)
	}
	return t, nil
}

// column is one of a relation's columns, as system.columns has it.
type column struct {
	name, dataType string
}

func (d *DB) columns(ctx context.Context, schema, name string) ([]column, error) {
	var out []column
	err := d.each(ctx, "SELECT name, type FROM system.columns WHERE database = ? AND table = ? ORDER BY position", []any{schema, name}, func(rows *sql.Rows) error {
		var c column
		if err := rows.Scan(&c.name, &c.dataType); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	})
	return out, err
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	t, err := d.table(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	kind := kindOf(t.engine)
	r := dbselectv1.RelationDetails_builder{
		Schema:         proto.String(schema),
		Name:           proto.String(name),
		Kind:           kind.Enum(),
		Comment:        proto.String(t.comment),
		TotalSizeBytes: proto.Uint64(t.bytes),
		EstimatedRows:  proto.Float64(t.rows),
		Tablespace:     proto.String(t.engine),
		PrimaryKey:     keyParts(t.primaryKey),
		RowEdits:       rowEdits(kind, t.engine).Enum(),
		MergesRows:     proto.Bool(merging.MatchString(t.engine)),
		PartitionKey:   proto.String(t.partitionKey),
		SortingKey:     proto.String(t.sortingKey),
	}.Build()

	var dataBytes uint64
	err = d.each(ctx, columnsSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var columnName, dataType, defaultKind, defaultExpression, comment string
		var ordinal uint32
		var primary bool
		var size uint64
		if err := rows.Scan(&columnName, &ordinal, &dataType, &defaultKind, &defaultExpression, &comment, &primary, &size); err != nil {
			return err
		}
		dataBytes += size
		c := dbselectv1.ColumnDetails_builder{
			Name:       proto.String(columnName),
			Ordinal:    proto.Uint32(ordinal),
			DataType:   proto.String(dataType),
			Category:   categoryOf(dataType).Enum(),
			Nullable:   proto.Bool(nullable(dataType)),
			PrimaryKey: proto.Bool(primary),
			Comment:    proto.String(comment),
			EnumLabels: enumLabels(dataType),
		}.Build()
		switch defaultKind {
		case "MATERIALIZED", "ALIAS":
			c.SetGenerated(defaultKind + " " + defaultExpression)
		case "DEFAULT", "EPHEMERAL":
			c.SetDefaultValue(defaultExpression)
		}
		r.SetColumns(append(r.GetColumns(), c))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list columns: %w", err)
	}
	r.SetSizeBytes(dataBytes)

	definition := t.createQuery
	var shown string
	if err := d.db.QueryRowContext(ctx, "SHOW CREATE TABLE "+quote(schema, name)).Scan(&shown); err == nil {
		definition = shown
	}
	r.SetDefinition(definition)
	if len(r.GetPrimaryKey()) > 0 {
		r.SetIndexes(append(r.GetIndexes(), dbselectv1.Index_builder{
			Name:       proto.String("PRIMARY KEY"),
			Definition: proto.String("PRIMARY KEY (" + t.primaryKey + ")"),
			Primary:    proto.Bool(true),
			Method:     proto.String("sparse"),
			Columns:    r.GetPrimaryKey(),
		}.Build()))
	}
	indexes, constraints, ttl := elements(definition)
	r.SetIndexes(append(r.GetIndexes(), indexes...))
	r.SetConstraints(constraints)
	engine.CheckColumns(r, sqlsplit.ClickHouse)
	r.SetTtl(ttl)
	if t.partitionKey != "" {
		if err := d.partitions(ctx, schema, name, r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// rowEdits is what dbSelect does to a relation's rows: a table takes new rows, and a dictionary or a view none.
func rowEdits(kind dbselectv1.RelationKind, tableEngine string) dbselectv1.RowEdits {
	if kind != dbselectv1.RelationKind_RELATION_KIND_TABLE || tableEngine == "Dictionary" {
		return dbselectv1.RowEdits_ROW_EDITS_NONE
	}
	return dbselectv1.RowEdits_ROW_EDITS_INSERT
}

// partitions lists a partitioned table's partitions, the largest first, from its active parts. A login without
// SELECT on system.parts lists none.
func (d *DB) partitions(ctx context.Context, schema, name string, r *dbselectv1.RelationDetails) error {
	var out []*dbselectv1.Partition
	err := d.each(ctx, partitionsSQL, []any{schema, name, maxPartitions + 1}, func(rows *sql.Rows) error {
		var partition string
		var count, size, uncompressed uint64
		var parts uint32
		if err := rows.Scan(&partition, &count, &parts, &size, &uncompressed); err != nil {
			return err
		}
		out = append(out, dbselectv1.Partition_builder{
			Name:                  proto.String(partition),
			RowCount:              proto.Uint64(count),
			SizeBytes:             proto.Uint64(size),
			UncompressedSizeBytes: proto.Uint64(uncompressed),
			PartCount:             proto.Uint32(parts),
		}.Build())
		return nil
	})
	var refused *clickhouse.Exception
	if errors.As(err, &refused) && refused.Code == accessDenied {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to list partitions: %w", err)
	}
	if len(out) > maxPartitions {
		out = out[:maxPartitions]
		r.SetPartitionsTruncated(true)
	}
	r.SetPartitions(out)
	return nil
}

// elements reads a CREATE TABLE's skipping indexes, checks, and table TTL from its text, which SHOW CREATE TABLE
// writes one a line: system.data_skipping_indices and system.constraints need grants a login may not hold, and
// system.tables keeps the TTL only inside engine_full. A column's TTL is on its column's line.
func elements(definition string) ([]*dbselectv1.Index, []*dbselectv1.Constraint, string) {
	var indexes []*dbselectv1.Index
	var constraints []*dbselectv1.Constraint
	var ttl string
	for _, line := range strings.Split(definition, "\n") {
		line = strings.TrimSuffix(strings.TrimSpace(line), ",")
		switch {
		case strings.HasPrefix(line, "TTL "):
			ttl = strings.TrimPrefix(line, "TTL ")
		case strings.HasPrefix(line, "INDEX "):
			name, rest := identifier(strings.TrimPrefix(line, "INDEX "))
			i := strings.LastIndex(rest, " TYPE ")
			if i < 0 {
				continue
			}
			method, _, _ := strings.Cut(rest[i+len(" TYPE "):], " GRANULARITY")
			indexes = append(indexes, dbselectv1.Index_builder{
				Name:       proto.String(name),
				Definition: proto.String(line),
				Method:     proto.String(method),
				Columns:    []string{strings.TrimSpace(rest[:i])},
			}.Build())
		case strings.HasPrefix(line, "CONSTRAINT "):
			name, rest := identifier(strings.TrimPrefix(line, "CONSTRAINT "))
			check, ok := strings.CutPrefix(rest, "CHECK ")
			if !ok {
				continue
			}
			constraints = append(constraints, dbselectv1.Constraint_builder{
				Name:       proto.String(name),
				Kind:       dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
				Definition: proto.String(check),
			}.Build())
		}
	}
	return indexes, constraints, ttl
}

// identifier reads the name at the start of s, quoted in backticks or bare, and returns what follows it.
func identifier(s string) (string, string) {
	if !strings.HasPrefix(s, "`") {
		name, rest, _ := strings.Cut(s, " ")
		return name, rest
	}
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '`':
			return b.String(), strings.TrimSpace(s[i+1:])
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), ""
}

// keyParts are a key's columns or expressions in order, as system.tables writes them: "a, toDate(b)".
func keyParts(key string) []string {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	if enclosed(key) {
		// A key written in parentheses is its tuple's parts.
		key = key[1 : len(key)-1]
	}
	parts := parameters("k(" + key + ")")
	for i, p := range parts {
		if name, rest := identifier(p); rest == "" {
			parts[i] = name
		}
	}
	return parts
}

// enclosed is text whose first parenthesis closes at its end: (a, b), not (a) * (b).
func enclosed(s string) bool {
	if !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
		return false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i < len(s)-1 {
				return false
			}
		}
	}
	return depth == 0
}

func nullable(dataType string) bool {
	t := strings.TrimSpace(dataType)
	if wraps(t, "LowCardinality") {
		t = strings.TrimSpace(t[len("LowCardinality(") : len(t)-1])
	}
	return wraps(t, "Nullable")
}

// enumLabels are an Enum's names in order: Enum8('a' = 1, 'b' = 2) has a and b.
func enumLabels(dataType string) []string {
	if f := family(dataType); f != "Enum8" && f != "Enum16" {
		return nil
	}
	var labels []string
	for _, p := range args(dataType) {
		literal, _, _ := strings.Cut(p, " = ")
		if label, err := unquote(strings.TrimSpace(literal)); err == nil {
			labels = append(labels, label)
		}
	}
	return labels
}

// unquote reads a string literal in single quotes, its backslash escapes undone.
func unquote(literal string) (string, error) {
	if len(literal) < 2 || literal[0] != '\'' || closing(literal, 0) != len(literal) {
		return "", fmt.Errorf("%s is not a string literal", literal)
	}
	s := literal[1 : len(literal)-1]
	if !strings.ContainsAny(s, `\'`) {
		return s, nil
	}
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c != '\\' || i+1 == len(s) {
			// A quote within is doubled.
			if out.WriteByte(c); c == '\'' {
				i++
			}
			continue
		}
		i++
		if at := strings.IndexByte(`abefnrtv0`, s[i]); at >= 0 {
			out.WriteByte("\a\b\x1b\f\n\r\t\v\x00"[at])
			continue
		}
		if s[i] == 'x' && i+2 < len(s) {
			if b, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(b))
				i += 2
				continue
			}
		}
		if !strings.ContainsRune("\\'\"`/=", rune(s[i])) {
			out.WriteByte('\\')
		}
		out.WriteByte(s[i])
	}
	return out.String(), nil
}
