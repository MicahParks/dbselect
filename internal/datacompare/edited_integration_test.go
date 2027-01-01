package datacompare_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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

// workbook is an exported file, whose sheet a test edits as a spreadsheet program would save it.
type workbook struct {
	path  string
	parts map[string]string
}

const editedSheet = "xl/worksheets/sheet1.xml"

func exported(t *testing.T, from place, what datacompare.EditExport) *workbook {
	t.Helper()
	w := &workbook{path: filepath.Join(t.TempDir(), "edited.xlsx"), parts: map[string]string{}}
	var out bytes.Buffer
	for {
		_, _, _, err := datacompare.Export(t.Context(), datacompare.Side{DB: from.db, Schema: from.schema}, what, &out, nil)
		if err == nil {
			break
		}
		// Oracle reads no table in a snapshot for a few seconds after it is made.
		if !strings.Contains(err.Error(), "ORA-01466") {
			t.Fatal(err)
		}
		out.Reset()
		time.Sleep(250 * time.Millisecond)
	}
	if err := os.WriteFile(w.path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	book, err := zip.OpenReader(w.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = book.Close() }()
	for _, part := range book.File {
		r, err := part.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		w.parts[part.Name] = string(text)
	}
	return w
}

// save writes the workbook's parts, and opens the file.
func (w *workbook) save(t *testing.T) datacompare.Side { return openedAt(t, w.write(t)) }

func (w *workbook) write(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "edited.xlsx")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	to := zip.NewWriter(file)
	for name, text := range w.parts {
		part, err := to.Create(name)
		if err == nil {
			_, err = io.WriteString(part, text)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func openedAt(t *testing.T, path string) datacompare.Side { return openedWith(t, path, "") }

func openedWith(t *testing.T, path, password string, added ...*dbselectv1.AddedTable) datacompare.Side {
	t.Helper()
	db, err := files.Driver{}.Open(t.Context(), engine.Params{
		Files:         []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path, Added: added}.Build()},
		FilePasswords: map[string]string{path: password},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return datacompare.Side{DB: db.(engine.DataSource), Schema: "main"}
}

// set puts a cell in the place of another: a number, or a formula, an error, or a boolean by what it begins with, and any
// other is a text. An empty one takes the cell away.
func (w *workbook) set(at, value string) {
	cell := `<c r="` + at + `"`
	_, err := strconv.ParseFloat(value, 64)
	switch {
	case value == "":
		cell = ""
	case strings.HasPrefix(value, "="):
		cell += `><f>A1</f><v>` + value[1:] + `</v></c>`
	case strings.HasPrefix(value, "#"):
		cell += ` t="e"><v>` + value + `</v></c>`
	case value == "TRUE":
		cell += ` t="b"><v>1</v></c>`
	case err == nil:
		cell += `><v>` + value + `</v></c>`
	default:
		cell += ` t="inlineStr"><is><t xml:space="preserve">` + strings.TrimPrefix(value, "'") + `</t></is></c>`
	}
	sheet := w.parts[editedSheet]
	if old := regexp.MustCompile(`(?s)<c r="` + at + `".*?</c>`); old.MatchString(sheet) {
		w.parts[editedSheet] = old.ReplaceAllLiteralString(sheet, cell)
		return
	}
	// A cell the row did not have goes before the next one that it does.
	column, line := strings.TrimRight(at, "0123456789"), strings.TrimLeft(at, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	row := regexp.MustCompile(`(?s)<row r="` + line + `"[^>]*>.*?</row>`).FindString(sheet)
	cells := regexp.MustCompile(`(?s)<c r="([A-Z]+)\d+".*?</c>`).FindAllStringSubmatchIndex(row, -1)
	to := strings.LastIndex(row, "</row>")
	for _, c := range slices.Backward(cells) {
		if name := row[c[2]:c[3]]; len(name) > len(column) || len(name) == len(column) && name > column {
			to = c[0]
		}
	}
	w.parts[editedSheet] = strings.Replace(sheet, row, row[:to]+cell+row[to:], 1)
}

func (w *workbook) drop(line int) {
	w.parts[editedSheet] = regexp.MustCompile(`(?s)<row r="`+strconv.Itoa(line)+`"[^>]*>.*?</row>`).ReplaceAllString(w.parts[editedSheet], "")
}

func (w *workbook) add(line int, values ...string) {
	w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], "</sheetData>", `<row r="`+strconv.Itoa(line)+`"></row></sheetData>`, 1)
	for i, v := range values {
		w.set(string(rune('A'+i))+strconv.Itoa(line), v)
	}
}

// says is what a compare found, a line each: the rows to write, and those that it sets aside.
func says(r *datacompare.TableResult) []string {
	var out []string
	for kind, name := range []string{"insert", "update", "delete"} {
		for _, row := range r.Shown(datacompare.Kind(kind)) {
			side := row.Source
			if side == nil {
				side = row.Target
			}
			line := name + " " + side[0].Text
			for i, c := range r.Table.Compared() {
				if v := side[i]; i > 0 && (kind == 0 || slices.Contains(row.Changed, i)) {
					switch text := v.Text; {
					case v.Default:
						line += " " + c.Target.Name + "=default"
					case v.Null:
						line += " " + c.Target.Name + "=NULL"
					default:
						line += fmt.Sprintf(" %s=%q", c.Target.Name, text)
					}
				}
			}
			out = append(out, line)
		}
	}
	for _, s := range r.Skips {
		out = append(out, strings.TrimSpace(fmt.Sprintf("not %d %s", s.Number, s.Column))+": "+s.Reason)
	}
	for _, repeat := range r.Repeats {
		out = append(out, fmt.Sprintf("repeats %s", repeat.Source[0].Values[0].Text))
	}
	return out
}

func sameLines(t *testing.T, got, want []string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestExportedAsItIs exports every value of every type an engine has, finds no edit in the file, and then none but those
// made in it.
func TestExportedAsItIs(t *testing.T) {
	t.Parallel()
	for _, on := range servers {
		t.Run(on.name, func(t *testing.T) {
			if !on.set() {
				t.Skipf("%s is not set", on.env)
			}
			t.Parallel()
			turn(t, on)
			p := on.place(t, "x_"+on.name)
			has := slices.DeleteFunc(slices.Clone(fields), func(f field) bool { return on.typed(f.kind) == "" })
			statements := []string{p.create("every", has)}
			for id := range 20 {
				row := record{}
				for _, f := range has {
					if row[f.name] = null; id < len(f.values) {
						row[f.name] = f.values[id]
					}
				}
				statements = append(statements, p.insert("every", has, id, row))
			}
			p.run(t, statements...)
			book := exported(t, p, datacompare.EditExport{Table: p.fold("every")})
			target := datacompare.Side{DB: p.db, Schema: p.schema}
			spec := datacompare.Spec{Source: "edited", Target: p.fold("every")}
			r := compareSides(t, book.save(t), target, spec)
			found := r.Tables[0]
			if found.Table.Exported == nil {
				t.Fatal("the export is not known as one")
			}
			sameLines(t, says(found), nil)
			if found.Same != 20 {
				t.Errorf("%d rows are the same", found.Same)
			}
			if slices.ContainsFunc(found.Edits.ByExcel, func(n uint64) bool { return n > 0 }) {
				t.Errorf("changed by Excel: %v", found.Edits.ByExcel)
			}
		})
	}
}

// parts makes a table of parts, whose codes begin with zeros, on a server.
func (p place) parts() []string {
	identity := map[dbselectv1.Engine]string{
		dbselectv1.Engine_ENGINE_POSTGRESQL: "integer GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY",
		dbselectv1.Engine_ENGINE_MYSQL:      "int AUTO_INCREMENT PRIMARY KEY",
		dbselectv1.Engine_ENGINE_MARIADB:    "int AUTO_INCREMENT PRIMARY KEY",
		dbselectv1.Engine_ENGINE_SQLITE:     "integer PRIMARY KEY AUTOINCREMENT",
		dbselectv1.Engine_ENGINE_SQLSERVER:  "int IDENTITY(1,1) PRIMARY KEY",
		dbselectv1.Engine_ENGINE_ORACLE:     "NUMBER(10) GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY",
	}[p.engine]
	name := p.table("parts")
	out := []string{fmt.Sprintf("CREATE TABLE %s (id %s, code %s NOT NULL, name %s, qty %s DEFAULT 7 NOT NULL, big %s, made %s, note %s)",
		name, identity, p.typed("varchar"), p.typed("varchar"), p.typed("int"), p.typed("bigint"), p.typed("date"), p.typed("varchar"))}
	if on := p.db.DataDialect().IdentityInsert; on != nil {
		out = append(out, on(name, true))
	}
	for i := range 9 {
		out = append(out, fmt.Sprintf("INSERT INTO %s (id, code, name, qty, big, made, note) VALUES (%d, %s, %s, %d, 1234567890123456%d, %s, NULL)",
			name, i+1, p.literal("varchar", fmt.Sprintf("00%d", i+1)), p.literal("varchar", fmt.Sprintf("part %d", i+1)), i*10, i+1, p.literal("date", "2026-01-31")))
	}
	if on := p.db.DataDialect().IdentityInsert; on != nil {
		out = append(out, on(name, false))
	}
	return out
}

// TestEdited brings back a file that was edited as its table changed. Lines 2 to 10 of the sheet are parts 1 to 9.
func TestEdited(t *testing.T) {
	t.Parallel()
	for _, on := range servers {
		t.Run(on.name, func(t *testing.T) {
			if !on.set() {
				t.Skipf("%s is not set", on.env)
			}
			t.Parallel()
			turn(t, on)
			p := on.place(t, "e_"+on.name)
			p.run(t, p.parts()...)
			book := exported(t, p, datacompare.EditExport{Table: p.fold("parts")})
			book.set("C2", "renamed")               // part 1
			book.set("B3", "2")                     // part 2, whose code Excel made a number
			book.set("E3", "12345678901234500")     // and whose number it cut
			book.set("F3", "2026-01-31 00:00:00")   // and whose date is entered again
			book.set("D4", "=99")                   // part 3
			book.set("D5", "44")                    // part 4, which the database changes as well
			book.set("C6", "mine")                  // part 5, whose quantity the database changes
			book.drop(7)                            // part 6
			book.drop(8)                            // part 7, which the database changes
			book.set("A9", "88")                    // part 8, whose key changes
			book.set("D10", "#REF!")                // part 9
			book.add(11, "", "'0011", "new")        // a new one, without a key
			book.add(12, "50", "", "with a key")    // one without a code
			book.add(13, "51", "'0051", "", "", "") // one with a key
			set := func(what string, id int) string {
				return fmt.Sprintf("UPDATE %s SET %s WHERE id = %d", p.table("parts"), what, id)
			}
			p.run(t, set("qty = 1000", 4), set("qty = 1001", 5), set("note = "+p.literal("varchar", "kept"), 7))

			target := datacompare.Side{DB: p.db, Schema: p.schema}
			side := book.save(t)
			spec := datacompare.Spec{Source: "edited", Target: p.fold("parts")}
			r := compareSides(t, side, target, spec)
			n := func(name string) string { return p.fold(name) }
			withKey := "not 12 " + n("code") + ": the cell is empty, and the column takes no NULL"
			more := []string{}
			if !on.oracle() {
				withKey = fmt.Sprintf(`insert 50 %s="" %s="with a key" %s=default %s=NULL %s=NULL %s=NULL`, n("code"), n("name"), n("qty"), n("big"), n("made"), n("note"))
			}
			sameLines(t, says(r.Tables[0]), append(more,
				`update 1 `+n("name")+`="renamed"`,
				`update 3 `+n("qty")+`="99"`,
				"not 5 "+n("qty")+": the database changed it after the export, from 30 to 1000",
				`update 5 `+n("name")+`="mine"`,
				"delete 6",
				"not 0 "+n("id")+": it was deleted in the file, and the database changed its "+n("note")+" after the export",
				"not 9: its key was 8 when it was exported. Change a key in the table itself, or delete the row and add a new one",
				"not 10 "+n("qty")+": the cell holds Excel's error #REF!",
				withKey,
				fmt.Sprintf(`insert 51 %s="0051" %s=NULL %s=default %s=NULL %s=NULL %s=NULL`, n("code"), n("name"), n("qty"), n("big"), n("made"), n("note")),
				fmt.Sprintf(`insert 89 %s="0011" %s="new" %s=default %s=NULL %s=NULL %s=NULL`, n("code"), n("name"), n("qty"), n("big"), n("made"), n("note")),
			))
			edits := r.Tables[0].Edits
			if by := fmt.Sprint(edits.ByExcel); by != "[0 1 0 0 1 0 0]" {
				t.Errorf("changed by Excel: %s", by)
			}
			if edits.Conflicts != 2 || edits.Elsewhere != 1 || edits.Formulas != 1 || edits.Numbered != 1 || edits.From != "89" {
				t.Errorf("counted %+v", edits)
			}
			if why := r.Tables[0].NoSync(); why != "" {
				t.Fatal(why)
			}
			if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
				t.Fatal(err)
			}
			row := func(id int) (all string) {
				// A writer reads what was just changed on every engine.
				w, err := p.db.DataWriter(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer w.Rollback()
				st := engine.DataStatement{SQL: fmt.Sprintf("SELECT code, name, qty, big, note FROM %s WHERE id = %d", p.table("parts"), id)}
				if err := w.ReadData(t.Context(), st, make([]engine.DataColumn, 5), func(row [][]byte) error {
					all += string(bytes.Join(row, []byte("|")))
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return all
			}
			for id, want := range map[int]string{
				1: "001|renamed|0|12345678901234561|", 2: "002|part 2|10|12345678901234562|", 3: "003|part 3|99|12345678901234563|",
				4: "004|part 4|1000|12345678901234564|", 5: "005|mine|1001|12345678901234565|", 6: "", 7: "007|part 7|60|12345678901234567|kept",
				8: "008|part 8|70|12345678901234568|", 9: "009|part 9|80|12345678901234569|", 51: "0051||7||", 88: "", 89: "0011|new|7||",
			} {
				if got := row(id); got != want {
					t.Errorf("part %d is %q, want %q", id, got, want)
				}
			}

			// The same file again writes nothing twice.
			again := compareSides(t, side, target, spec).Tables[0]
			sameLines(t, says(again), slices.DeleteFunc([]string{
				"not 5 " + n("qty") + ": the database changed it after the export, from 30 to 1000",
				"not 0 " + n("id") + ": it was deleted in the file, and the database changed its " + n("note") + " after the export",
				"not 9: its key was 8 when it was exported. Change a key in the table itself, or delete the row and add a new one",
				"not 10 " + n("qty") + ": the cell holds Excel's error #REF!",
				"not 11: the table was given a row of the same values after the export, 89, so this one may be there already: enter a key to add it all the same",
				map[bool]string{true: withKey}[on.oracle()],
			}, func(s string) bool { return s == "" }))

			// The file's values are written over the database's where that is asked for.
			spec.Overwrite = true
			over := compareSides(t, side, target, spec).Tables[0]
			for _, want := range []string{`update 4 ` + n("qty") + `="44"`, "delete 7"} {
				if !slices.Contains(says(over), want) {
					t.Errorf("no %s in %q", want, says(over))
				}
			}
		})
	}
}

// TestEditedOddly brings back files in which more than cells was changed. Lines 2 to 10 of the sheet are parts 1 to 9,
// H the column that numbers them.
func TestEditedOddly(t *testing.T) {
	t.Parallel()
	const record = "xl/worksheets/sheet2.xml"
	book := "xl/workbook.xml"
	hide := func(w *workbook, line int) {
		w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], `<row r="`+strconv.Itoa(line)+`"`, `<row r="`+strconv.Itoa(line)+`" hidden="1"`, 1)
	}
	unmark := func(w *workbook) {
		w.parts[editedSheet] = regexp.MustCompile(`<c r="H\d+".*?</c>`).ReplaceAllString(w.parts[editedSheet], "")
	}
	for name, test := range map[string]struct {
		what datacompare.EditExport
		spec datacompare.Spec
		// later is run on the database once the file is made.
		later string
		edit  func(w *workbook)
		want  []string
		// noSync is why nothing can be written, and unrecorded that the file is compared as any other.
		noSync     string
		unrecorded bool
		check      func(t *testing.T, r *datacompare.TableResult)
	}{
		"some of the rows": {
			what: datacompare.EditExport{Where: "qty < 30", Filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: new("name"), Contains: new("part")}.Build()}},
			edit: func(w *workbook) { w.drop(2); w.set("C3", "x"); w.add(9, "9", "'009", "another") },
			want: []string{"delete 1", `update 2 name="x"`, "not 9 id: the table has a row of this key that was not exported, so it may be another row: give the new one a key of its own"},
			check: func(t *testing.T, r *datacompare.TableResult) {
				if !r.Table.Exported.Part || r.Edits.Beyond != 5 {
					t.Errorf("part of the table: %v, %d rows beyond it", r.Table.Exported.Part, r.Edits.Beyond)
				}
			},
		},
		"rows sorted by the name": {
			edit: func(w *workbook) {
				for a, b := 2, 10; a < b; a, b = a+1, b-1 {
					first, second := fmt.Sprintf(`<c r="[A-H]%d"`, a), fmt.Sprintf(`<c r="[A-H]%d"`, b)
					sheet := w.parts[editedSheet]
					rows := map[int]string{}
					for _, line := range []int{a, b} {
						rows[line] = regexp.MustCompile(`(?s)<row r="` + strconv.Itoa(line) + `">.*?</row>`).FindString(sheet)
					}
					turned := func(row string, from string, to int) string {
						row = regexp.MustCompile(from).ReplaceAllStringFunc(row, func(c string) string { return c[:7] + strconv.Itoa(to) + `"` })
						return regexp.MustCompile(`<row r="\d+"`).ReplaceAllString(row, `<row r="`+strconv.Itoa(to)+`"`)
					}
					sheet = strings.Replace(sheet, rows[a], "FIRST", 1)
					sheet = strings.Replace(sheet, rows[b], turned(rows[a], first, b), 1)
					w.parts[editedSheet] = strings.Replace(sheet, "FIRST", turned(rows[b], second, a), 1)
				}
			},
		},
		"a column taken out and one renamed": {
			edit: func(w *workbook) {
				w.parts[editedSheet] = strings.Replace(regexp.MustCompile(`<c r="D\d+".*?</c>`).ReplaceAllString(w.parts[editedSheet], ""), ">name<", ">title<", 1)
				w.set("C2", "x")
				w.set("G2", "a note")
			},
			want: []string{`update 1 note="a note"`},
		},
		"a column renamed and paired": {
			spec: datacompare.Spec{Columns: []datacompare.ColumnPair{{Source: "title", Target: "name"}}},
			edit: func(w *workbook) {
				w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], ">name<", ">title<", 1)
				w.set("C2", "x")
			},
			want: []string{`update 1 name="x"`},
		},
		"a copied row": {
			edit: func(w *workbook) { w.add(11, "", "'001", "part 1", "0", "'12345678901234561", "", "", "1") },
			want: []string{`insert 10 code="001" name="part 1" qty="0" big="12345678901234561" made=NULL note=NULL`},
		},
		"a copied row that keeps its key": {
			edit: func(w *workbook) { w.add(11, "1", "'001", "other", "0", "", "", "", "1"); w.set("C3", "x") },
			want: []string{"repeats 1", `update 2 name="x"`},
		},
		"a key that takes another's place": {
			edit: func(w *workbook) { w.set("A3", "1") },
			want: []string{"repeats 1"},
		},
		"keys sorted without the rest of their rows": {
			edit: func(w *workbook) {
				for line := 2; line <= 10; line++ {
					w.set("A"+strconv.Itoa(line), strconv.Itoa(11-line))
				}
				w.set("C4", "x")
			},
			want: func() (out []string) {
				for line := 2; line <= 10; line++ {
					if line != 6 {
						out = append(out, fmt.Sprintf("not %d: its key was %d when it was exported, and is another row's now: keys may have been sorted or moved without the rest of their rows", line, line-1))
					}
				}
				return out
			}(),
		},
		"a key taken out, and those below moved up": {
			edit: func(w *workbook) {
				for line := 7; line <= 9; line++ {
					w.set("A"+strconv.Itoa(line), strconv.Itoa(line))
				}
				w.set("A10", "")
			},
			want: []string{
				"not 10: its key is empty: it was 9",
				"not 7: its key was 6 when it was exported, and is another row's now: keys may have been sorted or moved without the rest of their rows",
				"not 8: its key was 7 when it was exported, and is another row's now: keys may have been sorted or moved without the rest of their rows",
				"not 9: its key was 8 when it was exported, and is another row's now: keys may have been sorted or moved without the rest of their rows",
			},
		},
		"rows sorted without the hidden column": {
			edit: func(w *workbook) {
				for line := 2; line <= 10; line++ {
					w.set("H"+strconv.Itoa(line), strconv.Itoa(11-line))
				}
				w.set("C2", "x")
			},
			want: []string{`update 1 name="x"`},
		},
		"a row whose cells are emptied": {
			edit: func(w *workbook) {
				for _, c := range "ABCDEFG" {
					w.set(string(c)+"4", "")
				}
				w.set("A5", "")
			},
			want: []string{
				"not 4: every cell of it is empty: delete the row in Excel if it is to be deleted",
				"not 5: its key is empty: it was 4",
			},
		},
		"a sheet that no longer numbers its rows": {
			edit: func(w *workbook) { unmark(w); w.set("C2", "x"); w.drop(3); w.add(11, "20", "'020", "new", "1") },
			want: []string{`insert 20 code="020" name="new" qty="1" big=NULL made=NULL note=NULL`, `update 1 name="x"`, "delete 2"},
		},
		"a sheet that no longer numbers its rows, and lost a key": {
			edit:   func(w *workbook) { unmark(w); w.set("A2", "") },
			want:   []string{"not 2: it has no key, and the sheet no longer numbers its rows, so it may be new or any that was exported", "delete 1"},
			noSync: "a row of the file has no key the table could hold, so a sync could delete the row it means",
		},
		"rows hidden by a filter": {
			edit: func(w *workbook) { hide(w, 2); hide(w, 3); w.set("C2", "x") },
			want: []string{`update 1 name="x"`},
			check: func(t *testing.T, r *datacompare.TableResult) {
				if r.Edits.Hidden != 1 {
					t.Errorf("%d hidden rows", r.Edits.Hidden)
				}
			},
		},
		"merged cells": {
			edit: func(w *workbook) {
				w.set("C3", "")
				w.parts[editedSheet] = strings.Replace(w.parts[editedSheet], "</sheetData>", `</sheetData><mergeCells count="1"><mergeCell ref="C2:C3"/></mergeCells>`, 1)
			},
			want: []string{"not 3 name: the cell is merged with others, which leaves it no value of its own: unmerge it"},
		},
		"a row deleted in the database": {
			later: "DELETE FROM parts WHERE id IN (1, 2, 3)",
			edit:  func(w *workbook) { w.set("C2", "x"); w.drop(3) },
			want:  []string{"not 2 name: the database no longer has this row: it was deleted after the export"},
		},
		"an edit the database has made as well": {
			later: "UPDATE parts SET name = 'x', qty = 5 WHERE id = 1",
			edit:  func(w *workbook) { w.set("C2", "x") },
		},
		"a second sheet": {
			edit: func(w *workbook) {
				w.parts["xl/worksheets/sheet3.xml"] = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>id</t></is></c></row><row r="2"><c r="A2"><v>1</v></c></row></sheetData></worksheet>`
				w.parts[book] = strings.Replace(w.parts[book], "<sheets>", `<sheets><sheet name="mine" sheetId="9" r:id="rId9"/>`, 1)
				w.parts["xl/_rels/workbook.xml.rels"] = strings.Replace(w.parts["xl/_rels/workbook.xml.rels"], "</Relationships>", `<Relationship Id="rId9" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet3.xml"/></Relationships>`, 1)
				w.set("C2", "x")
			},
			spec: datacompare.Spec{Source: "edited_parts"},
			want: []string{`update 1 name="x"`},
		},
		"a record that was changed": {
			edit: func(w *workbook) {
				w.parts[record] = strings.Replace(w.parts[record], "tpart 1", "tpart X", 1)
				w.set("C2", "x")
			},
			unrecorded: true,
			want:       []string{`update 1 name="x"`},
		},
		"no record": {
			edit: func(w *workbook) {
				w.parts[book] = regexp.MustCompile(`<sheet name="dbselect_export"[^>]*>`).ReplaceAllString(w.parts[book], "")
				w.set("B2", "1")                    // 001, whose zeros Excel dropped
				w.set("E2", "12345678901234500")    // cut to 15 digits
				w.set("E3", "99945678901234500")    // another, cut
				w.set("C4", "x")                    // edited
				w.drop(5)                           // a row less
				w.add(11, "20", "'020", "new", "1") // a row more
				w.add(12, "21", "'021", "new", "1", "99945678901234500")
			},
			unrecorded: true,
			want: []string{
				`update 3 name="x"`, "delete 4", `insert 20 code="020" name="new" qty="1" big=NULL made=NULL note=NULL`,
				"not 3 big: Excel keeps 15 digits of a number, so its last ones may be lost: format the cell as text and enter it again",
				"not 12 big: Excel keeps 15 digits of a number, so its last ones may be lost: format the cell as text and enter it again",
			},
			check: func(t *testing.T, r *datacompare.TableResult) {
				if by := fmt.Sprint(r.Edits.ByExcel); r.Table.Exported != nil || by != "[0 1 0 0 1 0 0]" {
					t.Errorf("changed by Excel: %s", by)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			on := servers[slices.IndexFunc(servers, func(s server) bool { return s.name == "sqlite" })]
			p := on.place(t, "odd")
			p.run(t, p.parts()...)
			test.what.Table = "parts"
			w := exported(t, p, test.what)
			test.edit(w)
			if test.later != "" {
				p.run(t, test.later)
			}
			if test.spec.Target = "parts"; test.spec.Source == "" {
				test.spec.Source = "edited"
			}
			r := compareSides(t, w.save(t), datacompare.Side{DB: p.db, Schema: p.schema}, test.spec).Tables[0]
			if r.Err != nil || r.Table.Why != "" {
				t.Fatal(r.Err, r.Table.Why)
			}
			if test.unrecorded != (r.Table.Unrecorded != "") {
				t.Errorf("not compared by its record: %q", r.Table.Unrecorded)
			}
			sameLines(t, says(r), test.want)
			if why := r.NoSync(); why != test.noSync {
				t.Errorf("no sync, since %q", why)
			}
			if test.check != nil {
				test.check(t, r)
			}
		})
	}
}

