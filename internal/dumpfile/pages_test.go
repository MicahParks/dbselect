package dumpfile

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// numbered is a dump of one table, whose row n is n and a text of its own.
func numbered(count int) []byte {
	var b bytes.Buffer
	b.WriteString(pgHead + "CREATE TABLE a.t (\n    id integer,\n    v text\n);\n\nCOPY a.t (id, v) FROM stdin;\n")
	for i := range count {
		fmt.Fprintf(&b, "%d\t%s\n", i, textOf(i))
	}
	b.WriteString("\\.\n\n" + pgTail)
	return b.Bytes()
}

func textOf(i int) string { return fmt.Sprintf("%x", i*i*7919) + strings.Repeat("v", i%97) }

// pageOf reads rows by a request of its own, which ends with it.
func pageOf(t testing.TB, table *Table, from, n int64) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rows, err := table.Rows(ctx, from)
	if err != nil {
		t.Fatalf("from %d: %v", from, err)
	}
	defer rows.Close()
	for i := from; i < from+n; i++ {
		if !rows.Next(ctx) {
			t.Fatalf("row %d: %v", i, rows.Err())
		}
		if got := string(rows.Values()[0].Data); got != fmt.Sprint(i) || string(rows.Values()[1].Data) != textOf(int(i)) || rows.Number() != i+1 {
			t.Fatalf("row %d is %q, number %d", i, rows.Values(), rows.Number())
		}
	}
}

// A compressed dump's read is kept from one page for the next, whose request is another: the first has ended by then.
func TestPageAfterPage(t *testing.T) {
	d := dumpOf(t, "a.sql.gz", []byte(gz(string(numbered(60_000)))))
	ended(t, d)
	for from := int64(0); from < 60_000; from += 10_000 {
		pageOf(t, d.Tables()[0], from, 9_000)
	}
}

// The rows of a table in an archive, a folder, and a tar are the same from any page's start as from the table's.
func TestPackedTables(t *testing.T) {
	closePoints(t)
	var rows []byte
	for i := range 40_000 {
		rows = fmt.Appendf(rows, "%d\t%s\n", i, textOf(i))
	}
	rows = append(rows, "\\.\n\n\n"...)
	how := map[string]byte{"none": 0, "zlib": 1, "lz4": 2, "zstd": 3}
	ends := map[string]string{"none": "", "gzip": ".gz", "lz4": ".lz4", "zstd": ".zst"}
	pack := func(name string) []byte {
		if name == "none" {
			return rows
		}
		return packings[name].pack(t, rows, 6<<2)
	}
	same := func(t *testing.T, d *Dump, apart bool) {
		t.Helper()
		table := d.Tables()[0]
		ended(t, d)
		if err := table.Ready(t.Context()); err != nil || table.Status().Rows != 40_000 {
			t.Fatalf("%d rows: %v", table.Status().Rows, err)
		}
		pageOf(t, table, 39_000, 1000)
		pageOf(t, table, 20_000, 1000)
		samePages(t, table, 1000)
		if at := table.stream.base(2_000_000); at > 1_500_000 != apart {
			t.Errorf("a page begins at %d of 2000000", at)
		}
	}
	for name, kind := range how {
		t.Run("archive, "+name, func(t *testing.T) {
			b := archiveOf(kind, nil)
			b = b[:len(b)-2*len(archiveNumber(nil, 0))]
			for part := range slices.Chunk(pack(name), 5000) {
				b = append(archiveNumber(b, int32(len(part))), part...)
			}
			// What is not compressed has a place for each MB of it alone.
			same(t, dumpOf(t, "a.dump", archiveNumber(b, 0)), name != "none")
		})
	}
	for name, end := range ends {
		file := string(pack(name))
		t.Run("folder, "+name, func(t *testing.T) {
			d, err := Open(folderOf(t, map[string]string{"toc.dat": string(besideList("1.dat")), "1.dat" + end: file}))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			same(t, d, true)
		})
		if name == "none" {
			t.Run("tar", func(t *testing.T) {
				same(t, dumpOf(t, "a.tar", tarOf(t, tarFile{name: "toc.dat", text: string(besideList("1.dat"))}, tarFile{name: "1.dat", text: file})), true)
			})
		}
	}
}
