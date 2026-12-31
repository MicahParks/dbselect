package files

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// table is a table's columns and its rows, each value as shown gives it, with the row's number.
func table(t *testing.T, db *DB, name string) (columns, rows []string, count *dbselectv1.RowCount) {
	t.Helper()
	h, release := db.hold()
	defer release()
	f, err := h.file(name)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Ready(t.Context())
	result, count, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: name, Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range result.GetColumns() {
		columns = append(columns, c.GetName()+" "+c.GetDataType())
	}
	for _, r := range result.GetRows() {
		text := shown(r)
		for _, c := range r.GetCells() {
			if c.GetNote() != "" {
				text += " <" + c.GetNote() + ">"
			}
		}
		rows = append(rows, fmt.Sprintf("%d: %s", r.GetNumber(), text))
	}
	return columns, rows, count
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n%s\nwant:\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func jsonAs(f *dbselectv1.DataFile, rows dbselectv1.JsonRows, path string, levels uint32) *dbselectv1.DataFile {
	f.SetJson(dbselectv1.JsonLayout_builder{Rows: &rows, Path: &path, Levels: &levels}.Build())
	return f
}

func TestJSON(t *testing.T) {
	const (
		lines  = dbselectv1.JsonRows_JSON_ROWS_LINES
		array  = dbselectv1.JsonRows_JSON_ROWS_ARRAY
		values = dbselectv1.JsonRows_JSON_ROWS_VALUES
		inside = dbselectv1.JsonRows_JSON_ROWS_INSIDE
		object = dbselectv1.JsonRows_JSON_ROWS_OBJECT
	)
	for name, c := range map[string]struct {
		text    string
		as      dbselectv1.JsonRows
		path    string
		levels  uint32
		found   dbselectv1.JsonRows
		columns []string
		rows    []string
		issues  []string
		err     string
	}{
		"lines": {
			text:    "{\"id\":1,\"price\":1.50,\"ok\":true}\r\n\n{\"id\":2,\"tag\":null,\"price\":12345678901234567890123}\n{\"id\":3,\"ok\":false}",
			found:   lines,
			columns: []string{"id integer", "price text", "ok boolean", "tag text"},
			rows:    []string{"1: '1' '1.50' 'true' none", "2: '2' '12345678901234567890123' none NULL", "3: '3' none 'false' none"},
		},
		"a line that is not JSON": {
			text: "{\"a\":1}\n{\"a\":2\n{\"a\":3} x\n{\"a\":4}\n", found: lines, columns: []string{"a integer"},
			rows:   []string{"1: '1'", "2: none <not JSON>", "3: none <not JSON>", "4: '4'"},
			issues: []string{"not-json 2: 2, 3"},
		},
		"an array": {
			text:  "\ufeff[\n {\"code\":\"007\",\"day\":\"2026-01-31\",\"at\":{\"city\" : \"Rome\", \"zip\":[1, 2]}},\n {\"day\":\"2026-02-01\",\"code\":\"8\",\"code\":\"9\"}\n]\n",
			found: array, columns: []string{"code text", "day date", "at json"},
			rows:   []string{`1: '007' '2026-01-31' '{"city":"Rome","zip":[1,2]}'`, "2: '9' '2026-02-01' none"},
			issues: []string{"twice 1: 2"},
		},
		"nested objects as columns": {
			text: `[{"at":{"city":"Rome","geo":{"lat":1.5}},"none":{}},{"at":7}]`, as: array, levels: 1, found: array,
			columns: []string{"at.city text", "at.geo json", "none json", "at integer"},
			rows:    []string{`1: 'Rome' '{"lat":1.5}' '{}' none`, "2: none none none '7'"},
		},
		"every level": {
			text: `[{"at":{"city":"Rome","geo":{"lat":1.5}}}]`, as: array, levels: 100, found: array,
			columns: []string{"at.city text", "at.geo.lat real"}, rows: []string{`1: 'Rome' '1.5'`},
		},
		"a number among objects": {
			text: `[{"a":1},2,[3]]`, found: array, columns: []string{"a integer", "value text"},
			rows: []string{"1: '1' none", "2: none '2'", "3: none '[3]'"}, issues: []string{"not-object 2: 2, 3"},
		},
		"numbers alone": {text: "1\n2.5\n", found: lines, columns: []string{"value real"}, rows: []string{"1: '1'", "2: '2.5'"}},
		"values over lines": {
			text: "{\n \"a\": 1\n}\n{\n \"a\": 2\n}\n", found: values, columns: []string{"a integer"}, rows: []string{"1: '1'", "2: '2'"},
		},
		"an array inside": {
			text:  `{"meta":{"tags":["x"]},"data":{"items":[{"id":1},{"id":2}]},"next":null}`,
			found: inside, columns: []string{"id integer"}, rows: []string{"1: '1'", "2: '2'"},
		},
		"another array inside": {
			text: `{"meta":{"tags":["x"]},"data":{"items":[{"id":1},{"id":2}]}}`, as: inside, path: "meta.tags",
			found: inside, columns: []string{"value text"}, rows: []string{"1: 'x'"},
		},
		"one object": {
			text: `{"name":"a","n":[1]}`, found: object, columns: []string{"name text", "n json"}, rows: []string{"1: 'a' '[1]'"},
		},
		"an object with an array, as one row": {
			text: `{"items":[{"id":1}],"n":2}`, as: object, found: inside, columns: []string{"items json", "n integer"}, rows: []string{`1: '[{"id":1}]' '2'`},
		},
		"an empty array": {text: "[]", found: array},
		"cut short": {
			text: `[{"a":1},{"a":2},{"a":`, found: array, columns: []string{"a integer"}, rows: []string{"1: '1'", "2: '2'"},
			err: "It ends inside row 3. The 2 rows before it are shown.",
		},
		"cut short between rows": {
			text: `[{"a":1},{"a":2}`, found: array, columns: []string{"a integer"}, rows: []string{"1: '1'", "2: '2'"},
			err: "It ends before its array does. The 2 rows before it are shown.",
		},
		"broken": {
			text: "[{\"a\":1},\n{\"a\" 2}]", found: array, columns: []string{"a integer"}, rows: []string{"1: '1'"},
			err: "It can't be read past line 2, column 6: '2' where a colon belongs. The row before it is shown.",
		},
		"more after the array": {
			text: `[{"a":1}] [2]`, found: array, columns: []string{"a integer"}, rows: []string{"1: '1'"},
			err: "It can't be read past line 1, column 11: there is more after the array's end. The row before it is shown.",
		},
		"characters": {
			text: `[{"a":"\u00e9\ud83d\ude00\n\/","\u0062":"\ud800"}]`, found: array, columns: []string{"a text", "b text"},
			rows: []string{"1: 'é😀\n/' '\uFFFD'"}, issues: []string{"unreadable 1: 1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := file(t, t.TempDir(), "a.json", c.text)
			if c.as != 0 {
				f = jsonAs(f, c.as, c.path, c.levels)
			}
			db := open(t, f)
			columns, rows, count := table(t, db, "a")
			equal(t, "the columns", columns, c.columns)
			equal(t, "the rows", rows, c.rows)
			if !count.GetExact() || int(count.GetValue()) != len(rows) {
				t.Errorf("the count is %v", count)
			}
			status, err := db.OpenFile("a")
			if err != nil || status.GetError() != c.err || status.GetDetectedJson().GetRows() != c.found {
				t.Errorf("%v: %q, found %v", err, status.GetError(), status.GetDetectedJson())
			}
			problems, err := db.FileProblems(t.Context(), "a")
			if err != nil {
				t.Fatal(err)
			}
			var issues []string
			for _, i := range status.GetIssues() {
				var at []string
				for _, p := range problems {
					if p.GetIssue() == i.GetId() {
						at = append(at, fmt.Sprint(p.GetRow()))
					}
				}
				issues = append(issues, fmt.Sprintf("%s %d: %s", i.GetId(), i.GetCount(), strings.Join(at, ", ")))
			}
			equal(t, "the issues", issues, c.issues)
			if c.err != "" {
				if _, err := db.Count(t.Context(), "main", "a", nil, "1 = 1"); err == nil {
					t.Error("a file that can't be read to its end was counted under a condition")
				}
			}
		})
	}
}

func TestJSONRefused(t *testing.T) {
	folder := t.TempDir()
	keys := make([]string, 2100)
	for i := range keys {
		keys[i] = fmt.Sprintf(`{"k%d":1}`, i)
	}
	for name, c := range map[string]struct {
		file *dbselectv1.DataFile
		want string
	}{
		"UTF-16":       {file(t, folder, "wide.json", "\xFF\xFE[\x00]\x00"), "it is JSON in UTF-16. Save it as UTF-8, and open that"},
		"text":         {file(t, folder, "text.json", "hello"), "it does not read as JSON: line 1 has 'h' where a value belongs"},
		"empty":        {file(t, folder, "empty.json", ""), "it is empty"},
		"blank":        {file(t, folder, "blank.json", " \n "), "it is empty"},
		"not an array": {jsonAs(file(t, folder, "o.json", `{"a":1}`), dbselectv1.JsonRows_JSON_ROWS_ARRAY, "", 0), "it is not an array"},
		"no such path": {jsonAs(file(t, folder, "p.json", `{"a":[{"b":1}]}`), dbselectv1.JsonRows_JSON_ROWS_INSIDE, "c", 0), "it holds no array at c"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{c.file}})
			if err == nil || !strings.HasSuffix(err.Error(), "was not opened: "+c.want) {
				t.Errorf("%v, want %s", err, c.want)
			}
		})
	}
	db := open(t, file(t, folder, "keys.jsonl", strings.Join(keys, "\n")))
	if _, err := db.Count(t.Context(), "main", "keys", nil, ""); err == nil || !strings.Contains(err.Error(), "more than the 2000 columns") {
		t.Errorf("2,100 columns: %v", err)
	}
}

