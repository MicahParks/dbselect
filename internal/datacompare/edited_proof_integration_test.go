package datacompare_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
)

// uncolumn empties a column of the sheet, its header too, as deleting it does.
func (w *workbook) uncolumn(letter string) {
	w.parts[editedSheet] = regexp.MustCompile(`(?s)<c r="`+letter+`\d+".*?</c>`).ReplaceAllString(w.parts[editedSheet], "")
}

func onSQLite(t *testing.T, statements ...string) place {
	t.Helper()
	p := servers[slices.IndexFunc(servers, func(s server) bool { return s.name == "sqlite" })].place(t, "proof")
	p.run(t, statements...)
	return p
}

func compareEdited(t *testing.T, p place, source datacompare.Side, spec datacompare.Spec) *datacompare.TableResult {
	t.Helper()
	if spec.Source == "" {
		spec.Source = "edited"
	}
	r := compareSides(t, source, datacompare.Side{DB: p.db, Schema: p.schema}, spec).Tables[0]
	if r.Err != nil || r.Table.Why != "" && r.Table.Exported != nil && r.Table.Exported.Refused == "" {
		t.Fatal(r.Err, r.Table.Why)
	}
	return r
}

const movedKey = "it has the values that were exported with the key %s, and another key: keys may have been changed, sorted, or moved without the rest of their rows"

// TestEditedProof brings back sheets that do not show which row each of theirs is.
func TestEditedProof(t *testing.T) {
	t.Parallel()
	const (
		moments = "CREATE TABLE t (at DATETIME NOT NULL PRIMARY KEY, name TEXT)"
		codes   = "CREATE TABLE t (code TEXT NOT NULL PRIMARY KEY, name TEXT)"
		status  = "CREATE TABLE t (id INTEGER PRIMARY KEY, status TEXT)"
	)
	for name, test := range map[string]struct {
		// make are the statements of the table t, the shared table of parts where there are none.
		make     []string
		edit     func(w *workbook)
		want     []string
		withheld uint64
		proven   bool
	}{
		"a sheet as it was": {edit: func(*workbook) {}, proven: true},
		"no hidden column":  {edit: func(w *workbook) { w.uncolumn("H"); w.set("C2", "x"); w.drop(3) }, want: []string{`update 1 name="x"`, "delete 2"}},
		"keys sorted alone without the hidden column": {
			edit: func(w *workbook) {
				w.uncolumn("H")
				for line := 2; line <= 10; line++ {
					w.set(fmt.Sprintf("A%d", line), strconv.Itoa(11-line))
				}
			},
			want: func() (out []string) {
				for line := 2; line <= 10; line++ {
					if line != 6 {
						out = append(out, fmt.Sprintf("not %d: "+movedKey, line, strconv.Itoa(line-1)))
					}
				}
				return out
			}(),
		},
		"a key typed over without the hidden column": {
			edit:     func(w *workbook) { w.uncolumn("H"); w.set("A4", "44") },
			want:     []string{"not 4: " + fmt.Sprintf(movedKey, "3")},
			withheld: 1,
		},
		"a value that other rows have as well, without the hidden column": {
			make: []string{status, "INSERT INTO t VALUES (1, 'open'), (2, 'open'), (3, 'closed')"},
			edit: func(w *workbook) { w.uncolumn("C"); w.set("B2", "closed") },
			want: []string{`update 1 status="closed"`},
		},
		"cells pasted lower down, the row deleted": {
			make: []string{moments, "INSERT INTO t VALUES ('2026-01-31 10:00:00.123456', 'a'), ('2026-01-31 10:00:01', 'b')"},
			edit: func(w *workbook) {
				w.drop(2)
				w.add(4, "1", "a")
				w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], `<c r="A4"><v>1</v></c>`, `<c r="A4" s="13"><v>46053.41666809028</v></c>`, 1)
			},
			proven: true,
		},
		"cells pasted lower down, the row left empty": {
			edit: func(w *workbook) { w.set("C5", "x"); w.uncells(5, 11) },
			want: []string{`update 4 name="x"`},
		},
		"keys that Excel made numbers, without the hidden column": {
			make: []string{codes, "INSERT INTO t VALUES ('001', 'a'), ('1234567890123456', 'c')"},
			edit: func(w *workbook) { w.uncolumn("C"); w.set("A2", "1"); w.set("A3", "1234567890123450") },
		},
		"a key that may be either of two": {
			make:     []string{codes, "INSERT INTO t VALUES ('01', 'a'), ('001', 'b'), ('2', 'c')"},
			edit:     func(w *workbook) { w.uncolumn("C"); w.set("A2", "1"); w.set("A3", "1") },
			want:     []string{"repeats 1"},
			withheld: 2,
		},
		"a key left as Excel made another, whose row is deleted": {
			make:     []string{codes, "INSERT INTO t VALUES ('1', 'a'), ('001', 'b')"},
			edit:     func(w *workbook) { w.uncolumn("C"); w.drop(2); w.set("A3", "1"); w.set("B3", "x") },
			want:     []string{`update 1 name="x"`},
			withheld: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := onSQLite(t, test.make...)
			table := "t"
			if test.make == nil {
				table = "parts"
				p.run(t, p.parts()...)
			}
			w := exported(t, p, datacompare.EditExport{Table: table})
			test.edit(w)
			r := compareEdited(t, p, w.save(t), datacompare.Spec{Target: table})
			sameLines(t, says(r), test.want)
			if r.Edits.Withheld != test.withheld {
				t.Errorf("%d deletes are not offered, want %d", r.Edits.Withheld, test.withheld)
			}
			if r.Unproven() == test.proven {
				t.Errorf("unproven: %v", r.Unproven())
			}
		})
	}
}

