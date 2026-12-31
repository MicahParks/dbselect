package server

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// compared is what a compare streamed.
type compared struct {
	id      string
	tables  []*dbselectv1.DataTable
	results []*dbselectv1.DataTableResult
}

func (b *browser) compareData(ctx context.Context, source, target *dbselectv1.SchemaRef, specs ...*dbselectv1.DataTableSpec) (compared, error) {
	var out compared
	stream, err := b.db.CompareData(ctx, dbselectv1.CompareDataRequest_builder{Source: source, Target: target, Specs: specs}.Build())
	if err != nil {
		return out, err
	}
	done := false
	err = drain(stream, func(event *dbselectv1.CompareDataResponse) {
		switch {
		case event.HasStarted():
			out.id, out.tables = event.GetStarted().GetCompareId(), event.GetStarted().GetTables()
		case event.HasResult():
			out.results = append(out.results, event.GetResult())
		case event.HasDone():
			done = true
		}
	})
	if err == nil && !done {
		err = errors.New("the stream ended before the compare did")
	}
	return out, err
}

// drain hands on each of a stream's messages to its end.
func drain[T any](stream interface {
	Receive() (T, error)
	Close() error
}, on func(T)) error {
	defer func() { _ = stream.Close() }()
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		on(event)
	}
}

func (b *browser) syncData(ctx context.Context, req *dbselectv1.SyncDataRequest) (*dbselectv1.DataSyncDone, error) {
	stream, err := b.db.SyncData(ctx, req)
	if err != nil {
		return nil, err
	}
	var done *dbselectv1.DataSyncDone
	err = drain(stream, func(event *dbselectv1.SyncDataResponse) {
		if event.HasDone() {
			done = event.GetDone()
		}
	})
	return done, err
}

func (b *browser) writeSync(ctx context.Context, req *dbselectv1.WriteDataSyncRequest) (*dbselectv1.DataScript, error) {
	stream, err := b.db.WriteDataSync(ctx, req)
	if err != nil {
		return nil, err
	}
	var done *dbselectv1.DataScript
	err = drain(stream, func(event *dbselectv1.WriteDataSyncResponse) {
		if event.HasDone() {
			done = event.GetDone()
		}
	})
	return done, err
}

// detail is the detail of type T an error carries.
func detail[T proto.Message](t *testing.T, err error) T {
	t.Helper()
	var cerr *connect.Error
	if errors.As(err, &cerr) {
		for _, d := range cerr.Details() {
			if v, derr := connectproto.UnmarshalErrorDetail(d); derr == nil {
				if m, ok := v.(T); ok {
					return m
				}
			}
		}
	}
	t.Fatalf("%v carries no %T", err, *new(T))
	return *new(T)
}

func spec(table string) *dbselectv1.DataTableSpec {
	return dbselectv1.DataTableSpec_builder{Source: proto.String(table), Target: proto.String(table)}.Build()
}

const comparedSQL = `CREATE TABLE people (id integer PRIMARY KEY, name text);
CREATE TABLE notes (id integer PRIMARY KEY, person_id integer REFERENCES people (id) ON DELETE CASCADE);
CREATE TABLE loose (code text, n integer);`

