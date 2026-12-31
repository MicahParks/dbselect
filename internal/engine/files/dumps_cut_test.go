package files_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
)

// smallRows are what each table of the small dumps holds, which each database's own tool made.
var smallRows = func() map[string][]row {
	out := map[string][]row{
		"first":    {cells("1", "a"), cells("2", nullCell), cells("3", "c")},
		"middle":   {cells("1", "tab\tand \\ slash", "1.50"), cells("2", "it's; ),(", nullCell), cells("3", "", "3.10")},
		"the_last": {cells("1", "x"), cells("2", "y")},
	}
	for i := 4; i <= 60; i++ {
		out["middle"] = append(out["middle"], cells(fmt.Sprint(i), fmt.Sprintf("note %d", i), fmt.Sprintf("%d.%d0", i/10, i%10)))
	}
	return out
}()

var smallOrder = []string{"first", "middle", "the_last"}

func smallDump(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "dumps", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func gzipped(t *testing.T, content []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func zstandard(t *testing.T, content []byte) []byte {
	t.Helper()
	w, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	return w.EncodeAll(content, nil)
}

// cutDump is what a cut file came to: refused, or the state of each table once all it gives was read.
type cutDump struct {
	refused error
	dump    *dbselectv1.Dump
	tables  map[string]cutTable
}

type cutTable struct {
	state dbselectv1.DumpTableState
	// rows are those shown, and failed why no more are.
	rows   []row
	failed error
}

func allCells(r *dbselectv1.Row) row {
	keep := make([]int, len(r.GetCells()))
	for i := range keep {
		keep[i] = i
	}
	return rowOf(r, keep)
}

// openCut writes content as a file and reads all it gives.
func openCut(t *testing.T, path string, content []byte) cutDump {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		return cutDump{refused: err}
	}
	defer db.Close()
	dump, ok := db.(engine.DumpFile)
	if !ok {
		// So little is left that it reads as text of no kind, a CSV file.
		return cutDump{refused: errors.New("not a dump")}
	}
	readDump(t, dump)
	out := cutDump{tables: map[string]cutTable{}}
	for _, table := range dump.Dump().GetTables() {
		var got cutTable
		p := engine.RowsParams{Schema: table.GetSchema(), Name: table.GetName(), Limit: 10}
		for {
			result, count, err := dump.Rows(t.Context(), p)
			if err != nil {
				got.failed = err
				break
			}
			for _, r := range result.GetRows() {
				got.rows = append(got.rows, allCells(r))
			}
			p.Offset += uint64(len(result.GetRows()))
			if len(result.GetRows()) == 0 || count.GetExact() && p.Offset >= count.GetValue() {
				break
			}
		}
		out.tables[table.GetName()] = got
	}
	out.dump = dump.Dump()
	for _, table := range out.dump.GetTables() {
		got := out.tables[table.GetName()]
		got.state = table.GetState()
		out.tables[table.GetName()] = got
	}
	return out
}

const (
	stateWhole   = dbselectv1.DumpTableState_DUMP_TABLE_STATE_WHOLE
	stateCut     = dbselectv1.DumpTableState_DUMP_TABLE_STATE_CUT
	stateMissing = dbselectv1.DumpTableState_DUMP_TABLE_STATE_MISSING
)

// faults are where a cut file is shown as more than it holds: a table said to be whole that lacks a row, or rows that
// are not the first of its own.
func (c cutDump) faults() []string {
	var out []string
	if c.refused != nil {
		return nil
	}
	for name, table := range c.tables {
		want, ok := smallRows[name]
		if !ok {
			out = append(out, fmt.Sprintf("there is a table %q", name))
			continue
		}
		if len(table.rows) > len(want) || !slices.Equal(table.rows, want[:len(table.rows)]) {
			out = append(out, name+" shows rows that are not its own")
		}
		if len(table.rows) < len(want) && table.state != stateCut && table.state != stateMissing {
			out = append(out, fmt.Sprintf("%s lacks rows and is %s, error %v", name, table.state, table.failed))
		}
	}
	return out
}

// TestCutDumps cuts each small dump after every one of its bytes. No cut file is shown as whole, none loses a row in
// silence, and none ends the test.
func TestCutDumps(t *testing.T) {
	copied, mysql := smallDump(t, "small-copy.sql"), smallDump(t, "small-mysql.sql")
	tests := map[string]struct {
		content []byte
		// marks says the file's last bytes, but white space, are its end mark, so any cut before them is seen as one.
		mark string
	}{
		"copy.sql":            {copied, "-- PostgreSQL database dump complete"},
		"inserts.sql":         {smallDump(t, "small-inserts.sql"), "-- PostgreSQL database dump complete"},
		"rows-per-insert.sql": {smallDump(t, "small-rows-per-insert.sql"), "-- PostgreSQL database dump complete"},
		"mysql.sql":           {mysql, "-- Dump completed"},
		"mariadb.sql":         {smallDump(t, "small-mariadb.sql"), "-- Dump completed"},
		"copy.sql.gz":         {gzipped(t, copied), ""},
		"mysql.sql.gz":        {gzipped(t, mysql), ""},
		"copy.sql.zst":        {zstandard(t, copied), ""},
		"none.dump":           {smallDump(t, "small-none.dump"), ""},
		"gzip.dump":           {smallDump(t, "small-gzip.dump"), ""},
		"lz4.dump":            {smallDump(t, "small-lz4.dump"), ""},
		"zstd.dump":           {smallDump(t, "small-zstd.dump"), ""},
		"pipe.dump":           {smallDump(t, "small-pipe.dump"), ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), name)
			whole := openCut(t, path, tt.content)
			if whole.refused != nil {
				t.Fatalf("the whole file was refused: %v", whole.refused)
			}
			if whole.dump.GetState() != dbselectv1.DumpState_DUMP_STATE_WHOLE {
				t.Errorf("the whole file is %s: %s", whole.dump.GetState(), whole.dump.GetError())
			}
			for name, want := range smallRows {
				if got := whole.tables[name]; got.state != stateWhole || !slices.Equal(got.rows, want) {
					t.Errorf("%s is %s, with %d of %d rows, error %v", name, got.state, len(got.rows), len(want), got.failed)
				}
			}
			if t.Failed() {
				return
			}
			// The mark's own line: a file cut in it is one the tool did not end.
			end := len(tt.content)
			if tt.mark != "" {
				end = bytes.LastIndex(tt.content, []byte(tt.mark)) + len(tt.mark)
			}
			refused, cut, damaged := 0, 0, 0
			// The cuts of each fault, from the first to the last.
			found := map[string][2]int{}
			for at := range tt.content {
				c := openCut(t, path, tt.content[:at])
				faults := c.faults()
				switch {
				case c.refused != nil:
					refused++
				case c.dump.GetState() == dbselectv1.DumpState_DUMP_STATE_CUT:
					cut++
				case c.dump.GetState() == dbselectv1.DumpState_DUMP_STATE_DAMAGED:
					damaged++
				case at < end:
					faults = append(faults, "the file is "+c.dump.GetState().String())
				}
				for _, fault := range faults {
					cuts, seen := found[fault]
					if !seen {
						cuts[0] = at
					}
					cuts[1] = at
					found[fault] = cuts
				}
			}
			for fault, cuts := range found {
				t.Errorf("cut after %d to %d of %d bytes, first at %q: %s", cuts[0], cuts[1], len(tt.content), tt.content[max(0, cuts[0]-60):cuts[0]], fault)
			}
			t.Logf("%d bytes: %d refused, %d cut, %d damaged", len(tt.content), refused, cut, damaged)
		})
	}
}

