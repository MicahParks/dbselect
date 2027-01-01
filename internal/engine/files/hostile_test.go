package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestFolderLinks holds a folder from someone else to the files in it: a link leads to any file of this computer.
func TestFolderLinks(t *testing.T) {
	folder, outside := t.TempDir(), t.TempDir()
	secret := file(t, outside, "secret.csv", "k\nhunter2\n").GetPath()
	memos := file(t, outside, "secret.txt", strings.Repeat(" ", 512)+"hunter2\x1A").GetPath()
	file(t, folder, "ok.csv", "a\n1\n")
	file(t, folder, "x.dbf", dbfOf(0x83, 0, []dbfField{{name: "N", kind: 'M', width: 10}}, "          1"))
	for name, to := range map[string]string{"link.csv": secret, "x.dbt": memos, "x.cpg": memos} {
		if err := os.Symlink(to, filepath.Join(folder, name)); err != nil {
			t.Skip(err)
		}
	}
	db := open(t, dbselectv1.DataFile_builder{Path: &folder}.Build())
	catalog, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range catalog[0].GetRelations() {
		names = append(names, r.GetName())
	}
	equal(t, "a folder's tables", names, []string{"ok", "x"})
	_, rows, _ := table(t, db, "x")
	equal(t, "a linked memo", rows, []string{"1: NULL <no memo file>"})
	if len(db.unopened) != 1 || filepath.Base(db.unopened[0].GetPath()) != "link.csv" || !strings.Contains(db.unopened[0].GetReason(), "a link") {
		t.Errorf("not opened: %v", db.unopened)
	}
	alone := open(t, dbselectv1.DataFile_builder{Path: new(filepath.Join(folder, "link.csv"))}.Build())
	_, rows, _ = table(t, alone, "link")
	equal(t, "a link opened by itself", rows, []string{"1: 'hunter2'"})
}

// TestRowNames are conditions in SQL on a table whose columns have the names of a row's own number.
func TestRowNames(t *testing.T) {
	folder := t.TempDir()
	db := open(t, file(t, folder, "one.csv", "rowid,_rowid_,v\n10,3,a\n11,1,b\n"), file(t, folder, "all.csv", "ROWID,_rowid_,oid,v\n10,20,3,a\n11,21,1,b\n12,22,2,c\n"))
	where := engine.RowsParams{Schema: "main", Name: "one", Limit: 10, Where: "v = 'a'"}
	result, _, err := db.Rows(t.Context(), where)
	if err != nil || strings.Join(cellsOf(result.GetRows()), " ") != "10|3|a" {
		t.Errorf("read %v, %v", cellsOf(result.GetRows()), err)
	}
	where.Name = "all"
	if result, _, err = db.Rows(t.Context(), where); err == nil {
		t.Errorf("a condition no row can be told by read %v", cellsOf(result.GetRows()))
	} else if said := db.Describe(err).GetMessage(); !strings.Contains(said, "rowid") {
		t.Errorf("said %q", said)
	}
}

// TestZeroInName is a name no SQL can hold.
func TestZeroInName(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "a.json", `[{"a\u0000b":1,"c":2}]`))
	got, err := query(t, db, "SELECT \"a\uFFFDb\", c FROM a")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "a name with a zero byte", got, []string{"1|2"})
	dump := openText(t, dumpHead+"CREATE TABLE public.t (\"a\x00b\" integer, c integer);\nCOPY public.t FROM stdin;\n1\t2\n\\.\n"+dumpTail)
	if got, err = query(t, dump, "SELECT c FROM t"); err != nil {
		t.Fatal(err)
	}
	equal(t, "a dump's", got, []string{"2"})
}

// TestExactInSQL holds SQL to the digits the grid shows.
func TestExactInSQL(t *testing.T) {
	fields := []dbfField{{name: "AMT", kind: 'N', width: 20, decimals: 2}, {name: "BIG", kind: 'N', width: 20}, {name: "SMALL", kind: 'N', width: 10, decimals: 2}}
	db := open(t, file(t, t.TempDir(), "money.dbf", dbfOf(3, 0, fields,
		" "+" 1234567890123456.78"+"12345678901234567890"+"      9.50",
		" "+"12345678901234567.89"+"                   7"+"     10.50")))
	for sql, want := range map[string][]string{
		"SELECT AMT, BIG, SMALL FROM money ORDER BY SMALL":          {"1234567890123456.78|12345678901234567890|9.5", "12345678901234567.89|7|10.5"},
		"SELECT BIG FROM money ORDER BY BIG":                        {"7", "12345678901234567890"},
		"SELECT SMALL FROM money WHERE BIG > 100":                   {"9.5"},
		"SELECT SMALL FROM money WHERE AMT = '1234567890123456.78'": {"9.5"},
	} {
		got, err := query(t, db, sql)
		if err != nil {
			t.Error(err)
		}
		equal(t, sql, got, want)
	}
}