// TestEditedInCalc has LibreOffice Calc open an export, edit it, and save it (dev/calc/edited.sh).
func TestEditedInCalc(t *testing.T) {
	script := os.Getenv("DBSELECT_CALC_EDIT")
	if script == "" {
		t.Skip("DBSELECT_CALC_EDIT is not set")
	}
	on := servers[slices.IndexFunc(servers, func(s server) bool { return s.name == "sqlite" })]
	calc := func(t *testing.T, p place, table string, steps map[string][][]any) func(t *testing.T, name string) *datacompare.TableResult {
		t.Helper()
		work := t.TempDir()
		book, err := os.ReadFile(exported(t, p, datacompare.EditExport{Table: table}).path)
		if err != nil {
			t.Fatal(err)
		}
		text, err := json.Marshal(steps)
		if err != nil {
			t.Fatal(err)
		}
		edit, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		for name, content := range map[string][]byte{"exported.xlsx": book, "steps.json": text, "edit.py": edit} {
			if err := os.WriteFile(filepath.Join(work, name), content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		out, err := exec.CommandContext(t.Context(), "docker", "run", "--rm", "--network", "none", "--memory", "2g", "--cpu-shares", "2",
			"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "-e", "HOME=/tmp", "-v", work+":/work", "dbselect-calc", "python3", "-u", "/work/edit.py", "/work").CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return func(t *testing.T, name string) *datacompare.TableResult {
			t.Helper()
			password, ext := "", "xlsx"
			for _, step := range steps[name] {
				switch step[0] {
				case "password":
					password = step[1].(string)
				case "as":
					ext = step[1].(string)
				}
			}
			path := filepath.Join(work, name+"."+ext)
			if password != "" {
				if _, err := (files.Driver{}).Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}}); err == nil {
					t.Error("it opens without its password")
				}
			}
			r := compareSides(t, openedWith(t, path, password), datacompare.Side{DB: p.db, Schema: p.schema}, datacompare.Spec{Source: sourceIn(name, steps[name], table), Target: table}).Tables[0]
			if r.Err != nil || r.Table.Why != "" || r.Table.Exported == nil {
				t.Fatalf("%v %q, its record %q", r.Err, r.Table.Why, r.Table.Unrecorded)
			}
			return r
		}
	}

	t.Run("every type, saved as it is", func(t *testing.T) {
		p := on.place(t, "calc")
		statements := []string{p.create("every", fields)}
		for id := range 20 {
			row := record{}
			for _, f := range fields {
				if row[f.name] = null; id < len(f.values) {
					row[f.name] = f.values[id]
				}
			}
			statements = append(statements, p.insert("every", fields, id, row))
		}
		p.run(t, statements...)
		r := calc(t, p, "every", map[string][][]any{"saved": {}, "sorted": {{"sort", "txt_", false}}, "open": {{"as", "ods"}}, "old": {{"as", "xls"}}})
		for _, name := range []string{"saved", "sorted", "open", "old"} {
			found := r(t, name)
			sameLines(t, says(found), nil)
			t.Logf("%s: %d rows the same, changed by Calc %v", name, found.Same, found.Edits.ByExcel)
		}
	})

	t.Run("saved with a password", func(t *testing.T) {
		p := on.place(t, "calc")
		p.run(t, p.parts()...)
		found := calc(t, p, "parts", map[string][][]any{"locked": {{"type", "C2", "x"}, {"password", lockedBy}}})(t, "locked")
		sameLines(t, says(found), []string{`update 1 name="x"`})
		if found.Unproven() {
			t.Error("unproven")
		}
	})

	t.Run("long texts, saved as they are", func(t *testing.T) {
		p := on.place(t, "calc")
		p.run(t, "CREATE TABLE mail (id integer PRIMARY KEY, body text)")
		id := 0
		for _, line := range []string{"line %d of the letter\n", "строка %d письма\r\n", "%d <&> \"\n", "%d\n"} {
			var b strings.Builder
			for n := range 20_000 {
				fmt.Fprintf(&b, line, n)
			}
			for _, size := range []int{7_000, 14_000, 14_900, 15_100, 16_400, 20_000, 32_000} {
				id++
				p.run(t, fmt.Sprintf("INSERT INTO mail VALUES (%d, '%s')", id, strings.ToValidUTF8(b.String()[:size], "")))
			}
		}
		p.run(t, fmt.Sprintf("INSERT INTO mail VALUES (%d, '%s')", id+1, strings.Repeat("no break ", 3_600)))
		r := calc(t, p, "mail", map[string][][]any{"first": {}, "second": {{"sort", "id", false}}, "third": {}, "open": {{"as", "ods"}}, "old": {{"as", "xls"}}})
		for _, name := range []string{"first", "second", "third", "open", "old"} {
			if found := r(t, name); found.Unproven() {
				t.Error("unproven")
			} else {
				sameLines(t, says(found), nil)
			}
		}
	})

	var apart []string
	for line := 2; line <= 10; line++ {
		if line != 6 {
			apart = append(apart, fmt.Sprintf("not %d: its key was %d when it was exported, and is another row's now: keys may have been sorted or moved without the rest of their rows", line, line-1))
		}
	}
	p := on.place(t, "calc")
	p.run(t, p.parts()...)
	tests := map[string]struct {
		steps [][]any
		want  []string
	}{
		"cells": {
			steps: [][]any{{"type", "C2", "renamed"}, {"type", "D3", "=5*5"}, {"type", "F4", "2026-02-28"}, {"clear", "C5"}, {"type", "B6", "0055"}, {"type", "E7", "99945678901234567"}},
			want:  []string{`update 1 name="renamed"`, `update 2 qty="25"`, `update 3 made="2026-02-28"`, "update 4 name=NULL", `update 5 code="0055"`, `update 6 big="99945678901234567"`},
		},
		"entered again": {
			steps: [][]any{{"general", "B2:B10"}, {"general", "E2:E10"}, {"type", "C2", "x"}},
			want:  []string{`update 1 name="x"`},
		},
		"rows": {
			steps: [][]any{{"delete-row", 3}, {"insert-row", 3}, {"type", "B3", "0100"}, {"type", "C3", "between"}, {"copy-row", 2, 12}, {"clear", "A12"}, {"type", "C12", "a copy"}},
			want: []string{
				"delete 2", `insert 10 code="0100" name="between" qty=default big=NULL made=NULL note=NULL`,
				`insert 11 code="001" name="a copy" qty="0" big="12345678901234561" made="2026-01-31" note=NULL`,
			},
		},
		"columns": {
			steps: [][]any{{"move-column", "name"}, {"delete-column", "qty"}, {"type", "A2", "x"}, {"sheet", "mine", 0}},
			want:  []string{`update 1 name="x"`},
		},
		"sorted and filtered": {
			steps: [][]any{{"sort", "id", false}, {"type", "C2", "the last"}, {"filter", "name", "part 1"}},
			want:  []string{`update 9 name="the last"`},
		},
		"keys sorted alone": {
			steps: [][]any{{"sort", "id", false, "A1:A10"}},
			want:  apart,
		},
	}
	steps := map[string][][]any{}
	for name, test := range tests {
		steps[name] = test.steps
	}
	r := calc(t, p, "parts", steps)
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			found := r(t, name)
			sameLines(t, says(found), test.want)
			t.Logf("%d the same, %+v", found.Same, found.Edits)
		})
	}
}

// sourceIn is the table of an exported sheet: a workbook with another sheet names it by both.
func sourceIn(file string, steps [][]any, sheet string) string {
	if slices.ContainsFunc(steps, func(step []any) bool { return step[0] == "sheet" }) {
		return file + "_" + sheet
	}
	return file
}