// uncells moves the visible cells of a line to another, and leaves its number.
func (w *workbook) uncells(from, to int) {
	line := regexp.MustCompile(`(?s)<row r="` + strconv.Itoa(from) + `">.*?</row>`).FindString(w.parts[editedSheet])
	var moved strings.Builder
	left := line
	for _, c := range regexp.MustCompile(`(?s)<c r="([A-G])\d+".*?</c>`).FindAllString(line, -1) {
		moved.WriteString(strings.Replace(c, strconv.Itoa(from)+`"`, strconv.Itoa(to)+`"`, 1))
		left = strings.Replace(left, c, "", 1)
	}
	w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], line, left, 1)
	w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], "</sheetData>", `<row r="`+strconv.Itoa(to)+`">`+moved.String()+`</row></sheetData>`, 1)
}

// TestEditedDelete deletes a row that the database has changed where the sheet does not show it.
func TestEditedDelete(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		edit  func(w *workbook)
		leave []string
		later []string
		why   string
	}{
		"in a column deleted from the sheet": {
			edit: func(w *workbook) { w.uncolumn("D") }, later: []string{"UPDATE parts SET qty = 777 WHERE id = 2"}, why: "the database changed its qty after the export",
		},
		"in a column left out of the compare": {
			leave: []string{"qty"}, later: []string{"UPDATE parts SET qty = 777 WHERE id = 2"}, why: "the database changed its qty after the export",
		},
		"in a column added since the export was": {
			later: []string{"ALTER TABLE parts ADD COLUMN paid TEXT", "UPDATE parts SET paid = 'yes' WHERE id = 2"}, why: "the table has yes in its paid, which was not exported",
		},
		"nowhere": {later: []string{"ALTER TABLE parts ADD COLUMN paid TEXT", "UPDATE parts SET qty = 777 WHERE id = 1"}, leave: []string{"qty"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := onSQLite(t)
			p.run(t, p.parts()...)
			w := exported(t, p, datacompare.EditExport{Table: "parts"})
			if test.edit != nil {
				test.edit(w)
			}
			w.drop(3)
			p.run(t, test.later...)
			spec := datacompare.Spec{Target: "parts", Leave: test.leave}
			side := w.save(t)
			want := []string{"delete 2"}
			if test.why != "" {
				want = []string{"not 0 id: it was deleted in the file, and " + test.why}
			}
			sameLines(t, says(compareEdited(t, p, side, spec)), want)
			spec.Overwrite = true
			sameLines(t, says(compareEdited(t, p, side, spec)), []string{"delete 2"})
		})
	}
}

