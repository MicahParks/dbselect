package csvfile

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	a := open(t, []byte("id,name,price,at\n1,Ann,1.50,2026-01-01\n2,Bob,2,2026-01-02 10:00\n3,Cy,3,2026-01-03\n4,Di,4,\n5,Ed,5,2026-01-05\n5,Ed,6,2026-01-05\n"), Options{})
	b := open(t, []byte("at,price,name,id\n2026-01-02 10:00:01,2.0,BOB,2\n2026-01-03,3.2,Cy,3\n2026-01-01,1.50,Ann ,1\n2026-01-05,5,Ed,5\n,4,Di,6\n"), Options{})
	columns := []Pair{{A: 0, B: 3}, {A: 1, B: 2}, {A: 2, B: 1}, {A: 3, B: 0}}
	loose := []Pair{{A: 0, B: 3}, {A: 1, B: 2, FoldCase: true, TrimSpace: true}, {A: 2, B: 1, Numbers: new(0.1)}, {A: 3, B: 0, Dates: new(time.Second)}}
	tests := map[string]struct {
		how  Comparison
		want string
	}{
		"as written":        {Comparison{Pairs: columns, Key: []int{0}}, "6 and 5 rows: 0 the same, 3 different, 1 only in the first, 1 only in the second, 1 keys repeated"},
		"within a distance": {Comparison{Pairs: loose, Key: []int{0}}, "6 and 5 rows: 2 the same, 1 different, 1 only in the first, 1 only in the second, 1 keys repeated"},
		"by two columns":    {Comparison{Pairs: columns, Key: []int{0, 2}}, "6 and 5 rows: 1 the same, 1 different, 4 only in the first, 3 only in the second, 0 keys repeated"},
		"whole rows":        {Comparison{Pairs: columns}, "6 and 5 rows: 1 the same, 0 different, 5 only in the first, 4 only in the second, 0 keys repeated"},
		"some of the rows":  {Comparison{Pairs: columns, Key: []int{0}, AFilters: []Filter{{Column: 0, Max: "3"}}, BFilters: []Filter{{Column: 3, Max: "3"}}}, "3 and 3 rows: 0 the same, 3 different, 0 only in the first, 0 only in the second, 0 keys repeated"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Compare(t.Context(), a, b, tt.how)
			if err != nil || got.String() != tt.want {
				t.Errorf("%v, %v; want %s", got, err, tt.want)
			}
		})
	}
	// A field a row has not is no field that is empty.
	c := open(t, []byte("id,name\n1,a\n2\n3,\n4\n"), Options{})
	d := open(t, []byte("id,name\n1,a\n2,\n3,\n4\n"), Options{})
	for _, key := range [][]int{{0}, nil} {
		got, err := Compare(t.Context(), c, d, Comparison{Pairs: []Pair{{A: 0, B: 0}, {A: 1, B: 1}}, Key: key})
		if err != nil || got.Same != 3 {
			t.Errorf("rows cut short, by %v: %v, %v", key, got, err)
		}
	}
	if _, err := Compare(t.Context(), a, b, Comparison{Pairs: loose}); err == nil {
		t.Error("whole rows were compared within a distance")
	}
}

