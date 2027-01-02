package across

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// A read runs ahead of its statement by so many bytes, however long its rows are.
func TestReadAhead(t *testing.T) {
	t.Parallel()
	db := csv(t, map[string]string{"long.csv": "id,words\n" + strings.Repeat("1,"+strings.Repeat("x", 12<<20)+"\n", 9)})
	files, release := db.(filedb.Holder).Hold()
	defer release()
	r, err := fileRelation(t.Context(), &source{files: files}, files.Tables()[0], "main", "long")
	if err != nil {
		t.Fatal(err)
	}
	var running crash.WaitGroup
	var taken atomic.Int64
	s := r.start(t.Context(), &running, query{columns: []int{0, 1}}, func(b *batch) error {
		taken.Add(b.size())
		return nil
	})
	for last := int64(-1); last != taken.Load(); time.Sleep(200 * time.Millisecond) {
		last = taken.Load()
	}
	if most := taken.Load(); most > 48<<20 {
		t.Errorf("%d MB were read ahead", most>>20)
	}
	rows := 0
	for {
		b, err := s.next()
		if err != nil {
			t.Fatal(err)
		}
		if b == nil {
			break
		}
		rows += b.rows()
	}
	if rows != 9 {
		t.Errorf("%d rows", rows)
	}
	running.Wait()
}
