package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// cellsOf are the rows of a run, its cells with commas and its rows with semicolons between.
func cellsOf(e events) string {
	var rows []string
	for _, ev := range e {
		for _, r := range ev.GetRows().GetRows() {
			cells := make([]string, len(r.GetCells()))
			for i, c := range r.GetCells() {
				if cells[i] = "NULL"; !c.GetIsNull() {
					cells[i] = c.GetText()
				}
			}
			rows = append(rows, strings.Join(cells, ","))
		}
	}
	return strings.Join(rows, ";")
}

func TestAcross(t *testing.T) {
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		{Name: "Shop (EU)", Engine: "sqlite", File: newFile(t)},
		{Name: "warehouse", Engine: "sqlite", File: newFile(t)},
		{Name: "cache", URL: "redis://localhost:1"},
	}
	b := start(t, cfg).browser(t)
	shop := b.connect(t, saved("Shop (EU)")).GetId()
	stock := b.connect(t, saved("warehouse")).GetId()
	for id, sql := range map[string]string{
		shop:  "CREATE TABLE orders (id INTEGER PRIMARY KEY, sku TEXT, total NUMERIC, placed DATE); INSERT INTO orders VALUES (1, 'a', 10.5, '2026-01-31'), (2, 'b', 3, NULL)",
		stock: "CREATE TABLE stock (sku TEXT PRIMARY KEY, n INTEGER); INSERT INTO stock VALUES ('a', 7), ('c', 1)",
	} {
		if got, err := b.execute(t.Context(), query(id, sql)); err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("%v: %v", err, got)
		}
	}
	if _, err := b.db.Disconnect(t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: &stock}.Build()); err != nil {
		t.Fatal(err)
	}
	opened, err := b.db.OpenAcross(t.Context(), &dbselectv1.OpenAcrossRequest{})
	if err != nil {
		t.Fatal(err)
	}
	id := opened.GetConnection().GetId()
	if again, err := b.db.OpenAcross(t.Context(), &dbselectv1.OpenAcrossRequest{}); err != nil || again.GetConnection().GetId() != id {
		t.Fatalf("opened again, it is %v, %v, not %s", again, err, id)
	}
	if of := opened.GetConnection(); of.GetEngine() != dbselectv1.Engine_ENGINE_ACROSS || !of.GetReadOnly() {
		t.Errorf("the connection is %v", of)
	}

	const sql = "SELECT o.id, o.total, o.placed, s.n FROM shop_eu.orders o LEFT JOIN warehouse.stock s ON s.sku = o.sku"
	_, err = b.execute(t.Context(), query(id, sql))
	wantCode(t, err, connect.CodeFailedPrecondition)
	if names := detailOf(t, err).(*dbselectv1.ConnectionsNeeded).GetSavedNames(); len(names) != 1 || names[0] != "warehouse" {
		t.Errorf("it needs %q", names)
	}
	stock = b.connect(t, saved("warehouse")).GetId()
	got, err := b.execute(t.Context(), query(id, sql))
	if err != nil || cellsOf(got) != "1,10.5,2026-01-31,7;2,3,NULL,NULL" {
		t.Errorf("got %v, %v", got, err)
	}

	listed, err := b.db.ListAcrossSources(t.Context(), dbselectv1.ListAcrossSourcesRequest_builder{}.Build())
	if err != nil {
		t.Fatal(err)
	}
	var sources []string
	for _, s := range listed.GetSources() {
		line := s.GetName() + " " + s.GetSqlName()
		if s.GetConnectionId() == "" {
			line += " closed"
		}
		if s.GetUnreadable() != "" {
			line += " unreadable"
		}
		sources = append(sources, line)
	}
	if got, want := strings.Join(sources, "; "), "Shop (EU) shop_eu; warehouse warehouse; cache cache closed unreadable"; got != want {
		t.Errorf("the sources are %q, want %q", got, want)
	}

	plan, err := b.db.PlanAcross(t.Context(), dbselectv1.PlanAcrossRequest_builder{ConnectionId: &id, Sql: proto.String(sql)}.Build())
	if err != nil || len(plan.GetReads()) != 2 || plan.GetReads()[0].GetConnectionId() != shop || !strings.Contains(plan.GetReads()[0].GetSql(), `FROM "main"."orders"`) {
		t.Errorf("the plan is %v, %v", plan, err)
	}
	if _, err := b.db.PlanAcross(t.Context(), dbselectv1.PlanAcrossRequest_builder{ConnectionId: &id, Sql: proto.String("SELECT nope FROM warehouse.stock")}.Build()); err == nil || queryError(t, err).GetPosition() != 8 {
		t.Errorf("a column of no one's: %v", err)
	}
	if _, err := b.db.PlanAcross(t.Context(), dbselectv1.PlanAcrossRequest_builder{ConnectionId: &shop, Sql: proto.String(sql)}.Build()); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("a plan across one connection: %v", err)
	}

	for name, format := range map[string]dbselectv1.ExportFormat{"out.csv": dbselectv1.ExportFormat_EXPORT_FORMAT_CSV, "out.parquet": dbselectv1.ExportFormat_EXPORT_FORMAT_PARQUET} {
		path := filepath.Join(t.TempDir(), name)
		done, err := b.export(t.Context(), dbselectv1.ExportQueryRequest_builder{ConnectionId: &id, QueryId: proto.String("export"), Sql: proto.String(sql), Path: &path, Format: format.Enum()}.Build())
		if err != nil || done.done.GetRows() != 2 {
			t.Errorf("%s: %v, %v", name, done.done, err)
		}
		if content, err := os.ReadFile(path); err != nil || name == "out.csv" && string(content) != "id,total,placed,n\r\n1,10.5,2026-01-31,7\r\n2,3,,\r\n" {
			t.Errorf("%s: %q, %v", name, content, err)
		}
	}
}
