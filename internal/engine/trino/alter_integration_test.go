package trino

import (
	"context"
	"fmt"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestColumnEdits makes every set of edits to one column in one save, and each two of them as changes of their own in
// either order: what the table then has is what the edits say. The memory connector changes no type; one that does is
// given by DBSELECT_TEST_TRINO_URL.
func TestColumnEdits(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()
	send := func(t *testing.T, statement string) error {
		t.Helper()
		_, err := db.db.ExecContext(ctx, statement)
		return err
	}
	const in = "edits"
	if err := send(t, "CREATE SCHEMA IF NOT EXISTS "+quote(db.catalog, in)); err != nil {
		t.Fatal(err)
	}
	rel := db.rel(in, "edited")
	t.Cleanup(func() {
		_, _ = db.db.ExecContext(context.WithoutCancel(ctx), "DROP TABLE IF EXISTS "+rel)
		_, _ = db.db.ExecContext(context.WithoutCancel(ctx), "DROP SCHEMA IF EXISTS "+quote(db.catalog, in))
	})
	with := ""
	if db.catalog == "iceberg" {
		with = " WITH (format_version = 3)"
	}
	remake := func(t *testing.T) {
		t.Helper()
		for _, statement := range []string{"DROP TABLE IF EXISTS " + rel, `CREATE TABLE ` + rel + ` (id integer, v integer DEFAULT 1 NOT NULL)` + with, "INSERT INTO " + rel + " (id) VALUES (1)"} {
			if err := send(t, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
	}
	remake(t)
	types := send(t, "ALTER TABLE "+rel+` ALTER COLUMN "v" SET DATA TYPE bigint`) == nil
	alters := func(name string, b dbselectv1.AlterColumn_builder) *dbselectv1.TableChange {
		b.Name = new(name)
		return dbselectv1.TableChange_builder{AlterColumn: b.Build()}.Build()
	}
	rename := dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: new("v"), NewName: new("named")}.Build()}.Build()
	for bits := 1; bits < 32; bits++ {
		retypes, turns, sets, removes, renames := bits&1 > 0, bits&2 > 0, bits&4 > 0, bits&8 > 0, bits&16 > 0
		if retypes && !types || sets && removes {
			continue
		}
		name, dataType, value, null := "v", "integer", " DEFAULT 1", " NOT NULL"
		var one dbselectv1.AlterColumn_builder
		var apart []dbselectv1.AlterColumn_builder
		if retypes {
			dataType, one.DataType = "bigint", new("bigint")
			apart = append(apart, dbselectv1.AlterColumn_builder{DataType: one.DataType})
		}
		if turns {
			null, one.Nullable = "", new(true)
			apart = append(apart, dbselectv1.AlterColumn_builder{Nullable: one.Nullable})
		}
		if sets {
			value, one.DefaultValue = " DEFAULT 9", new("9")
			apart = append(apart, dbselectv1.AlterColumn_builder{DefaultValue: one.DefaultValue})
		}
		if removes {
			value, one.DefaultValue = "", new("")
			apart = append(apart, dbselectv1.AlterColumn_builder{DefaultValue: one.DefaultValue})
		}
		orders := [][]*dbselectv1.TableChange{{alters("v", one)}}
		switch len(apart) {
		case 0:
			orders[0] = nil
		case 1:
			if renames {
				orders = append(orders, []*dbselectv1.TableChange{rename, alters("named", apart[0])})
			}
		case 2:
			orders = append(orders, []*dbselectv1.TableChange{alters("v", apart[0]), alters("v", apart[1])}, []*dbselectv1.TableChange{alters("v", apart[1]), alters("v", apart[0])})
		}
		if renames {
			name = "named"
			for i := range orders {
				if len(orders[i]) == 0 || orders[i][0] != rename {
					orders[i] = append(orders[i], rename)
				}
			}
		}
		for i, changes := range orders {
			t.Run(fmt.Sprintf("type %v NULL %v set %v remove %v rename %v/%d", retypes, turns, sets, removes, renames, i), func(t *testing.T) {
				remake(t)
				stmts, err := db.PlanAlter(ctx, in, "edited", changes)
				if err != nil {
					t.Fatal(err)
				}
				plan := strings.Join(engine.Displays(stmts), "\n")
				if _, err := db.ApplyDDL(ctx, stmts); err != nil {
					t.Fatalf("%v\nby %s", err, plan)
				}
				var made string
				if err := db.db.QueryRowContext(ctx, "SHOW CREATE TABLE "+rel).Scan(&made); err != nil {
					t.Fatal(err)
				}
				if want := "\n   " + name + " " + dataType + value + null + "\n"; !strings.Contains(made, want) {
					t.Errorf("%s\nhas no%sby %s", made, want, plan)
				}
				r, err := db.Relation(ctx, in, "edited")
				if err != nil {
					t.Fatal(err)
				}
				if c := r.GetColumns()[1]; c.GetDefaultValue() != strings.TrimPrefix(value, " DEFAULT ") || c.GetNullable() != turns {
					t.Errorf("the column is read as %v", c)
				}
				var got string
				if err := db.db.QueryRowContext(ctx, "SELECT CAST("+name+" AS varchar) FROM "+rel).Scan(&got); err != nil || got != "1" {
					t.Errorf("the value is %q: %v", got, err)
				}
			})
		}
	}
}
