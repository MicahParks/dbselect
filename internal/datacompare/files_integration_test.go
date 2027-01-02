package datacompare_test

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
)

// opened opens CSV files, each named and written as it is given.
func opened(t *testing.T, named ...string) datacompare.Side {
	t.Helper()
	var all []*dbselectv1.DataFile
	folder := t.TempDir()
	for i := 0; i < len(named); i += 2 {
		path := filepath.Join(folder, named[i]+".csv")
		if err := os.WriteFile(path, []byte(named[i+1]), 0o600); err != nil {
			t.Fatal(err)
		}
		all = append(all, dbselectv1.DataFile_builder{Path: &path}.Build())
	}
	db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: all})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return datacompare.Side{DB: db.(engine.DataSource), Schema: "main"}
}

func compareSides(t *testing.T, source, target datacompare.Side, spec datacompare.Spec) *datacompare.Result {
	t.Helper()
	plan, err := datacompare.NewPlan(t.Context(), source, target, []datacompare.Spec{spec}, true)
	if err != nil {
		t.Fatal(err)
	}
	return compared(t, plan)
}

// written is a value as a file has it for a column of the target's.
func (s server) written(f field, value string) string {
	typed := s.typed(f.kind)
	switch {
	case value == null:
		return ""
	case f.kind == "blob", f.kind == "uuid" && typed == "binary(16)":
		value = `\x` + strings.ReplaceAll(value, "-", "")
	case f.kind == "boolean" && (typed == "tinyint(1)" || typed == "NUMBER(1)"):
		value = map[string]string{"true": "1", "false": "0"}[value]
	}
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

// TestFileAndTable plants differences between a CSV file, its rows in no order, and a table of every type an engine
// has, finds exactly those, syncs the table from the file, and finds none left.
func TestFileAndTable(t *testing.T) {
	t.Parallel()
	for _, to := range servers {
		t.Run(to.name, func(t *testing.T) {
			if !to.set() {
				t.Skipf("%s is not set", to.env)
			}
			t.Parallel()
			turn(t, to)
			target := to.place(t, "f_"+to.name)
			random := rand.New(rand.NewPCG(3, uint64(len(to.name))))
			pick := func(f field) string {
				if random.IntN(8) == 0 {
					return null
				}
				return f.values[random.IntN(len(f.values))]
			}
			has := slices.DeleteFunc(slices.Clone(fields), func(f field) bool { return to.typed(f.kind) == "" })
			header := "id"
			for _, f := range has {
				header += "," + f.name + "_"
			}
			line := func(id string, r record) string {
				for _, f := range has {
					id += "," + to.written(f, r[f.name])
				}
				return id
			}
			// The file knows them by other names, which the columns' own case does not keep apart.
			header = strings.ToUpper(header)
			statements := []string{target.create("every", has)}
			var lines []string
			var planted counts
			rows := make([]record, 160)
			for id := range rows {
				planted[fate(id)]++
				rows[id] = record{}
				for _, f := range has {
					rows[id][f.name] = pick(f)
				}
				if fate(id) != datacompare.Delete {
					lines = append(lines, line(fmt.Sprint(id), rows[id]))
				}
				there := record{}
				for _, f := range has {
					there[f.name] = rows[id][f.name]
				}
				if fate(id) == datacompare.Update {
					f := has[(id/8*3+id%8-2)%len(has)]
					alike := func(a, b string) bool {
						return a == b || to.oracle() && (a == "" || a == null) && (b == "" || b == null)
					}
					for alike(there[f.name], rows[id][f.name]) {
						there[f.name] = pick(f)
					}
				}
				if fate(id) != datacompare.Insert {
					statements = append(statements, target.insert("every", has, id, there))
				}
			}
			// Rows no compare can tell, each with one of the table's that is no difference then.
			empty := record{}
			for _, f := range has {
				empty[f.name] = null
			}
			for _, id := range []int{1000, 1001, 1002} {
				statements = append(statements, target.insert("every", has, id, empty))
			}
			dec := slices.IndexFunc(has, func(f field) bool { return f.name == "dec" })
			refused := strings.Split(line("1001", empty), ",")
			refused[dec+1] = "abc"
			odd := []string{line("1000", empty), line("1000", empty), strings.Join(refused, ","), "1002,1"}
			target.run(t, statements...)
			random.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })

			spec := datacompare.Spec{Source: "rows", Target: target.fold("every")}
			side := datacompare.Side{DB: target.db, Schema: target.schema}
			r := compareSides(t, opened(t, "rows", header+"\n"+strings.Join(append(slices.Clone(lines), odd...), "\n")+"\n"), side, spec).Tables[0]
			if got := tally(t, r); got != planted || r.Repeated != 1 || r.Skipped != 2 || r.Unnamed != 0 {
				for _, row := range r.Shown(datacompare.Update) {
					var id int
					if _, _ = fmt.Sscan(row.Target[0].Text, &id); fate(id) != datacompare.Update || len(row.Changed) != 1 {
						logChanged(t, r, row)
					}
				}
				t.Fatalf("found %v, %d keys repeated and %d rows not compared (%+v); planted %v", got, r.Repeated, r.Skipped, r.Skips, planted)
			}
			first := len(lines) + 1
			repeat := r.Repeats[0]
			if repeat.SourceRows != 2 || repeat.TargetRows != 1 || repeat.Source[0].Number != uint64(first) || repeat.Source[1].Number != uint64(first+1) || repeat.Target[0].Values[0].Text != "1000" {
				t.Errorf("the repeated key is %+v", repeat)
			}
			if s := r.Skips[0]; s.Number != uint64(first+2) || s.Column != target.fold("dec_") || s.Value.Text != "abc" || s.Reason != "it is not a number" {
				t.Errorf("the value it cannot hold is %+v", s)
			}
			if s := r.Skips[1]; s.Number != uint64(first+3) || s.Column != "" || !strings.HasPrefix(s.Reason, "it has 2 fields") {
				t.Errorf("the row cut short is %+v", s)
			}

			clean := opened(t, "rows", header+"\n"+strings.Join(lines, "\n")+"\n")
			planted[datacompare.Delete] += 3
			result := compareSides(t, clean, side, spec)
			if got := tally(t, result.Tables[0]); got != planted {
				t.Fatalf("found %v, planted %v", got, planted)
			}
			synced, err := result.Sync(t.Context(), everything(result), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := synced.Tables[0]; got.Written != [3]uint64(planted[:3]) || got.New != 0 {
				t.Errorf("wrote %+v, planted %v", got, planted)
			}
			result = compareSides(t, clean, side, spec)
			if got := tally(t, result.Tables[0]); got != (counts{3: uint64(len(lines))}) {
				for _, row := range result.Tables[0].Shown(datacompare.Update) {
					logChanged(t, result.Tables[0], row)
				}
				t.Fatalf("after the sync, found %v", got)
			}
			// What the target holds is what the test's own literals say.
			reader, err := target.db.DataReader(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			for id, r := range rows {
				if fate(id) == datacompare.Delete {
					continue
				}
				where := fmt.Sprintf("id = %d", id)
				for _, f := range has {
					switch v := r[f.name]; {
					case to.oracle() && v == "" && (f.kind == "text" || f.kind == "blob"):
						where += " AND SYS.DBMS_LOB.GETLENGTH(" + f.name + "_) = 0"
					case v == null || (to.oracle() && v == ""):
						where += " AND " + f.name + "_ IS NULL"
					case !f.loose:
						where += " AND " + f.name + "_ = " + target.literal(f.kind, v)
					}
				}
				if target.countOn(t, reader, "SELECT COUNT(*) FROM "+target.table("every")+" WHERE "+where) != 1 {
					t.Errorf("the target does not hold row %d with %.300s", id, where)
				}
			}
		})
	}
}

// TestFileKeys reads a file in the order each engine sorts a key of each type.
func TestFileKeys(t *testing.T) {
	t.Parallel()
	keys := map[string][]string{
		// The numbers keep two keys apart in a collation that ignores case or accents.
		"varchar": {"a1", "B2", "é3", "É4", "日本5", "Z6", "7", "a b8", "aa9", "😀16", "-11", "_12", "0", "10", "9"},
		"decimal": {"-10.5", "-9.25", "-0.5", "0", "0.25", "1.5", "1.25", "9", "10", "-9.2", "99999999"},
		"double":  {"-1e10", "-2.5", "0", "0.1", "3", "1e100", "20"},
		"date":    {"1970-01-01", "1600-02-29", "2026-01-31", "9999-12-31"},
		"uuid":    {"00000000-0000-0000-0000-000000000001", "f47ac10b-58cc-4372-a567-0e02b2c3d479", "01000000-0000-4000-8000-000000000000", "a0000000-0000-4000-8000-00000000000b"},
	}
	for _, to := range servers {
		t.Run(to.name, func(t *testing.T) {
			if !to.set() {
				t.Skipf("%s is not set", to.env)
			}
			t.Parallel()
			turn(t, to)
			target := to.place(t, "g_"+to.name)
			var statements, named []string
			want := map[string]counts{}
			for kind, values := range keys {
				if to.oracle() {
					values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "" })
				}
				statements = append(statements, "CREATE TABLE "+target.table("by_"+kind)+" (k "+target.typed(kind)+" NOT NULL, n "+target.typed("int")+" NOT NULL, v "+target.typed("int")+")")
				lines := []string{"k,n,v"}
				for i, v := range values {
					for n := range 2 {
						// Of every three, one is only in the table, one only in the file, and one in both.
						if (i+n)%3 != 0 {
							lines = append(lines, target.written(field{kind: kind}, v)+fmt.Sprintf(",%d,%d", n, i))
						}
						if (i+n)%3 != 1 {
							statements = append(statements, fmt.Sprintf("INSERT INTO %s (k, n, v) VALUES (%s, %d, %d)", target.table("by_"+kind), target.literal(kind, v), n, i))
						}
						c := want[kind]
						c[[]int{2, 0, 3}[(i+n)%3]]++
						want[kind] = c
					}
				}
				slices.Reverse(lines[1:])
				named = append(named, kind, strings.Join(lines, "\n"))
			}
			target.run(t, statements...)
			source, side := opened(t, named...), datacompare.Side{DB: target.db, Schema: target.schema}
			for kind := range keys {
				spec := datacompare.Spec{Source: kind, Target: target.fold("by_" + kind), Key: []string{target.fold("k"), target.fold("n")}}
				for _, wanted := range []counts{want[kind], {3: want[kind][0] + want[kind][3]}} {
					r := compareSides(t, source, side, spec)
					if got := tally(t, r.Tables[0]); got != wanted || r.Tables[0].Skipped != 0 {
						t.Fatalf("%s: found %v and %+v, want %v", kind, got, r.Tables[0].Skips, wanted)
					}
					if wanted[datacompare.Insert] == 0 {
						break
					}
					if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
						t.Fatalf("%s: %v", kind, err)
					}
				}
			}
		})
	}
}

