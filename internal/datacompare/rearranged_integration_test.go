package datacompare_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/datacompare"
)

// TestRearranged edits a table of 24 rows as Excel moves cells apart from the rest of their rows, and as people edit many
// rows at once, and tells the first from the second. Lines 2 to 25 of the sheet are its rows 1 to 24.
func TestRearranged(t *testing.T) {
	t.Parallel()
	const count = 24
	name := func(i int) string { return fmt.Sprintf("name %02d", i*7%count) }
	kind := func(i int) string { return []string{"open", "closed", "late"}[i*5%7%3] }
	day := func(i int) string { return fmt.Sprintf("2026-03-%02d", 1+i*11%28) }
	price := func(i int) string { return strconv.Itoa(100 + i*i*3) }
	at := func(c rune, row int) string { return string(c) + strconv.Itoa(row+1) }
	// turn has a column in the order of other rows.
	turn := func(w *workbook, c rune, of func(int) string, from, to int, row func(int) int) {
		for i := from; i <= to; i++ {
			v := ""
			if on := row(i); on >= 1 && on <= count {
				v = of(on)
			}
			w.set(at(c, i), v)
		}
	}
	sorted := func(of func(int) string) func(int) int {
		rows := make([]int, count)
		for i := range rows {
			rows[i] = i + 1
		}
		slices.SortStableFunc(rows, func(a, b int) int { return strings.Compare(of(a), of(b)) })
		return func(i int) int { return rows[i-1] }
	}
	hide := func(w *workbook, rows ...int) {
		for _, row := range rows {
			line := `<row r="` + strconv.Itoa(row+1) + `"`
			w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], line, line+` hidden="1"`, 1)
		}
	}
	up := func(i int) int { return i + 1 }
	for what, test := range map[string]struct {
		edit func(w *workbook)
		// moved are the columns whose values may be other rows', and covered that filtered rows were pasted over.
		moved   string
		covered bool
	}{
		"every column but the key sorted": {
			edit: func(w *workbook) {
				by := sorted(name)
				turn(w, 'B', name, 1, count, by)
				turn(w, 'C', kind, 1, count, by)
				turn(w, 'D', day, 1, count, by)
				turn(w, 'E', price, 1, count, by)
			},
			moved: "name kind day price",
		},
		"one column sorted":              {edit: func(w *workbook) { turn(w, 'B', name, 1, count, sorted(name)) }, moved: "name"},
		"a column of few values sorted":  {edit: func(w *workbook) { turn(w, 'C', kind, 1, count, sorted(kind)) }, moved: "kind"},
		"a cell deleted":                 {edit: func(w *workbook) { turn(w, 'E', price, 9, count, up) }, moved: "price"},
		"a cell deleted among few kinds": {edit: func(w *workbook) { turn(w, 'C', kind, 3, count, up) }, moved: "kind"},
		"a cell inserted": {
			edit:  func(w *workbook) { turn(w, 'D', day, 5, count, func(i int) int { return i - 1 }); w.set("D6", "") },
			moved: "day",
		},
		"two cells deleted": {edit: func(w *workbook) { turn(w, 'B', name, 9, count, func(i int) int { return i + 2 }) }, moved: "name"},
		"a row pasted over another": {
			edit: func(w *workbook) {
				for c, of := range map[rune]func(int) string{'B': name, 'C': kind, 'D': day, 'E': price} {
					w.set(at(c, 7), of(3))
				}
			},
			moved: "name kind day price",
		},
		"two rows changed places but for their keys": {
			edit: func(w *workbook) {
				for c, of := range map[rune]func(int) string{'B': name, 'D': day} {
					w.set(at(c, 7), of(3))
					w.set(at(c, 3), of(7))
				}
			},
			moved: "name day",
		},
		"new prices pasted over filtered rows": {
			edit: func(w *workbook) {
				hide(w, 4, 5, 7)
				for i := 3; i <= 7; i++ {
					w.set(at('E', i), strconv.Itoa(9000+i*i))
				}
			},
			covered: true,
		},

		"new names": {edit: func(w *workbook) {
			turn(w, 'B', func(i int) string { return "new " + name(i) }, 1, count, func(i int) int { return i })
		}},
		"one value for every row":   {edit: func(w *workbook) { turn(w, 'C', func(int) string { return "closed" }, 1, count, up) }},
		"one value for hidden rows": {edit: func(w *workbook) { hide(w, 4, 5); turn(w, 'C', func(int) string { return "gone" }, 3, 7, up) }},
		"each open row closed": {edit: func(w *workbook) {
			for i := 1; i <= count; i++ {
				if kind(i) == "open" {
					w.set(at('C', i), "closed")
				}
			}
		}},
		"each price raised": {edit: func(w *workbook) {
			for i := 1; i <= count; i++ {
				w.set(at('E', i), fmt.Sprintf("%.1f", float64(100+i*i*3)*1.1))
			}
		}},
		"each rank moved by one": {edit: func(w *workbook) {
			for i := 1; i <= count; i++ {
				w.set(at('F', i), strconv.Itoa(i+1))
			}
		}},
		"two names exchanged": {edit: func(w *workbook) { w.set("B2", name(2)); w.set("B3", name(1)) }},
		"kinds corrected": {edit: func(w *workbook) {
			w.set("C2", "late")
			w.set("C5", "open")
			w.set("C9", "closed")
			w.set("C14", "open")
		}},
		"a kind given to each part of the sheet": {edit: func(w *workbook) {
			turn(w, 'C', func(i int) string { return []string{"late", "open"}[(i-1)/12] }, 1, count, func(i int) int { return i })
		}},
		"a value filled down":   {edit: func(w *workbook) { turn(w, 'D', day, 4, 12, func(int) int { return 4 }) }},
		"a column of few typed": {edit: func(w *workbook) { w.set("E4", "1"); w.set("E5", "2"); w.set("E6", price(1)) }},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			on := servers[slices.IndexFunc(servers, func(s server) bool { return s.name == "sqlite" })]
			p := on.place(t, "moved")
			statements := []string{"CREATE TABLE items (id integer PRIMARY KEY, name text, kind text, day date, price numeric, rank integer)"}
			for i := 1; i <= count; i++ {
				statements = append(statements, fmt.Sprintf("INSERT INTO items VALUES (%d, '%s', '%s', '%s', %s, %d)", i, name(i), kind(i), day(i), price(i), i))
			}
			p.run(t, statements...)
			w := exported(t, p, datacompare.EditExport{Table: "items"})
			test.edit(w)
			r := compareSides(t, w.save(t), datacompare.Side{DB: p.db, Schema: p.schema}, datacompare.Spec{Source: "edited", Target: "items"}).Tables[0]
			if r.Err != nil || r.Table.Why != "" {
				t.Fatal(r.Err, r.Table.Why)
			}
			if len(r.Shown(datacompare.Update)) == 0 {
				t.Fatal("no update was found")
			}
			var moved []string
			for i, n := range r.Edits.Moved {
				if n > 0 {
					moved = append(moved, r.Table.Compared()[i].Target.Name)
				}
			}
			if got := strings.Join(moved, " "); got != test.moved {
				t.Errorf("moved: %q, not %q", got, test.moved)
			}
			if covered := r.Edits.Covered > 0; covered != test.covered {
				t.Errorf("covered: %v", covered)
			}
			if want := test.covered || test.moved != ""; r.Unproven() != want {
				t.Errorf("unproven: %v", !want)
			}
		})
	}
}
