package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func altersColumn(name string, b dbselectv1.AlterColumn_builder) *dbselectv1.TableChange {
	b.Name = proto.String(name)
	return dbselectv1.TableChange_builder{AlterColumn: b.Build()}.Build()
}

func renamesColumn(name, to string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String(name), NewName: proto.String(to)}.Build()}.Build()
}

// line is a column's line of SHOW CREATE TABLE.
func line(t *testing.T, db *DB, table, column string) string {
	t.Helper()
	made, err := db.made(t.Context(), "dbselect", table)
	if err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(made) {
		if l = strings.TrimSuffix(strings.TrimSpace(l), ","); strings.HasPrefix(l, quote(column)+" ") {
			return l
		}
	}
	return "no " + column
}

func send(t *testing.T, db *DB, statements ...string) {
	t.Helper()
	for _, st := range statements {
		if _, err := db.db.ExecContext(t.Context(), st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
}

// TestColumnEdits makes every set of edits to one column in one save, and each two of them as changes of their own in
// either order: what the table then has is what the edits say, and the rest of the column as it was.
func TestColumnEdits(t *testing.T) {
	t.Parallel()
	db := open(t, "")
	type column struct{ dataType, kind, value, rest string }
	said := func(name string, c column) string {
		words := []string{quote(name), c.dataType, c.kind, c.value, c.rest}
		return strings.Join(strings.Fields(strings.Join(words, " ")), " ")
	}
	columns := map[string]struct {
		was                      column
		retyped, turned, both    string
		set                      string
		keptDoesNotFit, noRemove bool
	}{
		"plain":           {was: column{"Int32", "", "", ""}, retyped: "Int64", turned: "Nullable(Int32)", both: "Nullable(Int64)", set: "9", noRemove: true},
		"with a default":  {was: column{"Int32", "DEFAULT", "1", "COMMENT 'c' CODEC(ZSTD(3)) TTL d + toIntervalYear(90)"}, retyped: "Int64", turned: "Nullable(Int32)", both: "Nullable(Int64)", set: "9"},
		"takes NULL":      {was: column{"Nullable(Int32)", "DEFAULT", "1", "COMMENT 'c'"}, retyped: "Int64", turned: "Int32", both: "Int64", set: "9"},
		"NULL alone":      {was: column{"Nullable(Int32)", "", "", ""}, retyped: "String", turned: "Int32", both: "String", set: "9", noRemove: true},
		"low cardinality": {was: column{"LowCardinality(String)", "DEFAULT", "'x'", "COMMENT 'c'"}, retyped: "String", turned: "LowCardinality(Nullable(String))", both: "Nullable(String)", set: "'y'"},
		"another default": {was: column{"String", "DEFAULT", "'x'", ""}, retyped: "Int32", turned: "Nullable(String)", both: "Nullable(Int32)", set: "9", keptDoesNotFit: true},
		"ephemeral":       {was: column{"Int32", "EPHEMERAL", "1", "COMMENT 'c'"}, retyped: "Int64", turned: "Nullable(Int32)", both: "Nullable(Int64)", set: "9"},
		"materialized":    {was: column{"Int32", "MATERIALIZED", "id + 1", "CODEC(ZSTD(2))"}, retyped: "Int64", turned: "Nullable(Int32)", both: "Nullable(Int64)", set: "9", noRemove: true},
	}
	for name, c := range columns {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			table := "edits_" + strings.ReplaceAll(strings.ToLower(name), " ", "_")
			t.Cleanup(func() { _, _ = db.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TABLE IF EXISTS "+table) })
			for bits := 1; bits < 32; bits++ {
				retypes, turns, sets, removes, renames := bits&1 > 0, bits&2 > 0, bits&4 > 0, bits&8 > 0, bits&16 > 0
				if sets && removes || removes && c.noRemove {
					continue
				}
				want, now := c.was, "v"
				var one dbselectv1.AlterColumn_builder
				var apart []*dbselectv1.TableChange
				add := func(b dbselectv1.AlterColumn_builder) { apart = append(apart, altersColumn("v", b)) }
				if retypes {
					one.DataType = &c.retyped
					add(dbselectv1.AlterColumn_builder{DataType: &c.retyped})
					want.dataType = c.retyped
					if nullable(c.was.dataType) {
						want.dataType = withNull(c.retyped, true)
					}
				}
				if turns {
					one.Nullable = proto.Bool(!nullable(c.was.dataType))
					add(dbselectv1.AlterColumn_builder{Nullable: one.Nullable})
					want.dataType = c.turned
					if retypes {
						want.dataType = c.both
					}
				}
				if sets {
					one.DefaultValue = &c.set
					add(dbselectv1.AlterColumn_builder{DefaultValue: &c.set})
					want.value = c.set
					if want.kind != "EPHEMERAL" {
						want.kind = "DEFAULT"
					}
				}
				if removes {
					one.DefaultValue = proto.String("")
					add(dbselectv1.AlterColumn_builder{DefaultValue: one.DefaultValue})
					want.kind, want.value = "", ""
					if c.was.kind == "EPHEMERAL" {
						want.kind, want.value = "EPHEMERAL", "defaultValueOfTypeName('"+want.dataType+"')"
					}
				}
				alone := len(apart)
				var orders [][]*dbselectv1.TableChange
				if alone > 0 {
					orders = append(orders, []*dbselectv1.TableChange{altersColumn("v", one)})
				}
				if alone == 2 {
					orders = append(orders, apart, []*dbselectv1.TableChange{apart[1], apart[0]})
				}
				if renames {
					now = "named"
					if alone == 0 {
						orders = append(orders, nil)
					}
					if alone == 1 {
						after := proto.CloneOf(apart[0])
						after.GetAlterColumn().SetName(now)
						orders = append(orders, []*dbselectv1.TableChange{after})
					}
					for i := range orders {
						if len(orders[i]) > 0 && orders[i][0].GetAlterColumn().GetName() == now {
							orders[i] = append([]*dbselectv1.TableChange{renamesColumn("v", now)}, orders[i]...)
							continue
						}
						orders[i] = append(orders[i][:len(orders[i]):len(orders[i])], renamesColumn("v", now))
					}
				}
				if c.was.kind == "EPHEMERAL" && removes && alone == 2 {
					// The default it is left with is of the type it had.
					orders = orders[:2]
				}
				for i, changes := range orders {
					t.Run(fmt.Sprintf("type %v NULL %v set %v remove %v rename %v/%d", retypes, turns, sets, removes, renames, i), func(t *testing.T) {
						send(t, db,
							"DROP TABLE IF EXISTS "+table,
							"CREATE TABLE "+table+" (id UInt32, d Date, "+said("v", c.was)+") ENGINE = MergeTree ORDER BY id",
							"INSERT INTO "+table+" (id, d) VALUES (1, '2026-01-01')")
						value := "1"
						if c.was.kind != "MATERIALIZED" && c.was.kind != "EPHEMERAL" {
							send(t, db, "INSERT INTO "+table+" (id, d, v) VALUES (2, '2026-01-01', '12')", "ALTER TABLE "+table+" DELETE WHERE id = 1 SETTINGS mutations_sync = 1")
							value = "12"
						}
						stmts, err := db.PlanAlter(t.Context(), "dbselect", table, changes)
						if err != nil {
							t.Fatal(err)
						}
						plan := strings.Join(engine.Displays(stmts), "\n")
						_, err = db.ApplyDDL(t.Context(), stmts)
						if c.keptDoesNotFit && retypes && (i == 1 || alone == 1) {
							// The old default is no value of the new type: refused, and the column as it was.
							left := "v"
							if renames && i == 1 && alone == 1 {
								left = now
							}
							if want := said(left, c.was); err == nil || line(t, db, table, left) != want {
								t.Errorf("taken, %v: %s\nby %s", err, line(t, db, table, left), plan)
							}
							return
						}
						if err != nil {
							t.Fatalf("%v\nby %s", err, plan)
						}
						if got := line(t, db, table, now); got != said(now, want) {
							t.Errorf("got  %s\nwant %s\nby %s", got, said(now, want), plan)
						}
						if c.was.kind != "EPHEMERAL" {
							if c.was.kind == "MATERIALIZED" {
								value = "2"
							}
							if n := count(t, db, table, ""); n != 1 {
								t.Errorf("%d rows", n)
							}
							var got string
							if err := db.db.QueryRowContext(t.Context(), "SELECT toString("+now+") FROM "+table).Scan(&got); err != nil || got != value {
								t.Errorf("the value is %q, not %q: %v\nby %s", got, value, err, plan)
							}
						} else if want.kind == "" {
							t.Errorf("a value only an INSERT sees became a column of its own")
						}
					})
				}
			}
		})
	}
}

// TestRetype changes the type of a column whose value the new type holds or does not.
func TestRetype(t *testing.T) {
	t.Parallel()
	db := open(t, "")
	t.Cleanup(func() { _, _ = db.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TABLE IF EXISTS retyped") })
	for name, tt := range map[string]struct {
		from, value, to string
		// want is the value after the change, empty where it is refused.
		want string
	}{
		"text that is no number":          {"String", "'abc'", "Int32", ""},
		"text that is one":                {"String", "'12'", "Int32", "12"},
		"a number out of range":           {"Int32", "300", "UInt8", ""},
		"a number in range":               {"Int32", "200", "UInt8", "200"},
		"a negative number":               {"Int32", "-1", "UInt32", ""},
		"an alias of a type":              {"Int64", "3000000000", "INT", ""},
		"a wider number":                  {"Int32", "-5", "Int64", "-5"},
		"a fraction":                      {"Float64", "1.5", "Int32", ""},
		"a float":                         {"Float64", "1.1", "Float32", "1.1"},
		"a decimal":                       {"Decimal(18, 4)", "1.2567", "Decimal(18, 2)", "1.25"},
		"a decimal out of range":          {"Decimal(18, 4)", "12345678901", "Decimal(9, 2)", ""},
		"a day before the type's first":   {"Date32", "'1900-01-01'", "Date", ""},
		"a day":                           {"Date32", "'2026-01-01'", "Date", "2026-01-01"},
		"a moment past the type's last":   {"DateTime64(3, 'UTC')", "'2200-01-01 10:00:00.5'", "DateTime('UTC')", ""},
		"a moment":                        {"DateTime64(3, 'UTC')", "'2026-01-01 10:00:00.5'", "DateTime('UTC')", "2026-01-01 10:00:00"},
		"a moment's day":                  {"DateTime('UTC')", "'2026-01-01 10:00:00'", "Date", "2026-01-01"},
		"an old day written as text":      {"String", "'1900-01-01'", "Date", ""},
		"a label that goes":               {"Enum8('a' = 1, 'b' = 2)", "'b'", "Enum8('a' = 1)", ""},
		"a label nothing has":             {"Enum8('a' = 1, 'b' = 2)", "'a'", "Enum8('a' = 1)", "a"},
		"a label added":                   {"Enum8('a' = 1)", "'a'", "Enum8('a' = 1, 'b' = 2)", "a"},
		"a label by another name":         {"Enum8('a' = 1)", "'a'", "Enum8('b' = 1)", "b"},
		"text that is no label":           {"String", "'c'", "Enum8('a' = 1)", ""},
		"text that is a label":            {"String", "'a'", "LowCardinality(String)", "a"},
		"NULL":                            {"Nullable(Int32)", "NULL", "Int32 NOT NULL", ""},
		"a value of a column of NULL":     {"Nullable(String)", "'7'", "Int32 NOT NULL", "7"},
		"NULL that stays":                 {"Nullable(String)", "NULL", "Int32", "NULL"},
		"a low cardinality":               {"LowCardinality(Nullable(String))", "'7'", "Int32", "7"},
		"a number out of range within":    {"Array(Int32)", "[1, 300]", "Array(UInt8)", ""},
		"numbers within":                  {"Array(Int32)", "[1, 200]", "Array(UInt8)", "[1,200]"},
		"numbers within that become text": {"Array(Int32)", "[1, 300]", "Array(String)", "['1','300']"},
		"a label within":                  {"Array(Enum8('a' = 1, 'b' = 2))", "['b']", "Array(Enum8('a' = 1))", ""},
		"a map":                           {"Map(String, Int32)", "map('a', 300)", "Map(String, UInt8)", ""},
		"text too long":                   {"String", "'abcde'", "FixedString(4)", ""},
		"text that is no JSON":            {"String", "'abc'", "JSON", ""},
		"text that is JSON":               {"String", `'{"a":1}'`, "JSON", `{"a":1}`},
		"a type typed with its NULL":      {"Int32", "5", "Nullable(Int64)", "5"},
	} {
		t.Run(name, func(t *testing.T) {
			send(t, db, "DROP TABLE IF EXISTS retyped",
				"CREATE TABLE retyped (id UInt32, v "+tt.from+") ENGINE = MergeTree ORDER BY id",
				"INSERT INTO retyped VALUES (1, "+tt.value+")")
			was := line(t, db, "retyped", "v")
			value := func() string {
				var got string
				if err := db.db.QueryRowContext(t.Context(), "SELECT ifNull(toString(v), 'NULL') FROM retyped").Scan(&got); err != nil {
					t.Errorf("the table can't be read: %v", err)
				}
				return got
			}
			before := value()
			_, err := alter(t.Context(), db, "retyped", altersColumn("v", dbselectv1.AlterColumn_builder{DataType: &tt.to}))
			if tt.want == "" {
				if err == nil || db.Describe(err) == nil || line(t, db, "retyped", "v") != was || value() != before {
					t.Errorf("%v, and the table has %s of %s", err, line(t, db, "retyped", "v"), value())
				}
				return
			}
			if err != nil || value() != tt.want {
				t.Errorf("%q, %v", value(), err)
			}
			if name == "a type typed with its NULL" && !strings.Contains(line(t, db, "retyped", "v"), tt.to) {
				t.Errorf("the type is %s", line(t, db, "retyped", "v"))
			}
		})
	}
}

// TestOldPartsKept changes the default of a column that was added after the rows were written: they have its default only
// as they are read, and keep what they show.
func TestOldPartsKept(t *testing.T) {
	t.Parallel()
	db := open(t, "")
	t.Cleanup(func() { _, _ = db.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TABLE IF EXISTS old_parts") })
	for name, tt := range map[string]struct {
		declared string
		change   dbselectv1.AlterColumn_builder
		want     string
	}{
		"a default dropped":               {"String DEFAULT 'active'", dbselectv1.AlterColumn_builder{DefaultValue: proto.String("")}, "active"},
		"a default changed":               {"String DEFAULT 'active'", dbselectv1.AlterColumn_builder{DefaultValue: proto.String("'new'")}, "active"},
		"a default given to NULL":         {"Nullable(Int32)", dbselectv1.AlterColumn_builder{DefaultValue: proto.String("5")}, "NULL"},
		"a default given":                 {"Int32", dbselectv1.AlterColumn_builder{DefaultValue: proto.String("5")}, "0"},
		"a type and its default changed":  {"Int32 DEFAULT 1", dbselectv1.AlterColumn_builder{DataType: proto.String("String"), DefaultValue: proto.String("'n'")}, "1"},
		"a type without a default":        {"Int32", dbselectv1.AlterColumn_builder{DataType: proto.String("String")}, "0"},
		"a type, and the default dropped": {"Int32 DEFAULT 1", dbselectv1.AlterColumn_builder{DataType: proto.String("String"), DefaultValue: proto.String("")}, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			send(t, db, "DROP TABLE IF EXISTS old_parts",
				"CREATE TABLE old_parts (id UInt32) ENGINE = MergeTree ORDER BY id",
				"INSERT INTO old_parts VALUES (1)",
				"ALTER TABLE old_parts ADD COLUMN v "+tt.declared)
			change := altersColumn("v", tt.change)
			if _, err := alter(t.Context(), db, "old_parts", change); err != nil {
				t.Fatal(err)
			}
			var got string
			if err := db.db.QueryRowContext(t.Context(), "SELECT ifNull(toString(v), 'NULL') FROM old_parts").Scan(&got); err != nil || got != tt.want {
				t.Errorf("the old row has %q: %v", got, err)
			}
		})
	}
}

// TestAlterTaken has an ALTER whose wait ends after ClickHouse took it.
func TestAlterTaken(t *testing.T) {
	t.Parallel()
	// The login reads system.parts_columns, and may stop merges.
	db := openAs(t, "", "dbselect_admin", false)
	t.Cleanup(func() { _, _ = db.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TABLE IF EXISTS taken") })
	make := func(t *testing.T) {
		send(t, db, "DROP TABLE IF EXISTS taken",
			"CREATE TABLE taken (id UInt32, v String DEFAULT 'x') ENGINE = MergeTree ORDER BY id",
			"INSERT INTO taken VALUES (1, '12'), (2, 'abc')")
	}
	t.Run("the rows are rewritten past the time limit", func(t *testing.T) {
		make(t)
		send(t, db, "ALTER TABLE taken DELETE WHERE id = 2 SETTINGS mutations_sync = 1")
		send(t, db, "SYSTEM STOP MERGES dbselect.taken")
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		retypes := altersColumn("v", dbselectv1.AlterColumn_builder{DataType: proto.String("Int32"), DefaultValue: proto.String("0")})
		applied, err := alter(ctx, db, "taken", retypes)
		if got := line(t, db, "taken", "v"); err != nil || got != "`v` Int32 DEFAULT 0" {
			t.Errorf("%d applied, %v, and the table has %s", applied, err, got)
		}
		send(t, db, "SYSTEM START MERGES dbselect.taken")
	})
	t.Run("a statement after it does not run", func(t *testing.T) {
		make(t)
		send(t, db, "ALTER TABLE taken DELETE WHERE id = 2 SETTINGS mutations_sync = 1")
		send(t, db, "SYSTEM STOP MERGES dbselect.taken")
		stmts := []engine.Statement{
			engine.DDL("ALTER TABLE `dbselect`.`taken` MODIFY COLUMN `v` Int32 DEFAULT 0"),
			engine.DDL("ALTER TABLE `dbselect`.`taken` RENAME COLUMN `v` TO `w`"),
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if applied, err := db.ApplyDDL(ctx, stmts); applied != 1 || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%d applied: %v", applied, err)
		}
		send(t, db, "SYSTEM START MERGES dbselect.taken")
	})
	t.Run("rows that do not convert", func(t *testing.T) {
		make(t)
		// A row written after the check is as one the check did not see.
		applied, err := db.ApplyDDL(t.Context(), []engine.Statement{engine.DDL("ALTER TABLE `dbselect`.`taken` MODIFY COLUMN `v` Int32 DEFAULT 0")})
		const back = "ALTER TABLE `dbselect`.`taken` MODIFY COLUMN `v` String DEFAULT 'x';"
		if applied != 1 || err == nil || !strings.Contains(db.Describe(err).GetMessage(), back) {
			t.Fatalf("%d applied: %v", applied, err)
		}
		send(t, db, strings.TrimSuffix(back, ";"))
		if n := count(t, db, "taken", "v = 'abc'"); n != 1 {
			t.Errorf("%d rows after the column was put back", n)
		}
	})
}
