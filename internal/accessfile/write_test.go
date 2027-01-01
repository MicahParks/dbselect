package accessfile_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
)

var versions = []accessfile.Version{accessfile.Access97, accessfile.Access2000, accessfile.Access2007, accessfile.Access2010, accessfile.Access2016, accessfile.Access2019}

// write writes a database, and opens it.
func write(t testing.TB, db accesstest.DB) *accessfile.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.accdb")
	if err := accesstest.Write(path, db); err != nil {
		t.Fatal(err)
	}
	f, err := accessfile.Open(t.Context(), path, db.Password)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	for _, p := range f.Problems {
		t.Error(p)
	}
	return f
}

func table(t testing.TB, f *accessfile.File, name string) *accessfile.Table {
	t.Helper()
	for _, x := range f.Tables {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("no table %s", name)
	return nil
}

// cells are a table's, as text.
func cells(t testing.TB, table *accessfile.Table) [][]string {
	t.Helper()
	rows, err := table.Rows(t.Context(), 0)
	if err != nil {
		t.Fatalf("%s: %v", table.Name, err)
	}
	var out [][]string
	for rows.Next(t.Context()) {
		row := make([]string, len(table.Columns))
		for i := range row {
			switch v := rows.Value(i); v.Kind {
			case accessfile.Null:
				row[i] = "-"
			case accessfile.Whole:
				row[i] = fmt.Sprint(v.Whole)
			case accessfile.Real:
				row[i] = fmt.Sprint(v.Real)
			case accessfile.Bad:
				t.Errorf("%s.%s: %v", table.Name, table.Columns[i].Name, v.Err)
			default:
				row[i] = string(v.Bytes)
			}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func check(t testing.TB, what string, got, want any) {
	t.Helper()
	if g, w := fmt.Sprintf("%q", got), fmt.Sprintf("%q", want); g != w {
		t.Errorf("%s:\n got %.600s\nwant %.600s", what, g, w)
	}
}

func TestShop(t *testing.T) {
	for _, version := range versions {
		t.Run(version.String(), func(t *testing.T) {
			f := write(t, accesstest.Shop(version))
			want := [][]string{
				{"1", "Ada Ferreira", "ada@example.com", "1", "2019-03-01 00:00:00", "08:30:00", "Ada's shop#https://example.com/ada##"},
				{"2", "Bo Lindström", "bo@example.com", "0", "2021-11-20 00:00:00", "09:00:00", "-"},
				{"3", "Chen Wei", "-", "1", "1899-12-29 06:00:00", "-", "#https://example.com/chen#"},
			}
			if version > accessfile.Access97 {
				want = append(want, []string{"4", "山田 花子", "hanako@example.com", "0", "-", "-", "-"})
			}
			customers := table(t, f, "Customers")
			check(t, "customers", cells(t, customers), want)
			if !customers.Columns[0].Auto || !customers.Columns[1].Required || customers.Columns[1].Size != 80 || customers.Columns[3].Default != "No" || !customers.Columns[6].Hyperlink || customers.Description != "Who buys" || !customers.Times(5) || customers.Times(4) {
				t.Errorf("columns: %+v", customers.Columns)
			}
			check(t, "key", customers.Key(), []int{0})
			products := cells(t, table(t, f, "Products"))
			check(t, "a product", products[1][:7], []string{"CACTUS-2", "Barrel cactus", "7.0100", "0.4", "2.5", "-1", "255"})
			check(t, "long values", []string{products[0][8], products[1][9], products[0][7], products[2][2], products[2][8]},
				[]string{accesstest.Story, strings.Repeat("\x07", 9000), "3f2504e0-4f89-11d3-9a0c-0305e82c3301", "922337203685477.5807", ""})
			if version > accessfile.Access97 {
				check(t, "decimals", []string{products[0][11], products[1][11], products[2][11]}, []string{"0.125000", "-12345678901234567890.123456", "-"})
			}
			if version >= accessfile.Access2007 {
				files := table(t, f, "Products_Files")
				got := cells(t, files)
				if files.Role != accessfile.Attachments || files.Link != 1 || len(got) != 3 {
					t.Fatalf("files: %+v, %d of them", files, len(got))
				}
				check(t, "files", []string{got[0][2], got[1][2], got[2][2], got[1][4]}, []string{string(accesstest.Photo), string(accesstest.Note), "", "care.txt"})
				check(t, "values", cells(t, table(t, f, "Products_Colors")), [][]string{{"4", "1", "green"}, {"5", "1", "silver"}, {"6", "2", "green"}})
				check(t, "history", cells(t, table(t, f, "Products_VersionHistory_F5F8918F-0A3F-4DA9-AE71-184EE5012880")), [][]string{{"7", "1", "New", "2020-01-01 10:00:00"}, {"8", "1", "Sells well", "2021-06-01 00:00:00"}})
			}
			orders := cells(t, table(t, f, "Orders"))
			if version >= accessfile.Access2019 {
				check(t, "an order", orders[0], []string{"1", "1", "FERN-1", "2", "2024-02-29 13:45:10", "9007199254740993", "2024-03-02 07:08:09.1234567"})
				check(t, "the first day", orders[1][6], "0001-01-01 00:00:00")
			}
			check(t, "nothing", len(cells(t, table(t, f, "Empty"))), 0)
			if !table(t, f, "Old prices").Hidden {
				t.Error("Old prices is not hidden")
			}
			if len(f.Relationships) != 2 || f.Relationships[0].From != "Customers" || !f.Relationships[0].CascadeDelete || f.Relationships[1].Enforced {
				t.Errorf("relationships: %+v", f.Relationships)
			}
			if len(f.Queries) != 1 || f.Queries[0].SQL != "SELECT OrderID, Placed\nFROM Orders;" || f.Objects != (accessfile.Objects{Forms: 3, Reports: 2, Macros: 1, Modules: 1, Hidden: 1}) {
				t.Errorf("queries: %+v, objects: %+v", f.Queries, f.Objects)
			}
			if len(f.Linked) != 2 || strings.Contains(f.Linked[0].Connect, "hunter2") || !strings.Contains(f.Linked[0].Connect, "SERVER=books") {
				t.Errorf("linked: %+v", f.Linked)
			}
		})
	}
}

func TestEncrypted(t *testing.T) {
	for name, tt := range map[string]struct {
		version accessfile.Version
		how     accesstest.Encryption
	}{
		"97":       {accessfile.Access97, accesstest.Plain},
		"2000":     {accessfile.Access2000, accesstest.Plain},
		"encoded":  {accessfile.Access2000, accesstest.Encoded},
		"old code": {accessfile.Access97, accesstest.Encoded},
		"RC4":      {accessfile.Access2007, accesstest.RC4},
		"AES":      {accessfile.Access2007, accesstest.AES},
		"agile":    {accessfile.Access2010, accesstest.Agile},
	} {
		t.Run(name, func(t *testing.T) {
			db := accesstest.Shop(tt.version)
			db.Encryption, db.Password = tt.how, "Sésame 1"
			f := write(t, db)
			check(t, "rows", len(cells(t, table(t, f, "Products"))), 3)
			path := filepath.Join(t.TempDir(), "x.mdb")
			if err := accesstest.Write(path, db); err != nil {
				t.Fatal(err)
			}
			for _, password := range []string{"", "sesame"} {
				_, err := accessfile.Open(t.Context(), path, password)
				if p := (*accessfile.PasswordError)(nil); !asPassword(err, &p) || p.Wrong != (password != "") {
					t.Errorf("%q: %v", password, err)
				}
			}
		})
	}
}

func asPassword(err error, to **accessfile.PasswordError) bool {
	p, ok := err.(*accessfile.PasswordError)
	*to = p
	return ok
}

// TestFrom reads on from every row, and finds those after it.
func TestFrom(t *testing.T) {
	db := accesstest.DB{Version: accessfile.Access2007, Tables: []accesstest.Table{{Name: "T", Columns: []accesstest.Column{{Name: "N", Type: accessfile.Long}, {Name: "S", Type: accessfile.ShortText}}}}}
	const n = 5000
	for i := range n {
		db.Tables[0].Rows = append(db.Tables[0].Rows, []any{i, strings.Repeat("x", i%200)})
	}
	f := write(t, db)
	at := table(t, f, "T")
	for from := range int64(n + 1) {
		rows, err := at.Rows(t.Context(), from)
		if err != nil {
			t.Fatal(err)
		}
		if ok := rows.Next(t.Context()); ok != (from < n) || ok && rows.Value(0).Whole != from {
			t.Fatalf("from %d: %v, %d", from, ok, rows.Value(0).Whole)
		}
	}
	check(t, "count", at.Count(), int64(n))
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"ODBC;DSN=x;UID=a;PWD=b c;APP=y":   "ODBC;DSN=x;UID=a;PWD=…;APP=y",
		"MS Access;PWD=s3cret":             "MS Access;PWD=…",
		"odbc;password={a;b}};c};server=x": "odbc;password=…;server=x",
		`ODBC;pwd = "q;r";DB=x`:            `ODBC;pwd = …;DB=x`,
		"ODBC;DSN=x;PWD=ab]cd;DATABASE=y":  "ODBC;DSN=x;PWD=…;DATABASE=y",
		"ODBC;DSN=x;PWD=ab] cd":            "ODBC;DSN=x;PWD=…",
	} {
		check(t, in, accessfile.Redact(in), want)
	}
	for in, want := range map[string]string{
		`SELECT 1 IN '' [ODBC;pwd = "q;r";DB=x]`:          `SELECT 1 IN '' [ODBC;pwd = …;DB=x]`,
		"SELECT * FROM t WHERE a=1":                       "SELECT * FROM t WHERE a=1",
		"SELECT a FROM [ODBC;PWD=s3cret].t WHERE b = 'c'": "SELECT a FROM [ODBC;PWD=…].t WHERE b = 'c'",
		"SELECT a FROM t IN '' [ODBC;PWD=ab]cd;DB=x];":    "SELECT a FROM t IN '' [ODBC;PWD=…;DB=x];",
	} {
		check(t, in, accessfile.RedactSQL(in), want)
	}
}

// TestCut cuts a file at each of its pages. What is left opens with every row of each table or with an error, and never
// with fewer rows.
func TestCut(t *testing.T) {
	db := accesstest.Shop(accessfile.Access2010)
	path := filepath.Join(t.TempDir(), "x.accdb")
	if err := accesstest.Write(path, db); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	whole := map[string]string{}
	f := write(t, db)
	for _, x := range f.Tables {
		whole[x.Name] = fmt.Sprintf("%q", cells(t, x))
	}
	for size := len(b) - 1; size > 0; size -= 2048 {
		if err := os.WriteFile(path, b[:size], 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := accessfile.Open(t.Context(), path, "")
		if err != nil {
			continue
		}
		for _, x := range f.Tables {
			if _, err := x.Rows(t.Context(), 0); err != nil {
				continue
			}
			if _, bad := readAll(t.Context(), &accessfile.File{Tables: []*accessfile.Table{x}}); bad == nil && whole[x.Name] != fmt.Sprintf("%q", cells(t, x)) {
				t.Errorf("cut to %d bytes, %s is not whole and does not say so", size, x.Name)
			}
		}
		_ = f.Close()
	}
}

// TestChanged writes to a file that is open.
func TestChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.accdb")
	if err := accesstest.Write(path, accesstest.Shop(accessfile.Access2007)); err != nil {
		t.Fatal(err)
	}
	f, err := accessfile.Open(t.Context(), path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := os.Chtimes(path, time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	_, err = readAll(t.Context(), f)
	if changed := (*accessfile.ChangedError)(nil); !errors.As(err, &changed) {
		t.Errorf("%v", err)
	}
	if got := accessfile.Users(path); got != "" {
		t.Errorf("in use: %s", got)
	}
	lock := strings.TrimSuffix(path, ".accdb") + ".laccdb"
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	check(t, "in use", accessfile.Users(path), lock)
}