// TestCutObject says that a file ends before its object does, where the rows shown are whole.
func TestCutObject(t *testing.T) {
	tests := map[string]struct {
		text   string
		issues []string
	}{
		"whole":              {text: `{"rows":[{"a":1},{"a":2}],"next":"x"}`},
		"cut after the rows": {text: `{"rows":[{"a":1},{"a":2}],"next":"x`, issues: []string{"cut"}},
		"cut in a later one": {text: `{"rows":[{"a":1},{"a":2}],"more":[{"a":1`, issues: []string{"cut"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			db := open(t, file(t, t.TempDir(), "a.json", tt.text))
			_, rows, _ := table(t, db, "a")
			equal(t, "rows", rows, []string{"1: '1'", "2: '2'"})
			status, err := db.OpenFile("a")
			if err != nil {
				t.Fatal(err)
			}
			var issues []string
			for _, i := range status.GetIssues() {
				issues = append(issues, i.GetId())
			}
			equal(t, "issues", issues, tt.issues)
		})
	}
}

// TestDumpTruth are the words PostgreSQL takes for a boolean.
func TestDumpTruth(t *testing.T) {
	db := openText(t, dumpHead+`CREATE TABLE public.u (id integer, ok boolean);
INSERT INTO public.u VALUES (1, true), (2, 't'), (3, '1'), (4, 'yes'), (5, 'on'), (6, 'y'), (7, 'TRUE');
INSERT INTO public.u VALUES (8, false), (9, 'f'), (10, '0'), (11, 'no'), (12, 'off'), (13, 'n'), (14, NULL), (15, 'maybe');
`+dumpTail)
	for sql, want := range map[string][]string{
		"SELECT count(*), sum(id) FROM u WHERE ok":                 {"7|28"},
		"SELECT count(*), sum(id) FROM u WHERE ok = 0":             {"6|63"},
		"SELECT id, ok FROM u WHERE ok IS NULL OR ok NOT IN (0,1)": {"14|NULL", "15|maybe"},
	} {
		got, err := query(t, db, sql)
		if err != nil {
			t.Error(err)
		}
		equal(t, sql, got, want)
	}
	result, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "public", Name: "u", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "the grid", cellsOf(result.GetRows()), strings.Fields("1|t 2|t 3|t 4|t 5|t 6|t 7|t 8|f 9|f 10|f 11|f 12|f 13|f 14|NULL 15|maybe"))
}

// TestUnreadWritten holds a sync to the rows whose every letter was read: another's would be written changed.
func TestUnreadWritten(t *testing.T) {
	folder := t.TempDir()
	db := open(t,
		file(t, folder, "d.dbf", dbfOf(3, 0x03, []dbfField{{name: "N", kind: 'C', width: 4}}, " caf\xE9", " caf\x81")),
		file(t, folder, "j.json", "[{\"N\":\"café\"},{\"N\":\"caf\xE9\"}]"))
	reader, err := db.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, name := range []string{"d", "j"} {
		var got []string
		err := reader.(engine.WrittenReader).ReadWritten(t.Context(), name, "", []string{"N"}, func(out []byte, values [][]byte) []byte { return append(out, values[0]...) }, func(r engine.WrittenRow) error {
			got = append(got, string(r.Values[0])+" "+r.Malformed)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || !strings.Contains(strings.Join(got, "\n")+"\n", "café \n") || !strings.Contains(strings.Join(got, "\n"), unreadBytes) {
			t.Errorf("%s: %q", name, got)
		}
		status, err := db.OpenFile(name)
		if err != nil || len(status.GetIssues()) != 1 || status.GetIssues()[0].GetId() != "unreadable" {
			t.Errorf("%s: %v, %v", name, status.GetIssues(), err)
		}
	}
}