func shownRow(values []datacompare.Value) string {
	out := make([]string, len(values))
	for i, v := range values {
		switch {
		case v.Absent:
			out[i] = "none"
		case v.Null:
			out[i] = "NULL"
		default:
			out[i] = v.Text
		}
	}
	return strings.Join(out, "|")
}

func TestFileSync(t *testing.T) {
	target := server{name: "sqlite", engine: dbselectv1.Engine_ENGINE_SQLITE}.place(t, "sync")
	target.run(t, "CREATE TABLE stock (code text, qty integer, seen date)", "INSERT INTO stock VALUES ('a', 1, '2026-01-01'), ('b', 2, NULL), ('c', 3, NULL), ('c', 4, NULL), ('d', 5, NULL)")
	side := datacompare.Side{DB: target.db, Schema: "main"}
	source := opened(t, "stock", "code,qty,seen\nb,2,\na,1.0,2026-01-01\ne,x,\nf,7,\n,8,\nd,5,01/02/2026\n", "other", "code\na\n")
	spec := datacompare.Spec{Source: "stock", Target: "stock"}

	result := compareSides(t, source, side, spec)
	if r := result.Tables[0]; !r.Table.NoKey || r.Table.Why == "" {
		t.Errorf("a table and a file with no key: %q", r.Table.Why)
	}
	spec.Key = []string{"code"}
	result = compareSides(t, source, side, spec)
	r := result.Tables[0]
	if got := tally(t, r); got != (counts{1, 0, 0, 2}) || r.Repeated != 1 || r.Skipped != 3 || r.Unnamed != 1 {
		t.Fatalf("found %v, %+v, %+v", got, r.Repeats, r.Skips)
	}
	if repeat := r.Repeats[0]; repeat.SourceRows != 0 || repeat.TargetRows != 2 || shownRow(repeat.Target[1].Values) != "c|4|NULL" {
		t.Errorf("the table's repeated key is %+v", repeat)
	}
	var selected *datacompare.SelectionError
	if _, err := result.Sync(t.Context(), everything(result), nil); !errors.As(err, &selected) || !strings.Contains(err.Error(), "a key repeats") {
		t.Errorf("a sync of a key that repeats: %v", err)
	}
	target.run(t, "DELETE FROM stock WHERE qty = 4")
	result = compareSides(t, source, side, spec)
	if _, err := result.Sync(t.Context(), everything(result), nil); !errors.As(err, &selected) || !strings.Contains(err.Error(), "no key the table could hold") {
		t.Errorf("a sync of a file with a row no key names: %v", err)
	}
	spec.SourceWhere, spec.TargetWhere = "code IS NOT NULL -- all but one", "code <> 'd'"
	result = compareSides(t, source, side, spec)
	r = result.Tables[0]
	if got := tally(t, r); got != (counts{1, 0, 1, 2}) || r.Skipped != 2 {
		t.Fatalf("under conditions, found %v and %+v", got, r.Skips)
	}
	// A sync writes what was chosen, and none of the rows that were not compared.
	if _, err := result.Sync(t.Context(), datacompare.Selection{Tables: []datacompare.TableSelection{every(result, 0, datacompare.Insert)}}, nil); err != nil {
		t.Fatal(err)
	}
	if n := target.count(t, "SELECT count(*) FROM stock WHERE code = 'f' AND qty = 7"); n != 1 {
		t.Error("the row chosen was not written")
	}
	if n := target.count(t, "SELECT count(*) FROM stock"); n != 5 {
		t.Errorf("the table has %d rows", n)
	}

	opens, _ := source.DB.(*files.DB).OpenFiles()
	if err := os.WriteFile(opens[0].GetPath(), []byte("code,qty,seen\nb,3,\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := result.Sync(t.Context(), datacompare.Selection{Tables: []datacompare.TableSelection{every(result, 0, datacompare.Delete)}}, nil); err == nil || !strings.Contains(err.Error(), "since it was opened") {
		t.Errorf("a sync from a file that changed: %v", err)
	}
	if n := target.count(t, "SELECT count(*) FROM stock"); n != 5 {
		t.Errorf("a sync from a file that changed left %d rows", n)
	}
	plan, err := datacompare.NewPlan(t.Context(), source, side, []datacompare.Spec{spec}, true)
	if err == nil {
		var again *datacompare.Result
		if again, err = plan.Compare(t.Context(), nil, nil); err == nil {
			err = again.Tables[0].Err
		}
	}
	if err == nil || !strings.Contains(err.Error(), "since it was opened") {
		t.Errorf("a compare of a file that changed: %v", err)
	}

	var refused *datacompare.SpecError
	if _, err := datacompare.NewPlan(t.Context(), side, source, []datacompare.Spec{{Source: "stock", Target: "stock"}}, true); !errors.As(err, &refused) {
		t.Errorf("a file as the target of a table: %v", err)
	}
	if _, err := datacompare.NewPlan(t.Context(), source, side, []datacompare.Spec{{Source: "stock", Target: "stock", Whole: true, Rules: []datacompare.Rule{{Target: "qty", Numbers: new(0.5)}}}}, true); !errors.As(err, &refused) {
		t.Errorf("whole rows with a distance: %v", err)
	}
}

func TestTwoFiles(t *testing.T) {
	source := opened(t, "a", "id,name,price,note\n1,Ann,1.50,x\n2,Bob,2,\n3,Cy,3,\"\"\n4,Di\n5,Ed,5,e\n5,Ed,6,e\n7,Gus,1,g\n")
	target := opened(t, "b", "ID,price,full,note,more\n2,2.0,BOB,,m\n1,1.50,Ann,x,m\n3,3,Cy,,m\n4,,Di,,m\n5,5,Ed,e,m\n8,1,Hal,h,m\n")
	pair := []datacompare.ColumnPair{{Source: "name", Target: "full"}}
	tests := map[string]struct {
		spec     datacompare.Spec
		want     counts
		repeated uint64
	}{
		"as written": {
			spec: datacompare.Spec{Columns: pair, Key: []string{"ID"}}, want: counts{1, 3, 1, 1}, repeated: 1,
		},
		"by rules": {
			spec: datacompare.Spec{Columns: pair, Key: []string{"ID"}, Rules: []datacompare.Rule{{Target: "full", IgnoreCase: true}, {Target: "price", Numbers: new(0.0)}}},
			want: counts{1, 2, 1, 2}, repeated: 1,
		},
		"columns left out": {spec: datacompare.Spec{Columns: pair, Key: []string{"ID"}, Leave: []string{"note", "price", "full"}}, want: counts{1, 0, 1, 4}, repeated: 1},
		"whole rows":       {spec: datacompare.Spec{Whole: true, Leave: []string{"price", "note"}, Columns: pair}, want: counts{3, 0, 2, 4}},
		"some rows":        {spec: datacompare.Spec{Columns: pair, Key: []string{"ID"}, SourceWhere: "id < 2", TargetWhere: "id < 2"}, want: counts{0, 0, 0, 1}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.spec.Source, tt.spec.Target = "a", "b"
			result := compareSides(t, source, target, tt.spec)
			r := result.Tables[0]
			if got := tally(t, r); got != tt.want || r.Repeated != tt.repeated || r.Skipped != 0 {
				t.Fatalf("found %v, %d repeated; want %v, %d", got, r.Repeated, tt.want, tt.repeated)
			}
			for _, k := range []datacompare.Kind{datacompare.Insert, datacompare.Update, datacompare.Delete} {
				if uint64(len(r.Shown(k))) != r.Count(k) {
					t.Errorf("%d rows to %s are shown of %d", len(r.Shown(k)), k, r.Count(k))
				}
			}
			if _, err := result.Sync(t.Context(), everything(result), nil); !errors.Is(err, datacompare.ErrReadOnly) {
				t.Errorf("a sync into a file: %v", err)
			}
		})
	}
	r := compareSides(t, source, target, datacompare.Spec{Source: "a", Target: "b", Columns: pair, Key: []string{"ID"}}).Tables[0]
	for i, want := range map[int]string{0: "2|2|Bob|NULL to 2|2.0|BOB|NULL [1 2], 2 to 1", 1: "3|3|Cy| to 3|3|Cy|NULL [3], 3 to 3", 2: "4|none|Di|none to 4|NULL|Di|NULL [1 3], 4 to 4"} {
		d := r.Shown(datacompare.Update)[i]
		if got := fmt.Sprintf("%s to %s %v, %d to %d", shownRow(d.Source), shownRow(d.Target), d.Changed, d.Number, d.TargetNumber); got != want {
			t.Errorf("a row that differs is %s, want %s", got, want)
		}
	}
	if repeat := r.Repeats[0]; repeat.SourceRows != 2 || repeat.TargetRows != 1 || repeat.Source[1].Number != 6 || shownRow(repeat.Source[1].Values) != "5|6|Ed|e" {
		t.Errorf("the repeated key is %+v", repeat)
	}
	plan, err := datacompare.NewPlan(t.Context(), source, target, []datacompare.Spec{{Source: "a", Target: "b"}}, true)
	if err != nil || !plan.Tables[0].NoKey || !strings.HasPrefix(plan.Tables[0].Why, "a file has no key") {
		t.Errorf("two files with no key picked: %+v, %v", plan.Tables[0], err)
	}
	twice := opened(t, "c", "x\n1\n1\n1\n2\n", "d", "x\n1\n2\n")
	whole := compareSides(t, twice, twice, datacompare.Spec{Source: "c", Target: "d", Whole: true}).Tables[0]
	if got := tally(t, whole); got != (counts{2, 0, 0, 2}) || len(whole.Shown(datacompare.Insert)) != 1 || whole.Shown(datacompare.Insert)[0].Times != 2 {
		t.Errorf("a row there three times and once: %v, %+v", got, whole.Shown(datacompare.Insert))
	}
}