// TestEditedPart reads less of a sheet than there is, which would make the rest look deleted.
func TestEditedPart(t *testing.T) {
	t.Parallel()
	p := onSQLite(t)
	p.run(t, p.parts()...)
	t.Run("a range of it", func(t *testing.T) {
		w := exported(t, p, datacompare.EditExport{Table: "parts"})
		db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{
			Path: &w.path, Workbook: dbselectv1.WorkbookLayout_builder{Sheets: []*dbselectv1.SheetLayout{dbselectv1.SheetLayout_builder{Name: new("parts"), Range: new("A1:H5")}.Build()}}.Build(),
		}.Build()}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		r := compareEdited(t, p, datacompare.Side{DB: db.(engine.DataSource), Schema: "main"}, datacompare.Spec{Target: "parts"})
		if want := "only the range A1:H5 of it is read"; !strings.Contains(r.Table.Why, want) || len(says(r)) > 0 {
			t.Errorf("%q does not say %q, or found %q", r.Table.Why, want, says(r))
		}
	})
	t.Run("the header sorted among the rows", func(t *testing.T) {
		w := exported(t, p, datacompare.EditExport{Table: "parts"})
		w.swap(1, 4)
		r := compareSides(t, w.save(t), datacompare.Side{DB: p.db, Schema: p.schema}, datacompare.Spec{Source: "edited", Target: "parts"}).Tables[0]
		if r.Err == nil && (r.Table.Why == "" || len(says(r)) > 0) {
			t.Errorf("compared, and found %q", says(r))
		}
	})
	t.Run("a second sheet of some of the rows", func(t *testing.T) {
		w := exported(t, p, datacompare.EditExport{Table: "parts"})
		all := w.parts[editedSheet]
		for line := 5; line <= 10; line++ {
			w.drop(line)
		}
		w.set("C2", "x")
		w.parts["xl/worksheets/sheet3.xml"], w.parts[editedSheet] = w.parts[editedSheet], strings.Replace(all, `<row r="10">`, `<row r="10" hidden="1">`, 1)
		w.drop(10)
		book, rels := "xl/workbook.xml", "xl/_rels/workbook.xml.rels"
		w.parts[book] = strings.Replace(w.parts[book], "<sheets>", `<sheets><sheet name="todo" sheetId="9" r:id="rId9"/>`, 1)
		w.parts[rels] = strings.Replace(w.parts[rels], "</Relationships>", `<Relationship Id="rId9" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet3.xml"/></Relationships>`, 1)
		r := compareEdited(t, p, w.save(t), datacompare.Spec{Source: "edited_todo", Target: "parts"})
		sameLines(t, says(r), []string{`update 1 name="x"`, "delete 9"})
		if r.Edits.Withheld != 5 || !r.Unproven() || !slices.Equal(r.Table.Exported.Others, []string{"edited_parts"}) {
			t.Errorf("%d withheld, unproven %v, the others %q", r.Edits.Withheld, r.Unproven(), r.Table.Exported.Others)
		}
	})
}

// swap trades two lines of the sheet.
func (w *workbook) swap(a, b int) {
	sheet := w.parts[editedSheet]
	line := func(n int) string {
		return regexp.MustCompile(`(?s)<row r="` + strconv.Itoa(n) + `">.*?</row>`).FindString(sheet)
	}
	renumbered := func(row string, to int) string {
		row = regexp.MustCompile(`<c r="([A-H])\d+"`).ReplaceAllString(row, `<c r="${1}`+strconv.Itoa(to)+`"`)
		return regexp.MustCompile(`<row r="\d+"`).ReplaceAllString(row, `<row r="`+strconv.Itoa(to)+`"`)
	}
	first, second := line(a), line(b)
	sheet = strings.Replace(sheet, first, "FIRST", 1)
	sheet = strings.Replace(sheet, second, renumbered(first, b), 1)
	w.parts[editedSheet] = strings.Replace(sheet, "FIRST", renumbered(second, a), 1)
}

