package datacompare_test

import (
	"encoding/csv"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestShownFile brings back the rows of a SQLite file by the text a result shows, which is all that a file has of them:
// bytes in a column of text, and numbers in one without a type.
func TestShownFile(t *testing.T) {
	t.Parallel()
	const create = "CREATE TABLE x (id INTEGER PRIMARY KEY, t TEXT, n, code VARCHAR(20) NOT NULL UNIQUE)"
	rows := []string{
		"INSERT INTO x VALUES (1, x'00ff', x'00ff', x'f47ac10b58cc4372a5670e02b2c3d479')",
		"INSERT INTO x VALUES (2, x'416c616e', x'3432', 'Zoë')",
		"INSERT INTO x VALUES (3, 'Alan', 42, 'alan')",
		"INSERT INTO x VALUES (4, '42', 1.5, x'416c')",
		"INSERT INTO x VALUES (5, x'', 'text', 'Zed')",
		"INSERT INTO x VALUES (6, '\\x0', 0.1 + 0.2, '\\x0F')",
		"INSERT INTO x VALUES (7, NULL, NULL, '~')",
	}
	stored := func(p place) string {
		return p.values(t, "SELECT id || (SELECT group_concat(' ' || typeof(v) || ' ' || quote(v)) FROM (SELECT t v UNION ALL SELECT n UNION ALL SELECT code)) FROM x ORDER BY id")
	}
	p := onSQLite(t, append([]string{create}, rows...)...)
	want := stored(p)
	shown, _, err := p.db.(engine.DB).Rows(t.Context(), engine.RowsParams{Schema: p.schema, Name: "x", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	w := csv.NewWriter(&text)
	_ = w.Write([]string{"id", "t", "n", "code"})
	for _, row := range shown.GetRows() {
		var line []string
		for _, c := range row.GetCells() {
			line = append(line, c.GetText())
		}
		_ = w.Write(line)
	}
	w.Flush()
	for name, spec := range map[string]datacompare.Spec{
		"by its key":             {Source: "x", Target: "x"},
		"by a key of every kind": {Source: "x", Target: "x", Key: []string{"code"}},
	} {
		t.Run(name, func(t *testing.T) {
			file := opened(t, "x", text.String())
			table := datacompare.Side{DB: p.db, Schema: p.schema}
			if said := says(compareSides(t, file, table, spec).Tables[0]); len(said) > 0 {
				t.Errorf("the rows are not their own file's: %q", said)
			}
			p.run(t, "DELETE FROM x WHERE id < 4", "UPDATE x SET t = 'other', n = 'other' WHERE id > 3")
			r := compareSides(t, file, table, spec)
			var script strings.Builder
			if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
				t.Fatal(err)
			}
			for _, literal := range []string{"x'00ff'", "x''", ", 42, ", "'\\x0'"} {
				if !strings.Contains(script.String(), literal) {
					t.Errorf("the script has no %s:\n%s", literal, script.String())
				}
			}
			if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
				t.Fatal(err)
			}
			if got := stored(p); got != want {
				t.Errorf("from the file:\n%s\nand not\n%s", got, want)
			}
		})
	}
	t.Run("edited in Excel", func(t *testing.T) {
		w := exported(t, p, datacompare.EditExport{Table: "x"})
		if r := compareEdited(t, p, w.save(t), datacompare.Spec{Target: "x"}); len(says(r)) > 0 {
			t.Errorf("a sheet as it was: %q", says(r))
		}
		w.set("B2", `\x0102`)
		w.set("C3", "43")
		w.set("C6", "other")
		r := compareSides(t, w.save(t), datacompare.Side{DB: p.db, Schema: p.schema}, datacompare.Spec{Source: "edited", Target: "x"})
		sameLines(t, says(r.Tables[0]), []string{`update 1 t="\\x0102"`, `update 2 n="43"`, `update 5 n="other"`})
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		edited := strings.NewReplacer("1 blob X'00FF'", "1 blob X'0102'", "blob X'3432'", "integer 43", "text 'text'", "text 'other'").Replace(want)
		if got := stored(p); got != edited {
			t.Errorf("after the edits:\n%s\nand not\n%s", got, edited)
		}
	})
}

// TestShownAcross brings bytes to a column of another affinity, which keeps them as bytes too.
func TestShownAcross(t *testing.T) {
	t.Parallel()
	source := onSQLite(t, "CREATE TABLE x (id INTEGER PRIMARY KEY, a GUID, b VARCHAR(20))",
		"INSERT INTO x VALUES (1, x'00ff', 'A'), (2, 'f47ac10b-58cc-4372-a567-0e02b2c3d479', x'e9'), (3, NULL, x'')")
	target := onSQLite(t, "CREATE TABLE x (id INTEGER PRIMARY KEY, a TEXT, b GUID)")
	r := compareSides(t, datacompare.Side{DB: source.db, Schema: source.schema}, datacompare.Side{DB: target.db, Schema: target.schema}, datacompare.Spec{Source: "x", Target: "x"})
	if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
		t.Fatal(err)
	}
	const stored = "SELECT id || ' ' || typeof(a) || quote(a) || ' ' || typeof(b) || quote(b) FROM x ORDER BY id"
	if got, want := target.values(t, stored), source.values(t, stored); got != want {
		t.Errorf("%s\nand not %s\n%q", got, want, says(r.Tables[0]))
	}
}
