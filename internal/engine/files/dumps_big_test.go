package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestBigDump times each thing a person does with a dump, on those that DBSELECT_BIG_DUMPS names, a colon between two.
func TestBigDump(t *testing.T) {
	paths := os.Getenv("DBSELECT_BIG_DUMPS")
	if paths == "" {
		t.Skip("DBSELECT_BIG_DUMPS is not set")
	}
	for path := range strings.SplitSeq(paths, ":") {
		t.Run(filepath.Base(path), func(t *testing.T) { timeDump(t, path) })
	}
}

func timeDump(t *testing.T, path string) {
	start := time.Now()
	took := func(what string) {
		t.Logf("%-28s %8.1f ms", what, float64(time.Since(start).Microseconds())/1000)
		start = time.Now()
	}
	db := openDumpAt(t, path)
	took("open")
	page := func(p engine.RowsParams) uint64 {
		t.Helper()
		p.Limit = 100
		result, count, err := db.Rows(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.GetRows()) == 0 {
			t.Fatalf("no row from %d of %v", p.Offset, count)
		}
		return count.GetValue()
	}
	first := db.Dump().GetTables()[0]
	page(engine.RowsParams{Schema: first.GetSchema(), Name: first.GetName()})
	took("first page of " + first.GetName())
	for db.Dump().GetState() == dbselectv1.DumpState_DUMP_STATE_READING {
		time.Sleep(time.Millisecond)
	}
	big := engine.RowsParams{}
	for _, table := range db.Dump().GetTables() {
		if table.GetName() == "events" || big.Name == "" {
			big.Schema, big.Name = table.GetSchema(), table.GetName()
		}
	}
	if _, err := db.Count(t.Context(), big.Schema, big.Name, nil, ""); err != nil {
		t.Fatal(err)
	}
	took("read to its end, " + big.Name)
	rows := page(big)
	took("page 1")
	at := func(what string, offset uint64) {
		t.Helper()
		p := big
		p.Offset = offset
		page(p)
		took(what)
	}
	at("page 2", 100)
	at("half way", rows/2)
	at("the page after it", rows/2+100)
	at("the page before it", rows/2-100)
	at("a tenth on", rows/10)
	at("the last page", rows-100)
	at("the page before the last", rows-200)
	p := big
	p.Filters = []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("id"), Contains: proto.String("777")}.Build()}
	page(p)
	took("a filter")
	p.Offset = 500
	page(p)
	took("a filter's sixth page")
	p = big
	p.Sort = []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("amount"), Descending: proto.Bool(true)}.Build()}
	page(p)
	took("a sort")
	p.Offset = 100
	page(p)
	took("a sort's second page")
	got, err := query(t, db, "SELECT count(*), max(id) FROM "+big.Name)
	if err != nil {
		t.Fatal(err)
	}
	took("SQL count and max " + got[0])
}
