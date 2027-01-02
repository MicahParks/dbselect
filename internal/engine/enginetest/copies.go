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
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// copiesFile holds the rows a package's servers show, each with the INSERT it is copied as. The server's own test writes
// it and runs it, and the page's test holds the page to the same bytes. UPDATE_PARITY=1 adds the rows that are not in it.
const copiesFile = "testdata/inserts.json"

// Copy is a row as the page knows it, and its INSERT: empty where the page's test has yet to write it.
type Copy struct {
	Engine string `json:"engine"`
	// Page is a row of a table's page, and not of a query's result.
	Page    bool         `json:"page,omitempty"`
	Columns []CopyColumn `json:"columns"`
	Cells   []*CopyCell  `json:"cells"`
	Insert  string       `json:"insert"`
}

type CopyColumn struct {
	Name      string `json:"name"`
	DataType  string `json:"dataType"`
	Category  string `json:"category"`
	Generated string `json:"generated,omitempty"`
	Identity  string `json:"identity,omitempty"`
	Beyond    string `json:"beyond,omitempty"`
}

type CopyCell struct {
	Text    string `json:"text"`
	Class   string `json:"class,omitempty"`
	Inexact string `json:"inexact,omitempty"`
}

func (c Copy) compare(other Copy) int {
	return cmp.Compare(c.key(), other.key())
}

func (c Copy) key() string {
	c.Insert = ""
	text, _ := json.Marshal(c)
	return string(text)
}

const copiedFrom, copiedTo = "copied_from", "copied_to"

// Copied is an engine whose rows are written as INSERTs, one of each type and value.
type Copied struct {
	DB     engine.DB
	Schema string
	// Fold is a name in the case the database keeps it in, nil for one kept as it is.
	Fold func(string) string
	// Create makes the table of a type's column, nil for the plain statement.
	Create func(table, columnType string) string
	// Session is run ahead of the statements that fill the table, in their session, and not ahead of its INSERTs.
	Session []string
	Sought  []Sought
	// Stored is what the server itself says that the column c of a type holds, as one text. It is what a result shows of
	// the column where nil or empty.
	Stored func(columnType string) string
	// Untrue are the types, or a type with a space and a value, whose INSERT says that it does not hold all of the value.
	// Rounded are those, whose INSERT of a query's result alone says so, and Asked those whose INSERT of a page's row
	// alone does, which the server is asked about.
	Untrue, Rounded, Asked []string
	// PageOnly is a type that a query's result does not say enough of.
	PageOnly func(columnType string) bool
}

