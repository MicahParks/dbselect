package files

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestLocked(t *testing.T) {
	path, err := filepath.Abs("../../xlsxfile/testdata/agile.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	book := func() []*dbselectv1.DataFile {
		return []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}
	}
	for password, want := range map[string]string{"": "it is protected by a password", "Café 7": "the password does not open it"} {
		_, err := Driver{}.Open(t.Context(), engine.Params{Files: book(), FilePasswords: map[string]string{path: password}})
		if refused := (Driver{}).Describe(err); err == nil || !strings.HasSuffix(refused.GetMessage(), want) || !slices.Equal(refused.GetLockedFiles(), []string{path}) {
			t.Errorf("the password %q: %v, %v", password, err, refused.GetLockedFiles())
		}
	}
	own := file(t, t.TempDir(), "own.csv", "a\n1\n")
	db := open(t, append(book(), own)...)
	if _, left := db.OpenFiles(); len(left) != 1 || !left[0].GetLocked() {
		t.Fatalf("not opened: %v", left)
	}
	passwords := map[string]string{path: "café 7"}
	if err := db.SetFiles(t.Context(), append(book(), own), passwords); err != nil {
		t.Fatal(err)
	}
	// The password is known from then on, and told to no one.
	files, left := db.OpenFiles()
	if len(files) != 2 || len(left) != 0 || strings.Contains(files[0].String(), "caf") {
		t.Fatalf("open: %v, left: %v", files, left)
	}
	if err := db.SetFiles(t.Context(), append(slices.Clone(files), file(t, t.TempDir(), "more.csv", "b\n2\n")), nil); err != nil {
		t.Fatal(err)
	}
	files[0].SetWorkbook(dbselectv1.WorkbookLayout_builder{Sheets: []*dbselectv1.SheetLayout{dbselectv1.SheetLayout_builder{Name: new("Orders"), Range: new("A1:A9")}.Build()}}.Build())
	if err := db.SetFiles(t.Context(), files, nil); err != nil {
		t.Fatal(err)
	}
	if columns, rows, _ := table(t, db, "agile"); len(columns) != 1 || len(rows) != 8 {
		t.Errorf("read another way it has the columns %v and %d rows", columns, len(rows))
	}
	if preview, err := db.PreviewFile(t.Context(), sheetAs(book()[0], dbselectv1.SheetLayout_builder{Name: new("Orders")}), 5); err != nil || len(preview.GetResult().GetRows()) == 0 {
		t.Errorf("the preview: %v", err)
	}
}

func TestAdded(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, "orders.xlsx")
	header := row(1, textCell("A1", "id"), textCell("B1", "n"), textCell("D1", "city"))
	book := file(t, folder, "orders.xlsx", string(bookOf(t, "", `<definedName name="Cities">S!$D$1:$D$3</definedName>`, nil,
		aSheet{name: "S", rows: header + row(2, cell("A2", 0, "1"), cell("B2", 0, "2"), textCell("D2", "Oslo")) + row(3, textCell("D3", "Rome"))})))
	added := func(name, cells string) *dbselectv1.AddedTable {
		return dbselectv1.AddedTable_builder{Name: &name, Sheet: dbselectv1.SheetLayout_builder{Name: new("S"), Range: &cells}.Build()}.Build()
	}
	book.SetAdded([]*dbselectv1.AddedTable{added("Cities", "Cities"), added("first", "A1:B2")})
	shop := file(t, folder, "shop.json", `{"orders": [{"id": 1}, {"id": 2}], "people": {"staff": [{"name": "Ann"}]}}`)
	shop.SetAdded([]*dbselectv1.AddedTable{dbselectv1.AddedTable_builder{
		Name: new("staff"), Json: dbselectv1.JsonLayout_builder{Rows: dbselectv1.JsonRows_JSON_ROWS_INSIDE.Enum(), Path: new("people.staff")}.Build(),
	}.Build()})
	db := open(t, book, shop)
	for name, want := range map[string][2]string{
		"orders": {"id n city", "2"}, "orders_Cities": {"city", "2"}, "orders_first": {"id n", "1"}, "shop": {"id", "2"}, "shop_staff": {"name", "1"},
	} {
		columns, rows, _ := table(t, db, name)
		var names []string
		for _, c := range columns {
			names = append(names, strings.Fields(c)[0])
		}
		if got := strings.Join(names, " "); !strings.HasPrefix(got, strings.Fields(want[0])[0]) || len(rows) != int(want[1][0]-'0') {
			t.Errorf("%s has the columns %q and %d rows", name, columns, len(rows))
		}
	}
	status, err := db.OpenFile("orders_Cities")
	if err != nil || status.GetAdded() != "Cities" || status.GetFile().HasWorkbook() || status.GetFile().GetAdded()[0].GetSheet().GetRange() != "Cities" || status.GetSheetFacts().GetRange() != "D1:D3" {
		t.Errorf("the added table is %v, %v", status, err)
	}
	for want, wrong := range map[string]*dbselectv1.AddedTable{
		"its table x: it has no sheet T":  dbselectv1.AddedTable_builder{Name: new("x"), Sheet: dbselectv1.SheetLayout_builder{Name: new("T")}.Build()}.Build(),
		"a table added to it has no name": added(" ", "A1"), "its table x: nope is not a range": added("x", "nope"),
		"the table x added to it is not of a file of its kind": dbselectv1.AddedTable_builder{Name: new("x"), Json: &dbselectv1.JsonLayout{}}.Build(),
	} {
		asked := dbselectv1.DataFile_builder{Path: &path, Added: []*dbselectv1.AddedTable{wrong}}.Build()
		if _, err := (Driver{}).Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{asked}}); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%v, want %s", err, want)
		}
	}
}

func TestShown(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "s.xlsx", string(bookOf(t, "", "", nil, aSheet{name: "S", rows: row(1, textCell("A1", "a"), textCell("B1", "b"), textCell("C1", "c"), textCell("D1", "d")) +
		row(2, cell("A2", 6, "0.05"), cell("B2", aDate, "45352"), cell("C2", 0, "7"), textCell("D2", "x"))}))))
	result, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "s", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range result.GetRows()[0].GetCells() {
		got = append(got, c.GetText()+"|"+c.GetShown())
	}
	equal(t, "the cells", got, []string{"0.05|5%", "2024-03-01|3/1/2024", "7|", "x|"})
}