// TestJSONParallel holds that a file read on every core, from guessed beginnings, is the file read by one.
func TestJSONParallel(t *testing.T) {
	folder := t.TempDir()
	rng := rand.New(rand.NewPCG(1, 2))
	var rows []map[string]any
	for i := range 40_000 {
		row := map[string]any{"id": i, "name": strings.Repeat("x", rng.IntN(60)) + "},\n {\"id\":1"}
		if i%3 == 0 {
			row["nested"] = []map[string]any{{"id": 1}, {"id": 2}}
		}
		if i > 30_000 {
			row[fmt.Sprintf("late_%d", i%5)] = i
		}
		rows = append(rows, row)
	}
	for name, write := range map[string]func() []byte{
		"compact.json":  func() []byte { b, _ := json.Marshal(rows); return b },
		"indented.json": func() []byte { b, _ := json.MarshalIndent(rows, "", "  "); return b },
		"lines.jsonl": func() []byte {
			var out []byte
			for _, r := range rows {
				b, _ := json.Marshal(r)
				out = append(append(out, b...), '\n')
			}
			return out
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(folder, name)
			if err := os.WriteFile(path, write(), 0o600); err != nil {
				t.Fatal(err)
			}
			db := open(t, dbselectv1.DataFile_builder{Path: &path}.Build())
			table := strings.TrimSuffix(name, filepath.Ext(name))
			n := 0
			var columns []string
			err := db.ExportRows(t.Context(), "q", engine.RowsParams{Schema: "main", Name: table}, func(c []*dbselectv1.ResultColumn, got []*dbselectv1.Row) error {
				if columns == nil {
					for _, column := range c {
						columns = append(columns, column.GetName())
					}
				}
				for _, r := range got {
					want := rows[n]
					n++
					if r.GetNumber() != uint64(n) {
						return fmt.Errorf("row %d has the number %d", n, r.GetNumber())
					}
					for i, cell := range r.GetCells() {
						v, has := want[columns[i]]
						text := fmt.Sprint(v)
						if columns[i] == "nested" {
							b, _ := json.Marshal(v)
							text = string(b)
						}
						if cell.GetAbsent() == has || has && cell.GetText() != text {
							return fmt.Errorf("row %d has %s %v, want %v", n, columns[i], cell, v)
						}
					}
				}
				return nil
			})
			if err != nil || n != len(rows) {
				t.Fatalf("%d rows, %v", n, err)
			}
			slices.Sort(columns)
			equal(t, "the columns", columns, []string{"id", "late_0", "late_1", "late_2", "late_3", "late_4", "name", "nested"})
			place, found, err := db.FindRow(t.Context(), table, 30_001)
			if err != nil || !found || place != 30_000 {
				t.Errorf("row 30,001 is at %d, %v, %v", place, found, err)
			}
			result, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: table, Limit: 2, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("late_2"), Descending: new(true)}.Build()}})
			if err != nil || result.GetRows()[0].GetNumber() != 39_998 {
				t.Errorf("sorted, the first row is %v, %v", result.GetRows(), err)
			}
			n = 0
			err = db.ExportRows(t.Context(), "q", engine.RowsParams{Schema: "main", Name: table, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("id"), Descending: new(true)}.Build()}}, func(_ []*dbselectv1.ResultColumn, got []*dbselectv1.Row) error {
				for _, r := range got {
					if want := uint64(len(rows) - n); r.GetNumber() != want {
						return fmt.Errorf("sorted, row %d is %d", n, r.GetNumber())
					}
					n++
				}
				return nil
			})
			if err != nil || n != len(rows) {
				t.Errorf("sorted, %d rows, %v", n, err)
			}
		})
	}
}

func TestJSONInSQL(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "people.json", `[{"id":1,"ok":true,"address":{"city":"Rome"}},{"id":2,"ok":false},{"id":3,"address":{"city":"Oslo"}}]`))
	for name, c := range map[string]struct {
		where string
		want  uint64
	}{
		"a value inside an object": {`address ->> '$.city' = 'Rome'`, 1},
		"true":                     {`ok`, 1},
		"false":                    {`NOT ok`, 1},
		"a key left out":           {`address IS NULL`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			if n, err := db.Count(t.Context(), "main", "people", nil, c.where); err != nil || n != c.want {
				t.Errorf("%s keeps %d rows, %v", c.where, n, err)
			}
		})
	}
}
