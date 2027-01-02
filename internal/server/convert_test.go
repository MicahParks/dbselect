package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// converted is what a conversion streamed.
type converted struct {
	id   string
	plan *dbselectv1.ConversionPlan
	done *dbselectv1.ConversionDone
}

func (b *browser) convert(ctx context.Context, req *dbselectv1.ConvertDatabaseRequest) (converted, error) {
	var out converted
	stream, err := b.db.ConvertDatabase(ctx, req)
	if err != nil {
		return out, err
	}
	err = drain(stream, func(event *dbselectv1.ConvertDatabaseResponse) {
		switch {
		case event.HasStarted():
			out.id, out.plan = event.GetStarted().GetConversionId(), event.GetStarted().GetPlan()
		case event.HasDone():
			out.done = event.GetDone()
		}
	})
	if err == nil && out.done == nil {
		err = errors.New("the stream ended before the conversion did")
	}
	return out, err
}

func (b *browser) prove(ctx context.Context, id string) ([]*dbselectv1.ConversionProof, *dbselectv1.ConversionProofDone, error) {
	stream, err := b.db.ProveConversion(ctx, dbselectv1.ProveConversionRequest_builder{ConversionId: proto.String(id)}.Build())
	if err != nil {
		return nil, nil, err
	}
	var proofs []*dbselectv1.ConversionProof
	var done *dbselectv1.ConversionProofDone
	err = drain(stream, func(event *dbselectv1.ProveConversionResponse) {
		switch {
		case event.HasProof():
			proofs = append(proofs, event.GetProof())
		case event.HasDone():
			done = event.GetDone()
		}
	})
	return proofs, done, err
}

const convertedSQL = `CREATE TABLE people (id integer PRIMARY KEY, name varchar(5) NOT NULL);
CREATE TABLE notes (id integer PRIMARY KEY, person_id integer REFERENCES people (id), note text);
CREATE TABLE loose (code text);
CREATE VIEW named AS SELECT name FROM people;
INSERT INTO people VALUES (1, 'a'), (2, 'b');
INSERT INTO notes VALUES (1, 2, 'x');
INSERT INTO loose VALUES ('x'), ('x');`

func TestConvert(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	ref := func(id string) *dbselectv1.SchemaRef {
		return dbselectv1.SchemaRef_builder{ConnectionId: proto.String(id), Schema: proto.String("main")}.Build()
	}
	source := ref(b.connect(t, byFile(newFile(t))).GetId())
	if _, err := b.execute(t.Context(), query(source.GetConnectionId(), convertedSQL)); err != nil {
		t.Fatal(err)
	}
	file := newFile(t)
	target := ref(b.connect(t, byFile(file)).GetId())
	readOnly := byFile(file)
	readOnly.SetReadOnly(true)
	guarded := byFile(file)
	guarded.SetConfirmWrites(true)
	refusing, asking := ref(b.connect(t, readOnly).GetId()), ref(b.connect(t, guarded).GetId())

	var specs []*dbselectv1.ConversionTableSpec
	planned, err := b.db.PlanConversion(t.Context(), dbselectv1.PlanConversionRequest_builder{Source: source, Target: target}.Build())
	if err != nil {
		t.Fatal(err)
	}
	plan := planned.GetPlan()
	for _, table := range plan.GetTables() {
		specs = append(specs, dbselectv1.ConversionTableSpec_builder{Source: proto.String(table.GetSource())}.Build())
	}
	if len(specs) != 3 || plan.GetReason() != "" || !strings.Contains(plan.GetScript(), "CREATE TABLE") {
		t.Fatalf("the plan is %v", plan)
	}
	left := ""
	for _, r := range plan.GetLeftBehind() {
		left += r.GetKind() + " " + r.GetName() + ": " + r.GetSource() + "\n"
	}
	if !strings.Contains(left, "view named: CREATE VIEW named") {
		t.Errorf("the view is not left behind with its source: %s", left)
	}

	count := func() string {
		t.Helper()
		got, err := b.execute(t.Context(), query(target.GetConnectionId(), "SELECT count(*) FROM sqlite_schema WHERE type = 'table'"))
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
	for name, tt := range map[string]struct {
		target *dbselectv1.SchemaRef
		says   string
	}{
		"a read-only target":            {target: refusing, says: "read-only"},
		"a target that confirms writes": {target: asking, says: "confirms writes"},
		"the source itself":             {target: source, says: "one schema"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := b.convert(t.Context(), dbselectv1.ConvertDatabaseRequest_builder{Source: source, Target: tt.target, Tables: specs}.Build()); err == nil || !strings.Contains(err.Error(), tt.says) {
				t.Errorf("answered %v", err)
			}
			if n := count(); n != "0" {
				t.Errorf("the target has %s tables", n)
			}
		})
	}

	made, err := b.convert(t.Context(), dbselectv1.ConvertDatabaseRequest_builder{Source: source, Target: asking, Tables: specs, WritesConfirmed: proto.Bool(true)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if made.done.GetError() != "" || len(made.done.GetTables()) != 3 {
		t.Fatalf("made %v", made.done)
	}
	for _, table := range made.done.GetTables() {
		if !table.GetCreated() || table.GetError() != "" || table.GetRows() == 0 || len(table.GetLeftBehind()) > 0 {
			t.Errorf("made %v", table)
		}
	}
	proofs, done, err := b.prove(t.Context(), made.id)
	if err != nil {
		t.Fatal(err)
	}
	if len(proofs) != 3 || done.GetCompareId() == "" {
		t.Fatalf("proved %v, %v", proofs, done)
	}
	for _, p := range proofs {
		if name := plan.GetTables()[p.GetTable()].GetSource(); !p.GetSame() || p.GetWhole() != (name == "loose") {
			t.Errorf("%s is proved %v", name, p)
		}
	}

	// The proof reads the target again: a row changed behind it shows.
	if _, err := b.execute(t.Context(), query(target.GetConnectionId(), "UPDATE people SET name = 'z' WHERE id = 1; DELETE FROM loose WHERE rowid = 1")); err != nil {
		t.Fatal(err)
	}
	if proofs, _, err = b.prove(t.Context(), made.id); err != nil {
		t.Fatal(err)
	}
	differ := 0
	for _, p := range proofs {
		if !p.GetSame() {
			differ++
		}
	}
	if differ != 2 {
		t.Errorf("%d tables differ in %v", differ, proofs)
	}

	path := filepath.Join(t.TempDir(), "report.html")
	report := dbselectv1.WriteConversionReportRequest_builder{ConversionId: proto.String(made.id), Path: proto.String(path)}.Build()
	if _, err := b.db.WriteConversionReport(t.Context(), report); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2 of 3 tables differ", "CREATE VIEW named", "people"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the report says nothing of %q", want)
		}
	}

	again, err := b.db.PlanConversion(t.Context(), dbselectv1.PlanConversionRequest_builder{Source: source, Target: target}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if again.GetPlan().GetReason() == "" || !strings.Contains(strings.Join(again.GetPlan().GetTables()[0].GetProblems(), " "), "is taken") {
		t.Errorf("a name taken is planned: %v", again.GetPlan().GetTables()[0].GetProblems())
	}

	drop := dbselectv1.DropConvertedTablesRequest_builder{ConversionId: proto.String(made.id), Tables: []uint32{0, 1, 2}}.Build()
	if _, err := b.db.DropConvertedTables(t.Context(), drop); err == nil || !strings.Contains(err.Error(), "confirms writes") {
		t.Errorf("an unconfirmed drop answered %v", err)
	}
	if _, err := b.execute(t.Context(), query(target.GetConnectionId(), "CREATE TABLE kept (id integer)")); err != nil {
		t.Fatal(err)
	}
	drop.SetWritesConfirmed(true)
	if _, err := b.db.DropConvertedTables(t.Context(), drop); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != "1" {
		t.Errorf("%s tables are left where the one the conversion did not make should be", n)
	}
	if _, err := b.db.CancelConversion(t.Context(), dbselectv1.CancelConversionRequest_builder{ConversionId: proto.String(made.id)}.Build()); err != nil {
		t.Errorf("cancelling one that has ended: %v", err)
	}
	if _, _, err := b.prove(t.Context(), "nothing"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown conversion answered %v", err)
	}
}

