package server

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

func listing(id, schema, name string) *dbselectv1.ListDependenciesRequest {
	return dbselectv1.ListDependenciesRequest_builder{
		ConnectionId: proto.String(id),
		Object: dbselectv1.DependencyObject_builder{
			Kind:   dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE.Enum(),
			Schema: proto.String(schema),
			Name:   proto.String(name),
		}.Build(),
		Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY.Enum(),
	}.Build()
}

func retyping(table, column, dataType string) *dbselectv1.SchemaChange {
	return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{
		Name: proto.String(table),
		Changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{
			AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String(column), DataType: proto.String(dataType)}.Build(),
		}.Build()},
	}.Build()}.Build()
}

func TestDependenciesRefused(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	noObject, noDirection, noTable := listing(id, "main", "people"), listing(id, "main", "people"), listing(id, "main", "nope")
	usesOfColumn := listing(id, "main", "people")
	usesOfColumn.SetColumn("name")
	usesOfColumn.SetDirection(dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES)
	noObject.ClearObject()
	noDirection.ClearDirection()
	for name, tt := range map[string]struct {
		req  *dbselectv1.ListDependenciesRequest
		want connect.Code
	}{
		"no object":    {noObject, connect.CodeInvalidArgument},
		"no direction": {noDirection, connect.CodeInvalidArgument},
		"no such one":  {noTable, connect.CodeNotFound},
		"a column's":   {usesOfColumn, connect.CodeInvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := b.db.ListDependencies(ctx, tt.req)
			wantCode(t, err, tt.want)
		})
	}
	t.Run("views remade where the engine remakes none", func(t *testing.T) {
		_, err := b.db.AlterTable(ctx, dbselectv1.AlterTableRequest_builder{
			ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people"),
			Changes:     retyping("people", "name", "TEXT").GetAlterTable().GetChanges(),
			RemakeViews: []*dbselectv1.ViewRef{dbselectv1.ViewRef_builder{Schema: proto.String("main"), Name: proto.String("v")}.Build()},
		}.Build())
		wantCode(t, err, connect.CodeUnimplemented)
	})
	t.Run("an engine that reads none", func(t *testing.T) {
		s := startWith(t, sqliteConfig(newFile(t)), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}})
		b := s.browser(t)
		id := b.connect(t, saved("notes")).GetId()
		_, err := b.db.ListDependencies(ctx, listing(id, "main", "people"))
		wantCode(t, err, connect.CodeUnimplemented)
		_, err = b.db.AssessDependents(ctx, dbselectv1.AssessDependentsRequest_builder{Target: dbselectv1.SchemaRef_builder{ConnectionId: proto.String(id), Schema: proto.String("main")}.Build()}.Build())
		wantCode(t, err, connect.CodeUnimplemented)
	})
}

