package files_test

import (
	"os"
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestDumpConvertsBack makes a server's tables in a new database of it out of its dump, and compares each with the
// table the dump was made of, by the server's own reading of the two.
func TestDumpConvertsBack(t *testing.T) {
	for _, s := range realServers {
		if !slices.Contains([]string{"PostgreSQL 18", "MySQL 8.4", "MariaDB 11.8"}, s.name) {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			raw := os.Getenv(s.env)
			if raw == "" {
				t.Skipf("%s is not set", s.env)
			}
			f := s.fill(t, raw)
			r := realDump{name: "converted.sql", args: append(slices.Clone(f.tool), dumped)}
			path, _ := r.make(t, dumpFolder(t, f.name), f.at, r.args)
			dump := openDump(t, path)
			schemas := []string{dumped}
			if f.release > 0 {
				schemas = []string{"public", "app"}
			}
			for _, schema := range schemas {
				t.Run(schema, func(t *testing.T) { f.convertsBack(t, dump, schema) })
			}
		})
	}
}

func (f filled) convertsBack(t *testing.T, dump engine.DumpFile, schema string) {
	const made = "open_dumps_made"
	live := f.live(t, schema)
	if f.release > 0 {
		f.sql(dumped, nil, "SET client_min_messages = error", "DROP SCHEMA IF EXISTS "+made+" CASCADE", "CREATE SCHEMA "+made)
	} else {
		f.sql("", nil, "DROP DATABASE IF EXISTS "+made, "CREATE DATABASE "+made)
		t.Cleanup(func() { f.sql("", nil, "DROP DATABASE IF EXISTS "+made) })
	}
	source, err := dump.(engine.ConvertedDump).ConvertSource(t.Context(), schema)
	if err != nil {
		t.Fatal(err)
	}
	target := live.DB.(engine.Converter)
	spec := convert.Spec{Exact: true}
	listed, err := source.SchemaDiagram(t.Context(), schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range listed.GetTables() {
		// No engine but PostgreSQL has a table of no column.
		if table.GetName() != "no_columns" {
			spec.Tables = append(spec.Tables, convert.TableSpec{Source: table.GetName()})
		}
	}
	plan, err := convert.NewPlan(t.Context(), convert.Source{DB: source, Schema: schema}, convert.Side{DB: target, Schema: made}, spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range plan.Tables {
		for _, why := range table.Problems {
			t.Errorf("%s: %s", table.Source, why)
		}
		for _, l := range table.Left {
			t.Logf("%s leaves %s %s: %s", table.Source, l.Kind, l.Name, l.Reason())
		}
	}
	out, err := plan.Run(t.Context(), func(int, convert.Stage, uint64) {}, nil)
	if err != nil || out.Err != nil {
		t.Fatal(err, out)
	}
	var specs []datacompare.Spec
	for _, m := range out.Tables {
		if m.Err != nil {
			t.Errorf("%s: %v", m.Table.Source, m.Err)
			continue
		}
		for _, l := range m.Left {
			t.Logf("%s left %s %s: %s", m.Table.Source, l.Kind, l.Name, l.Reason())
		}
		if m.Table.Source == "versioned" {
			// The server's diagram has no table that keeps its rows' history.
			continue
		}
		specs = append(specs, datacompare.Spec{Source: m.Table.Source, Target: m.Table.Target})
	}
	proof, err := out.Prove(t.Context(), func(int, uint64, uint64) {}, func(int, *convert.Proven) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range proof.Tables {
		if p != nil && !p.Same() {
			t.Errorf("%s is proved another: %v, %+v, %+v", plan.Tables[i].Source, p.Err, p.Result, p.Whole)
		}
	}
	compared, err := datacompare.NewPlan(t.Context(), live, datacompare.Side{DB: live.DB, Schema: made}, specs, true)
	if err != nil {
		t.Fatal(err)
	}
	for i, table := range compared.Tables {
		w, err := compared.CompareWhole(t.Context(), i, nil)
		if err != nil {
			t.Errorf("%s: %v", table.Target.Name, err)
		} else if !w.Same {
			t.Errorf("%s: %d rows of %d are not all the server's", table.Target.Name, w.Target, w.Source)
		}
		for _, c := range table.Columns {
			if c.Why != "" {
				t.Logf("%s: not compared: %s", table.Target.Name, c.Why)
			}
		}
	}
}
