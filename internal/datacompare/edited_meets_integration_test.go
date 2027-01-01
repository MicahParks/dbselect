package datacompare_test

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
)

// TestEditedRules compares an exported file by rules: a value they take for the same is never written, and a change of
// the database's is told however small it is.
func TestEditedRules(t *testing.T) {
	t.Parallel()
	near := 0.1
	rules := []datacompare.Rule{{Target: "price", Numbers: &near}, {Target: "name", IgnoreCase: true, TrimSpace: true}}
	for name, test := range map[string]struct {
		edit  func(w *workbook)
		later string
		want  []string
		// over is what is found where the file wins over later changes, the same where nil.
		over      []string
		elsewhere uint64
	}{
		"edits the rules take for the same": {edit: func(w *workbook) { w.set("B2", "1.56"); w.set("C3", "'  BOLT ") }},
		"edits past them":                   {edit: func(w *workbook) { w.set("B2", "1.75"); w.set("C3", "nut") }, want: []string{`update 1 price="1.75"`, `update 2 name="nut"`}},
		"an edit beside one they take for the same": {
			edit: func(w *workbook) { w.set("B2", "1.56"); w.set("C2", "nut") }, want: []string{`update 1 name="nut"`},
		},
		"both changed it, and by little": {
			edit: func(w *workbook) { w.set("B2", "1.56") }, later: "UPDATE t SET price = 1.55 WHERE id = 1",
			want: []string{"not 2 price: the database changed it after the export, from 1.5 to 1.55"}, over: []string{},
		},
		"the database changed by little what the file changed by much": {
			edit: func(w *workbook) { w.set("B2", "9") }, later: "UPDATE t SET price = 1.55 WHERE id = 1",
			want: []string{"not 2 price: the database changed it after the export, from 1.5 to 1.55"}, over: []string{`update 1 price="9"`},
		},
		"the database changed by little what no one edited": {
			edit: func(w *workbook) { w.set("C2", "nut") }, later: "UPDATE t SET price = 1.55 WHERE id = 1",
			want: []string{`update 1 name="nut"`}, elsewhere: 1,
		},
		"a deleted row that the database changed by little": {
			edit: func(w *workbook) { w.drop(3) }, later: "UPDATE t SET name = 'BOLT' WHERE id = 2",
			want: []string{"not 0 id: it was deleted in the file, and the database changed its name after the export"}, over: []string{"delete 2"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := onSQLite(t, "CREATE TABLE t (id INTEGER PRIMARY KEY, price DECIMAL(10,2), name TEXT)", "INSERT INTO t VALUES (1, 1.5, 'screw'), (2, 2.5, 'bolt')")
			w := exported(t, p, datacompare.EditExport{Table: "t"})
			test.edit(w)
			if test.later != "" {
				p.run(t, test.later)
			}
			side, spec := w.save(t), datacompare.Spec{Target: "t", Rules: rules}
			r := compareEdited(t, p, side, spec)
			sameLines(t, says(r), test.want)
			if r.Edits.Elsewhere != test.elsewhere {
				t.Errorf("%d rows were changed elsewhere, want %d", r.Edits.Elsewhere, test.elsewhere)
			}
			if spec.Overwrite = true; test.over == nil {
				test.over = test.want
			}
			sameLines(t, says(compareEdited(t, p, side, spec)), test.over)
		})
	}
}

// TestEditedRulesSynced writes an edit beside values the rules take for the same, and leaves those as the table has them.
func TestEditedRulesSynced(t *testing.T) {
	t.Parallel()
	near := 5.0
	for _, on := range servers {
		t.Run(on.name, func(t *testing.T) {
			if !on.set() {
				t.Skipf("%s is not set", on.env)
			}
			t.Parallel()
			turn(t, on)
			p := on.place(t, "r_"+on.name)
			p.run(t, p.parts()...)
			w := exported(t, p, datacompare.EditExport{Table: p.fold("parts")})
			w.set("C2", "PART 1")
			w.set("D2", "3")
			w.set("G2", "edited")
			w.set("D3", "14")
			spec := datacompare.Spec{Source: "edited", Target: p.fold("parts"), Rules: []datacompare.Rule{{Target: p.fold("qty"), Numbers: &near}, {Target: p.fold("name"), IgnoreCase: true}}}
			source, to := w.save(t), datacompare.Side{DB: p.db, Schema: p.schema}
			r := compareSides(t, source, to, spec)
			sameLines(t, says(r.Tables[0]), []string{"update 1 " + p.fold("note") + `="edited"`})
			if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
				t.Fatal(err)
			}
			if n := p.count(t, "SELECT COUNT(*) FROM "+p.table("parts")+" WHERE id = 1 AND name = 'part 1' AND qty = 0 AND note = 'edited' OR id = 2 AND qty = 10"); n != 2 {
				t.Errorf("%d of the two rows are as they should be", n)
			}
			sameLines(t, says(compareSides(t, source, to, spec).Tables[0]), nil)
		})
	}
}

