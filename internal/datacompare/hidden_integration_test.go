package datacompare_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// A login that row-level security hides rows from compares and exports its own, and both say that there may be more.
func TestHiddenRows(t *testing.T) {
	at := slices.IndexFunc(servers, func(s server) bool { return s.name == "postgres" })
	if !servers[at].set() {
		t.Skipf("%s is not set", servers[at].env)
	}
	source, target := servers[at].place(t, "hidden_s"), servers[at].place(t, "hidden_t")
	const reader = "dbselect_dc_reader"
	admin := source.db
	source.run(t, `DO $$ BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = '`+reader+`') THEN EXECUTE 'DROP OWNED BY `+reader+`'; EXECUTE 'DROP ROLE `+reader+`'; END IF; END $$`,
		`CREATE ROLE `+reader+` LOGIN PASSWORD 'dbselect'`)
	t.Cleanup(func() { enginetest.Exec(t, admin, `DROP OWNED BY `+reader, `DROP ROLE `+reader) })
	for _, p := range []place{source, target} {
		p.run(t, `CREATE TABLE `+p.table("invoices")+` (id integer PRIMARY KEY, tenant integer)`, `INSERT INTO `+p.table("invoices")+` VALUES (1, 1), (2, 2)`,
			`GRANT USAGE ON SCHEMA `+p.schema+` TO `+reader, `GRANT SELECT ON `+p.table("invoices")+` TO `+reader)
	}
	source.run(t, `ALTER TABLE `+source.table("invoices")+` ENABLE ROW LEVEL SECURITY`, `CREATE POLICY own ON `+source.table("invoices")+` USING (tenant = 1)`)
	if r := compare(t, source, target); len(r.Moves) != 0 {
		t.Errorf("the owner sees every row, and the compare says %v", r.Moves)
	}
	source.url = enginetest.As(t, source.url, reader, "dbselect")
	source.db = source.open(t, "", true)
	r := compare(t, source, target)
	if got := tally(t, r.Tables[0]); got != (counts{0, 0, 1, 1}) || len(r.Moves) != 1 || !strings.Contains(r.Moves[0], "The source's invoices: row-level security may hide") {
		t.Errorf("%+v, and the compare says %v", got, r.Moves)
	}
	var out bytes.Buffer
	rows, _, hidden, err := datacompare.Export(t.Context(), datacompare.Side{DB: source.db, Schema: source.schema}, datacompare.EditExport{Table: "invoices"}, &out, nil)
	if err != nil || rows != 1 || hidden == "" {
		t.Fatalf("%d rows were written, hidden since %q: %v", rows, hidden, err)
	}
	path := filepath.Join(t.TempDir(), "invoices.xlsx")
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := datacompare.NewPlan(t.Context(), openedAt(t, path), datacompare.Side{DB: source.db, Schema: source.schema}, []datacompare.Spec{{Source: "invoices", Target: "invoices"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if of := plan.Tables[0].Exported; of == nil || !of.Part {
		t.Errorf("the workbook says it has every row: %+v", of)
	}
}
