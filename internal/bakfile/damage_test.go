package bakfile

import (
	"errors"
	"fmt"
	"io"
	"testing"
)

// rowsOf reads a table to its end, or to its first error.
func rowsOf(t *testing.T, table *Table) (out []string, err error) {
	rows, err := table.Scan(t.Context(), 0)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next(t.Context()) {
		row := ""
		for i := range table.Columns {
			v, err := rows.Value(i)
			if err != nil {
				return out, err
			}
			row += shownValue(v) + "|"
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// TestDamagedPages changes one byte of every page of every table in turn. The table is read as it was, where the byte
// is none of its rows', or not to its end: its rows are never others.
func TestDamagedPages(t *testing.T) {
	d, whole := openWhole(t, shopBackup)
	damagedPages, tables := 0, 0
	for i, table := range d.Tables {
		if table.Unread != "" || table.partitions[0].columns != nil {
			continue
		}
		want, err := rowsOf(t, table)
		if err != nil {
			t.Fatal(err)
		}
		pages, err := table.find(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(pages) > 0 {
			tables++
		}
		for at := 0; at < len(pages); at += max(len(pages)/20, 1) {
			id := pages[at].id
			for _, in := range []int64{2, 22, 60, 96, 131, 4096, pageSize - 1} {
				changed := false
				store := storeOf(d, func(p *part) io.ReaderAt {
					e := &edited{bytes: whole[p], changes: map[int64]byte{}, told: true}
					for off := int64(0); off+pageSize <= p.size; off += pageSize {
						if held := page(whole[p][off : off+pageSize]); held[0] == 1 && held.id() == id {
							e.changes[off+in], changed = held[in]^0x41, true
						}
					}
					return e
				})
				if !changed {
					t.Fatalf("page %s of %s is nowhere", id, table.Name)
				}
				other, err := openDatabase(t.Context(), store)
				if err != nil {
					t.Fatal(err)
				}
				got, err := rowsOf(t, other.Tables[i])
				if _, ok := errors.AsType[*DamageError](err); !ok {
					t.Fatalf("%s with byte %d of page %s changed: %v", table.Name, in, id, err)
				}
				if len(got) > len(want) || fmt.Sprint(got) != fmt.Sprint(want[:len(got)]) {
					t.Fatalf("%s with byte %d of page %s changed has other rows", table.Name, in, id)
				}
				damagedPages++
			}
		}
	}
	if damagedPages == 0 || tables < 3 {
		t.Fatalf("only %d pages of %d tables were changed", damagedPages, tables)
	}
	t.Logf("%d changes in %d tables, each told", damagedPages, tables)
}
