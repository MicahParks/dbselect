package enginetest

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// conditionsFile holds the cells a package's servers show, each with the condition the page writes of it, which the
// page's own test holds it to. UPDATE_PARITY=1 adds a cell that is not in it, and then writes its condition in the
// page's test.
const conditionsFile = "testdata/conditions.json"

var writingShown sync.Mutex

// Shown is a cell as the page knows it, and the condition that Filter where … = this makes of it: none where the page
// does not offer one.
type Shown struct {
	Engine     string   `json:"engine"`
	Column     string   `json:"column"`
	DataType   string   `json:"dataType"`
	Category   string   `json:"category"`
	EnumLabels []string `json:"enumLabels,omitempty"`
	Comment    string   `json:"comment,omitempty"`
	// EqualSchema is where the page names the schema of the = it writes.
	EqualSchema string `json:"equalSchema,omitempty"`
	Value       string `json:"value"`
	// Class is the cell's where the condition depends on it.
	Class     string  `json:"class,omitempty"`
	Condition *string `json:"condition"`
}

func (s Shown) compare(other Shown) int {
	return cmp.Or(cmp.Compare(s.Engine, other.Engine), cmp.Compare(s.Column, other.Column), cmp.Compare(s.DataType, other.DataType), cmp.Compare(s.Category, other.Category), cmp.Compare(s.Value, other.Value), cmp.Compare(s.EqualSchema, other.EqualSchema), cmp.Compare(s.Class, other.Class))
}

// Sought is a column's type, a value of it, and another, both as SQL.
type Sought struct {
	Type, Value, Other string
	// Unoffered is a value no honest condition finds.
	Unoffered bool
}

// Conditioned is an engine whose rows are found again by the conditions made of their cells.
type Conditioned struct {
	DB     engine.DB
	Schema string
	// Fold is a name in the case the database keeps it in, nil for one kept as it is.
	Fold func(string) string
	// Create makes the table of a type's column, nil for the plain statement.
	Create func(table, columnType string) string
	// Session is run ahead of the statements that fill the table, in their session.
	Session []string
	Sought  []Sought
}

// Conditions puts each value in a table beside another and a NULL, and finds its row, and no other, by the condition
// the page makes of its cell.
func Conditions(t *testing.T, c Conditioned) {
	const table, column = "conditioned", "c"
	name := table
	if c.Fold != nil {
		name = c.Fold(table)
	}
	create := c.Create
	if create == nil {
		create = func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, c " + columnType + " NULL)"
		}
	}
	known := readShown(t)
	drop := "DROP TABLE " + table
	t.Cleanup(func() { Try(t, c.DB, drop) })
	for _, k := range c.Sought {
		t.Run(k.Type+" "+engine.Clip(k.Value), func(t *testing.T) {
			Try(t, c.DB, drop)
			ExecCommitted(t, c.DB, append(slices.Clone(c.Session), create(table, k.Type),
				"INSERT INTO "+table+" (id, c) VALUES (1, "+k.Value+")", "INSERT INTO "+table+" (id, c) VALUES (2, "+k.Other+")", "INSERT INTO "+table+" (id) VALUES (3)")...)
			relation, err := c.DB.Relation(t.Context(), c.Schema, name)
			if err != nil {
				t.Fatal(err)
			}
			at := slices.IndexFunc(relation.GetColumns(), func(d *dbselectv1.ColumnDetails) bool { return strings.EqualFold(d.GetName(), column) })
			if at < 0 {
				t.Fatalf("no column %s in %v", column, relation.GetColumns())
			}
			_, held, cells := shownWhere(t, c.DB, c.Schema, name, "", 10)
			first := slices.IndexFunc(held, func(row []string) bool { return row[0] == "1" })
			if first < 0 || held[first][at] == nullText {
				t.Fatalf("the rows are %q", held)
			}
			shown := shownIn(c.DB, relation.GetColumns()[at], cells[first].GetCells()[at])
			condition, offered, ok := conditionOf(t, known, shown)
			switch {
			case !ok:
				return
			case offered == k.Unoffered:
				t.Errorf("a condition is made of %+v: %v", shown, offered)
			case !offered:
				return
			}
			var ids []string
			_, found, _ := shownWhere(t, c.DB, c.Schema, name, condition, 10)
			for _, row := range found {
				ids = append(ids, row[0])
			}
			if !slices.Equal(ids, []string{"1"}) {
				t.Errorf("%s finds the rows %v", engine.Clip(condition), ids)
			}
		})
	}
}

// longShown is the longest text that Finds reads, to keep the file of cells small: Conditions is for a longer one.
const longShown = 1000

