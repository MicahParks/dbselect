package files

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestBackupConverts(t *testing.T) {
	for schema, tt := range map[string]struct {
		left    []string
		queries map[string]string
	}{
		"dbo": {
			left: []string{"files: column half", "grants dbo", "history: index cci", "synonym clients", "table sessions"},
			queries: map[string]string{
				"SELECT count(*), min(day), max(visits) FROM history": "200|2025-01-02|600",
				"SELECT name, length(body), taken, tags FROM files":   `logo.png|8|2025-03-04 03:06:07.891|<tags><tag n="1">logo</tag></tags> big.bin|50000|NULL|NULL`,
			},
		},
		"sales": {
			left: []string{
				"customers: trigger no_deletes", "function spent", "grants sales", "order_lines: generated column amount", "orders: included columns ix_orders_customer",
				"procedure close_order", "sequence numbers", "view open_orders",
			},
			queries: map[string]string{
				"SELECT id, name, email, joined, credit, active FROM customers WHERE id IN (1, 200) ORDER BY id":                               "1|Zoë Ångström|c1@example.com|2025-01-01 07:00:00|12.34|1 200|Customer 200|c200@example.com|2025-02-28 08:00:00|2468|0",
				"SELECT count(*), sum(amount = quantity * price) FROM order_lines":                                                             "2400|2400",
				"SELECT \"table\", \"from\", \"to\" FROM pragma_foreign_key_list('orders')":                                                    "customers|customer_id|id",
				"SELECT name FROM pragma_index_list('customers') UNION ALL SELECT name FROM pragma_index_list('orders') WHERE name LIKE 'ix%'": "sqlite_autoindex_customers_1 ix_orders_customer",
			},
		},
	} {
		t.Run(schema, func(t *testing.T) {
			out, target := converted(t, openShop(t), schema, convert.Spec{})
			provesSame(t, out)
			if left := leftOf(out); !slices.Equal(left, tt.left) {
				t.Errorf("left behind %q", left)
			}
			for sql, want := range tt.queries {
				got, err := query(t, target, sql)
				if err != nil || strings.Join(got, " ") != want {
					t.Errorf("%s: %q, %v", sql, got, err)
				}
			}
		})
	}
}

func TestBackupConvertsWhere(t *testing.T) {
	out, target := converted(t, openShop(t), "sales", convert.Spec{Tables: []convert.TableSpec{{Source: "orders", Where: "id <= 5 -- SQLite's SQL"}}})
	provesSame(t, out)
	if got, err := query(t, target, "SELECT count(*), max(id) FROM orders"); err != nil || !slices.Equal(got, []string{"5|5"}) {
		t.Errorf("%q, %v", got, err)
	}
}

// A table that was written to while the backup was taken is named in the plan, where it is one of those converted.
func TestBackupConvertsInDoubt(t *testing.T) {
	db := openShop(t)
	s := db.inner.current.backup
	<-s.settled
	s.mu.Lock()
	s.doubts[s.table("sales", "orders")] = "it was written to"
	s.mu.Unlock()
	for name, tt := range map[string]struct {
		tables []convert.TableSpec
		named  bool
	}{
		"every table": {nil, true},
		"it alone":    {[]convert.TableSpec{{Source: "orders"}}, true},
		"another":     {[]convert.TableSpec{{Source: "customers"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			out, _ := converted(t, db, "sales", convert.Spec{Tables: tt.tables})
			if named := strings.Contains(strings.Join(out.Plan.Notes, " "), "in orders: what was written to while the backup was taken"); named != tt.named {
				t.Errorf("the plan says %q", out.Plan.Notes)
			}
		})
	}
}

// A backup cut short anywhere gives a conversion whole tables alone: the rest are named, or fail and are not made.
func TestBackupCutConverts(t *testing.T) {
	whole, err := os.ReadFile(shopBackup)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]uint64{"customers": 200, "orders": 1200, "order_lines": 2400}
	path := filepath.Join(t.TempDir(), "cut.bak")
	seen := map[string]bool{}
	for size := len(whole) / 3; size < len(whole); size += len(whole) / 20 {
		if err := os.WriteFile(path, whole[:size], 0o600); err != nil {
			t.Fatal(err)
		}
		db, ok, err := openBackup(t.Context(), []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}, "")
		if !ok || err != nil {
			continue
		}
		source, err := db.(engine.ConvertedDump).ConvertSource(t.Context(), "sales")
		if err != nil {
			t.Fatal(err)
		}
		listed, err := source.SchemaDiagram(t.Context(), "sales")
		if err != nil {
			t.Fatal(err)
		}
		remains, err := source.Remains(t.Context(), "sales")
		if err != nil {
			t.Fatal(err)
		}
		made := map[string]uint64{}
		if len(listed.GetTables()) > 0 {
			out, _ := converted(t, db.(engine.DumpFile), "sales", convert.Spec{})
			for _, m := range out.Tables {
				if m.Err != nil && !m.Created {
					remains = append(remains, engine.Remainder{Kind: "table", Name: m.Table.Source, Why: m.Err.Error()})
				} else {
					made[m.Table.Source] = m.Rows
				}
			}
		}
		for _, table := range db.(*backupDB).inner.current.backup.tables {
			table := table.(*backupTable)
			if table.schema != "sales" {
				continue
			}
			rows, is := made[table.Table.Name]
			named := slices.ContainsFunc(remains, func(r engine.Remainder) bool { return r.Kind == "table" && r.Name == table.Table.Name && r.Why != "" })
			if is == named || is && rows != want[table.Table.Name] {
				t.Errorf("cut to %d bytes, %s is made %t with %d rows, and named %t", size, table.Table.Name, is, rows, named)
			}
			seen[fmt.Sprint(is)] = true
		}
		db.Close()
	}
	if len(seen) != 2 {
		t.Errorf("no cut leaves one table whole and another not: %v", seen)
	}
}

// A row that begins with an empty value has it, the first of a table too: nil is NULL.
func TestBackupRowsHoldEmpty(t *testing.T) {
	s, release := openShop(t).open()
	defer release()
	table := s.table("sales", "customers")
	rows, err := table.Table.Scan(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next(t.Context()) {
		t.Fatal(rows.Err())
	}
	got, err := table.valuesOf([]int{0}, func(out []byte, _, _ int, _ bakfile.Value) ([]byte, error) { return out, nil })(rows)
	if err != nil || got[0] == nil {
		t.Errorf("an empty value is read as NULL: %v", err)
	}
}
