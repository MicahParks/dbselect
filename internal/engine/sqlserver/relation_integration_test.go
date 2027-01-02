package sqlserver

import (
	"fmt"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// Every index is listed, with the columns it only holds.
func TestIndexes(t *testing.T) { eachOwned(t, testIndexes) }

func testIndexes(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	drop := []string{"DROP TABLE IF EXISTS dbo.indexed", "DROP TABLE IF EXISTS dbo.stored"}
	et.Exec(t, db, drop...)
	t.Cleanup(func() { et.Exec(t, db, drop...) })
	et.Exec(t, db, "CREATE TABLE dbo.indexed (id INT NOT NULL CONSTRAINT indexed_pk PRIMARY KEY, a INT, b INT, [c]]c] INT)",
		"CREATE INDEX indexed_a ON dbo.indexed (a DESC, b) INCLUDE ([c]]c], id) WHERE a > 0",
		"CREATE NONCLUSTERED COLUMNSTORE INDEX indexed_store ON dbo.indexed (b, a)",
		"CREATE TABLE dbo.stored (id INT, a INT)", "CREATE CLUSTERED COLUMNSTORE INDEX stored_all ON dbo.stored")
	for table, want := range map[string][]string{
		"indexed": {
			"indexed_a nonclustered [a b] include [c]c id]: CREATE NONCLUSTERED INDEX [indexed_a] ON [dbo].[indexed] ([a] DESC, [b]) INCLUDE ([c]]c], [id]) WHERE ([a]>(0))",
			"indexed_pk clustered [id] include []: PRIMARY KEY CLUSTERED ([id])",
			"indexed_store nonclustered columnstore [b a] include []: CREATE NONCLUSTERED COLUMNSTORE INDEX [indexed_store] ON [dbo].[indexed] ([b], [a])",
		},
		"stored": {"stored_all clustered columnstore [] include []: CREATE CLUSTERED COLUMNSTORE INDEX [stored_all] ON [dbo].[stored]"},
	} {
		r, err := db.Relation(t.Context(), "dbo", table)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, i := range r.GetIndexes() {
			got = append(got, fmt.Sprintf("%s %s %v include %v: %s", i.GetName(), i.GetMethod(), i.GetColumns(), i.GetInclude(), i.GetDefinition()))
		}
		et.SameLines(t, table, got, want)
	}

	// A plan names what it reads as it is called, not in the brackets a statement needs.
	et.Exec(t, db, "CREATE INDEX [odd]]one] ON dbo.indexed (b, [c]]c])")
	ran, err := run(t.Context(), db, engine.ExecParams{SQL: "SELECT [c]]c] FROM dbo.indexed WITH (INDEX ([odd]]one])) ORDER BY [c]]c]", MaxRows: 1, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
	if err != nil || ran.kinds() != "started done finished" {
		t.Fatalf("explained: %s: %v %v", ran.kinds(), ran, err)
	}
	var named []string
	for _, n := range et.PlanNodes(ran[1].GetDone().GetPlan().GetRoot()) {
		for _, p := range n.GetProperties() {
			if p.GetName() == "Order by" {
				named = append(named, p.GetValue())
			}
		}
		if n.GetRelation() != "" {
			named = append(named, n.GetRelation(), n.GetDetail())
		}
	}
	if got := strings.Join(named, "; "); !strings.HasPrefix(got, "c]c") || !strings.Contains(got, "; indexed; ") || !strings.Contains(got, "using odd]one") {
		t.Errorf("the plan names %s", got)
	}
}

// A login that may read a table and not its definition opens it, and is told what is left out.
func TestRelationUnreadable(t *testing.T) { eachOwned(t, testRelationUnreadable) }

func testRelationUnreadable(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	drop := []string{"DROP TABLE IF EXISTS hides.t", "DROP TABLE IF EXISTS hides.plain", "DROP SCHEMA IF EXISTS hides"}
	et.Exec(t, db, drop...)
	t.Cleanup(func() { et.Exec(t, db, drop...) })
	et.Exec(t, db, "CREATE SCHEMA hides", "CREATE TABLE hides.t (id INT PRIMARY KEY, a INT DEFAULT 1, b AS (a + 1), c INT CONSTRAINT checked CHECK (c > 0))",
		"CREATE INDEX filtered ON hides.t (a) WHERE a > 0", "CREATE TABLE hides.plain (id INT PRIMARY KEY)", "GRANT SELECT ON SCHEMA::hides TO dbselect_plain")
	plain := openAs(t, url, "dbselect_plain")
	read := func(table string) *dbselectv1.RelationDetails {
		t.Helper()
		r, err := plain.Relation(t.Context(), "hides", table)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := read("t")
	if want := "This login may not read the expressions of the table's defaults, computed columns, checks, and indexes' filters: it needs VIEW DEFINITION on the table."; r.GetUnreadable() != want {
		t.Errorf("unreadable %q", r.GetUnreadable())
	}
	if len(r.GetColumns()) != 4 || len(r.GetIndexes()) != 2 || len(r.GetConstraints()) != 2 {
		t.Errorf("the table is not whole: %v", r)
	}
	if got := read("plain").GetUnreadable(); got != "" {
		t.Errorf("a table with nothing hidden: %q", got)
	}

	// What is blank is not planned away.
	compare := func(from, to *DB) *dbselectv1.SchemaDifference {
		t.Helper()
		source, err := engine.ReadSchema(t.Context(), from, "hides")
		if err != nil {
			t.Fatal(err)
		}
		target, err := engine.ReadSchema(t.Context(), to, "hides")
		if err != nil {
			t.Fatal(err)
		}
		differences := engine.Compare(source, target, db.Comparison())
		if len(differences) != 1 {
			t.Fatalf("%d differences: %v", len(differences), differences)
		}
		return differences[0]
	}
	for _, d := range []*dbselectv1.SchemaDifference{compare(plain, db), compare(db, plain)} {
		if d.HasChange() || !strings.HasPrefix(d.GetReason(), "it is not compared. This login may not read") {
			t.Errorf("%v", d)
		}
	}
	et.Exec(t, db, "GRANT VIEW DEFINITION ON SCHEMA::hides TO dbselect_plain")
	r = read("t")
	if r.GetUnreadable() != "" || r.GetConstraints()[0].GetCheck() != "([c]>(0))" || r.GetColumns()[1].GetDefaultValue() != "((1))" {
		t.Errorf("with VIEW DEFINITION: %v", r)
	}
}