// TestCutAt holds what is said of each table at each kind of place a dump may be cut.
func TestCutAt(t *testing.T) {
	const (
		none    = dbselectv1.DumpTableState_DUMP_TABLE_STATE_UNSPECIFIED
		whole   = stateWhole
		cut     = stateCut
		missing = stateMissing
	)
	tests := map[string]struct {
		file string
		// after is what the file is cut after, its last place where there is more than one.
		after string
		// states are the three tables', and rows how many of the second's are shown.
		states [3]dbselectv1.DumpTableState
		rows   int
	}{
		"in a definition":                    {"small-copy.sql", "CREATE TABLE public.middle (\n    id integer NOT", [3]dbselectv1.DumpTableState{missing, none, none}, 0},
		"after the definitions":              {"small-copy.sql", "ALTER TABLE public.the_last OWNER TO dbselect;\n", [3]dbselectv1.DumpTableState{missing, missing, missing}, 0},
		"in a COPY's own line":               {"small-copy.sql", "COPY public.middle (id, no", [3]dbselectv1.DumpTableState{whole, missing, missing}, 0},
		"before a COPY's first row":          {"small-copy.sql", "COPY public.middle (id, note, amount) FROM stdin;\n", [3]dbselectv1.DumpTableState{whole, cut, missing}, 0},
		"in a COPY's row":                    {"small-copy.sql", "note 20\t2.", [3]dbselectv1.DumpTableState{whole, cut, missing}, 19},
		"at the end of a row, no line break": {"small-copy.sql", "note 20\t2.00", [3]dbselectv1.DumpTableState{whole, cut, missing}, 19},
		"between a COPY's rows":              {"small-copy.sql", "note 20\t2.00\n", [3]dbselectv1.DumpTableState{whole, cut, missing}, 20},
		"after a COPY's last row":            {"small-copy.sql", "note 60\t6.00\n", [3]dbselectv1.DumpTableState{whole, cut, missing}, 60},
		"between tables":                     {"small-copy.sql", "note 60\t6.00\n\\.\n", [3]dbselectv1.DumpTableState{whole, whole, missing}, 60},
		"before the end mark":                {"small-copy.sql", "PRIMARY KEY (id);\n", [3]dbselectv1.DumpTableState{whole, whole, whole}, 60},
		"in an INSERT's string":              {"small-inserts.sql", "'note 2", [3]dbselectv1.DumpTableState{whole, cut, missing}, 28},
		"between INSERTs":                    {"small-inserts.sql", "'note 20', 2.00);\n", [3]dbselectv1.DumpTableState{whole, cut, missing}, 20},
		"between an INSERT's rows":           {"small-mariadb.sql", "'note 20',2.00),\n", [3]dbselectv1.DumpTableState{whole, cut, none}, 20},
		"in a mysqldump INSERT's string":     {"small-mysql.sql", "'note 3", [3]dbselectv1.DumpTableState{whole, cut, none}, 38},
		// More of its rows may come in an INSERT after this one.
		"after a mysqldump's last INSERT":      {"small-mysql.sql", "(1,'x'),(2,'y');\n", [3]dbselectv1.DumpTableState{whole, whole, cut}, 60},
		"after a mysqldump's last table":       {"small-mysql.sql", "UNLOCK TABLES;\n", [3]dbselectv1.DumpTableState{whole, whole, whole}, 60},
		"in what follows a mysqldump's tables": {"small-mysql.sql", "-- Final view structure for view `some`\n", [3]dbselectv1.DumpTableState{whole, whole, whole}, 60},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			content := smallDump(t, tt.file)
			at := bytes.LastIndex(content, []byte(tt.after))
			if at < 0 {
				t.Fatalf("%s has no %q", tt.file, tt.after)
			}
			c := openCut(t, filepath.Join(t.TempDir(), "cut.sql"), content[:at+len(tt.after)])
			if c.refused != nil {
				t.Fatalf("refused: %v", c.refused)
			}
			for _, fault := range c.faults() {
				t.Error(fault)
			}
			if c.dump.GetState() != dbselectv1.DumpState_DUMP_STATE_CUT {
				t.Errorf("the file is %s", c.dump.GetState())
			}
			for i, want := range tt.states {
				if got := c.tables[smallOrder[i]]; got.state != want {
					t.Errorf("%s is %s with %d rows, want %s", smallOrder[i], got.state, len(got.rows), want)
				}
			}
			if got := len(c.tables["middle"].rows); got != tt.rows {
				t.Errorf("middle shows %d rows, want %d", got, tt.rows)
			}
			if c.dump.GetEndLine() == 0 {
				t.Error("the line it ends at is not said")
			}
		})
	}
}