// TestEditedHostile opens files made to end the program or to keep it busy.
func TestEditedHostile(t *testing.T) {
	const record, inside = "xl/worksheets/sheet2.xml", "DBSELECT_TEST_HOSTILE"
	cells := map[string]string{
		"a second cell in the first column": `<c r="A3" t="inlineStr"><is><t>tx</t></is></c><c r="B3"`,
		"a cell far to the right":           `<c r="XFD3" t="inlineStr"><is><t>tx</t></is></c><c r="B3"`,
		"a text of no kind":                 `<c r="B3" t="inlineStr"><is><t>l00</t></is></c><c r="C3"`,
	}
	if name := os.Getenv(inside); name != "" {
		p := onSQLite(t)
		p.run(t, p.parts()...)
		w := exported(t, p, datacompare.EditExport{Table: "parts"})
		w.parts[record] = strings.Replace(w.parts[record], `<c r="B3"`, cells[name], 1)
		if r := compareEdited(t, p, w.save(t), datacompare.Spec{Target: "parts"}); r.Table.Unrecorded == "" || len(says(r)) > 0 {
			t.Errorf("unrecorded %q, found %q", r.Table.Unrecorded, says(r))
		}
		return
	}
	for name := range cells {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A panic of a goroutine ends the process, so it runs in one of its own.
			c := exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^TestEditedHostile$")
			c.Env = append(os.Environ(), inside+"="+name)
			if out, err := c.CombinedOutput(); err != nil {
				t.Errorf("%v\n%.1000s", err, out)
			}
		})
	}
	t.Run("merges over one another", func(t *testing.T) {
		t.Parallel()
		p := onSQLite(t)
		p.run(t, p.parts()...)
		w := exported(t, p, datacompare.EditExport{Table: "parts"})
		w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], "</sheetData>", `</sheetData><mergeCells>`+strings.Repeat(`<mergeCell ref="A2:XFD1048576"/>`, 200_000)+`</mergeCells>`, 1)
		side := w.save(t)
		plan, err := datacompare.NewPlan(t.Context(), side, datacompare.Side{DB: p.db, Schema: p.schema}, []datacompare.Spec{{Source: "edited", Target: "parts"}}, true)
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
		defer stop()
		r, err := plan.Compare(ctx, nil, nil)
		if err != nil || r.Tables[0].Err == nil || !strings.Contains(r.Tables[0].Err.Error(), "merged cells lie over one another") {
			t.Fatalf("%v, %v", err, r)
		}
	})
}

// TestEditedTexts has long texts come back with nothing edited but what a program does by itself.
func TestEditedTexts(t *testing.T) {
	t.Parallel()
	p := onSQLite(t, "CREATE TABLE mail (id INTEGER PRIMARY KEY, body TEXT)", "INSERT INTO mail VALUES (1, '"+strings.Repeat("я", 5700)+"\r\nб"+"'), (2, 'a"+strings.Repeat("\r\n", 1500)+"'), (3, 'a\r\nb'), (4, 'a\rb'), (5, 'a\r\nb\nc'), (6, '"+strings.Repeat("a line\n", 4000)+"')")
	w := exported(t, p, datacompare.EditExport{Table: "mail"})
	w.parts[editedSheet] = strings.NewReplacer("_x000D_\n", "\n", "_x000D_", "\n").Replace(w.parts[editedSheet])
	sameLines(t, says(compareEdited(t, p, w.save(t), datacompare.Spec{Target: "mail"})), nil)
	for line, text := range map[int]string{2: "edited\nя", 3: "short\nnow", 4: "a\nx", 5: "a\nx", 6: "a\nb\nx", 7: "x"} {
		w.set("B"+strconv.Itoa(line), text)
	}
	sameLines(t, says(compareEdited(t, p, w.save(t), datacompare.Spec{Target: "mail"})), []string{
		`update 1 body="edited\r\nя"`, `update 2 body="short\r\nnow"`, `update 3 body="a\r\nx"`, `update 4 body="a\rx"`,
		"not 6 body: its line breaks were of more than one kind, which a cell does not keep: change it in dbSelect",
		"not 7 body: the value was too long for a cell, so only its beginning was exported: change it in dbSelect",
	})
}

