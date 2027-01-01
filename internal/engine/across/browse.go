package across

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// Catalog lists each connection as a schema, and its tables and views by the names that come after the connection's in
// a statement.
func (d *DB) Catalog(ctx context.Context, _ bool) ([]*dbselectv1.Schema, error) {
	sources := d.sources()
	out := make([]*dbselectv1.Schema, len(sources))
	err := together(indexes(len(sources)), func(i int) error {
		s := &source{Source: sources[i]}
		out[i] = dbselectv1.Schema_builder{Name: &s.Name}.Build()
		if Unreadable(s.Source) != "" {
			return nil
		}
		schemas, err := s.DB.Catalog(ctx, false)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// One connection that does not answer hides no other's tables.
			return nil
		}
		if _, ok := s.DB.(filedb.Holder); !ok {
			d.keep(s.ID, schemas)
		}
		for _, schema := range schemas {
			for _, r := range schema.GetRelations() {
				r = proto.CloneOf(r)
				r.SetName((&tableName{schema: schema.GetName(), name: r.GetName()}).shown(s))
				out[i].SetRelations(append(out[i].GetRelations(), r))
			}
		}
		return nil
	})
	return out, err
}

func indexes(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// at is the connection of a schema of Catalog's, and a relation there by its own names.
func (d *DB) at(ctx context.Context, schema, name string) (engine.DB, *tableName, error) {
	all := d.sources()
	i := slices.IndexFunc(all, func(s Source) bool { return s.Name == schema })
	if i < 0 {
		return nil, nil, fmt.Errorf("%w: %s is no open connection", engine.ErrRelationNotFound, schema)
	}
	s := &source{Source: all[i]}
	if of, ok := s.DB.(filedb.Holder); ok {
		files, release := of.Hold()
		defer release()
		s.files = files
	}
	for _, anew := range []bool{false, true} {
		tables, err := d.tables(ctx, s, anew)
		if err != nil {
			return nil, nil, err
		}
		for _, t := range tables {
			if t.shown(s) == name {
				return s.DB, &t, nil
			}
		}
	}
	return nil, nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
}

// Relation is a table's columns and keys, as its own database has them. What is changed by them is its own
// connection's.
func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	db, t, err := d.at(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	of, err := db.Relation(ctx, t.schema, t.name)
	if err != nil {
		return nil, err
	}
	return dbselectv1.RelationDetails_builder{
		Schema: &schema, Name: &name, Kind: of.GetKind().Enum(), Comment: proto.String(of.GetComment()), Columns: of.GetColumns(),
		PrimaryKey: of.GetPrimaryKey(), Indexes: of.GetIndexes(), EstimatedRows: proto.Float64(of.GetEstimatedRows()),
	}.Build(), nil
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	db, t, err := d.at(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	p.Schema, p.Name = t.schema, t.name
	return db.Rows(ctx, p)
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error) {
	db, t, err := d.at(ctx, schema, name)
	if err != nil {
		return 0, err
	}
	return db.Count(ctx, t.schema, t.name, filters, where)
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	db, t, err := d.at(ctx, schema, name)
	if err != nil {
		return nil, false, err
	}
	return db.DistinctValues(ctx, t.schema, t.name, column, limit)
}