// Copies puts each value in a table, writes its row as an INSERT as a table's page and as a query's result have it, and
// runs it on the server, which is to hold the same value after it.
func Copies(t *testing.T, c Copied) {
	fold := c.Fold
	if fold == nil {
		fold = func(name string) string { return name }
	}
	create := c.Create
	if create == nil {
		create = func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, c " + columnType + " NULL)"
		}
	}
	known := readCopies(t)
	drop := []string{"DROP TABLE " + copiedFrom, "DROP TABLE " + copiedTo}
	t.Cleanup(func() { Try(t, c.DB, drop...) })
	for _, k := range c.Sought {
		t.Run(k.Type+" "+engine.Clip(k.Value), func(t *testing.T) {
			Try(t, c.DB, drop...)
			ExecCommitted(t, c.DB, append(slices.Clone(c.Session), create(copiedFrom, k.Type), create(copiedTo, k.Type), "INSERT INTO "+copiedFrom+" (id, c) VALUES (1, "+k.Value+")")...)
			held := func(table string) string {
				stored := ""
				if c.Stored != nil {
					stored = c.Stored(k.Type)
				}
				out := shownRow(t, c.DB, c.Schema, fold(table))
				if stored != "" {
					_, rows := queried(t, c.DB, "SELECT "+stored+" FROM "+table)
					for _, row := range rows {
						out += "\n" + heldText(row.GetCells()[0])
					}
				}
				return out
			}
			want := held(copiedFrom)
			for from, read := range map[string]func() ([]*dbselectv1.ResultColumn, []*dbselectv1.Row){
				"page": func() ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
					columns, rows := pageOf(t, c.DB, c.Schema, fold(copiedFrom))
					return resultColumns(columns), rows
				},
				"query": func() ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
					return queried(t, c.DB, "SELECT * FROM "+copiedFrom)
				},
			} {
				if from == "query" && c.PageOnly != nil && c.PageOnly(k.Type) {
					continue
				}
				columns, rows := read()
				if len(rows) != 1 {
					t.Fatalf("the %s has %d rows", from, len(rows))
				}
				insert := insertsOf(t, c.DB, copiedTo, from == "page", columns, rows)
				made := copyOf(c.DB, columns, rows[0])
				made.Page, made.Insert = from == "page", insert
				checkCopy(t, known, made)
				named := func(types []string) bool {
					return slices.Contains(types, k.Type) || slices.Contains(types, k.Type+" "+k.Value)
				}
				untrue := named(c.Untrue) || (from == "query" && named(c.Rounded)) || (from == "page" && named(c.Asked))
				if says := strings.Contains(insert, " /* Not exact: "); says != untrue {
					t.Errorf("%s, %s: says that it is not exact: %v\n%.1000s", from, columns[1].GetDataType(), says, insert)
				}
				Try(t, c.DB, "DROP TABLE "+copiedTo)
				ExecCommitted(t, c.DB, append(slices.Clone(c.Session), create(copiedTo, k.Type))...)
				if refused := Refused(t, c.DB, insert); refused != nil {
					t.Errorf("%s, %s: %s\n%.1000s", from, columns[1].GetDataType(), refused.GetMessage(), insert)
				} else if got := held(copiedTo); got != want && !untrue {
					t.Errorf("%s, %s: holds\n%.500q\nof\n%.500q\n%.1000s", from, columns[1].GetDataType(), got, want, insert)
				}
			}
		})
	}
}

// CopiesRows runs the INSERT of each row that a table's page and that a query shows, and tells copied of each.
func CopiesRows(t *testing.T, db engine.DB, schema, name, query string, copied func(row *dbselectv1.Row, insert string)) {
	t.Helper()
	known := readCopies(t)
	run := func(page bool, columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) {
		for _, row := range rows {
			made := copyOf(db, columns, row)
			made.Page, made.Insert = page, insertsOf(t, db, copiedTo, page, columns, []*dbselectv1.Row{row})
			checkCopy(t, known, made)
			if refused := Refused(t, db, made.Insert); refused != nil {
				t.Errorf("%s\n%s", refused.GetMessage(), made.Insert)
				continue
			}
			copied(row, made.Insert)
		}
	}
	columns, rows := pageOf(t, db, schema, name)
	run(true, resultColumns(columns), rows)
	sent, rows := queried(t, db, query)
	run(false, sent, rows)
}

func resultColumns(columns []*dbselectv1.ColumnDetails) []*dbselectv1.ResultColumn {
	out := make([]*dbselectv1.ResultColumn, len(columns))
	for i, column := range columns {
		out[i] = dbselectv1.ResultColumn_builder{Name: proto.String(column.GetName()), DataType: proto.String(column.GetDataType()), Category: column.GetCategory().Enum()}.Build()
	}
	return out
}

// Filled is a table with columns that the server fills.
type Filled struct {
	DB     engine.DB
	Schema string
	Fold   func(string) string
	Create func(table string) string
	// Given are the columns with values of their own, as the statement that fills the table names them, and Values those.
	// The row's INSERT names and keeps them, and no column of Left.
	Given, Values string
	Left          []string
	// Session is run ahead of that statement.
	Session []string
	// Varies are texts for the values that no two runs have alike, as the file holds them.
	Varies map[string]string
}

