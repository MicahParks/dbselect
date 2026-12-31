package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func (b *browser) fill(ctx context.Context, req *dbselectv1.FillTestDataRequest, on func(*dbselectv1.FillTestDataResponse)) (*dbselectv1.TestDataDone, error) {
	stream, err := b.db.FillTestData(ctx, req)
	if err != nil {
		return nil, err
	}
	var done *dbselectv1.TestDataDone
	err = drain(stream, func(event *dbselectv1.FillTestDataResponse) {
		if event.HasDone() {
			done = event.GetDone()
		}
		on(event)
	})
	return done, err
}

const filledSQL = `CREATE TABLE teams (id integer PRIMARY KEY, name text NOT NULL UNIQUE);
CREATE TABLE people (id integer PRIMARY KEY, team_id integer NOT NULL REFERENCES teams (id), email text NOT NULL UNIQUE, age integer CHECK (age < 100));`

func TestTestData(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	file := newFile(t)
	conn := b.connect(t, byFile(file)).GetId()
	if _, err := b.execute(t.Context(), query(conn, filledSQL)); err != nil {
		t.Fatal(err)
	}
	readOnly := byFile(file)
	readOnly.SetReadOnly(true)
	guarded := byFile(file)
	guarded.SetConfirmWrites(true)
	refusing, asking := b.connect(t, readOnly).GetId(), b.connect(t, guarded).GetId()

	recipe := func(rows uint64, people ...*dbselectv1.TestDataColumnSpec) *dbselectv1.TestDataRecipe {
		return dbselectv1.TestDataRecipe_builder{Seed: proto.String("k3f9m2"), Today: proto.String("2026-06-30"), Tables: []*dbselectv1.TestDataTableSpec{
			dbselectv1.TestDataTableSpec_builder{Table: proto.String("teams"), Rows: proto.Uint64(rows)}.Build(),
			dbselectv1.TestDataTableSpec_builder{Table: proto.String("people"), Rows: proto.Uint64(rows), Columns: people}.Build(),
		}}.Build()
	}
	fill := func(conn string, r *dbselectv1.TestDataRecipe, typed string) *dbselectv1.FillTestDataRequest {
		return dbselectv1.FillTestDataRequest_builder{
			ConnectionId: proto.String(conn), Schema: proto.String("main"), Recipe: r, WritesConfirmed: proto.Bool(true), TypedName: proto.String(typed),
		}.Build()
	}
	quiet := func(*dbselectv1.FillTestDataResponse) {}
	count := func() string {
		t.Helper()
		got, err := b.execute(t.Context(), query(conn, "SELECT (SELECT count(*) FROM teams) || ' ' || (SELECT count(*) FROM people)"))
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range got {
			if event.HasRows() {
				return event.GetRows().GetRows()[0].GetCells()[0].GetText()
			}
		}
		t.Fatalf("no count in %s", got.kinds())
		return ""
	}

	unconfirmed := fill(conn, recipe(20), "")
	unconfirmed.SetWritesConfirmed(false)
	unready := fill(conn, recipe(20, dbselectv1.TestDataColumnSpec_builder{
		Column: proto.String("age"), Generator: dbselectv1.TestDataGenerator_builder{Id: proto.String("fixed"), Value: proto.String("old")}.Build(),
	}.Build()), "")
	for name, tt := range map[string]struct {
		req  *dbselectv1.FillTestDataRequest
		says string
	}{
		"unconfirmed":                    {req: unconfirmed, says: "writes_confirmed"},
		"a read-only connection":         {req: fill(refusing, recipe(20), ""), says: "read-only"},
		"a connection that asks, unread": {req: fill(asking, recipe(20), ""), says: "typed"},
		"a connection that asks, wrong":  {req: fill(asking, recipe(20), "main"), says: "typed"},
		"a plan with a problem":          {req: unready, says: "age"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := b.fill(t.Context(), tt.req, quiet); err == nil || !strings.Contains(err.Error(), tt.says) {
				t.Errorf("the fill ended with %v", err)
			}
			if got := count(); got != "0 0" {
				t.Errorf("a refused fill left %s", got)
			}
		})
	}

	plan := func(conn string) *dbselectv1.TestDataPlan {
		t.Helper()
		got, err := b.db.PlanTestData(t.Context(), dbselectv1.PlanTestDataRequest_builder{
			ConnectionId: proto.String(conn), Schema: proto.String("main"), Recipe: recipe(20), Sampled: []string{"people"}, Refresh: proto.Bool(true),
		}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return got.GetPlan()
	}
	if p := plan(conn); p.GetTypedName() != "" || strings.Join(p.GetOrder(), " ") != "teams people" {
		t.Errorf("the plan of empty tables is %v", p)
	}
	if p := plan(asking); p.GetTypedName() == "" {
		t.Error("a connection that confirms writes asks for no name")
	}

	started := 0
	done, err := b.fill(t.Context(), fill(conn, recipe(20), ""), func(event *dbselectv1.FillTestDataResponse) {
		if event.HasStarted() {
			started += len(event.GetStarted().GetTables())
		}
	})
	if err != nil || started != 2 || len(done.GetTables()) != 2 || done.HasRefusal() {
		t.Fatalf("the fill ended with %v, %v", done, err)
	}
	if got := count(); got != "20 20" {
		t.Errorf("the fill left %s", got)
	}

	typed := plan(conn).GetTypedName()
	if typed == "" {
		t.Error("a fill of tables that hold rows asks for no name")
	}
	if _, err := b.fill(t.Context(), fill(conn, recipe(20), ""), quiet); err == nil || !strings.Contains(err.Error(), "typed") {
		t.Errorf("a second fill, unasked, ended with %v", err)
	}
	old := dbselectv1.TestDataColumnSpec_builder{Column: proto.String("age"), Generator: dbselectv1.TestDataGenerator_builder{
		Id: proto.String("pattern"), Pattern: proto.String("[0-9]{3}"),
	}.Build()}.Build()
	if _, err := b.fill(t.Context(), fill(conn, recipe(20, old), typed), quiet); err == nil {
		t.Error("a number is made of a pattern")
	}
	done, err = b.fill(t.Context(), fill(conn, recipe(200_000), typed), func(event *dbselectv1.FillTestDataResponse) {
		if event.HasStarted() {
			if _, err := b.db.CancelTestDataFill(t.Context(), dbselectv1.CancelTestDataFillRequest_builder{FillId: proto.String(event.GetStarted().GetFillId())}.Build()); err != nil {
				t.Error(err)
			}
		}
	})
	if err != nil || !done.GetCanceled() {
		t.Errorf("a cancelled fill ended with %v, %v", done, err)
	}
	if got := count(); got != "20 20" {
		t.Errorf("a cancelled fill left %s", got)
	}

	path := filepath.Join(t.TempDir(), "rows.sql")
	stream, err := b.db.WriteTestData(t.Context(), dbselectv1.WriteTestDataRequest_builder{
		ConnectionId: proto.String(refusing), Schema: proto.String("main"), Recipe: recipe(20), Path: proto.String(path),
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	rows := uint64(0)
	if err := drain(stream, func(event *dbselectv1.WriteTestDataResponse) {
		if event.HasDone() {
			rows = event.GetDone().GetRows()
		}
	}); err != nil {
		t.Fatal(err)
	}
	if script, err := os.ReadFile(path); err != nil || rows != 40 || !strings.Contains(string(script), "INSERT INTO") {
		t.Errorf("the script of %d rows is %.300s, %v", rows, script, err)
	}
	if got := count(); got != "20 20" {
		t.Errorf("a script left %s", got)
	}
}