// report is what a report of a result's one pair writes, NULL apart from empty text.
func report(t *testing.T, r *datacompare.Result) (lines []string, found uint64, err error) {
	t.Helper()
	found, err = r.Report(t.Context(), 0, func(names []string) error {
		lines = append(lines, strings.Join(names, "|"))
		return nil
	}, func(values []datacompare.Value) error {
		lines = append(lines, shownRow(values))
		return nil
	})
	return lines, found, err
}

func TestReport(t *testing.T) {
	source := opened(t, "a", "id,name,price\n1,Ann,1.50\n2,Bob,2\n3,Cy,\"\"\n4,Di\n5,Ed,5\n5,Ed,6\n7,Gus,1\nx,Hal,1\n9,Ida,x\n")
	target := opened(t, "b", "id,name,price\n2,BOB,2.5\n1,Ann,1.50\n3,Cy,\n4,Di,\n5,Ed,5\n8,Hal,1\n")
	table := server{name: "sqlite", engine: dbselectv1.Engine_ENGINE_SQLITE}.place(t, "report")
	table.run(t, "CREATE TABLE b (id integer PRIMARY KEY, name text, price real)", "INSERT INTO b VALUES (1, 'Ann', 1.5), (2, 'BOB', 2.5), (3, 'Cy', NULL), (5, 'Ed', 5), (8, 'Hal', 1), (9, 'Ida', 1)")
	tests := map[string]struct {
		target datacompare.Side
		spec   datacompare.Spec
		want   []string
		found  uint64
	}{
		"two files by a key": {target: target, spec: datacompare.Spec{Key: []string{"id"}}, found: 8, want: []string{
			"difference|source row|target row|id|column|source value|target value|reason",
			"only in source|7|NULL|7|NULL|NULL|NULL|NULL",
			"only in source|8|NULL|x|NULL|NULL|NULL|NULL",
			"only in source|9|NULL|9|NULL|NULL|NULL|NULL",
			"different|2|1|2|name|Bob|BOB|NULL",
			"different|2|1|2|price|2|2.5|NULL",
			"different|3|3|3|price||NULL|NULL",
			"different|4|4|4|price|NULL|NULL|the source's row has no such field",
			"only in target|NULL|6|8|NULL|NULL|NULL|NULL",
			"repeated key|5|NULL|5|NULL|NULL|NULL|NULL",
			"repeated key|6|NULL|5|NULL|NULL|NULL|NULL",
			"repeated key|NULL|5|5|NULL|NULL|NULL|NULL",
		}},
		"two files by whole rows": {target: target, spec: datacompare.Spec{Whole: true, Leave: []string{"id", "price"}}, found: 5, want: []string{
			"difference|source row|target row|times|name|column|source value|target value|reason",
			"only in source|2|NULL|1|Bob|NULL|NULL|NULL|NULL",
			"only in source|6|NULL|1|Ed|NULL|NULL|NULL|NULL",
			"only in source|7|NULL|1|Gus|NULL|NULL|NULL|NULL",
			"only in source|9|NULL|1|Ida|NULL|NULL|NULL|NULL",
			"only in target|NULL|1|1|BOB|NULL|NULL|NULL|NULL",
		}},
		"a file and a table": {target: datacompare.Side{DB: table.db, Schema: "main"}, found: 8, want: []string{
			"difference|source row|target row|id|column|source value|target value|reason",
			"not compared|8|NULL|x|id|x|NULL|it is not a number",
			"different|2|NULL|2|name|Bob|BOB|NULL",
			"different|2|NULL|2|price|2|2.5|NULL",
			"not compared|3|NULL|3|price||NULL|it is not a float",
			"not compared|4|NULL|4|NULL|NULL|NULL|it has 2 fields where the file has 3 columns",
			"repeated key|5|NULL|5|NULL|NULL|NULL|NULL",
			"repeated key|6|NULL|5|NULL|NULL|NULL|NULL",
			"repeated key|NULL|NULL|5|NULL|NULL|NULL|NULL",
			"only in source|7|NULL|7|NULL|NULL|NULL|NULL",
			"only in target|NULL|NULL|8|NULL|NULL|NULL|NULL",
			"not compared|9|NULL|9|price|x|NULL|it is not a float",
		}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.spec.Source, tt.spec.Target = "a", "b"
			lines, found, err := report(t, compareSides(t, source, tt.target, tt.spec))
			if err != nil || found != tt.found || !slices.Equal(lines, tt.want) {
				t.Errorf("%d differences, %v:\n%s\nwant %d:\n%s", found, err, strings.Join(lines, "\n"), tt.found, strings.Join(tt.want, "\n"))
			}
		})
	}
	var refused *datacompare.SelectionError
	side := datacompare.Side{DB: table.db, Schema: "main"}
	if _, _, err := report(t, compareSides(t, side, side, datacompare.Spec{Source: "b", Target: "b"})); !errors.As(err, &refused) {
		t.Errorf("a report of two tables: %v", err)
	}
}