func TestDataCompare(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	open := func(sql string, readOnly bool) *dbselectv1.SchemaRef {
		file := newFile(t)
		c := b.connect(t, byFile(file))
		if _, err := b.execute(t.Context(), query(c.GetId(), comparedSQL+sql)); err != nil {
			t.Fatal(err)
		}
		if readOnly {
			req := byFile(file)
			req.SetReadOnly(true)
			c = b.connect(t, req)
		}
		return dbselectv1.SchemaRef_builder{ConnectionId: proto.String(c.GetId()), Schema: proto.String("main")}.Build()
	}
	source := open(`INSERT INTO people VALUES (1, 'a'), (2, 'b'), (3, 'c'); INSERT INTO loose VALUES ('x', 1), ('x', 2)`, false)
	target := open(`INSERT INTO people VALUES (2, 'b'), (3, 'z'), (4, 'd'); INSERT INTO notes VALUES (1, 4), (2, 4); INSERT INTO loose VALUES ('x', 1)`, false)

	list, err := b.db.ListDataTables(t.Context(), dbselectv1.ListDataTablesRequest_builder{Source: source, Target: target}.Build())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, table := range list.GetTables() {
		names = append(names, table.GetTarget())
		if table.GetNeedsKey() != (table.GetTarget() == "loose") || (table.GetReason() != "") != table.GetNeedsKey() {
			t.Errorf("%s: %v", table.GetTarget(), table)
		}
	}
	if slices.Sort(names); !slices.Equal(names, []string{"loose", "notes", "people"}) {
		t.Errorf("tables: %v", names)
	}

	r, err := b.compareData(t.Context(), source, target, spec("people"))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.results[0]; got.GetInserts() != 1 || got.GetUpdates() != 1 || got.GetDeletes() != 1 || got.GetSame() != 1 {
		t.Fatalf("result: %v", got)
	}
	insert, update := dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_INSERT, dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_UPDATE
	page, err := b.db.ListDataDifferences(t.Context(), dbselectv1.ListDataDifferencesRequest_builder{CompareId: proto.String(r.id), Kind: update.Enum()}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if d := page.GetDifferences(); len(d) != 1 || d[0].GetSource()[1].GetText() != "c" || d[0].GetTarget()[1].GetText() != "z" || !slices.Equal(d[0].GetChanged(), []uint32{1}) {
		t.Errorf("updates: %v", d)
	}

	// every is each kind's rows of the one table, as many as the customer was shown.
	every := func(rows uint64) []*dbselectv1.DataTableSelection {
		var kinds []*dbselectv1.DataKindSelection
		for _, kind := range []dbselectv1.DataDifferenceKind{insert, update, dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_DELETE} {
			kinds = append(kinds, dbselectv1.DataKindSelection_builder{Kind: kind.Enum(), All: proto.Bool(true), Rows: proto.Uint64(rows)}.Build())
		}
		return []*dbselectv1.DataTableSelection{dbselectv1.DataTableSelection_builder{Kinds: kinds}.Build()}
	}
	all := every(1)
	_, err = b.writeSync(t.Context(), dbselectv1.WriteDataSyncRequest_builder{CompareId: proto.String(r.id), Tables: every(2)}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	script, err := b.writeSync(t.Context(), dbselectv1.WriteDataSyncRequest_builder{CompareId: proto.String(r.id), Tables: all}.Build())
	if err != nil || script.GetRows() != 3 || !strings.Contains(script.GetText(), `UPDATE "main"."people" SET "name" = 'c' WHERE "id" = 3;`) {
		t.Errorf("script: %v, %v", script, err)
	}
	file := filepath.Join(t.TempDir(), "sync.sql")
	save := dbselectv1.WriteDataSyncRequest_builder{CompareId: proto.String(r.id), Tables: all, Path: proto.String(file)}.Build()
	if saved, err := b.writeSync(t.Context(), save); err != nil || saved.GetPath() != file || saved.GetText() != "" {
		t.Errorf("a script saved: %v, %v", saved, err)
	}
	if text, err := os.ReadFile(file); err != nil || string(text) != script.GetText() {
		t.Errorf("the file differs from the text: %v", err)
	}
	_, err = b.writeSync(t.Context(), save)
	wantCode(t, err, connect.CodeAlreadyExists)

	// The rows a delete takes with it are listed, and the sync runs once they are agreed to.
	sync := dbselectv1.SyncDataRequest_builder{CompareId: proto.String(r.id), Tables: all}.Build()
	_, err = b.syncData(t.Context(), sync)
	wantCode(t, err, connect.CodeFailedPrecondition)
	cascades := detail[*dbselectv1.DataCascades](t, err).GetCascades()
	if len(cascades) != 1 || cascades[0].GetTable() != "notes" || cascades[0].GetRows() != 2 || cascades[0].GetOnDelete() != "cascade" {
		t.Fatalf("cascades: %v", cascades)
	}
	sync.SetAgreedCascades(cascades)
	done, err := b.syncData(t.Context(), sync)
	if err != nil {
		t.Fatal(err)
	}
	if got := done.GetTables()[0]; got.GetInserts() != 1 || got.GetUpdates() != 1 || got.GetDeletes() != 1 {
		t.Errorf("synced: %v", got)
	}

	// What was compared is no longer so: the same sync again is refused, and names the table.
	_, err = b.syncData(t.Context(), sync)
	wantCode(t, err, connect.CodeFailedPrecondition)
	if refusal := detail[*dbselectv1.DataSyncRefusal](t, err); !refusal.GetChanged() || refusal.GetTable() != "people" || refusal.GetKind() != insert {
		t.Errorf("a stale sync: %v", refusal)
	}

	keyed := spec("loose")
	keyed.SetKey([]string{"code"})
	if r, err := b.compareData(t.Context(), source, target, keyed); err != nil || !r.results[0].GetKeyError() || r.results[0].GetSame() != 0 {
		t.Errorf("a key that repeats: %v, %v", r.results, err)
	}
	_, err = b.compareData(t.Context(), source, target, spec("gone"))
	wantCode(t, err, connect.CodeInvalidArgument)

	held := open(`INSERT INTO people VALUES (9, 'x')`, true)
	r, err = b.compareData(t.Context(), source, held, spec("people"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.syncData(t.Context(), dbselectv1.SyncDataRequest_builder{CompareId: proto.String(r.id), Tables: all}.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "read-only") {
		t.Errorf("a read-only target: %v", err)
	}

	// Another browser holds none of it, and closing a connection lets go of its compares.
	_, err = s.browser(t).db.ListDataDifferences(t.Context(), dbselectv1.ListDataDifferencesRequest_builder{CompareId: proto.String(r.id), Kind: insert.Enum()}.Build())
	if err == nil {
		t.Error("another session read a compare")
	}
	if _, err := b.db.Disconnect(t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(held.GetConnectionId())}.Build()); err != nil {
		t.Fatal(err)
	}
	_, err = b.db.ListDataDifferences(t.Context(), dbselectv1.ListDataDifferencesRequest_builder{CompareId: proto.String(r.id), Kind: insert.Enum()}.Build())
	wantCode(t, err, connect.CodeNotFound)
}

func TestDataReport(t *testing.T) {
	folder := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a, b := write("a.csv", "id,v\n1,x\n2,\"\"\n3,z\n"), write("b.csv", "id,v\n1,\"x, y\"\n2,\n")
	partial := write("c.csv.part", "id\n1\n")
	cfg := config.Default()
	cfg.Connections = []config.Connection{{Name: "files", Engine: "files", Files: []config.DataFile{{Path: a}, {Path: b}, {Path: partial}}}}
	browser := start(t, cfg).browser(t)
	side := dbselectv1.SchemaRef_builder{ConnectionId: proto.String(browser.connect(t, saved("files")).GetId()), Schema: proto.String("main")}.Build()
	r, err := browser.compareData(t.Context(), side, side, dbselectv1.DataTableSpec_builder{Source: proto.String("a"), Target: proto.String("b"), Key: []string{"id"}}.Build())
	if err != nil {
		t.Fatal(err)
	}
	report := func(path string, overwrite bool) (*dbselectv1.DataReport, error) {
		stream, err := browser.db.WriteDataReport(t.Context(), dbselectv1.WriteDataReportRequest_builder{CompareId: &r.id, Path: &path, Overwrite: &overwrite}.Build())
		if err != nil {
			return nil, err
		}
		var done *dbselectv1.DataReport
		err = drain(stream, func(event *dbselectv1.WriteDataReportResponse) {
			if event.HasDone() {
				done = event.GetDone()
			}
		})
		return done, err
	}
	to := filepath.Join(folder, "report.csv")
	done, err := report(to, false)
	if err != nil || done.GetRows() != 3 || done.GetPath() != to {
		t.Fatalf("a report: %v, %v", done, err)
	}
	want := "difference,source row,target row,id,column,source value,target value,reason\r\n" +
		"only in source,3,,3,,,,\r\ndifferent,1,1,1,v,x,\"x, y\",\r\ndifferent,2,2,2,v,\"\",,\r\n"
	if text, err := os.ReadFile(to); err != nil || string(text) != want {
		t.Errorf("the report is %q, %v; want %q", text, err, want)
	}
	_, err = report(to, false)
	wantCode(t, err, connect.CodeAlreadyExists)
	for _, path := range []string{a, b, filepath.Join(folder, "c.csv")} {
		_, err = report(path, true)
		wantCode(t, err, connect.CodeInvalidArgument)
	}
	if text, err := os.ReadFile(a); err != nil || string(text) != "id,v\n1,x\n2,\"\"\n3,z\n" {
		t.Errorf("a file compared is now %q, %v", text, err)
	}

	// A file that changed since is no report, and leaves the file there as it was.
	write("b.csv", "id,v\n1,x\n")
	if _, err = report(to, true); err == nil {
		t.Error("a report was written of a file that changed")
	}
	if text, err := os.ReadFile(to); err != nil || string(text) != want {
		t.Errorf("a report that stopped left %q, %v", text, err)
	}
	if _, err := os.Stat(to + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a report that stopped left its part: %v", err)
	}
}
