package convert_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/engine"
)

var file = server{name: "sqlite", engine: dbselectv1.Engine_ENGINE_SQLITE}

func ignore(int, convert.Stage, uint64) {}

func planned(t *testing.T, source, target place, spec convert.Spec) *convert.Plan {
	t.Helper()
	plan, err := convert.NewPlan(t.Context(), source.source(), target.side(), spec)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// unheard is a database that makes each index, and whose answer to it is lost.
type unheard struct{ engine.Converter }

func (u unheard) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	applied, err := u.Converter.ApplyDDL(ctx, stmts)
	if err == nil && strings.Contains(stmts[0].SQL, "INDEX") {
		err = engine.Alone(errors.New("EOF"), func(error) bool { return false })
	}
	return applied, err
}

func TestUnheard(t *testing.T) {
	source, target := file.place(t, "source"), file.place(t, "target")
	source.run(t, "CREATE TABLE {s}.a (id INTEGER PRIMARY KEY, note TEXT)", "CREATE INDEX {s}.a_note ON a (note)")
	side := target.side()
	side.DB = unheard{side.DB}
	plan, err := convert.NewPlan(t.Context(), source.source(), side, convert.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := plan.Run(t.Context(), ignore, nil)
	if err != nil || out.Err != nil {
		t.Fatal(err, out.Err)
	}
	left := out.Tables[0].Left
	if len(left) != 1 || left[0].Name != "a_note" || left[0].Why != "SQLite did not answer, so it may be there" {
		t.Errorf("left: %+v", left)
	}
}

const tablesSQL = "SELECT COALESCE(group_concat(name, ' '), '') FROM (SELECT name FROM {s}.sqlite_schema WHERE type = 'table' ORDER BY name)"

func TestCancel(t *testing.T) {
	source, target := file.place(t, "source"), file.place(t, "target")
	source.run(t,
		"CREATE TABLE {s}.a (id INTEGER PRIMARY KEY)", "INSERT INTO {s}.a VALUES (1)",
		"CREATE TABLE {s}.b (id INTEGER PRIMARY KEY, a INTEGER REFERENCES a (id), note TEXT)",
		"INSERT INTO {s}.b WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 100000) SELECT i, 1, 'a note' FROM n",
		"CREATE TABLE {s}.c (id INTEGER PRIMARY KEY, b INTEGER REFERENCES b (id))")
	target.run(t, "CREATE TABLE {s}.theirs (id INTEGER)")
	plan := planned(t, source, target, convert.Spec{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out, err := plan.Run(ctx, func(table int, stage convert.Stage, rows uint64) {
		if plan.Tables[table].Source == "b" && stage == convert.StageRows && rows > 0 {
			cancel()
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(out.Err, context.Canceled) || out.Tables[0] == nil || !out.Tables[0].Created || out.Tables[1] == nil || out.Tables[1].Created || out.Tables[2] != nil {
		t.Fatalf("ended with %v and %+v", out.Err, out.Tables)
	}
	if got := target.text(t, tablesSQL); got != "a theirs" {
		t.Errorf("the target has %q", got)
	}
	if err := out.Drop(t.Context(), []int{1}); err == nil {
		t.Error("a table the run did not leave was dropped")
	}
	if err := out.Drop(t.Context(), []int{0}); err != nil {
		t.Fatal(err)
	}
	if got := target.text(t, tablesSQL); got != "theirs" {
		t.Errorf("after the drop the target has %q", got)
	}
}

// A value no one decided on fails its table, which is dropped, and no other.
func TestUndecided(t *testing.T) {
	source, target := file.place(t, "source"), file.place(t, "target")
	source.run(t,
		"CREATE TABLE {s}.a (id INTEGER PRIMARY KEY, live BOOLEAN)", "INSERT INTO {s}.a VALUES (1, 1), (2, 7)",
		"CREATE TABLE {s}.b (id INTEGER PRIMARY KEY)", "INSERT INTO {s}.b VALUES (1)")
	spec := convert.Spec{Tables: []convert.TableSpec{{Source: "a", Columns: []convert.ColumnSpec{{Source: "live", Type: "DATE"}}}, {Source: "b"}}}
	if plan := planned(t, source, target, spec); !strings.Contains(plan.Ready(), "1 table cannot") {
		t.Errorf("a boolean in a date is planned: %q", plan.Ready())
	}
	spec.Tables[0].Columns[0].Type = "INTEGER"
	plan := planned(t, source, target, spec)
	found := 0
	err := plan.Check(t.Context(), []int{0, 1}, func(int, uint64) {}, func(_ int, c *convert.Checked) error {
		if c.Err != nil {
			t.Error(c.Err)
		}
		for _, f := range c.Findings {
			if found++; f.Issue != convert.IssueRound || f.Rows != 1 || f.Example != "7" || !f.Blocks || f.Type != "TEXT" {
				t.Errorf("found %+v", f)
			}
		}
		return nil
	})
	if err != nil || found != 1 {
		t.Fatalf("%d findings: %v", found, err)
	}
	out, err := plan.Run(t.Context(), ignore, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Err != nil || out.Tables[0].Err == nil || out.Tables[0].Created || !out.Tables[1].Created {
		t.Fatalf("ended with %v, %+v, %+v", out.Err, out.Tables[0], out.Tables[1])
	}
	if got := target.text(t, tablesSQL); got != "b" {
		t.Errorf("the target has %q", got)
	}

	for name, tt := range map[string]struct {
		choice  convert.Choice
		rows    uint64
		skipped uint64
	}{
		"as NULL":          {choice: convert.ChoiceNull, rows: 2},
		"as what it keeps": {choice: convert.ChoiceFit, rows: 2},
		"left out":         {choice: convert.ChoiceSkip, rows: 1, skipped: 1},
		"undecided":        {},
	} {
		t.Run(name, func(t *testing.T) {
			target := file.place(t, "again")
			spec.Tables = spec.Tables[:1]
			spec.Tables[0].Columns[0].Choices = map[convert.Issue]convert.Choice{convert.IssueRound: tt.choice}
			out, err := planned(t, source, target, spec).Run(t.Context(), ignore, nil)
			if err != nil {
				t.Fatal(err)
			}
			m := out.Tables[0]
			if (m.Err == nil) != (tt.rows > 0) {
				t.Fatalf("ended with %v", m.Err)
			}
			if tt.rows == 0 {
				return
			}
			if m.Rows != tt.rows || m.Skipped != tt.skipped || len(m.Changed) != 1 && tt.skipped == 0 {
				t.Errorf("wrote %d, left out %d, changed %v", m.Rows, m.Skipped, m.Changed)
			}
			if r := prove(t, out).Tables[0]; !r.Same() {
				t.Errorf("the proof takes the choice for a difference: %v", r.Err)
			}
		})
	}
}

func TestTaken(t *testing.T) {
	source, target := file.place(t, "source"), file.place(t, "target")
	source.run(t, "CREATE TABLE {s}.a (id INTEGER PRIMARY KEY)", "CREATE TABLE {s}.b (id INTEGER PRIMARY KEY)")
	target.run(t, "CREATE TABLE {s}.A (id INTEGER)", "INSERT INTO {s}.A VALUES (7)")
	plan := planned(t, source, target, convert.Spec{})
	if len(plan.Tables[0].Problems) != 1 || !strings.Contains(plan.Tables[0].Problems[0], "taken") || len(plan.Tables[1].Problems) > 0 {
		t.Fatalf("planned %v and %v", plan.Tables[0].Problems, plan.Tables[1].Problems)
	}
	if _, err := plan.Run(t.Context(), ignore, nil); err == nil {
		t.Error("a plan with a name taken ran")
	}
	plan = planned(t, source, target, convert.Spec{Tables: []convert.TableSpec{{Source: "a", Target: "a2"}, {Source: "b"}}})
	out, err := plan.Run(t.Context(), ignore, nil)
	if err != nil || out.Err != nil {
		t.Fatal(err, out.Err)
	}
	if got := target.text(t, tablesSQL); got != "A a2 b" {
		t.Errorf("the target has %q", got)
	}
	if got := target.text(t, "SELECT id FROM {s}.A"); got != "7" {
		t.Errorf("the table that was there holds %s", got)
	}
}

// What is left behind is listed with what makes it again.
func TestLeftBehind(t *testing.T) {
	source, target := file.place(t, "source"), file.place(t, "target")
	source.run(t,
		"CREATE TABLE {s}.a (id INTEGER PRIMARY KEY, n INTEGER, twice INTEGER GENERATED ALWAYS AS (n * 2) STORED)",
		"CREATE INDEX {s}.a_some ON a (n) WHERE n > 5",
		"CREATE TRIGGER {s}.a_after AFTER INSERT ON a BEGIN SELECT 1; END",
		"CREATE VIEW {s}.a_seen AS SELECT n FROM a")
	plan := planned(t, source, target, convert.Spec{})
	left := map[string]string{}
	for _, l := range append(plan.Left, plan.Tables[0].Left...) {
		left[l.Kind+" "+l.Name] = l.Source
	}
	for what, want := range map[string]string{
		"generated column twice": "(n * 2)", "index a_some": "WHERE n > 5", "trigger a_after": "SELECT 1", "view a_seen": "SELECT n FROM a", "grants main": "",
	} {
		if got, ok := left[what]; !ok || !strings.Contains(got, want) {
			t.Errorf("%s is listed %t, as %q", what, ok, got)
		}
	}
}
