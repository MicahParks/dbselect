package resultfile

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// parityCase is a result and the bytes of each format the page's functions write it as, which a test of
// frontend/app/grid/export.ts holds them to and writes.
type parityCase struct {
	Name    string `json:"name"`
	Table   string `json:"table"`
	Columns []struct {
		Name     string `json:"name"`
		DataType string `json:"dataType"`
		Category string `json:"category"`
	} `json:"columns"`
	// A cell is a string, null for NULL, or {"absent": true} for a field the row lacks.
	Rows      [][]json.RawMessage `json:"rows"`
	CSV       string              `json:"csv"`
	JSON      string              `json:"json"`
	Documents string              `json:"documents"`
	SQL       map[string]string   `json:"sql"`
}

func (c parityCase) columns(t *testing.T) []*dbselectv1.ResultColumn {
	t.Helper()
	columns := make([]*dbselectv1.ResultColumn, len(c.Columns))
	for i, column := range c.Columns {
		category, ok := dbselectv1.TypeCategory_value["TYPE_CATEGORY_"+column.Category]
		if !ok {
			t.Fatalf("no type category %q", column.Category)
		}
		columns[i] = dbselectv1.ResultColumn_builder{
			Name:     proto.String(column.Name),
			DataType: proto.String(column.DataType),
			Category: dbselectv1.TypeCategory(category).Enum(),
		}.Build()
	}
	return columns
}

func (c parityCase) rows(t *testing.T) []*dbselectv1.Row {
	t.Helper()
	rows := make([]*dbselectv1.Row, len(c.Rows))
	for i, row := range c.Rows {
		cells := make([]*dbselectv1.Cell, len(row))
		for j, raw := range row {
			var text *string
			switch err := json.Unmarshal(raw, &text); {
			case err != nil:
				cells[j] = dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()
			case text == nil:
				cells[j] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
			default:
				cells[j] = dbselectv1.Cell_builder{Text: text}.Build()
			}
		}
		rows[i] = dbselectv1.Row_builder{Cells: cells}.Build()
	}
	return rows
}

// write is the file of a result's rows, given to the writer batch rows at a time.
func write(t *testing.T, o Options, columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row, batch int) string {
	t.Helper()
	var file bytes.Buffer
	buf := bufio.NewWriter(&file)
	w, err := New(buf, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Columns(columns); err != nil {
		t.Fatal(err)
	}
	for start := 0; start < len(rows); start += batch {
		if err := w.Rows(rows[start:min(start+batch, len(rows))]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.End(); err != nil {
		t.Fatal(err)
	}
	if err := buf.Flush(); err != nil {
		t.Fatal(err)
	}
	if w.Count() != uint64(len(rows)) {
		t.Errorf("counted %d rows of %d", w.Count(), len(rows))
	}
	return file.String()
}

func TestParity(t *testing.T) {
	data, err := os.ReadFile("testdata/parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []parityCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("the fixture holds no case")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			columns, rows := c.columns(t), c.rows(t)
			files := map[string]struct {
				options Options
				want    string
			}{
				"csv":       {options: Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV}, want: c.CSV},
				"json":      {options: Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_JSON}, want: c.JSON},
				"documents": {options: Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_JSON, Engine: dbselectv1.Engine_ENGINE_MONGODB}, want: c.Documents},
			}
			if len(c.SQL) == 0 {
				t.Error("the case holds no engine's INSERTs")
			}
			for name, want := range c.SQL {
				engine, ok := dbselectv1.Engine_value["ENGINE_"+name]
				if !ok {
					t.Fatalf("no engine %q", name)
				}
				files["sql "+name] = struct {
					options Options
					want    string
				}{
					options: Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: dbselectv1.Engine(engine), Table: c.Table},
					want:    want,
				}
			}
			for name, file := range files {
				for _, batch := range []int{1, 2, 256} {
					if got := write(t, file.options, columns, rows, batch); got != file.want {
						at := 0
						for at < min(len(got), len(file.want)) && got[at] == file.want[at] {
							at++
						}
						t.Errorf("%s, %d rows a batch, from byte %d:\n got %.300q\nwant %.300q", name, batch, at, got[max(at-40, 0):], file.want[max(at-40, 0):])
					}
				}
			}
		})
	}
}

// A SQLite column of any type holds bytes beside text, and its INSERTs write them as bytes.
func TestSQLiteBytes(t *testing.T) {
	for shown, want := range map[string]string{
		`\x00ff`: "x'00ff'", `\x`: "x''", `\x0`: `'\x0'`, `\x00FF`: `'\x00FF'`, `\x00fg`: `'\x00fg'`, "\\x00\n": "'\\x00\n'", "00ff": "'00ff'", "it's": "'it''s'",
	} {
		columns := []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a")}.Build()}
		rows := []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(shown)}.Build()}}.Build()}
		options := Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: dbselectv1.Engine_ENGINE_SQLITE, Table: "t"}
		if got := write(t, options, columns, rows, 1); got != `INSERT INTO t ("a") VALUES (`+want+");\n" {
			t.Errorf("%q: %s", shown, got)
		}
	}
}

func TestNew(t *testing.T) {
	tests := map[string]struct {
		options Options
		want    string
		refused bool
	}{
		"no format is refused":           {refused: true},
		"an unknown format is refused":   {options: Options{Format: 99}, refused: true},
		"INSERTs name table by default":  {options: Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: dbselectv1.Engine_ENGINE_SQLITE}, want: "INSERT INTO table (\"a\") VALUES (1);\n"},
		"INSERTs take the name as typed": {options: Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: dbselectv1.Engine_ENGINE_MYSQL, Table: "shop.`order`"}, want: "INSERT INTO shop.`order` (`a`) VALUES ('1');\n"},
	}
	columns := []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a")}.Build()}
	rows := []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String("1")}.Build()}}.Build()}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := New(bufio.NewWriter(&bytes.Buffer{}), tt.options); (err != nil) != tt.refused {
				t.Fatalf("New = %v, refused %v", err, tt.refused)
			}
			if tt.refused {
				return
			}
			if got := write(t, tt.options, columns, rows, 1); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

type failing struct{ after int }

var errDisk = errors.New("no space left on device")

func (f *failing) Write(p []byte) (int, error) {
	if f.after -= len(p); f.after < 0 {
		return 0, errDisk
	}
	return len(p), nil
}

func TestWriteFails(t *testing.T) {
	w, err := New(bufio.NewWriterSize(&failing{after: 64}, 16), Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Columns([]*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a")}.Build()}); err != nil {
		t.Fatal(err)
	}
	row := dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(strings.Repeat("x", 40))}.Build()}}.Build()
	var got error
	for range 4 {
		got = errors.Join(got, w.Rows([]*dbselectv1.Row{row}))
	}
	if !errors.Is(got, errDisk) || !errors.Is(w.End(), errDisk) {
		t.Errorf("a full disk is not reported: %v", got)
	}
}
