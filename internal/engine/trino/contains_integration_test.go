package trino

import (
	"context"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestContains searches for what a row shows in the types that Trino casts to no text, and in a time of day.
func TestContains(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()
	const in = "contains"
	rel := db.rel(in, "shown")
	t.Cleanup(func() {
		_, _ = db.db.ExecContext(context.WithoutCancel(ctx), "DROP TABLE IF EXISTS "+rel)
		_, _ = db.db.ExecContext(context.WithoutCancel(ctx), "DROP SCHEMA IF EXISTS "+quote(db.catalog, in))
	})
	for _, statement := range []string{
		"CREATE SCHEMA IF NOT EXISTS " + quote(db.catalog, in),
		"DROP TABLE IF EXISTS " + rel,
		"CREATE TABLE " + rel + ` (id integer, list array(varchar), pairs map(varchar, integer), part row("City" varchar, zip integer), bytes varbinary, at time(6))`,
		"INSERT INTO " + rel + ` VALUES
			(1, ARRAY['Math', 'it''s'], map(ARRAY['one'], ARRAY[1]), ROW('London', 10), X'DEAD0A', TIME '09:15:00'),
			(2, ARRAY['art'], map(ARRAY['two'], ARRAY[2]), ROW('Paris', 20), X'BEEF', TIME '17:45:00'),
			(3, NULL, NULL, NULL, NULL, NULL)`,
	} {
		if _, err := db.db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	tests := map[string]struct{ column, text, want string }{
		"an array's value":        {"list", "MATH", "1"},
		"an array as it is shown": {"list", `["art"]`, "2"},
		"a map's key":             {"pairs", `"two":2`, "2"},
		"a row's field":           {"part", "london", "1"},
		"a row's field by name":   {"part", `"zip":20`, "2"},
		"bytes as they are shown": {"bytes", `\xdead`, "1"},
		"bytes by their hex":      {"bytes", "EEF", "2"},
		"a time of day":           {"at", "17:", "2"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			filters := filter(tt.column, dbselectv1.ColumnFilter_builder{Contains: new(tt.text)})
			result, _, err := db.Rows(ctx, engine.RowsParams{Schema: in, Name: "shown", Limit: 10, Filters: filters, ExactCountThreshold: 1000})
			if err != nil {
				t.Fatal(err)
			}
			if got := nth(texts(result.GetRows()), 0); len(got) != 1 || got[0] != tt.want {
				t.Errorf("rows = %v, want %s", texts(result.GetRows()), tt.want)
			}
		})
	}
}