// TestCutQueries holds SQL, a count, and an export of a table the file ends in to an error, or to saying so: none
// answers from part of it as from all.
func TestCutQueries(t *testing.T) {
	content := smallDump(t, "small-copy.sql")
	at := bytes.LastIndex(content, []byte("note 20\t2.00\n"))
	path := filepath.Join(t.TempDir(), "cut.sql")
	if err := os.WriteFile(path, content[:at], 0o600); err != nil {
		t.Fatal(err)
	}
	dump := openDump(t, path)
	readDump(t, dump)
	for _, table := range dump.Dump().GetTables() {
		whole := table.GetName() == "first"
		var asked error
		console, err := dump.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		err = console.Execute(t.Context(), engine.ExecParams{SQL: "SELECT count(*) FROM " + quoted(table.GetSchema(), table.GetName()), MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
			if e.HasFailed() {
				asked = errors.New(e.GetFailed().String())
			}
			return nil
		})
		console.Close()
		asked = errors.Join(asked, err)
		_, _, counted := dump.Rows(t.Context(), engine.RowsParams{Schema: table.GetSchema(), Name: table.GetName(), Limit: 10, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("id")}.Build()}})
		exported := dump.(engine.RowExporter).ExportRows(t.Context(), "export", engine.RowsParams{Schema: table.GetSchema(), Name: table.GetName(), Limit: 10}, func([]*dbselectv1.ResultColumn, []*dbselectv1.Row) error { return nil })
		for what, err := range map[string]error{"a query": asked, "a sort": counted, "an export": exported} {
			if whole != (err == nil) {
				t.Errorf("%s of %s, %s: %v", what, table.GetName(), table.GetState(), err)
			}
			if err != nil && !strings.Contains(err.Error(), "cut short") {
				t.Errorf("%s of %s does not say why: %v", what, table.GetName(), err)
			}
		}
	}
}
