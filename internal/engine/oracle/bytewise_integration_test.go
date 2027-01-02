package oracle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestBytewise: under NLS_COMP = LINGUISTIC and a sort that ignores case, the keys a and A are one to Oracle's own
// comparison. The app's statements tell them apart, and the customer's run as their session has them.
func TestBytewise(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		ctx := t.Context()
		db := openFar(t, s)
		enginetest.Exec(t, db,
			"CREATE TABLE parents (k VARCHAR2(10) PRIMARY KEY, c CHAR(4), n NVARCHAR2(10), up VARCHAR2(10) REFERENCES parents (k), said VARCHAR2(40))",
			"CREATE TABLE children (k VARCHAR2(10) PRIMARY KEY, parent VARCHAR2(10) NOT NULL REFERENCES parents (k))",
			// Without an index, Oracle looks for a row's children by the session's rules itself, and finds A's for a.
			"CREATE INDEX parents_up ON parents (up)", "CREATE INDEX children_parent ON children (parent)",
			`CREATE TABLE "children" (other NUMBER PRIMARY KEY)`,
			"INSERT INTO parents (k, c, n) VALUES ('a', 'a', 'a')", "INSERT INTO parents (k, c, n) VALUES ('A', 'A', 'A')",
			"INSERT INTO parents (k, up) VALUES ('b', 'a')", "INSERT INTO parents (k, up) VALUES ('B', 'A')",
			"INSERT INTO children VALUES ('1', 'a')", "INSERT INTO children VALUES ('2', 'A')", "INSERT INTO children VALUES ('3', 'B')",
			"CREATE TRIGGER said BEFORE UPDATE ON parents FOR EACH ROW BEGIN "+
				"SELECT :NEW.said || ' ' || MAX(value) INTO :NEW.said FROM nls_session_parameters WHERE parameter = 'NLS_COMP'; END;")
		texts := func(query string) []string {
			t.Helper()
			var out []string
			rows, err := db.db.QueryContext(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var text string
				if err := rows.Scan(&text); err != nil {
					t.Fatal(err)
				}
				out = append(out, text)
			}
			return out
		}
		said := func(k, text string) engine.Changes {
			return engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
				Key: key(k), Changes: []*dbselectv1.CellChange{change("SAID", cell(text))},
			}.Build()}}
		}

		if err := applied(t, db, "PARENTS", said("a", "one")); err != nil {
			t.Errorf("an edit of a beside A: %v", err)
		}
		// The trigger is the customer's, and runs under their settings.
		if got := texts("SELECT k || ':' || said FROM parents ORDER BY k COLLATE BINARY"); !slices.Equal(got, []string{"A:", "B:", "a:one LINGUISTIC", "b:"}) {
			t.Errorf("the edit wrote %q", got)
		}

		relation, err := db.Relation(ctx, far, "children")
		if err != nil || len(relation.GetColumns()) != 1 || relation.GetColumns()[0].GetName() != "OTHER" {
			t.Errorf("the table children beside CHILDREN is %v, %v", relation.GetColumns(), err)
		}

		count := func(f dbselectv1.ColumnFilter_builder, raw string) uint64 {
			t.Helper()
			var filters []*dbselectv1.ColumnFilter
			if f.Column != nil {
				filters = []*dbselectv1.ColumnFilter{f.Build()}
			}
			n, err := db.Count(ctx, far, "PARENTS", filters, raw)
			if err != nil {
				t.Error(err)
			}
			return n
		}
		for _, column := range []string{"K", "C", "N"} {
			text := "a"
			if column == "C" {
				text = "a   "
			}
			if n := count(dbselectv1.ColumnFilter_builder{Column: proto.String(column), Equals: proto.String(text)}, ""); n != 1 {
				t.Errorf("the filter %s = a finds %d rows", column, n)
			}
			if n := count(dbselectv1.ColumnFilter_builder{Column: proto.String(column), In: dbselectv1.ValueSet_builder{Values: []string{text}}.Build()}, ""); n != 1 {
				t.Errorf("the filter %s IN (a) finds %d rows", column, n)
			}
		}
		if n := count(dbselectv1.ColumnFilter_builder{}, "k = 'a'"); n != 2 {
			t.Errorf("the customer's own condition finds %d rows, not the 2 of their session", n)
		}

		// Rows that tie in the session's order keep their places from page to page.
		for name, sort := range map[string][]*dbselectv1.SortKey{
			"none": nil, "k": {dbselectv1.SortKey_builder{Column: proto.String("K")}.Build()},
		} {
			var order []string
			for offset := range uint64(4) {
				page, _, err := db.Rows(ctx, engine.RowsParams{Schema: far, Name: "PARENTS", Sort: sort, Offset: offset, Limit: 1, ExactCountThreshold: 100})
				if err != nil {
					t.Fatal(err)
				}
				order = append(order, page.GetRows()[0].GetCells()[0].GetText())
			}
			want := []string{"A", "B", "a", "b"}
			if sort != nil {
				want = []string{"A", "a", "B", "b"}
			}
			if !slices.Equal(order, want) {
				t.Errorf("pages sorted by %s are %q, want %q", name, order, want)
			}
		}

		rows, err := db.PreviewDelete(ctx, far, "PARENTS", []*dbselectv1.RowKey{key("a")})
		if err != nil {
			t.Fatal(err)
		}
		reached := map[string]uint64{}
		for _, r := range rows {
			reached[r.GetName()] = r.GetRowCount()
		}
		if fmt.Sprint(reached) != "map[CHILDREN:1 PARENTS:2]" {
			t.Errorf("a cascade from a reaches %v", reached)
		}
		if _, _, _, err := db.ApplyCascade(ctx, far, "PARENTS", engine.Changes{Deletes: []*dbselectv1.RowKey{key("a")}}); err != nil {
			t.Fatal(err)
		}
		if got := texts("SELECT k FROM parents ORDER BY k COLLATE BINARY"); !slices.Equal(got, []string{"A", "B"}) {
			t.Errorf("a cascade from a leaves the parents %q", got)
		}
		if got := texts("SELECT k FROM children ORDER BY k"); !slices.Equal(got, []string{"2", "3"}) {
			t.Errorf("a cascade from a leaves the children %q", got)
		}

		// The row is gone: its edit finds none, and not A.
		if err := applied(t, db, "PARENTS", said("a", "two")); err == nil {
			t.Error("an edit of a deleted row was taken")
		}
		if got := texts("SELECT k FROM parents WHERE said IS NOT NULL"); len(got) > 0 {
			t.Errorf("an edit of a deleted row changed %q", got)
		}
		// One whose read of the dictionary failed, or was canceled, is too.
		for range 4 {
			short, cancel := context.WithCancel(ctx)
			for _, refused := range []func(){func() {}, cancel} {
				tx, err := db.db.BeginTx(short, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.byBytes(short, tx, func() error { refused(); return context.Canceled }); !errors.Is(err, context.Canceled) {
					t.Errorf("a read that failed: %v", err)
				}
				_ = tx.Rollback()
			}
		}
		// Every connection is handed back as it was.
		for range 8 {
			if got := texts("SELECT value FROM nls_session_parameters WHERE parameter IN ('NLS_COMP', 'NLS_SORT') ORDER BY parameter"); !slices.Equal(got, []string{"LINGUISTIC", "BINARY_CI"}) {
				t.Errorf("a session of the pool is left with %q", got)
			}
		}
	})
}