// TestCompareFindsEveryDifference plants differences in a shuffled copy and finds each, in one pass and in many.
func TestCompareFindsEveryDifference(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	const count = 60000
	var first, second []string
	want := map[string][]string{}
	for i := range count {
		row := fmt.Sprintf("%d,k%d,\"text, %d\",%d", i, i%7, rng.IntN(1000), rng.IntN(100))
		first = append(first, row)
		key := fmt.Sprint(i)
		switch n := rng.IntN(1000); {
		case n < 3:
			want["different"] = append(want["different"], key)
			second = append(second, row+"9")
		case n < 6:
			want["first"] = append(want["first"], key)
		case n < 8:
			want["second"] = append(want["second"], fmt.Sprint(i+count))
			second = append(second, row, fmt.Sprintf("%d,,,", i+count))
		case n < 10:
			want["repeated"] = append(want["repeated"], key)
			second = append(second, row, row)
		default:
			second = append(second, row)
		}
	}
	rng.Shuffle(len(first), func(i, j int) { first[i], first[j] = first[j], first[i] })
	rng.Shuffle(len(second), func(i, j int) { second[i], second[j] = second[j], second[i] })
	how := Comparison{Pairs: []Pair{{A: 0, B: 0}, {A: 1, B: 1}, {A: 2, B: 2}, {A: 3, B: 3}}, Key: []int{0}}
	for name, memory := range map[string]int64{"one pass": 0, "many passes": 1 << 20} {
		t.Run(name, func(t *testing.T) {
			a := open(t, []byte("id,kind,text,n\n"+strings.Join(first, "\n")), Options{Memory: memory, piece: 64 << 10})
			b := open(t, []byte("id,kind,text,n\n"+strings.Join(second, "\n")), Options{Memory: memory, piece: 64 << 10})
			got, err := Compare(t.Context(), a, b, how)
			if err != nil {
				t.Fatal(err)
			}
			each, handed := how, &Compared{}
			each.Each = func(found *Compared) error {
				handed.count(found)
				handed.Differences, handed.InA = append(handed.Differences, found.Differences...), append(handed.InA, found.InA...)
				handed.InB, handed.Repeats = append(handed.InB, found.InB...), append(handed.Repeats, found.Repeats...)
				return nil
			}
			counted, err := Compare(t.Context(), a, b, each)
			if err != nil {
				t.Fatal(err)
			}
			if handed.trim(0, 0); !reflect.DeepEqual(handed, got) {
				t.Errorf("handed on %v, and listed %v", handed, got)
			}
			if counted.String() != got.String() || len(counted.Differences)+len(counted.InA)+len(counted.InB)+len(counted.Repeats) != 0 {
				t.Errorf("counted %v and listed %d", counted, len(counted.Differences))
			}
			keys := func(f *File, offsets []int64) []string {
				var out []string
				if err := f.At(t.Context(), offsets, func(_ int, r *Row) error {
					out = append(out, string(r.Value(0)))
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				slices.Sort(out)
				return out
			}
			offsets := func(d []Difference, inA bool) []int64 {
				var out []int64
				for _, d := range d {
					if inA {
						out = append(out, d.A)
					} else {
						out = append(out, d.B)
					}
				}
				return out
			}
			var repeats []int64
			for _, r := range got.Repeats {
				if r.ARows != 1 || r.BRows != 2 || len(r.A) != 1 || len(r.B) != 2 {
					t.Errorf("a repeated key is %+v", r)
				}
				repeats = append(repeats, r.A...)
			}
			found := map[string][]string{
				"different": keys(a, offsets(got.Differences, true)), "first": keys(a, offsets(got.InA, true)),
				"second": keys(b, offsets(got.InB, false)), "repeated": keys(a, repeats),
			}
			for kind, list := range want {
				slices.Sort(list)
				if !slices.Equal(found[kind], list) {
					t.Errorf("%s: found %d, want %d", kind, len(found[kind]), len(list))
				}
			}
			same := int64(count - len(want["different"]) - len(want["first"]) - len(want["repeated"]))
			if got.Same != same || got.Different != int64(len(want["different"])) || got.RepeatedKeys != int64(len(want["repeated"])) || got.ARows != count || got.BRows != int64(len(second)) {
				t.Errorf("found %v, want %d the same", got, same)
			}
		})
	}
}

// TestMemory holds a sort and a comparison of rows many times the cap to it. DBSELECT_BIG_CSV is the bytes of its
// file, written twice in DBSELECT_BIG_CSV_DIR, and it times each step where it is set.
func TestMemory(t *testing.T) {
	size, folder, options := int64(96<<20), t.TempDir(), Options{Memory: 16 << 20, Workers: 4}
	big := os.Getenv("DBSELECT_BIG_CSV")
	if big != "" {
		if _, err := fmt.Sscan(big, &size); err != nil {
			t.Fatal(err)
		}
		disk := os.Getenv("DBSELECT_BIG_CSV_DIR")
		if disk == "" {
			t.Fatal("set DBSELECT_BIG_CSV_DIR to a folder on a disk with room for the file twice")
		}
		var err error
		if folder, err = os.MkdirTemp(disk, "big"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(folder) })
		options = Options{}
	} else if testing.Short() {
		t.Skip("writes 192 MB")
	}
	paths := []string{filepath.Join(folder, "a.csv"), filepath.Join(folder, "b.csv")}
	for i, path := range paths {
		if err := generate(path, size, i); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	debug.FreeOSMemory()
	var least runtime.MemStats
	runtime.ReadMemStats(&least)
	peak := make(chan uint64)
	var most atomic.Uint64
	stop := make(chan struct{})
	go func() {
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				peak <- most.Load()
				return
			case <-time.After(5 * time.Millisecond):
				runtime.ReadMemStats(&m)
				most.Store(max(most.Load(), m.HeapInuse))
			}
		}
	}()
	step := func(name string, fn func() error) {
		t.Helper()
		begin := time.Now()
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if big != "" {
			t.Logf("%s: %v, the most memory so far %d MB", name, time.Since(begin).Round(time.Millisecond), most.Load()>>20)
		}
	}
	var a, b *File
	none := func(*Row) error { return nil }
	step("open and the first page", func() (err error) {
		if a, err = Open(paths[0], options); err != nil {
			return err
		}
		return a.Page(t.Context(), 0, 100, none)
	})
	defer func() { _ = a.Close() }()
	step("count", func() error { return a.Wait(t.Context()) })
	step("a page in the middle", func() error { return a.Page(t.Context(), a.index.rows/2, 100, none) })
	pages := func(q Query) func() error {
		return func() error {
			n, err := a.Select(t.Context(), q, 0, 100, none)
			if big != "" {
				t.Logf("%d of %d rows", n, a.index.rows)
			}
			return err
		}
	}
	step("search every column", pages(Query{Filters: []Filter{{Column: AnyColumn, Contains: "zebra 77"}}, Key: "search"}))
	step("filter a number", pages(Query{Filters: []Filter{{Column: 2, Min: "100", Max: "200"}}, Key: "filter"}))
	step("sort by a number", pages(Query{Order: []Order{{Column: 2}}, Key: "number"}))
	step("sort by text", pages(Query{Order: []Order{{Column: 1, Descending: true}}, Key: "text"}))
	step("the next page of it", pages(Query{Order: []Order{{Column: 1, Descending: true}}, Key: "text"}))
	step("distinct values of a key", func() error { _, _, err := a.Distinct(t.Context(), 0, 100); return err })
	step("open the other", func() (err error) {
		if b, err = Open(paths[1], options); err != nil {
			return err
		}
		return b.Wait(t.Context())
	})
	defer func() { _ = b.Close() }()
	step("compare by a key", func() error {
		got, err := Compare(t.Context(), a, b, Comparison{Pairs: []Pair{{A: 0, B: 0}, {A: 1, B: 1}, {A: 2, B: 2}, {A: 3, B: 3}}, Key: []int{0}})
		if err != nil {
			return err
		}
		if got.Different == 0 || got.OnlyA+got.OnlyB != 0 || got.Same+got.Different != a.index.rows {
			return errors.New(got.String())
		}
		t.Log(got)
		return nil
	})
	close(stop)
	used := int64(<-peak) - int64(least.HeapInuse)
	// The garbage collector lets the heap double, and each worker holds two pieces of a file.
	allowed := 2*(a.options.Memory+int64(a.options.Workers)*2*pieceSize) + 32<<20
	t.Logf("the heap grew by %d MB, and %d MB is allowed", used>>20, allowed>>20)
	if used > allowed {
		t.Errorf("the heap grew by %d MB, more than %d MB", used>>20, allowed>>20)
	}
}

// generate writes rows of a shuffled key, a word, an amount, and a date. Another variant has the same keys in another
// order, and one row in a hundred thousand differs.
func generate(path string, size int64, variant int) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	words := []string{"apple", "zebra", "copper", "delta", "ember", "falcon", "granite", "harbor"}
	count := uint64(size / 56)
	// Steps of a prime visit every key once.
	step := []uint64{2654435761, 4294967311}[variant]
	out := append(make([]byte, 0, 2<<20), "id,name,amount,day\n"...)
	for i := range count {
		id := i * step % count
		n := id * 11400714819323198485
		price := n >> 40 % 1000000
		if variant == 1 && id%100000 == 7 {
			price++
		}
		out = fmt.Appendf(out, "%d,%s %d of the many,%d.%02d,20%02d-%02d-%02d\n", id, words[n>>61], n>>30%100000, price/100, price%100, n>>20%30, n>>10%12+1, n>>5%28+1)
		if len(out) > 1<<20 {
			if _, err := file.Write(out); err != nil {
				return err
			}
			out = out[:0]
		}
	}
	_, err = file.Write(out)
	return err
}
