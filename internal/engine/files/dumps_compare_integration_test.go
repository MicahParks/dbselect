package files_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/mysql"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
)

// TestDumpCompare compares a dump's tables with those of the server it is of, finds no difference, and puts back from
// the dump what is then deleted from the server and changed in it.
func TestDumpCompare(t *testing.T) {
	for _, s := range realServers {
		if !slices.Contains([]string{"PostgreSQL 18", "PostgreSQL 14", "MySQL 8.4", "MariaDB 11.8"}, s.name) {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(s.env)
			if raw == "" {
				t.Skipf("%s is not set", s.env)
			}
			f := s.fill(t, raw)
			folder := dumpFolder(t, f.name)
			args := append(slices.Clone(f.tool), dumped)
			dumps := []realDump{{name: "compared.sql"}}
			if f.release > 0 {
				dumps = append(dumps, realDump{name: "compared.dump", args: []string{"-Fc"}, seekable: true})
			}
			for _, r := range dumps {
				path, content := r.make(t, folder, f.at, append(slices.Clone(args), r.args...))
				t.Run(r.name, func(t *testing.T) { f.compares(t, path) })
				if r.name == "compared.sql" {
					t.Run("cut", func(t *testing.T) { f.comparesCut(t, filepath.Join(folder, "cut.sql"), content) })
				}
			}
		})
	}
}

// live is the server as the target of a compare.
func (f filled) live(t *testing.T, schema string) datacompare.Side {
	t.Helper()
	at := *f.base
	at.Path = "/" + dumped
	var driver engine.Driver = postgres.Driver{}
	if f.release == 0 {
		driver = mysql.Driver{}
	}
	return datacompare.Side{DB: enginetest.OpenURL(t, driver, at.String()).(engine.DataSource), Schema: schema}
}

// sideOf is a schema of a dump as the source of a compare.
func sideOf(dump engine.DumpFile, schema string) datacompare.Side {
	return datacompare.Side{DB: dump.(engine.SchemaSource).InSchema(schema), Schema: schema}
}