// Fills copies a row of such a table as the table's page does: the page's test writes the INSERT, which is run here.
func Fills(t *testing.T, f Filled) {
	fold := f.Fold
	if fold == nil {
		fold = func(name string) string { return name }
	}
	drop := []string{"DROP TABLE " + copiedFrom, "DROP TABLE " + copiedTo}
	Try(t, f.DB, drop...)
	t.Cleanup(func() { Try(t, f.DB, drop...) })
	ExecCommitted(t, f.DB, append(slices.Clone(f.Session), f.Create(copiedFrom), f.Create(copiedTo), "INSERT INTO "+copiedFrom+" ("+f.Given+") VALUES ("+f.Values+")")...)
	columns, rows := pageOf(t, f.DB, f.Schema, fold(copiedFrom))
	made := Copy{Engine: strings.TrimPrefix(f.DB.Info().Engine.String(), "ENGINE_"), Page: true}
	for i, c := range columns {
		made.Columns = append(made.Columns, CopyColumn{
			Name: c.GetName(), DataType: c.GetDataType(), Category: strings.TrimPrefix(c.GetCategory().String(), "TYPE_CATEGORY_"),
			Generated: c.GetGenerated(), Identity: c.GetIdentity(), Beyond: c.GetBeyond(),
		})
		var cell *CopyCell
		if held := rows[0].GetCells()[i]; !held.GetIsNull() && !held.GetAbsent() {
			cell = &CopyCell{Text: held.GetText(), Inexact: held.GetInexact()}
			if text, ok := f.Varies[strings.ToLower(c.GetName())]; ok {
				cell.Text = text
			}
		}
		made.Cells = append(made.Cells, cell)
	}
	if os.Getenv("UPDATE_PARITY") != "" {
		addCopy(t, made)
	}
	known := readCopies(t)
	n, ok := slices.BinarySearchFunc(known, made, Copy.compare)
	if !ok || known[n].Insert == "" {
		t.Fatalf("%s holds no INSERT of %s: run with UPDATE_PARITY=1, and then the page's test", copiesFile, made.key())
	}
	insert := known[n].Insert
	if refused := Refused(t, f.DB, insert); refused != nil {
		t.Fatalf("%s\n%s", refused.GetMessage(), insert)
	}
	_, copied := pageOf(t, f.DB, f.Schema, fold(copiedTo))
	if len(copied) != 1 {
		t.Fatalf("made %d rows\n%s", len(copied), insert)
	}
	_, statement, _ := strings.Cut(insert, "INSERT")
	names, _, _ := strings.Cut(statement, ") VALUES (")
	for i, c := range columns {
		was, got := heldText(rows[0].GetCells()[i]), heldText(copied[0].GetCells()[i])
		left := containsFold(f.Left, c.GetName())
		if named := strings.Contains(names, c.GetName()); named == left {
			t.Errorf("%s: named %v\n%s", c.GetName(), named, insert)
		}
		if (!left && got != was) || (left && (got == "NULL") != (was == "NULL")) {
			t.Errorf("%s: %q of %q\n%s", c.GetName(), got, was, insert)
		}
	}
}

// Refused runs a script, commits it, and returns what the database refused.
func Refused(t *testing.T, db engine.DB, script string) *dbselectv1.QueryError {
	t.Helper()
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	if refused := refusal(t.Context(), console, script); refused != nil {
		return refused
	}
	if tx, ok := console.(engine.Transactor); ok && tx.Transaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return nil
}