// TestEditedDigits types a number of more digits than Excel keeps.
func TestEditedDigits(t *testing.T) {
	t.Parallel()
	p := onSQLite(t, "CREATE TABLE money (id INTEGER PRIMARY KEY, amount DECIMAL(19,4))", "INSERT INTO money VALUES (1, 5.25), (2, 5.25), (3, 5.25)")
	w := exported(t, p, datacompare.EditExport{Table: "money"})
	w.set("B2", "123456789012.345") // 123456789012.3456 as Excel keeps it
	w.set("B3", "1234.5678")
	w.set("B4", "=0.333333333333333")
	sameLines(t, says(compareEdited(t, p, w.save(t), datacompare.Spec{Target: "money"})), []string{
		"not 2 amount: Excel keeps 15 digits of a number, so its last ones may be lost: format the cell as text and enter it again",
		`update 2 amount="1234.5678"`, `update 3 amount="0.333333333333333"`,
	})
}

// TestEditedNumbers has a new row numbered past the ones the database has given and no row has any longer.
func TestEditedNumbers(t *testing.T) {
	t.Parallel()
	for _, on := range servers {
		t.Run(on.name, func(t *testing.T) {
			if !on.set() {
				t.Skipf("%s is not set", on.env)
			}
			t.Parallel()
			turn(t, on)
			p := on.place(t, "n_"+on.name)
			p.run(t, p.parts()...)
			name, want := p.table("parts"), "11"
			switch p.engine {
			case dbselectv1.Engine_ENGINE_POSTGRESQL:
				p.run(t, "SELECT setval(pg_get_serial_sequence('"+name+"', 'id'), 20)")
				want = "21"
			case dbselectv1.Engine_ENGINE_ORACLE:
				p.run(t, "ALTER TABLE "+name+" MODIFY (id GENERATED BY DEFAULT AS IDENTITY (START WITH 21))")
				want = "21"
			default:
				p.run(t, "INSERT INTO "+name+" (code, name) VALUES ('c', 'counted')", "DELETE FROM "+name+" WHERE name = 'counted'")
			}
			w := exported(t, p, datacompare.EditExport{Table: p.fold("parts")})
			w.add(11, "", "'010", "new", "1")
			r := compareEdited(t, p, w.save(t), datacompare.Spec{Target: p.fold("parts")})
			if r.Edits.From != want || r.Count(datacompare.Insert) != 1 {
				t.Fatalf("numbered from %q, want %s: %q", r.Edits.From, want, says(r))
			}
		})
	}
}

func TestEditedInstant(t *testing.T) {
	on := servers[slices.IndexFunc(servers, func(s server) bool { return s.name == "postgres" })]
	if !on.set() {
		t.Skipf("%s is not set", on.env)
	}
	turn(t, on)
	p := on.place(t, "instant")
	p.run(t, "CREATE TABLE "+p.table("ev")+" (id int PRIMARY KEY, at timestamptz)", "INSERT INTO "+p.table("ev")+" SELECT i, '2026-01-01 00:00:00+00' FROM generate_series(1, 4) i", "INSERT INTO "+p.table("ev")+" VALUES (5, 'infinity'), (6, '-infinity')")
	w := exported(t, p, datacompare.EditExport{Table: "ev"})
	for line, text := range map[int]string{2: "2026-01-31", 3: "2026-01-31 09:30", 4: "2026-01-31 09:30:00+02:00"} {
		w.set("B"+strconv.Itoa(line), "'"+text)
	}
	w.drop(7)
	const why = "it does not say its time zone: enter it as text that ends with one, such as 2026-01-31 09:30:00+00:00"
	r := compareEdited(t, p, w.save(t), datacompare.Spec{Target: "ev"})
	sameLines(t, says(r), []string{"not 2 at: " + why, "not 3 at: " + why, `update 3 at="2026-01-31 09:30:00+02:00"`, "delete 6"})
}
