package postgres

import (
	"cmp"
	"context"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// byText are the types whose values have no equality, or one of something else: two boxes are equal by their areas, two
// paths by how many points they have, and two segments that are near enough. The last four are PostGIS's and ltree's.
var byText = []string{
	"json", "xml", "jsonpath", "point", "box", "circle", "path", "polygon", "lseg", "pg_snapshot", "txid_snapshot", "refcursor",
	"box2d", "box3d", "lquery", "ltxtquery",
}

// Filtered is the dialect for filters, by the types of the relation's columns.
func (d *DB) Filtered(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter) (engine.Dialect, error) {
	if len(filters) == 0 {
		return d.dialect(), nil
	}
	columns, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return engine.Dialect{}, err
	}
	return d.dialect().WithLoose(looseOf(columns)), nil
}

// typed reports a type whose comparison leaves a value without one unread: an oid is compared with a regclass, and takes
// no name, and a record of no type with any, and reads nothing.
func (t *heldType) typed() bool {
	return strings.HasPrefix(strings.TrimPrefix(t.declared, "pg_catalog."), "reg") || t.kind == "record" && t.by.Equal == ""
}

// asText renders a column as its type's own text. A cast to text runs the function that the type's owner made of it.
func asText(expr string) string {
	return "CASE WHEN " + expr + " IS NULL THEN NULL ELSE pg_catalog.format('%s', " + expr + ") END"
}

func looseOf(columns map[string]heldColumn) map[string]engine.Loose {
	out := make(map[string]engine.Loose, len(columns))
	for name, c := range columns {
		loose := engine.Loose{By: c.held.by}
		declared, text := c.held.declared, dialect.Text
		if c.held.cast {
			text, loose.Text = asText, asText
		}
		switch {
		case slices.ContainsFunc(byText, c.held.has):
			loose.Equal = func(column, param, _ string) string {
				return text(column) + " OPERATOR(pg_catalog.=) " + param
			}
			loose.Shown = func(column, param, _ string) string { return column + "::text = " + param }
		case c.held.typed():
			loose.Equal = func(column, param, _ string) string {
				return column + " OPERATOR(pg_catalog.=) " + param + "::" + cmp.Or(loose.By.Type, declared)
			}
			loose.Shown = func(column, param, _ string) string { return column + " = " + param + "::" + declared }
		}
		out[name] = loose
	}
	return out
}