// TestEditedWhole compares an exported file by whole rows, which has no key to tell its rows by.
func TestEditedWhole(t *testing.T) {
	t.Parallel()
	p := onSQLite(t)
	p.run(t, p.parts()...)
	w := exported(t, p, datacompare.EditExport{Table: "parts"})
	w.set("C2", "x")
	w.drop(3)
	result := compareSides(t, w.save(t), datacompare.Side{DB: p.db, Schema: p.schema}, datacompare.Spec{Source: "edited", Target: "parts", Whole: true})
	r := result.Tables[0]
	if r.Err != nil || r.Table.Why != "" {
		t.Fatal(r.Err, r.Table.Why)
	}
	if in, up, out := r.Count(datacompare.Insert), r.Count(datacompare.Update), r.Count(datacompare.Delete); in != 1 || up != 0 || out != 2 || r.Same != 7 {
		t.Errorf("%d only in the file, %d updates, %d only in the table, %d the same", in, up, out, r.Same)
	}
	if r.NoSync() == "" || !r.Unproven() || r.Table.Exported != nil || !strings.HasPrefix(r.Table.Unrecorded, "whole rows are compared") {
		t.Errorf("no sync %q, unproven %v, exported %v, unrecorded %q", r.NoSync(), r.Unproven(), r.Table.Exported, r.Table.Unrecorded)
	}
	if _, err := result.Sync(t.Context(), everything(result), nil); err == nil {
		t.Error("a sync wrote whole rows")
	}
	if n := p.count(t, "SELECT COUNT(*) FROM parts WHERE name = 'x' OR id = 2"); n != 1 {
		t.Errorf("the table has %d of the rows", n)
	}
}

// TestEditedRanges has tables made of ranges of an exported sheet: its rows outside them are no deletes.
func TestEditedRanges(t *testing.T) {
	t.Parallel()
	p := onSQLite(t)
	p.run(t, p.parts()...)
	w := exported(t, p, datacompare.EditExport{Table: "parts"})
	w.parts["xl/workbook.xml"] = strings.Replace(w.parts["xl/workbook.xml"], "</sheets>", `</sheets><definedNames><definedName name="Some">parts!$A$1:$C$4</definedName></definedNames>`, 1)
	w.drop(3)
	added := func(name, sheet, cells string) *dbselectv1.AddedTable {
		return dbselectv1.AddedTable_builder{Name: &name, Sheet: dbselectv1.SheetLayout_builder{Name: &sheet, Range: &cells}.Build()}.Build()
	}
	side := openedWith(t, w.write(t), "", added("numbered", "parts", "A1:H5"), added("bare", "parts", "A1:C5"), added("Some", "parts", "Some"))
	sameLines(t, says(compareEdited(t, p, side, datacompare.Spec{Target: "parts"})), []string{"delete 2"})
	if r := compareEdited(t, p, side, datacompare.Spec{Target: "parts"}); r.Unproven() || len(r.Table.Exported.Others) > 0 {
		t.Errorf("unproven beside its own ranges: %q", r.Table.Exported.Others)
	}
	for _, name := range []string{"numbered", "bare", "Some"} {
		r := compareEdited(t, p, side, datacompare.Spec{Source: "edited_" + name, Target: "parts"})
		if want := "of its sheet: compare edited instead"; !strings.HasSuffix(r.Table.Why, want) || len(says(r)) > 0 {
			t.Errorf("%s: %q does not end with %q, or found %q", name, r.Table.Why, want, says(r))
		}
		whole := compareEdited(t, p, side, datacompare.Spec{Source: "edited_" + name, Target: "parts", Whole: true})
		if whole.Count(datacompare.Update) > 0 || whole.NoSync() == "" {
			t.Errorf("%s by whole rows: %q can be written", name, says(whole))
		}
	}
}

const lockedBy = "café 7"
