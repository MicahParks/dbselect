package files

import (
	"context"
	"maps"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// loneDB is what a dump and a backup have in common: each is a connection of its own, which takes no other file. It names
// no plan of a statement, which would be SQLite's of a file.
type loneDB struct {
	engine.DB
	inner *DB
	// refusal is its answer to what is asked of one data file among several.
	refusal error
}

func openLone(h *held, refusal error) loneDB {
	db := openHeld(h, nil)
	return loneDB{DB: db, inner: db, refusal: refusal}
}

// Hold is its tables, for a query that reads them beside another connection's.
func (d loneDB) Hold() (filedb.Source, func()) { return d.inner.Hold() }

func (loneDB) QueriesReadOnly() {}
func (loneDB) OpensReadOnly()   {}

func (d loneDB) OpenFile(string) (*dbselectv1.OpenFile, error) { return nil, d.refusal }

func (loneDB) FileProblems(context.Context, string) ([]*dbselectv1.FileProblem, error) {
	return nil, nil
}

func (d loneDB) SummarizeColumn(context.Context, string, string) (*dbselectv1.ColumnSummary, error) {
	return nil, d.refusal
}

func (d loneDB) FindRow(context.Context, string, uint64) (uint64, bool, error) {
	return 0, false, d.refusal
}

// schemas puts a catalog together: schema is the one of a name, made where there is none yet.
func schemas() (schema func(name string) *dbselectv1.Schema, sorted func() []*dbselectv1.Schema) {
	named := map[string]*dbselectv1.Schema{}
	schema = func(name string) *dbselectv1.Schema {
		if named[name] == nil {
			named[name] = dbselectv1.Schema_builder{Name: proto.String(name)}.Build()
		}
		return named[name]
	}
	return schema, func() []*dbselectv1.Schema {
		return slices.SortedFunc(maps.Values(named), func(a, b *dbselectv1.Schema) int { return strings.Compare(a.GetName(), b.GetName()) })
	}
}