func compare(t *testing.T, source, target datacompare.Side, specs ...datacompare.Spec) *datacompare.Result {
	t.Helper()
	plan, err := datacompare.NewPlan(t.Context(), source, target, specs, len(specs) > 0)
	if err != nil {
		t.Fatal(err)
	}
	r, err := plan.Compare(t.Context(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// notCompared are the columns of the fixture's that a compare with the dump leaves out.
func (f filled) notCompared() []string {
	computed := []string{"made.label", "made.total"}
	if f.release > 0 {
		// An identity made GENERATED ALWAYS.
		computed = append(computed, "orders.id")
		if f.release >= 18 {
			computed = append(computed, "made_virtual.twice")
		}
		return computed
	}
	for _, name := range strings.Fields("any_shape area areas piece pieces shapes spot spots") {
		computed = append(computed, "everything."+name)
	}
	if f.maria {
		return append(computed, "only_here.address", "only_here.short", "vectors.v")
	}
	return append(computed, "only_here.located")
}

// unreadable are values no compare with a file has a form for, by the rows of the table everything that have them:
// each row is counted as not compared, and never as a difference.
func (f filled) unreadable() []string {
	if f.release > 0 {
		return []string{"exact NaN", "exact Infinity", "exact -Infinity", "day 5874897-12-31"}
	}
	return []string{"day 0000-00-00", "day 2026-02-00"}
}

// alike fails for any difference between a dump's table and the server's.
func (f filled) alike(t *testing.T, r *datacompare.TableResult) {
	t.Helper()
	name := r.Table.Target.Name
	if r.Err != nil || r.Count(datacompare.Insert)+r.Count(datacompare.Update)+r.Count(datacompare.Delete)+r.Repeated != 0 {
		t.Errorf("%s: %d rows to insert, %d to update, %d to delete, %d keys repeated, error %v",
			name, r.Count(datacompare.Insert), r.Count(datacompare.Update), r.Count(datacompare.Delete), r.Repeated, r.Err)
	}
	var skipped, want []string
	for _, skip := range r.Skips {
		skipped = append(skipped, skip.Column+" "+skip.Value.Text)
	}
	if name == "everything" {
		want = f.unreadable()
	}
	if !slices.Equal(skipped, want) || r.Skipped != uint64(len(want)) {
		t.Errorf("%s: the values not compared are %q, want %q", name, skipped, want)
	}
	for _, row := range r.Shown(datacompare.Update) {
		for _, c := range row.Changed {
			t.Errorf("%s, row %s, column %s: %.80q, the server has %.80q", name, row.Target[0].Text, r.Table.Compared()[c].Target.Name, row.Source[c].Text, row.Target[c].Text)
		}
	}
}

func (f filled) compares(t *testing.T, path string) {
	dump := openDump(t, path)
	var schemas []string
	for _, table := range readDump(t, dump).GetTables() {
		if !slices.Contains(schemas, table.GetSchema()) {
			schemas = append(schemas, table.GetSchema())
		}
	}
	var left []string
	compared := 0
	for _, schema := range schemas {
		source, target := sideOf(dump, schema), f.live(t, schema)
		var specs []datacompare.Spec
		for _, r := range compare(t, source, target).Tables {
			if r.Table.Target == nil {
				if r.Table.Source.Name != "versioned" {
					t.Errorf("%s.%s is in the dump alone", schema, r.Table.Source.Name)
				}
				continue
			}
			name := r.Table.Target.Name
			if r.Table.Source == nil {
				t.Errorf("%s.%s is on the server alone", schema, name)
				continue
			}
			for _, c := range r.Table.Columns {
				if c.Why != "" {
					left = append(left, name+"."+c.Target.Name)
				}
			}
			switch {
			case r.Table.NoKey:
				// Any column of these names one row.
				at := slices.IndexFunc(r.Table.Columns, func(c datacompare.Column) bool { return c.Why == "" })
				specs = append(specs, datacompare.Spec{Source: r.Table.Source.Name, Target: name, Key: []string{r.Table.Columns[at].Target.Name}})
			case r.Table.Why != "":
				if name != "no_columns" {
					t.Errorf("%s.%s is not compared: %s", schema, name, r.Table.Why)
				}
			default:
				f.alike(t, r)
				compared++
				// An archive's rows are counted as they are read.
				for _, table := range dump.Dump().GetTables() {
					if table.GetSchema() == schema && writtenName(table) == name && table.GetRows() != r.Same+r.Skipped {
						t.Errorf("%s.%s: %d rows are alike of %d", schema, name, r.Same, table.GetRows())
					}
				}
			}
		}
		if len(specs) == 0 {
			continue
		}
		for _, r := range compare(t, source, target, specs...).Tables {
			f.alike(t, r)
			compared++
		}
	}
	want := f.notCompared()
	slices.Sort(want)
	slices.Sort(left)
	if !slices.Equal(left, want) {
		t.Errorf("the columns not compared are\n%q, want\n%q", left, want)
	}
	t.Logf("%d tables compared", compared)

	schema, off := "app", "SET session_replication_role = replica"
	if f.release == 0 {
		schema, off = dumped, "SET FOREIGN_KEY_CHECKS = 0"
	}
	for name, tt := range map[string]struct {
		table           string
		change          []string
		inserts, update uint64
	}{
		"customers":             {"customers", []string{"DELETE FROM %s WHERE id IN (2, 3)", "UPDATE %s SET name = 'Another' WHERE id = 1"}, 2, 1},
		"a table of every type": {"everything", []string{"DELETE FROM %s WHERE id IN (2, 8)", "UPDATE %s SET whole = 9, long_text = 'changed' WHERE id = 7"}, 2, 1},
		"every value":           {"texts", []string{"DELETE FROM %s WHERE id <> 9", "UPDATE %s SET value = '' WHERE id = 9"}, 27, 1},
		"every byte":            {"bytes", []string{"DELETE FROM %s"}, 260, 0},
	} {
		if f.release == 0 && tt.table == "everything" {
			tt.change = []string{"DELETE FROM %s WHERE id IN (2, 4)", "UPDATE %s SET whole = 9, some_text = 'changed' WHERE id = 1"}
		}
		if f.release == 0 && tt.table == "texts" {
			tt.inserts = 26
		}
		if f.release == 0 && tt.table == "bytes" {
			tt.inserts = 261
		}
		t.Run(name, func(t *testing.T) {
			before := f.table(t, schema, tt.table)
			statements := []string{off}
			for _, change := range tt.change {
				statements = append(statements, fmt.Sprintf(change, schema+"."+tt.table))
			}
			f.sql(dumped, nil, statements...)
			spec := datacompare.Spec{Source: tt.table, Target: tt.table}
			result := compare(t, sideOf(dump, schema), f.live(t, schema), spec)
			r := result.Tables[0]
			if r.Err != nil || r.Count(datacompare.Insert) != tt.inserts || r.Count(datacompare.Update) != tt.update || r.Count(datacompare.Delete) != 0 {
				t.Fatalf("%d rows to insert, %d to update, and %d to delete, error %v", r.Count(datacompare.Insert), r.Count(datacompare.Update), r.Count(datacompare.Delete), r.Err)
			}
			selection := datacompare.TableSelection{}
			for _, kind := range []datacompare.Kind{datacompare.Insert, datacompare.Update} {
				selection.Picks[kind] = datacompare.Pick{All: true, Rows: r.Count(kind)}
			}
			if _, err := result.Sync(t.Context(), datacompare.Selection{Tables: []datacompare.TableSelection{selection}}, nil); err != nil {
				t.Fatal(err)
			}
			var keep []string
			for _, c := range r.Table.Compared() {
				keep = append(keep, c.Target.Name)
			}
			after := f.table(t, schema, tt.table)
			if was, is := before.sorted(keep), after.sorted(keep); !slices.Equal(was, is) {
				for i := range min(len(was), len(is)) {
					w, g := strings.Split(string(was[i]), cellEnd), strings.Split(string(is[i]), cellEnd)
					for j, name := range keep {
						// A sync writes 1.10 as 1.1, the same number, which a numeric of no scale keeps as it is written.
						if w[j] != g[j] && (name != "exact" || !sameNumber(w[j], g[j])) {
							t.Errorf("row %.20q, column %s: it was %.200q, and is %.200q", w[0], name, w[j], g[j])
						}
					}
				}
				if len(was) != len(is) {
					t.Errorf("%d rows were there, and %d are", len(was), len(is))
				}
			}
		})
	}
}

// table is one of the server's as it is now.
func (f filled) table(t *testing.T, schema, name string) serverTable {
	t.Helper()
	at := *f.base
	at.Path = "/" + dumped
	var driver engine.Driver = postgres.Driver{}
	if f.release == 0 {
		driver = mysql.Driver{}
	}
	result, _, err := enginetest.OpenURL(t, driver, at.String()).Rows(t.Context(), engine.RowsParams{Schema: schema, Name: name, Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	out := serverTable{schema: schema, name: name, rows: result.GetRows()}
	for _, c := range result.GetColumns() {
		out.columns = append(out.columns, c.GetName())
	}
	return out
}

// comparesCut compares what a dump cut short in the table many has with the server.
func (f filled) comparesCut(t *testing.T, path string, content []byte) {
	start, schema := "COPY app.many ", "app"
	if f.release == 0 {
		start, schema = "INSERT INTO `many` ", dumped
	}
	i := bytes.Index(content, []byte(start))
	writeFile(t, path, content[:i+100_000])
	dump := openDump(t, path)
	states := map[string]dbselectv1.DumpTableState{}
	for _, table := range readDump(t, dump).GetTables() {
		if table.GetSchema() == schema {
			states[writtenName(table)] = table.GetState()
		}
	}
	if states["customers"] != dbselectv1.DumpTableState_DUMP_TABLE_STATE_WHOLE || states["many"] != stateCut || states["texts"] != stateMissing && f.release > 0 {
		t.Fatalf("the tables are %v", states)
	}
	for _, r := range compare(t, sideOf(dump, schema), f.live(t, schema)).Tables {
		if r.Table.Target == nil || r.Table.Source == nil || r.Table.Why != "" {
			continue
		}
		name := r.Table.Target.Name
		if state := states[name]; state == stateCut || state == stateMissing {
			if r.Err == nil || !strings.Contains(r.Err.Error(), "cut short") {
				t.Errorf("the compare of %s, which is %s, fails with %v", name, state, r.Err)
			}
			continue
		}
		f.alike(t, r)
	}
}
