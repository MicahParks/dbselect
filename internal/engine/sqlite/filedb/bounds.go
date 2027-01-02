package filedb

import (
	"fmt"
	"sync/atomic"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

var (
	// sqlMemory is what SQLite may hold at once in this process: a sort or a group of a whole table is all in memory.
	sqlMemory = int64(2 << 30)
	// pageBytes is the most that the values of a page take, and exportBytes of what an export reads at a time by SQL.
	pageBytes   = 256 << 20
	exportBytes = 64 << 20
)

const (
	// lookEvery is how much SQLite is handed between two looks at what it holds, and rowBytes what a row counts for
	// beside its values.
	lookEvery = 8 << 20
	rowBytes  = 512
)

func errSQLMemory() error {
	return fmt.Errorf("the statement needs more than %d MB of memory to sort or group its rows: read fewer columns, or filter the rows first", sqlMemory>>20)
}

// hand counts what SQLite is given, all of which a sort may keep.
func (s *session) hand(size int) error {
	if s.handed += size; s.handed < lookEvery {
		return nil
	}
	s.handed = 0
	if sqlite.MemoryUsed() > sqlMemory {
		return s.fail(errSQLMemory())
	}
	return nil
}

// PageSize counts what a page's values take as its rows are read, by several readers at once where there are.
type PageSize struct{ bytes atomic.Int64 }

// Add is an error once the page is more than is held.
func (p *PageSize) Add(row *dbselectv1.Row) error {
	if p.bytes.Add(int64(engine.SizeOf(row))) > int64(pageBytes) {
		return fmt.Errorf("the rows of this page take more than %d MB: show fewer rows at a time, or query only the columns you need", pageBytes>>20)
	}
	return nil
}
