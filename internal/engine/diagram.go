package engine

import (
	"context"
	"fmt"
	"slices"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// DiagramColumn is a column of a schema's table as a schema-wide catalog query reads it, the rows in each table's
// ordinal order. One with no Name stands for a table of no columns.
type DiagramColumn struct {
	Table      string
	Name       string
	Type       string
	Nullable   bool
	PrimaryKey bool
}

// DiagramKey is a foreign key of a schema's table: its columns and the ones they reference, in key order.
type DiagramKey struct {
	Name       string
	Table      string
	Columns    []string
	RefSchema  string
	RefTable   string
	Referenced []string
}

// BuildDiagram is schema's diagram from its tables' columns and its foreign keys: each table with every column, in
// ordinal order. A key's referenced schema is kept only where it is not schema.
func BuildDiagram(schema string, columns []DiagramColumn, keys []DiagramKey) *dbselectv1.SchemaDiagram {
	var tables []*dbselectv1.DiagramTable
	var current *dbselectv1.DiagramTable
	for _, c := range columns {
		if current == nil || current.GetName() != c.Table {
			current = dbselectv1.DiagramTable_builder{Name: new(c.Table)}.Build()
			tables = append(tables, current)
		}
		if c.Name == "" {
			continue
		}
		current.SetColumns(append(current.GetColumns(), dbselectv1.DiagramColumn_builder{
			Name:       new(c.Name),
			DataType:   new(c.Type),
			PrimaryKey: new(c.PrimaryKey),
			Nullable:   new(c.Nullable),
		}.Build()))
	}
	out := make([]*dbselectv1.DiagramForeignKey, len(keys))
	for i, k := range keys {
		ref := k.RefSchema
		if ref == schema {
			ref = ""
		}
		out[i] = dbselectv1.DiagramForeignKey_builder{
			Name:              new(k.Name),
			Table:             new(k.Table),
			Columns:           k.Columns,
			ReferencedSchema:  new(ref),
			ReferencedTable:   new(k.RefTable),
			ReferencedColumns: k.Referenced,
		}.Build()
	}
	return dbselectv1.SchemaDiagram_builder{Tables: tables, ForeignKeys: out}.Build()
}

// DiagramByRelation is schema's diagram read a table at a time through Relation, for an engine with no
// schema-wide query: the first limit tables by name, and truncated where the schema has more.
func DiagramByRelation(ctx context.Context, db DB, schema string, limit int) (*dbselectv1.SchemaDiagram, error) {
	schemas, err := db.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range schemas {
		if s.GetName() != schema {
			continue
		}
		for _, r := range s.GetRelations() {
			if r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_TABLE {
				names = append(names, r.GetName())
			}
		}
	}
	slices.Sort(names)
	truncated := len(names) > limit
	if truncated {
		names = names[:limit]
	}
	var columns []DiagramColumn
	var keys []DiagramKey
	for _, name := range names {
		r, err := db.Relation(ctx, schema, name)
		if err != nil {
			return nil, fmt.Errorf("failed to read %s.%s: %w", schema, name, err)
		}
		for _, c := range r.GetColumns() {
			columns = append(columns, DiagramColumn{Table: name, Name: c.GetName(), Type: c.GetDataType(), Nullable: c.GetNullable(), PrimaryKey: c.GetPrimaryKey()})
		}
		for _, k := range r.GetConstraints() {
			if k.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
				continue
			}
			ref := k.GetReferencedSchema()
			if ref == "" {
				ref = schema
			}
			keys = append(keys, DiagramKey{Name: k.GetName(), Table: name, Columns: k.GetColumns(), RefSchema: ref, RefTable: k.GetReferencedTable(), Referenced: k.GetReferencedColumns()})
		}
	}
	d := BuildDiagram(schema, columns, keys)
	if truncated {
		d.SetTruncated(true)
	}
	return d, nil
}