// pageOf is a table's rows, each cell under the column of its name, as the page draws them.
func pageOf(t *testing.T, db engine.DB, schema, name string) ([]*dbselectv1.ColumnDetails, []*dbselectv1.Row) {
	t.Helper()
	relation, err := db.Relation(t.Context(), schema, name)
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: name, Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	columns := relation.GetColumns()
	rows := make([]*dbselectv1.Row, len(result.GetRows()))
	for i, row := range result.GetRows() {
		cells := make([]*dbselectv1.Cell, len(columns))
		for n, c := range columns {
			at := slices.IndexFunc(result.GetColumns(), func(sent *dbselectv1.ResultColumn) bool { return sent.GetName() == c.GetName() })
			if at < 0 {
				cells[n] = dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()
				continue
			}
			cells[n] = row.GetCells()[at]
		}
		rows[i] = dbselectv1.Row_builder{Cells: cells}.Build()
	}
	return columns, rows
}

func heldText(c *dbselectv1.Cell) string {
	if c.GetIsNull() || c.GetAbsent() {
		return "NULL"
	}
	return c.GetText() + strings.TrimPrefix(c.GetClass().String(), "CELL_CLASS_UNSPECIFIED")
}

func shownRow(t *testing.T, db engine.DB, schema, name string) string {
	t.Helper()
	_, rows := pageOf(t, db, schema, name)
	var out []string
	for _, row := range rows {
		cells := make([]string, len(row.GetCells()))
		for i, cell := range row.GetCells() {
			cells[i] = heldText(cell)
		}
		out = append(out, strings.Join(cells, "|"))
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// classOf is what a cell is said to be, empty where nothing is.
func classOf(c *dbselectv1.Cell) string {
	if c.GetClass() == dbselectv1.CellClass_CELL_CLASS_UNSPECIFIED {
		return ""
	}
	return strings.TrimPrefix(c.GetClass().String(), "CELL_CLASS_")
}

func copyOf(db engine.DB, columns []*dbselectv1.ResultColumn, row *dbselectv1.Row) Copy {
	out := Copy{Engine: strings.TrimPrefix(db.Info().Engine.String(), "ENGINE_")}
	for i, c := range columns {
		held := row.GetCells()[i]
		if held.GetAbsent() {
			continue
		}
		var cell *CopyCell
		if !held.GetIsNull() {
			cell = &CopyCell{Text: held.GetText(), Class: classOf(held), Inexact: held.GetInexact()}
		}
		out.Cells = append(out.Cells, cell)
		out.Columns = append(out.Columns, CopyColumn{Name: c.GetName(), DataType: c.GetDataType(), Category: strings.TrimPrefix(c.GetCategory().String(), "TYPE_CATEGORY_")})
	}
	return out
}

// checkCopy holds a row's INSERT to the file's, but for one too long to keep there.
func checkCopy(t *testing.T, known []Copy, c Copy) {
	t.Helper()
	if len(c.Insert) > longCopy {
		return
	}
	if os.Getenv("UPDATE_PARITY") != "" {
		addCopy(t, c)
		return
	}
	n, ok := slices.BinarySearchFunc(known, c, Copy.compare)
	switch {
	case !ok:
		t.Errorf("%s holds no %s: run with UPDATE_PARITY=1, and then the page's test", copiesFile, c.key())
	case known[n].Insert != c.Insert:
		t.Errorf("the INSERT is\n%.1000s\nand not\n%.1000s", c.Insert, known[n].Insert)
	}
}

// longCopy is the longest INSERT the file keeps.
const longCopy = 40_000

func readCopies(t *testing.T) []Copy {
	t.Helper()
	var held []Copy
	text, err := os.ReadFile(copiesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(text, &held); err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(held, Copy.compare)
	return held
}

// addCopy puts a row in the file, which another server's test may be adding to.
func addCopy(t *testing.T, c Copy) {
	t.Helper()
	writingShown.Lock()
	defer writingShown.Unlock()
	held := readCopies(t)
	n, ok := slices.BinarySearchFunc(held, c, Copy.compare)
	switch {
	case !ok:
		held = slices.Insert(held, n, c)
	case c.Insert == "":
		return
	default:
		held[n] = c
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(held); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(copiesFile), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copiesFile, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}
