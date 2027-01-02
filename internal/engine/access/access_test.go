package access

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func write(t *testing.T, name string, db accesstest.DB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := accesstest.Write(path, db); err != nil {
		t.Fatal(err)
	}
	return path
}

func open(t *testing.T, path, password string) *DB {
	t.Helper()
	db, err := Driver{}.Open(t.Context(), engine.Params{File: path, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

func shop(t *testing.T) *DB {
	return open(t, write(t, "shop.accdb", accesstest.Shop(accessfile.Access2019)), "")
}

func lines(rows []*dbselectv1.Row) []string {
	var out []string
	for _, r := range rows {
		var cells []string
		for _, c := range r.GetCells() {
			switch {
			case c.GetNote() != "":
				cells = append(cells, "("+c.GetNote()+")")
			case c.GetIsNull():
				cells = append(cells, "NULL")
			default:
				cells = append(cells, c.GetText())
			}
		}
		out = append(out, strings.Join(cells, "|"))
	}
	return out
}

func query(t *testing.T, d *DB, sql string) ([]string, *dbselectv1.QueryError) {
	t.Helper()
	console, err := d.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	var rows []string
	var refused *dbselectv1.QueryError
	err = console.Execute(t.Context(), engine.ExecParams{QueryID: "q", SQL: sql, MaxRows: 1000}, func(r *dbselectv1.ExecuteQueryResponse) error {
		rows = append(rows, lines(r.GetRows().GetRows())...)
		if r.HasFailed() {
			refused = r.GetFailed().GetError()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return rows, refused
}

func page(t *testing.T, d *DB, p engine.RowsParams) []string {
	t.Helper()
	p.Schema = "main"
	if p.Limit == 0 {
		p.Limit = 100
	}
	result, count, err := d.Rows(t.Context(), p)
	if err != nil {
		t.Fatalf("%s: %v", p.Name, err)
	}
	if len(result.GetRows()) > 0 && len(result.GetRows()[0].GetCells()) != len(result.GetColumns()) || !count.GetExact() {
		t.Errorf("%s: %d columns, count %v", p.Name, len(result.GetColumns()), count)
	}
	return lines(result.GetRows())
}

func TestDeclares(t *testing.T) { enginetest.Declares(t, Driver{}, shop(t)) }

func TestCatalog(t *testing.T) {
	d := shop(t)
	schemas, err := d.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range schemas[0].GetRelations() {
		got = append(got, strings.TrimPrefix(r.GetKind().String(), "RELATION_KIND_")+" "+r.GetName()+": "+r.GetComment())
	}
	want := []string{
		"TABLE Customers: Who buys",
		"TABLE Empty: ",
		"TABLE Old prices: Hidden in Access",
		"TABLE Orders: ",
		"TABLE Products: ",
		"TABLE Products_Files: The files attached in Files in Products",
		"TABLE Products_Colors: The values chosen in Colors in Products",
		"TABLE Products_Story_history: What was written before in Story in Products",
		"FOREIGN_TABLE Invoices: Linked to dbo.Invoices in ODBC;DRIVER=SQL Server;SERVER=books;UID=reader;PWD=…;DATABASE=books",
		`FOREIGN_TABLE Suppliers: Linked to Suppliers in C:\Data\suppliers.mdb`,
		"VIEW Order list: Select query saved in Access",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRelation(t *testing.T) {
	d := shop(t)
	seen := func(name string) string {
		r, err := d.Relation(t.Context(), "main", name)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, c := range r.GetColumns() {
			b.WriteString(c.GetName() + " " + c.GetDataType())
			if !c.GetNullable() {
				b.WriteString(" required")
			}
			for _, s := range []string{c.GetDefaultValue(), c.GetIdentity(), c.GetGenerated(), c.GetComment()} {
				if s != "" {
					b.WriteString("; " + s)
				}
			}
			b.WriteString("\n")
		}
		b.WriteString("key " + strings.Join(r.GetPrimaryKey(), ",") + "\n")
		for _, i := range r.GetIndexes() {
			b.WriteString(i.GetDefinition() + "\n")
		}
		for _, c := range r.GetConstraints() {
			b.WriteString(c.GetName() + ": " + c.GetDefinition() + "\n")
		}
		return b.String() + r.GetUnreadable()
	}
	for name, want := range map[string]string{
		"Customers": `CustomerID Long Integer required; by default
Full Name Short Text(80) required; As on the invoice
Email Short Text(120)
Member Yes/No required; No
Joined Date/Time; Date()
Opens Date/Time; Times of the day alone
Web Long Text; Links: each is its text, its address, and a place in it, with # between
key CustomerID
CREATE UNIQUE INDEX [PrimaryKey] ON [Customers] ([CustomerID]) WITH PRIMARY
CREATE UNIQUE INDEX [Email] ON [Customers] ([Email])
`,
		"Orders": `OrderID Long Integer required; by default
CustomerID Long Integer required
SKU Short Text(12)
Quantity Long Integer; 1
Placed Date/Time
Tracking Large Number
Shipped Date/Time Extended
key OrderID
CREATE UNIQUE INDEX [PrimaryKey] ON [Orders] ([OrderID]) WITH PRIMARY
CREATE INDEX [CustomerID] ON [Orders] ([CustomerID])
CustomersOrders: FOREIGN KEY ([CustomerID]) REFERENCES [Customers] ([CustomerID]) ON DELETE CASCADE
ProductsOrders: FOREIGN KEY ([SKU]) REFERENCES [Products] ([SKU]) (shown in Access and not enforced: rows may reference none)
`,
		"Order list": "key \n",
		"Suppliers":  "key \nIts rows and its columns are in C:\\Data\\suppliers.mdb, which dbSelect does not open. Open that file or database by itself to read them.",
	} {
		if got := seen(name); got != want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got, want)
		}
	}
	products := seen("Products")
	for _, want := range []string{
		"Price Currency\n", "Gross Double; [Weight]*1.1\n", "Duty Decimal(28,6)\n", "; Its values are in Products_Files, by this number\n",
		"Products_Files: UNIQUE ([Files])\n", "Price rule: >=0 (\"A price is not below zero\")\n",
	} {
		if !strings.Contains(products, want) {
			t.Errorf("Products lacks %q:\n%s", want, products)
		}
	}
	view, err := d.Relation(t.Context(), "main", "Order list")
	if err != nil || view.GetDefinition() != "SELECT OrderID, Placed\nFROM Orders;" {
		t.Errorf("the query is %q, %v", view.GetDefinition(), err)
	}
	if _, err := d.Relation(t.Context(), "main", "None"); !errors.Is(err, engine.ErrRelationNotFound) {
		t.Errorf("no table: %v", err)
	}
}

func TestRows(t *testing.T) {
	d := shop(t)
	for name, tc := range map[string]struct {
		p    engine.RowsParams
		want []string
	}{
		"as they are": {engine.RowsParams{Name: "Customers"}, []string{
			"1|Ada Ferreira|ada@example.com|1|2019-03-01 00:00:00|08:30:00|Ada's shop#https://example.com/ada##",
			"2|Bo Lindström|bo@example.com|0|2021-11-20 00:00:00|09:00:00|NULL",
			"3|Chen Wei|NULL|1|1899-12-29 06:00:00|NULL|#https://example.com/chen#",
			"4|山田 花子|hanako@example.com|0|NULL|NULL|NULL",
		}},
		"a page":       {engine.RowsParams{Name: "Orders", Offset: 1, Limit: 1}, []string{"2|1|CACTUS-2|1|2024-03-01 00:00:00|-1|0001-01-01 00:00:00"}},
		"past the end": {engine.RowsParams{Name: "Orders", Offset: 9}, nil},
		"sorted":       {engine.RowsParams{Name: "Old prices", Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("Price")}.Build()}}, []string{"FERN-1|9.9900"}},
		"empty":        {engine.RowsParams{Name: "Empty"}, nil},
		"under a condition": {engine.RowsParams{Name: "Orders", Where: "Tracking > 9007199254740992"}, []string{
			"1|1|FERN-1|2|2024-02-29 13:45:10|9007199254740993|2024-03-02 07:08:09.1234567",
		}},
		"an attached file": {engine.RowsParams{Name: "Products_Files", Where: "FileType = 'txt' AND length(FileData) > 0"}, []string{
			page(t, d, engine.RowsParams{Name: "Products_Files"})[1],
		}},
	} {
		if got := page(t, d, tc.p); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
		}
	}
	// The grid's own read and SQL's are of one row.
	for _, name := range []string{"Customers", "Products", "Orders", "Products_Files", "Products_Colors", "Products_Story_history"} {
		rows, refused := query(t, d, `SELECT * FROM "`+name+`"`)
		if got := page(t, d, engine.RowsParams{Name: name}); refused != nil || !slices.Equal(got, rows) {
			t.Errorf("%s: the grid has\n%.600s\nand SQL\n%.600s\n%v", name, strings.Join(got, "\n"), strings.Join(rows, "\n"), refused)
		}
	}
	files := page(t, d, engine.RowsParams{Name: "Products_Files"})
	if !strings.Contains(files[0], `\x`+hex.EncodeToString(accesstest.Photo)) || !strings.Contains(files[1], `\x`+hex.EncodeToString(accesstest.Note)) {
		t.Error("an attached file is not as it was attached")
	}
}

func TestSQL(t *testing.T) {
	d := shop(t)
	for sql, want := range map[string][]string{
		`SELECT c."Full Name", sum(o.Quantity) FROM Customers c JOIN Orders o ON o.CustomerID = c.CustomerID GROUP BY 1 ORDER BY 1`: {"Ada Ferreira|3", "Chen Wei|12"},
		`SELECT SKU FROM Products ORDER BY Price`:                                                                {"CACTUS-2", "FERN-1", "MOSS-3"},
		`SELECT SKU FROM Products WHERE Price = '922337203685477.5807'`:                                          {"MOSS-3"},
		`SELECT SKU FROM Products WHERE Ratio = 0.1`:                                                             {"FERN-1"},
		`SELECT SKU FROM Products WHERE Price > 8 AND Price <= 12.5`:                                             {"FERN-1"},
		`SELECT Duty FROM Products WHERE Duty < 0`:                                                               {"-12345678901234567890.123456"},
		`SELECT p.Title, v.Value FROM Products p JOIN Products_Colors v ON v.Colors_ID = p.Colors ORDER BY 1, 2`: {"Barrel cactus|green", "Boston fern|green", "Boston fern|silver"},
		`SELECT ID, VersionHistory_ID, Story, Modified FROM Products_Story_history WHERE ID = 7`:                 {"7|1|New|2020-01-01 10:00:00"},
	} {
		got, refused := query(t, d, sql)
		if refused != nil || !slices.Equal(got, want) {
			t.Errorf("%s: got %q, %v, want %q", sql, got, refused, want)
		}
	}
	for sql, want := range map[string]string{
		`DELETE FROM Orders`:           "read-only",
		`ATTACH 'x.db' AS x`:           "read-only",
		`SELECT * FROM invoices`:       "Invoices is a linked table",
		`SELECT * FROM "Order list"`:   "Order list is a query saved in Access",
		`SELECT * FROM "None of them"`: "no such table",
	} {
		_, refused := query(t, d, sql)
		if refused == nil || !strings.Contains(refused.GetMessage()+"\n"+refused.GetHint(), want) {
			t.Errorf("%s: got %v, want %q", sql, refused, want)
		}
	}
	for _, name := range []string{"Invoices", "Order list"} {
		_, _, err := d.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: name, Limit: 1})
		if refused := d.Describe(err); refused == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExport(t *testing.T) {
	d := shop(t)
	for _, p := range []engine.RowsParams{{Name: "Products"}, {Name: "Products", Where: "true"}, {Name: "Empty"}} {
		want := page(t, d, engine.RowsParams{Name: p.Name})
		p.Schema = "main"
		var got []string
		columns := 0
		if err := d.ExportRows(t.Context(), "e", p, func(c []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error {
			columns = len(c)
			got = append(got, lines(rows)...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if columns == 0 || !slices.Equal(got, want) {
			t.Errorf("%s: %d rows of %d", p.Name, len(got), len(want))
		}
	}
}

func TestExportCancelled(t *testing.T) {
	d := shop(t)
	for _, where := range []string{"", "true"} {
		found := false
		_ = d.ExportRows(t.Context(), "e", engine.RowsParams{Schema: "main", Name: "Products", Where: where}, func([]*dbselectv1.ResultColumn, []*dbselectv1.Row) error {
			found = d.Cancel("e")
			return nil
		})
		if !found || d.Cancel("e") {
			t.Errorf("where %q: found while it ran %v, and after", where, found)
		}
	}
}

// TestCells holds a page to what it can show, and an export and SQL to a value that cannot be read.
func TestCells(t *testing.T) {
	long := make([]byte, 20<<20)
	d := open(t, write(t, "big.accdb", accesstest.DB{Version: accessfile.Access2007, Tables: []accesstest.Table{
		{Name: "Scans", Columns: []accesstest.Column{{Name: "ID", Type: accessfile.Long}, {Name: "Scan", Type: accessfile.OLE}}, Rows: [][]any{{1, long}, {2, long}, {3, []byte{1}}}},
		{Name: "Days", Columns: []accesstest.Column{{Name: "ID", Type: accessfile.Long}, {Name: "Day", Type: accessfile.DateTime}}, Rows: [][]any{{1, "2020-01-01"}, {2, 1e9}}},
	}}), "")
	got := page(t, d, engine.RowsParams{Name: "Scans"})
	if len(got[0]) < 40<<20 || !strings.HasPrefix(got[1], "2|(21.0 MB, too much for one page") || got[2] != `3|\x01` {
		t.Errorf("a page of long values: %d bytes, %.100s, %s", len(got[0]), got[1], got[2])
	}
	if got := page(t, d, engine.RowsParams{Name: "Days"}); got[0] != "1|2020-01-01 00:00:00" || !strings.HasPrefix(got[1], "2|(the value is no date") {
		t.Errorf("a value that cannot be read: %q", got)
	}
	const why = "Day in row 2 of Days: the value is no date"
	if _, refused := query(t, d, "SELECT Day FROM Days"); refused == nil || !strings.HasPrefix(refused.GetMessage(), why) {
		t.Errorf("SQL that reads it: %v", refused)
	}
	if rows, refused := query(t, d, "SELECT ID FROM Days"); refused != nil || len(rows) != 2 {
		t.Errorf("SQL that does not: %q, %v", rows, refused)
	}
	if _, refused := query(t, d, "SELECT a.ID FROM Days a JOIN Days b ON a.Day = b.Day JOIN Days c ON c.Day = b.Day"); refused == nil || !strings.HasPrefix(refused.GetMessage(), why) {
		t.Errorf("a join by it: %v", refused)
	}
	err := d.ExportRows(t.Context(), "e", engine.RowsParams{Schema: "main", Name: "Days"}, func([]*dbselectv1.ResultColumn, []*dbselectv1.Row) error { return nil })
	if refused := d.Describe(err); refused == nil || !strings.HasPrefix(refused.GetMessage(), why) {
		t.Errorf("an export: %v", err)
	}
}

func TestPassword(t *testing.T) {
	db := accesstest.Shop(accessfile.Access2010)
	db.Encryption, db.Password = accesstest.Agile, "fern"
	path := write(t, "locked.accdb", db)
	for given, want := range map[string]string{"": "is protected by a password", "moss": "The password is not that of"} {
		_, err := Driver{}.Open(t.Context(), engine.Params{File: path, Password: given})
		refused := Driver{}.Describe(err)
		if refused.GetCode() != CodePassword || !strings.Contains(refused.GetMessage(), want) || !strings.Contains(refused.GetMessage(), path) {
			t.Errorf("%q: %v", given, refused)
		}
	}
	d := open(t, path, "fern")
	if n := len(page(t, d, engine.RowsParams{Name: "Orders"})); n != 3 {
		t.Errorf("%d orders", n)
	}
	if got := d.AccessFile().GetEncryption(); got == "" {
		t.Error("the encryption has no name")
	}
}

func TestAccessFile(t *testing.T) {
	path := write(t, "shop.mdb", accesstest.Shop(accessfile.Access2000))
	d := open(t, path, "")
	got := d.AccessFile()
	if got.GetPath() != path || got.GetTables() != 5 || got.GetQueries() != 1 || got.GetHiddenQueries() != 1 || got.GetForms() != 3 || got.GetReports() != 2 || len(got.GetLinked()) != 2 ||
		got.GetLockFile() != "" || got.GetChanged() != "" || got.GetRelationships() != 2 {
		t.Errorf("the file is %v", got)
	}
	lock := strings.TrimSuffix(path, ".mdb") + ".ldb"
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := d.AccessFile().GetLockFile(); got != lock {
		t.Errorf("someone has it open: %q", got)
	}
	// Access writes to it.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(make([]byte, 4096))
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	if d.AccessFile().GetChanged() == "" {
		t.Error("a file that grew is as it was")
	}
	_, _, err = d.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "Orders", Limit: 1})
	if refused := d.Describe(err); refused == nil {
		t.Errorf("its rows: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 2 {
		t.Errorf("dbSelect made a file beside it: %v, %v", entries, err)
	}
}

func TestOpen(t *testing.T) {
	dir := t.TempDir()
	text := filepath.Join(dir, "notes.mdb")
	if err := os.WriteFile(text, []byte(strings.Repeat("not a database ", 900)), 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{filepath.Join(dir, "none.mdb"): "There is no file", text: "was not opened: it is not an Access database", dir: "was not opened"} {
		_, err := Driver{}.Open(t.Context(), engine.Params{File: path})
		if refused := (Driver{}).Describe(err); refused == nil || !strings.Contains(refused.GetMessage(), want) {
			t.Errorf("%s: got %v, want %q", path, err, want)
		}
	}
	if _, err := (Driver{}).Open(t.Context(), engine.Params{}); !errors.Is(err, engine.ErrNoTarget) {
		t.Errorf("no path: %v", err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := (Driver{}).Open(ctx, engine.Params{File: write(t, "a.mdb", accesstest.Shop(accessfile.Access97))}); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancel: %v", err)
	}
}

// Any number of a page's cells may name one long value, each shown in full, so all of them count toward what it holds.
func TestPageOfOneValue(t *testing.T) {
	columns, row := make([]accesstest.Column, 20), make([]any, 20)
	for i := range columns {
		columns[i], row[i] = accesstest.Column{Name: fmt.Sprintf("c%d", i), Type: accessfile.LongText}, strings.Repeat("x", 3000)
	}
	d := open(t, write(t, "wide.accdb", accesstest.DB{Version: accessfile.Access2007, Tables: []accesstest.Table{{Name: "Wide", Columns: columns, Rows: [][]any{row}}}}), "")
	table, err := d.table("main", "Wide")
	if err != nil {
		t.Fatal(err)
	}
	read, err := table.scan(t.Context(), 0)
	if err != nil || !read.Next(t.Context()) {
		t.Fatal("no row", err)
	}
	room, shown := 10_000, 0
	for _, c := range read.shown(&room).GetCells() {
		if c.GetText() != "" {
			shown++
		} else if !strings.HasPrefix(c.GetNote(), "3000 bytes, and the page is full") {
			t.Errorf("a cell past the page's room says %q", c.GetNote())
		}
	}
	if shown != 3 {
		t.Errorf("%d values are shown", shown)
	}
}