// TestRemakeViews gives a column three nested views use another type, from the Structure tab's request and from
// schema compare's.
func TestRemakeViews(t *testing.T) {
	url := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set DBSELECT_TEST_DATABASE_URL to run")
	}
	cfg := config.Default()
	cfg.Connections = []config.Connection{{Name: "plain", URL: url}}
	b := start(t, cfg).browser(t)
	ctx := t.Context()
	id := b.connect(t, saved("plain")).GetId()
	statements := func(ctx context.Context, sql string) events {
		t.Helper()
		got, err := b.execute(ctx, query(id, sql))
		if err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("%s: %v: %v", sql, err, got)
		}
		return got
	}
	const to, from = "dbselect_rpc_remade", "dbselect_rpc_remade_from"
	const drop = "DROP SCHEMA IF EXISTS " + to + " CASCADE;\nDROP SCHEMA IF EXISTS " + from + " CASCADE;\n"
	t.Cleanup(func() { statements(context.WithoutCancel(ctx), drop) })
	setup := drop
	for schema, dataType := range map[string]string{to: "integer", from: "bigint"} {
		setup += strings.ReplaceAll(`CREATE SCHEMA {s};
CREATE TABLE {s}.orders (id integer PRIMARY KEY, total `+dataType+`);
CREATE VIEW {s}.one AS SELECT id, total FROM {s}.orders;
CREATE VIEW {s}.two WITH (security_barrier = true) AS SELECT total FROM {s}.one;
CREATE VIEW {s}.three AS SELECT total FROM {s}.two;
GRANT SELECT ON {s}.two TO PUBLIC;
COMMENT ON COLUMN {s}.three.total IS 'kept';
`, "{s}", schema)
	}
	statements(ctx, setup)

	assess := func(changes ...*dbselectv1.SchemaChange) *dbselectv1.ChangeDependents {
		t.Helper()
		res, err := b.db.AssessDependents(ctx, dbselectv1.AssessDependentsRequest_builder{
			Target: dbselectv1.SchemaRef_builder{ConnectionId: proto.String(id), Schema: proto.String(to)}.Build(), Changes: changes,
		}.Build())
		if err != nil {
			t.Fatal(err)
		}
		if len(res.GetChanges()) != 1 {
			t.Fatalf("%d of the changes have dependents: %v", len(res.GetChanges()), res)
		}
		return res.GetChanges()[0]
	}
	refs := func(views []*dbselectv1.BlockingView) []*dbselectv1.ViewRef {
		var out []*dbselectv1.ViewRef
		for _, v := range views {
			out = append(out, dbselectv1.ViewRef_builder{Schema: proto.String(v.GetSchema()), Name: proto.String(v.GetName())}.Build())
		}
		return out
	}
	kept := func(t *testing.T, dataType string) {
		t.Helper()
		got := statements(ctx, `SELECT (SELECT string_agg(format_type(atttypid, atttypmod), ',') FROM pg_attribute a JOIN pg_class c ON c.oid = attrelid WHERE relnamespace = '`+to+`'::regnamespace AND relkind IN ('r', 'v') AND attname = 'total')
			|| ' ' || (SELECT relacl::text LIKE '%=r/%' AND reloptions = '{security_barrier=true}' FROM pg_class WHERE oid = '`+to+`.two'::regclass) || ' ' || col_description('`+to+`.three'::regclass, 1)`)
		if text := got[2].GetRows().GetRows()[0].GetCells()[0].GetText(); text != strings.Repeat(dataType+",", 3)+dataType+" true kept" {
			t.Errorf("the views hold %q", text)
		}
	}
	alter := func(dataType string, views []*dbselectv1.ViewRef, validateOnly bool) (*dbselectv1.AlterTableResponse, error) {
		return b.db.AlterTable(ctx, dbselectv1.AlterTableRequest_builder{
			ConnectionId: proto.String(id), Schema: proto.String(to), Name: proto.String("orders"),
			Changes: retyping("orders", "total", dataType).GetAlterTable().GetChanges(), RemakeViews: views, ValidateOnly: proto.Bool(validateOnly),
		}.Build())
	}

	change := assess(retyping("orders", "total", "numeric"))
	views := refs(change.GetViews())
	if len(views) != 3 || views[0].GetName() != "three" || views[2].GetName() != "one" {
		t.Fatalf("the views in the way: %v", change.GetViews())
	}
	if deps := change.GetLevel().GetDependencies(); len(deps) != 1 || deps[0].GetEffect() != dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS {
		t.Errorf("what uses the column: %v", deps)
	}

	t.Run("without the views the database refuses", func(t *testing.T) {
		_, err := alter("numeric", nil, false)
		if qe := queryError(t, err); !strings.Contains(qe.GetMessage(), "used by a view") {
			t.Errorf("refused with %v", qe)
		}
		kept(t, "integer")
	})
	t.Run("other views than those in the way", func(t *testing.T) {
		_, err := alter("numeric", views[1:], false)
		wantCode(t, err, connect.CodeFailedPrecondition)
		if !strings.Contains(err.Error(), to+".three") {
			t.Errorf("the refusal names no view: %v", err)
		}
		kept(t, "integer")
	})
	t.Run("a type a view cannot take", func(t *testing.T) {
		statements(ctx, "CREATE VIEW "+to+".half AS SELECT total / 2 AS half FROM "+to+".orders")
		defer statements(ctx, "DROP VIEW "+to+".half")
		_, err := alter("text", refs(assess(retyping("orders", "total", "text")).GetViews()), false)
		if qe := queryError(t, err); !strings.Contains(qe.GetMessage(), "operator does not exist") {
			t.Errorf("refused with %v", qe)
		}
		kept(t, "integer")
	})
	t.Run("the statements are shown and then run", func(t *testing.T) {
		shown, err := alter("numeric", views, true)
		if err != nil {
			t.Fatal(err)
		}
		kept(t, "integer")
		ran, err := alter("numeric", views, false)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(shown.GetStatements(), ran.GetStatements()) || len(ran.GetStatements()) != 9 || !strings.HasPrefix(ran.GetStatements()[0], "DROP VIEW") {
			t.Errorf("shown %q, ran %q", shown.GetStatements(), ran.GetStatements())
		}
		kept(t, "numeric")
	})
	t.Run("from schema compare", func(t *testing.T) {
		ref := func(schema string) *dbselectv1.SchemaRef {
			return dbselectv1.SchemaRef_builder{ConnectionId: proto.String(id), Schema: proto.String(schema)}.Build()
		}
		compare := func() []*dbselectv1.SchemaChange {
			t.Helper()
			res, err := b.db.CompareSchemas(ctx, dbselectv1.CompareSchemasRequest_builder{Live: ref(from), Target: ref(to)}.Build())
			if err != nil {
				t.Fatal(err)
			}
			var changes []*dbselectv1.SchemaChange
			for _, d := range res.GetDifferences() {
				if !d.HasChange() {
					t.Errorf("a difference by hand: %v", d)
				}
				changes = append(changes, d.GetChange())
			}
			return changes
		}
		changes := compare()
		if len(changes) != 1 {
			t.Fatalf("%d differences: %v", len(changes), changes)
		}
		_, err := b.db.ApplySchemaChanges(ctx, dbselectv1.ApplySchemaChangesRequest_builder{Target: ref(to), Changes: changes, RemakeViews: refs(assess(changes...).GetViews())}.Build())
		if err != nil {
			t.Fatal(err)
		}
		if left := compare(); len(left) != 0 {
			t.Errorf("still different: %v", left)
		}
		kept(t, "bigint")
	})
}
