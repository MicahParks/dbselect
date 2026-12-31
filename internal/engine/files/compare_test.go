package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func written(r engine.WrittenRow) string {
	out := fmt.Sprintf("%d:", r.Number)
	for _, v := range r.Values {
		if v == nil {
			out += " NULL"
			continue
		}
		out += fmt.Sprintf(" %q", v)
	}
	return out
}

func TestReadWritten(t *testing.T) {
	folder := t.TempDir()
	given := file(t, folder, "a.csv", "k,v,w\nb,1,x\na,\"\",y\nc\na,,z,\nd,2,x,more\n")
	db := open(t, given)
	if names := db.DataTables(); !slices.Equal(names, []string{"a"}) {
		t.Errorf("the tables are %q", names)
	}
	table, err := db.DataTable(t.Context(), "main", "a")
	if err != nil {
		t.Fatal(err)
	}
	if table.NoSync == "" || table.Rows != 5 || len(table.Key) != 0 || table.Columns[2].Name != "w" || table.Columns[2].Type.Kind != engine.KindWritten {
		t.Errorf("the table is %+v", table)
	}
	reader, err := db.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	read := func(where string, columns ...string) (rows []string, malformed map[uint64]string, err error) {
		malformed = map[uint64]string{}
		err = reader.(engine.WrittenReader).ReadWritten(t.Context(), "a", where, columns, func(out []byte, values [][]byte) []byte {
			return append(out, values[0]...)
		}, func(r engine.WrittenRow) error {
			rows = append(rows, written(r))
			if r.Malformed != "" {
				malformed[r.Number] = r.Malformed
			}
			return nil
		})
		return rows, malformed, err
	}
	rows, malformed, err := read("", "k", "v")
	if want := []string{`2: "a" ""`, `4: "a" NULL`, `1: "b" "1"`, `3: "c" NULL`, `5: "d" "2"`}; err != nil || !slices.Equal(rows, want) {
		t.Errorf("read %q, %v; want %q", rows, err, want)
	}
	if len(malformed) != 2 || malformed[3] != "it has 1 fields where the file has 3 columns" || malformed[5] != "it has 4 fields where the file has 3 columns" {
		t.Errorf("the malformed rows are %v", malformed)
	}
	rows, _, err = read("w = 'x' -- the x", "w", "k")
	if want := []string{`1: "x" "b"`, `5: "x" "d"`}; err != nil || !slices.Equal(rows, want) {
		t.Errorf("read %q, %v; want %q", rows, err, want)
	}
	if _, _, err := read("", "gone"); err == nil {
		t.Error("a column the file does not have was read")
	}

	// What a read holds stays open when the connection's files are changed under it.
	other := file(t, folder, "b.csv", "k\n1\n")
	if err := db.SetFiles(t.Context(), []*dbselectv1.DataFile{other}); err != nil {
		t.Fatal(err)
	}
	if rows, _, err := read("", "k"); err != nil || len(rows) != 5 {
		t.Errorf("after its files were changed, read %q, %v", rows, err)
	}
	if names := db.DataTables(); !slices.Equal(names, []string{"b"}) {
		t.Errorf("the tables are %q", names)
	}
	if err := os.WriteFile(given.GetPath(), []byte("k,v,w\n1,2,3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := read("", "k"); err == nil || !strings.HasSuffix(err.Error(), "since it was opened") {
		t.Errorf("a file that changed: %v", err)
	}
}

func TestMatchWritten(t *testing.T) {
	folder := t.TempDir()
	a := open(t, file(t, folder, "a.csv", "id,name\n1,Ann\n2,Bob\n3\n"))
	b := open(t, file(t, folder, "b.csv", "name,id\nAnn,1\nbob,2\n,3\nDi,4\n"))
	last := 0.0
	how := engine.WrittenMatch{Columns: []engine.WrittenPair{{Own: "id", Other: "id"}, {Own: "name", Other: "name"}}, Key: []int{0}, Shown: 10}
	found, err := a.MatchWritten(t.Context(), "a", b, "b", how, func(done float64) { last = max(last, done) })
	if err != nil {
		t.Fatal(err)
	}
	if found.Same != 1 || found.Different != 2 || found.OnlyOther != 1 || found.OnlyOwn != 0 || last <= 0 || last > 1 {
		t.Errorf("found %+v, %f done", found, last)
	}
	short := found.Differ[1]
	if len(found.Differ) != 2 || !slices.Equal(short.Own.Missing, []int{1}) || len(short.Other.Missing) != 0 || !slices.Equal(short.Changed, []int{1}) {
		t.Errorf("a row cut short differs as %+v", short)
	}
	if got := written(*found.Other[0].Other); got != `4: "4" "Di"` {
		t.Errorf("the row only the other has is %s", got)
	}
	how.TheirWhere, how.Shown = "id > 1", 1
	if found, err = a.MatchWritten(t.Context(), "a", b, "b", how, func(float64) {}); err != nil || found.OnlyOwn != 1 || len(found.Differ) != 1 || found.Different != 2 {
		t.Errorf("under a condition, found %+v, %v", found, err)
	}
	if _, err := a.MatchWritten(t.Context(), "a", b, "gone", how, func(float64) {}); err == nil {
		t.Error("a file that is not open was compared")
	}
}

// unread is a file that is still being read.
type unread struct{ writtenTable }

func (unread) Ready(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestDataTableOfAFileStillRead(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "a.csv", "k,v\n1,2\n"))
	f := db.current.source.open[0]
	f.opened = unread{f.opened.(writtenTable)}
	table, err := db.DataTable(t.Context(), "main", "a")
	if err != nil || table.Rows != -1 || len(table.Columns) != 2 {
		t.Errorf("the table is %+v, %v", table, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := db.DataTable(ctx, "main", "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("a list no one waits for: %v", err)
	}
}
