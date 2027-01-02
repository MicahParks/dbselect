package server

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// writes is a browser on a PostgreSQL server, and a connection of its own there to look from.
type writes struct {
	*browser
	t     *testing.T
	url   *dbselectv1.ConnectRequest
	watch string
}

// onPostgres makes the schemas, and drops them as the test ends.
func onPostgres(t *testing.T, schemas ...string) writes {
	t.Helper()
	url := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set DBSELECT_TEST_DATABASE_URL to run")
	}
	b := start(t, sqliteConfig(newFile(t))).browser(t)
	w := writes{browser: b, t: t, url: dbselectv1.ConnectRequest_builder{Url: proto.String(url)}.Build()}
	w.watch = w.open()
	t.Cleanup(func() {
		_, _ = b.execute(context.WithoutCancel(t.Context()), query(w.watch, "DROP SCHEMA IF EXISTS "+strings.Join(schemas, ", ")+" CASCADE"))
	})
	for _, schema := range schemas {
		w.run("CREATE SCHEMA " + schema)
	}
	return w
}

func (w writes) open() string { return w.connect(w.t, w.url).GetId() }

func (w writes) close(id string) {
	w.t.Helper()
	if _, err := w.db.Disconnect(w.t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: &id}.Build()); err != nil {
		w.t.Error(err)
	}
}

// run is the first value a script reads, empty where it reads none.
func (w writes) run(sql string) string {
	w.t.Helper()
	got, err := w.execute(w.t.Context(), query(w.watch, sql))
	if err != nil || strings.Contains(got.kinds(), "failed") {
		w.t.Fatalf("%s: %v: %v", sql, err, got)
	}
	for _, event := range got {
		if event.HasRows() {
			return event.GetRows().GetRows()[0].GetCells()[0].GetText()
		}
	}
	return ""
}

// A connection closed under a data sync stops it, and the target keeps none of it, as the window says it will.
func TestSyncEndsWithItsConnection(t *testing.T) {
	from, to := fmt.Sprintf("sync_from_%d", os.Getpid()), fmt.Sprintf("sync_to_%d", os.Getpid())
	w := onPostgres(t, from, to)
	for _, schema := range []string{from, to} {
		w.run("CREATE TABLE " + schema + ".many (id integer PRIMARY KEY, v text)")
	}
	w.run("INSERT INTO " + from + ".many SELECT i, 'row ' || i FROM generate_series(1, 200000) i")
	side := func(schema string) *dbselectv1.SchemaRef {
		return dbselectv1.SchemaRef_builder{ConnectionId: proto.String(w.open()), Schema: &schema}.Build()
	}
	source, target := side(from), side(to)
	r, err := w.compareData(t.Context(), source, target, spec("many"))
	if err != nil {
		t.Fatal(err)
	}
	every := dbselectv1.DataKindSelection_builder{Kind: dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_INSERT.Enum(), All: proto.Bool(true), Rows: proto.Uint64(200000)}.Build()
	stream, err := w.db.SyncData(t.Context(), dbselectv1.SyncDataRequest_builder{
		CompareId: proto.String(r.id),
		Tables:    []*dbselectv1.DataTableSelection{dbselectv1.DataTableSelection_builder{Kinds: []*dbselectv1.DataKindSelection{every}}.Build()},
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	_ = drain(stream, func(event *dbselectv1.SyncDataResponse) {
		if event.HasProgress() && !closed {
			closed = true
			w.close(target.GetConnectionId())
		}
	})
	if !closed {
		t.Fatal("the sync ended before its connection did")
	}
	if n := w.run("SELECT count(*) FROM " + to + ".many"); n != "0" {
		t.Errorf("the target keeps %s rows of a sync that was stopped", n)
	}
}

// A connection closed under a routine's run stops it, as it does a query tab's.
func TestRoutineEndsWithItsConnection(t *testing.T) {
	schema := fmt.Sprintf("routine_ends_%d", os.Getpid())
	w := onPostgres(t, schema)
	w.run("CREATE TABLE " + schema + ".notes (note text)")
	w.run("CREATE SEQUENCE " + schema + ".began")
	// A sequence outlives a rollback, so it tells that the run had begun.
	w.run("CREATE FUNCTION " + schema + ".slow() RETURNS void LANGUAGE plpgsql AS $$ BEGIN PERFORM nextval('" + schema + ".began'); PERFORM pg_sleep(1); INSERT INTO " + schema + ".notes VALUES ('kept'); END $$")
	id := w.open()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = runRoutine(t.Context(), w.browser, id, schema, "slow()", true)
	}()
	for w.run("SELECT is_called FROM "+schema+".began") != "t" {
		select {
		case <-ended:
			t.Fatal("the routine ended before its connection did")
		case <-time.After(10 * time.Millisecond):
		}
	}
	w.close(id)
	<-ended
	if n := w.run("SELECT count(*) FROM " + schema + ".notes"); n != "0" {
		t.Errorf("the routine ran on, and wrote %s rows", n)
	}
}