// Finds finds each of a table's first rows by the condition the page makes of each of its cells.
func Finds(t *testing.T, db engine.DB, schema, name string, rows uint32) {
	t.Helper()
	relation, err := db.Relation(t.Context(), schema, name)
	if err != nil {
		t.Fatal(err)
	}
	columns := map[string]*dbselectv1.ColumnDetails{}
	for _, c := range relation.GetColumns() {
		columns[c.GetName()] = c
	}
	known := readShown(t)
	names, held, cells := shownWhere(t, db, schema, name, "", rows)
	for i, row := range held {
		for n, column := range names {
			if row[n] == nullText || columns[column] == nil || len(row[n]) > longShown {
				continue
			}
			condition, offered, ok := conditionOf(t, known, shownIn(db, columns[column], cells[i].GetCells()[n]))
			if !ok || !offered {
				continue
			}
			if _, found, _ := shownWhere(t, db, schema, name, condition, 1000); !slices.ContainsFunc(found, func(other []string) bool { return slices.Equal(other, row) }) {
				t.Errorf("%s: %s finds %d rows, none of them %q", name, engine.Clip(condition), len(found), row)
			}
		}
	}
}

// nullText stands for a NULL among a row's texts.
const nullText = "\x00NULL"

// shownWhere are the texts of the rows that a condition finds, with the names of their columns, and the rows themselves.
func shownWhere(t *testing.T, db engine.DB, schema, name, where string, limit uint32) (columns []string, rows [][]string, cells []*dbselectv1.Row) {
	t.Helper()
	page, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: name, Where: where, Limit: limit})
	if err != nil {
		t.Errorf("WHERE %s: %v", where, err)
		return nil, nil, nil
	}
	for _, c := range page.GetColumns() {
		columns = append(columns, c.GetName())
	}
	rows = make([][]string, len(page.GetRows()))
	for i, row := range page.GetRows() {
		for _, cell := range row.GetCells() {
			text := cell.GetText()
			if cell.GetIsNull() || cell.GetAbsent() {
				text = nullText
			}
			rows[i] = append(rows[i], text)
		}
	}
	return columns, rows, page.GetRows()
}

func shownIn(db engine.DB, column *dbselectv1.ColumnDetails, cell *dbselectv1.Cell) Shown {
	class := ""
	if cell.GetClass() == dbselectv1.CellClass_CELL_CLASS_VERBATIM {
		class = classOf(cell)
	}
	return Shown{
		Engine:      strings.TrimPrefix(db.Info().Engine.String(), "ENGINE_"),
		Column:      column.GetName(),
		DataType:    column.GetDataType(),
		Category:    strings.TrimPrefix(column.GetCategory().String(), "TYPE_CATEGORY_"),
		EnumLabels:  column.GetEnumLabels(),
		Comment:     column.GetComment(),
		EqualSchema: column.GetEqualSchema(),
		Value:       cell.GetText(),
		Class:       class,
	}
}

// conditionOf is a cell's condition in the file, where the page offers one, and false where the file has no such cell.
func conditionOf(t *testing.T, known []Shown, shown Shown) (condition string, offered, ok bool) {
	t.Helper()
	if os.Getenv("UPDATE_PARITY") != "" {
		addShown(t, shown)
		return "", false, false
	}
	n, ok := slices.BinarySearchFunc(known, shown, Shown.compare)
	if !ok {
		t.Errorf("%s holds no %+v: run with UPDATE_PARITY=1, and then the page's test", conditionsFile, shown)
		return "", false, false
	}
	if known[n].Condition == nil {
		return "", false, true
	}
	return *known[n].Condition, true, true
}

func readShown(t *testing.T) []Shown {
	t.Helper()
	var held []Shown
	text, err := os.ReadFile(conditionsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(text, &held); err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(held, Shown.compare)
	return held
}

// addShown adds a cell to the file, which another server's test may be adding to.
func addShown(t *testing.T, shown Shown) {
	t.Helper()
	writingShown.Lock()
	defer writingShown.Unlock()
	held := readShown(t)
	n, ok := slices.BinarySearchFunc(held, shown, Shown.compare)
	if ok {
		return
	}
	held = slices.Insert(held, n, shown)
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(held); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(conditionsFile), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conditionsFile, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// FindsAll is Finds for every table and view of a database whose rows it reads.
func FindsAll(t *testing.T, db engine.DB) {
	schemas, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, schema := range schemas {
		for _, relation := range schema.GetRelations() {
			if _, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema.GetName(), Name: relation.GetName(), Limit: 1}); err != nil {
				continue
			}
			t.Run(schema.GetName()+"."+relation.GetName(), func(t *testing.T) { Finds(t, db, schema.GetName(), relation.GetName(), 5) })
		}
	}
}
