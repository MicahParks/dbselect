package files

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func packedBy(t *testing.T, text string, by func(w io.Writer) io.WriteCloser) []byte {
	t.Helper()
	var b bytes.Buffer
	w := by(&b)
	if _, err := io.WriteString(w, text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A long table is filtered and sorted by several reads of it at once, whose answers are those of one.
func TestDumpReadsAtOnce(t *testing.T) {
	const count = 300_000
	rng := rand.New(rand.NewPCG(1, 1))
	amounts := make([]int, count)
	var tables [2]bytes.Buffer
	for i := range amounts {
		amounts[i] = rng.IntN(5000)
		fmt.Fprintf(&tables[i*2/count], "%d\t%d\t%s\n", i, amounts[i], strings.Repeat("x", 30+rng.IntN(60)))
	}
	columns := "    id integer,\n    amount integer,\n    note text\n"
	copied := func(name string, b []byte) string {
		return "COPY public." + name + " (id, amount, note) FROM stdin;\n" + string(b) + "\\.\n\n"
	}
	whole := dumpHead + "CREATE TABLE public.sales (\n" + columns + ");\n\n" + copied("sales", append(bytes.Clone(tables[0].Bytes()), tables[1].Bytes()...)) + dumpTail
	parted := dumpHead + "CREATE TABLE public.sales (\n" + columns + ")\nPARTITION BY RANGE (id);\n\n"
	for _, name := range []string{"early", "late"} {
		parted += "CREATE TABLE public." + name + " (\n" + columns + ");\n\nALTER TABLE ONLY public.sales ATTACH PARTITION public." + name + map[string]string{"early": " FOR VALUES FROM (0) TO (150000);\n\n", "late": " FOR VALUES FROM (150000) TO (300000);\n\n"}[name]
	}
	parted += copied("early", tables[0].Bytes()) + copied("late", tables[1].Bytes()) + dumpTail

	var found []int
	for i := range amounts {
		if strings.Contains(fmt.Sprint(i), "77") {
			found = append(found, i)
		}
	}
	byValue := map[string]uint64{}
	for _, n := range amounts {
		byValue[fmt.Sprint(n)]++
	}
	byAmount := func(ids []int) []int {
		out := slices.Clone(ids)
		slices.SortStableFunc(out, func(a, b int) int { return cmp.Compare(amounts[b], amounts[a]) })
		return out
	}
	all := make([]int, count)
	for i := range all {
		all[i] = i
	}
	contains := []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("id"), Contains: proto.String("77")}.Build()}
	sorted := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("amount"), Descending: proto.Bool(true)}.Build()}

	for name, content := range map[string][]byte{"plain": []byte(whole), "gzip": packedBy(t, whole, func(w io.Writer) io.WriteCloser { return gzip.NewWriter(w) }), "zstd": packedBy(t, whole, func(w io.Writer) io.WriteCloser {
		z, err := zstd.NewWriter(w, zstd.WithWindowSize(64<<10))
		if err != nil {
			t.Fatal(err)
		}
		return z
	}), "in partitions": []byte(parted)} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.sql")
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			db := openDumpAt(t, path)
			values, more, err := db.DistinctValues(t.Context(), "public", "sales", "amount", 10_000)
			counts := map[string]uint64{}
			for _, v := range values {
				counts[v.GetValue().GetText()] = v.GetCount()
			}
			if err != nil || more || len(counts) != len(byValue) {
				t.Fatalf("%d values of %d: %v", len(counts), len(byValue), err)
			}
			for text, n := range byValue {
				if counts[text] != n {
					t.Fatalf("%s is counted %d times of %d", text, counts[text], n)
				}
			}
			for what, test := range map[string]struct {
				params engine.RowsParams
				want   []int
			}{
				"a filter":          {engine.RowsParams{Filters: contains}, found},
				"a sort":            {engine.RowsParams{Sort: sorted}, byAmount(all)},
				"a sort and filter": {engine.RowsParams{Filters: contains, Sort: sorted}, byAmount(found)},
			} {
				for _, offset := range []int{0, 700, 9950, len(test.want) - 100, len(test.want) - 20} {
					p := test.params
					p.Schema, p.Name, p.Offset, p.Limit = "public", "sales", uint64(offset), 100
					result, total, err := db.Rows(t.Context(), p)
					if err != nil {
						t.Fatalf("%s from %d: %v", what, offset, err)
					}
					var got []int
					for _, row := range result.GetRows() {
						var id int
						_, _ = fmt.Sscan(row.GetCells()[0].GetText(), &id)
						if got = append(got, id); row.GetNumber() != uint64(id+1) {
							t.Fatalf("%s: row %d has the number %d", what, id, row.GetNumber())
						}
					}
					if want := test.want[offset:min(len(test.want), offset+100)]; !slices.Equal(got, want) || total.GetValue() != uint64(len(test.want)) {
						t.Fatalf("%s from %d: %d rows of %d, want %d of %d\n%v\n%v", what, offset, len(got), total.GetValue(), len(want), len(test.want), got, want)
					}
				}
			}
		})
	}
}
