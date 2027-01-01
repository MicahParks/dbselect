package postgres

import (
	"context"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// byText are the types whose values have no equality, or one of something else: two boxes are equal by their areas, and
// two paths by how many points they have.
var byText = []string{"json", "xml", "jsonpath", "point", "box", "circle", "path", "polygon", "pg_snapshot", "txid_snapshot", "refcursor"}

// Filtered is the dialect for filters that compare whole values of the relation's columns.
func (d *DB) Filtered(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter) (engine.Dialect, error) {
	if !slices.ContainsFunc(filters, func(f *dbselectv1.ColumnFilter) bool { return f.HasEquals() || f.HasIn() }) {
		return dialect, nil
	}
	columns, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return engine.Dialect{}, err
	}
	return dialect.WithLoose(looseOf(columns)), nil
}

func looseOf(columns map[string]heldColumn) map[string]engine.Loose {
	out := map[string]engine.Loose{}
	for name, c := range columns {
		switch declared := c.held.declared; {
		case slices.ContainsFunc(byText, c.held.has):
			out[name] = engine.Loose{Equal: func(column, param, _ string) string { return column + "::text = " + param }}
		case strings.HasPrefix(declared, "reg"):
			// An oid is compared with it, which reads no name.
			out[name] = engine.Loose{Equal: func(column, param, _ string) string { return column + " = " + param + "::" + declared }}
		}
	}
	return out
}