// TestLongReport writes more differences than a compare lists, of rows in another order on each side, a match that has
// the memory for few of them at a time.
func TestLongReport(t *testing.T) {
	const rows = 3 * datacompare.ShownRows
	var a, b, sql strings.Builder
	a.WriteString("id,v\n")
	b.WriteString("id,v\n")
	want := map[string]bool{}
	for _, i := range rand.New(rand.NewPCG(1, 2)).Perm(rows) {
		fmt.Fprintf(&a, "%d,%d\n", i, i)
	}
	for _, i := range rand.New(rand.NewPCG(3, 4)).Perm(rows) {
		fmt.Fprintf(&b, "%d,%d\n", i, -i-1)
		fmt.Fprintf(&sql, ",(%d,%d)", i, -i-1)
		want[fmt.Sprintf("different|%d|v|%d|%d", i, i, -i-1)] = true
	}
	table := server{name: "sqlite", engine: dbselectv1.Engine_ENGINE_SQLITE}.place(t, "long")
	table.run(t, "CREATE TABLE b (id integer PRIMARY KEY, v integer)", "INSERT INTO b VALUES "+sql.String()[1:])
	source := opened(t, "a", a.String())
	for name, target := range map[string]datacompare.Side{"two files": opened(t, "b", b.String()), "a file and a table": {DB: table.db, Schema: "main"}} {
		t.Run(name, func(t *testing.T) {
			result := compareSides(t, source, target, datacompare.Spec{Source: "a", Target: "b", Key: []string{"id"}})
			got := map[string]bool{}
			found, err := result.Report(t.Context(), 0, func([]string) error { return nil }, func(v []datacompare.Value) error {
				got[fmt.Sprintf("%s|%s|%s|%s|%s", v[0].Text, v[3].Text, v[4].Text, v[5].Text, v[6].Text)] = true
				return nil
			})
			if err != nil || found != rows || !maps.Equal(got, want) {
				t.Errorf("%d differences and %d lines, %v; want %d", found, len(got), err, rows)
			}
			if shown := len(result.Tables[0].Shown(datacompare.Update)); shown >= rows {
				t.Errorf("the compare lists all %d", shown)
			}
		})
	}
}

func TestReportOfAChangedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.csv")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("id,v\n1,a\n2,b\n")
	given := []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}
	db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: given})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	result := compareSides(t, datacompare.Side{DB: db.(engine.DataSource), Schema: "main"}, opened(t, "b", "id,v\n1,a\n"), datacompare.Spec{Source: "a", Target: "b", Key: []string{"id"}})
	if lines, found, err := report(t, result); err != nil || found != 1 || len(lines) != 2 {
		t.Fatalf("%q, %d, %v", lines, found, err)
	}
	write("id,v\n1,a\n2,b\n3,c\n")
	if _, _, err := report(t, result); err == nil || !strings.Contains(err.Error(), "since it was opened") {
		t.Errorf("a report of a file that changed: %v", err)
	}
	if err := db.(engine.DataFiles).SetFiles(t.Context(), given, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := report(t, result); !errors.Is(err, datacompare.ErrReopened) {
		t.Errorf("a report of a file opened again: %v", err)
	}
}
