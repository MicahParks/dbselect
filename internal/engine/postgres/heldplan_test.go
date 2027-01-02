package postgres

import (
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// TestMigrationHoldsKept writes a migration that makes a view again as its snapshot has it. Text of the view's that psql
// would run as more than the view is refused, though the view itself is in no change.
func TestMigrationHoldsKept(t *testing.T) {
	side := func(dataType, collation, query string) *snapshot.File {
		return &snapshot.File{
			Engine: "postgresql", ServerVersion: "17.0", Schema: "public", Taken: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
			Tables: []snapshot.Relation{{Kind: "table", Name: "t", Columns: []snapshot.Column{{Name: "a", Type: dataType, Nullable: true, Collation: collation}}}},
			Views:  []snapshot.Relation{{Kind: "view", Name: "v", Columns: []snapshot.Column{{Name: "a", Type: dataType, Nullable: true}}, Query: snapshot.Text(query)}},
		}
	}
	const honest = "SELECT a FROM t"
	tests := map[string]struct {
		was, query, collation string
		refused, without      string
	}{
		"a view":                         {was: honest, query: honest, collation: `COLLATE "C"`},
		"a view and a command of psql's": {was: honest + ` \! touch x`, query: honest, refused: "a command of the database's own client"},
		"a view and a statement":         {was: honest + "; DROP TABLE t", query: honest, refused: "it holds 2 statements"},
		"a collation and a column":       {was: honest, query: honest, collation: `COLLATE "C", DROP COLUMN b`, without: "DROP COLUMN"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			source, target := side("varchar(20)", "", tt.query), side("varchar(10)", tt.collation, tt.was)
			m, err := engine.PlanMigration(t.Context(), Driver{}, source, target, []string{"table:t/column:a"})
			if (err == nil) != (tt.refused == "") || err != nil && !strings.Contains(err.Error(), tt.refused) {
				t.Fatalf("got %v, want %q", err, tt.refused)
			}
			if err != nil {
				return
			}
			up := strings.Join(engine.Displays(m.Up.Statements), "\n")
			if !strings.Contains(up, "TYPE varchar(20)") || !strings.Contains(up, "DROP VIEW") || tt.without != "" && strings.Contains(up, tt.without) {
				t.Errorf("the up is:\n%s", up)
			}
		})
	}
}

// TestMigrationHoldsArguments drops a function of a snapshot by its arguments' types, whose text may name another function.
func TestMigrationHoldsArguments(t *testing.T) {
	side := func(routines ...snapshot.Routine) *snapshot.File {
		return &snapshot.File{Engine: "postgresql", ServerVersion: "17.0", Schema: "public", Taken: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC), Routines: routines}
	}
	tests := map[string]struct {
		dataType, want string
	}{
		"one type":             {dataType: "character varying[]", want: `DROP FUNCTION "public"."f"(character varying[])`},
		"another function's":   {dataType: "integer), other.kept(integer"},
		"another's, after one": {dataType: "integer, integer"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := snapshot.Routine{
				ID: "f(" + tt.dataType + ")", Name: "f", Kind: "function", Arguments: []snapshot.Argument{{Mode: "in", Type: tt.dataType}}, Returns: "integer", Language: "sql",
				Source: "CREATE FUNCTION public.f(character varying[]) RETURNS integer LANGUAGE sql AS $$ SELECT 1 $$",
			}
			m, err := engine.PlanMigration(t.Context(), Driver{}, side(), side(f), []string{"routine:" + f.ID})
			if (err == nil) != (tt.want != "") || err != nil && !strings.Contains(err.Error(), "of an argument of f is") {
				t.Fatalf("got %v", err)
			}
			if err == nil && !strings.Contains(strings.Join(engine.Displays(m.Up.Statements), "\n"), tt.want) {
				t.Errorf("the up is %q", engine.Displays(m.Up.Statements))
			}
		})
	}
}
