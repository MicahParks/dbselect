package bakfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// twins are the columnstore tables of columnsBackup, and the tables that hold the same rows.
var twins = map[string]string{"columns": "plain", "archived": "plain", "changed": "changed_plain"}

func tablesOf(d *Database) map[string]*Table {
	out := map[string]*Table{}
	for _, table := range d.Tables {
		out[table.Name] = table
	}
	return out
}

func TestColumnstore(t *testing.T) {
	d, _ := openWhole(t, columnsBackup)
	tables := tablesOf(d)
	encodings := map[int]bool{}
	for name, twin := range twins {
		got, err := rowsOf(t, tables[name])
		if err != nil {
			t.Fatal(err)
		}
		want, err := rowsOf(t, tables[twin])
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(got)) != tables[name].Rows {
			t.Errorf("%s has %d rows, and counted %d", name, len(got), tables[name].Rows)
		}
		// From a row on, the rows are those a whole read has there.
		for _, from := range []int{1, 63, 64, 300, len(got) - 1, len(got)} {
			rows, err := tables[name].Scan(t.Context(), int64(from))
			if err != nil {
				t.Fatal(err)
			}
			n := from
			for ; rows.Next(t.Context()); n++ {
				if v, err := rows.Value(0); err != nil || n == from && shownValue(v)+"|" != got[n][:len(shownValue(v))+1] {
					t.Errorf("%s from row %d on begins with %s, %v; want %s", name, from, shownValue(v), err, got[n])
				}
			}
			rows.Close()
			if n != len(got) {
				t.Errorf("%s from row %d on has %d rows more, of %d", name, from, n-from, len(got))
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s does not have the rows of %s", name, twin)
		}
		for _, p := range tables[name].partitions {
			if p.columns == nil {
				continue
			}
			for _, group := range p.columns.groups {
				for _, s := range group.segments {
					encodings[s.encoding] = true
				}
			}
		}
	}
	if len(encodings) != 5 {
		t.Errorf("the tables have only the encodings %v", encodings)
	}
}

// within is whether all the rows are among others, each as often at most.
func within(rows, all []string) bool {
	left := map[string]int{}
	for _, row := range all {
		left[row]++
	}
	for _, row := range rows {
		if left[row]--; left[row] < 0 {
			return false
		}
	}
	return true
}

// TestDamagedColumns changes a byte of every page that holds a columnstore's columns. Its rows are as they were, or not
// read to the end, and never others.
func TestDamagedColumns(t *testing.T) {
	d, whole := openWhole(t, columnsBackup)
	units := map[uint64]string{}
	want := map[string][]string{}
	for name := range twins {
		table := tablesOf(d)[name]
		for _, p := range table.partitions {
			units[p.set.inRow.id] = name
			for _, unit := range p.set.units() {
				units[unit] = name
			}
			if p.columns != nil && p.columns.deleted != nil {
				units[p.columns.deleted.inRow.id] = name
			}
		}
		var err error
		if want[name], err = rowsOf(t, table); err != nil {
			t.Fatal(err)
		}
	}
	changed, told := 0, 0
	for of, b := range whole {
		for off := 0; off+pageSize <= len(b); off += pageSize {
			p := page(b[off : off+pageSize])
			name := units[p.unit()]
			if p[0] != 1 || name == "" || p.unit() == 0 || p.kind() != pageData && p.kind() != pageTextMix && p.kind() != pageTextTree {
				continue
			}
			store := storeOf(d, func(o *part) io.ReaderAt {
				e := &edited{bytes: whole[o], told: true}
				if o == of {
					e.changes = map[int64]byte{int64(off + 120): p[120] ^ 0x41}
				}
				return e
			})
			other, err := openDatabase(t.Context(), store)
			if err != nil {
				t.Fatal(err)
			}
			got, err := rowsOf(t, tablesOf(other)[name])
			changed++
			if err != nil {
				if _, ok := errors.AsType[*DamageError](err); !ok {
					t.Errorf("%s with page %s changed: %v", name, p.id(), err)
				}
				told++
				// Without the first page of a table's order, the rows come in another.
				if !within(got, want[name]) {
					t.Errorf("%s with page %s changed has other rows", name, p.id())
				}
			} else if !slices.Equal(got, want[name]) {
				t.Errorf("%s with page %s changed has other rows, and no error", name, p.id())
			}
		}
	}
	if told < 20 {
		t.Errorf("only %d of %d changes were told", told, changed)
	}
	t.Logf("%d of %d changed pages were told, and the others are none of the tables' any more", told, changed)
}

// TestCutColumns opens a backup of columnstore tables that ends early. A table is read whole, or to an error, and its
// rows are always its own.
func TestCutColumns(t *testing.T) {
	whole, err := os.ReadFile(columnsBackup)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := openWhole(t, columnsBackup)
	want := map[string][]string{}
	for _, table := range d.Tables {
		if want[table.Name], err = rowsOf(t, table); err != nil {
			t.Fatal(err)
		}
	}
	read, short := 0, 0
	for size := len(whole) - 4096; size > 0; size -= 32 << 10 {
		cut := filepath.Join(t.TempDir(), "cut.bak")
		if err := os.WriteFile(cut, whole[:size], 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := Open(t.Context(), []string{cut}, Options{})
		if err != nil {
			continue
		}
		for _, table := range d.Tables {
			got, err := rowsOf(t, table)
			switch {
			case err != nil && !within(got, want[table.Name]):
				t.Errorf("cut to %d, %s has rows that are not its own", size, table.Name)
			case err != nil:
				short++
			case !slices.Equal(got, want[table.Name]):
				t.Errorf("cut to %d, %s ends with %d rows of %d, and no error", size, table.Name, len(got), len(want[table.Name]))
			default:
				read++
			}
		}
		d.Close()
	}
	if read == 0 || short == 0 {
		t.Errorf("of the cut files' tables, %d were read whole and %d to an error", read, short)
	}
}