// A connection closed under a conversion leaves no table that was part copied, as the window says it will.
func TestConvertEndsWithItsConnection(t *testing.T) {
	for name, closes := range map[string]func(s *testServer, b *browser, source, target string) error{
		"the target disconnects": func(_ *testServer, b *browser, _, target string) error {
			_, err := b.db.Disconnect(t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(target)}.Build())
			return err
		},
		"the source disconnects": func(_ *testServer, b *browser, source, _ string) error {
			_, err := b.db.Disconnect(t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(source)}.Build())
			return err
		},
		"the app quits": func(s *testServer, _ *browser, _, _ string) error {
			s.sessions.CloseAll()
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t, sqliteConfig(newFile(t)))
			b := s.browser(t)
			ref := func(id string) *dbselectv1.SchemaRef {
				return dbselectv1.SchemaRef_builder{ConnectionId: proto.String(id), Schema: proto.String("main")}.Build()
			}
			from, to := b.connect(t, byFile(newFile(t))).GetId(), newFile(t)
			made, err := b.execute(t.Context(), query(from, `CREATE TABLE many (id integer PRIMARY KEY, v text);
WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 800000) INSERT INTO many SELECT i, 'row ' || i FROM n;`))
			if err != nil || strings.Contains(made.kinds(), "failed") {
				t.Fatalf("seeding: %v: %v", err, made)
			}
			into := b.connect(t, byFile(to)).GetId()
			stream, err := b.db.ConvertDatabase(t.Context(), dbselectv1.ConvertDatabaseRequest_builder{
				Source: ref(from), Target: ref(into), Tables: []*dbselectv1.ConversionTableSpec{dbselectv1.ConversionTableSpec_builder{Source: proto.String("many")}.Build()},
			}.Build())
			if err != nil {
				t.Fatal(err)
			}
			closed := false
			err = drain(stream, func(event *dbselectv1.ConvertDatabaseResponse) {
				if event.GetProgress().GetRows() > 0 && !closed {
					closed = true
					if err := closes(s, b, from, into); err != nil {
						t.Error(err)
					}
				}
				if event.HasDone() && event.GetDone().GetError() == "" {
					t.Error("the conversion ended before its connection did")
				}
			})
			if !closed {
				t.Fatalf("the conversion ended before its connection did: %v", err)
			}
			again := s.browser(t)
			got, err := again.execute(t.Context(), query(again.connect(t, byFile(to)).GetId(), "SELECT name FROM sqlite_schema"))
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range got {
				if event.HasRows() {
					t.Errorf("the target is left with %v", event.GetRows().GetRows())
				}
			}
		})
	}
}
