package convert_test

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/convert"
)

// TestRootedJSON: a JSON that is neither an object nor an array is told before the load, where SQL Server's json refuses
// it.
func TestRootedJSON(t *testing.T) {
	s, d := two(t, "sqlite", "sqlserver", "rooted_json")
	s.run(t, `CREATE TABLE {s}.docs (id INTEGER PRIMARY KEY, body JSON)`,
		`INSERT INTO {s}.docs VALUES (1, '{"a":1}'), (2, '[5]'), (3, '5'), (4, '"text"'), (5, 'true'), (6, 'null'), (7, NULL), (8, ' "}" '), (9, ' {"b":[1.50]}')`)
	spec := convert.Spec{Tables: []convert.TableSpec{{Source: "docs", Columns: []convert.ColumnSpec{{Source: "body", Type: "json"}}}}}
	plan, err := convert.NewPlan(t.Context(), s.source(), d.side(), spec)
	if err != nil {
		t.Fatal(err)
	}
	err = plan.Check(t.Context(), []int{0}, func(int, uint64) {}, func(_ int, c *convert.Checked) error {
		if f := c.Findings; c.Err != nil || len(f) != 1 || f[0].Issue != convert.IssueUnreadable || f[0].Rows != 5 || f[0].Example != "5" || f[0].Type != "nvarchar(max)" || !f[0].Blocks {
			t.Errorf("the check finds %+v, and not five values that the column refuses: %v", f, c.Err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	spec.Tables[0].Columns[0].Choices = map[convert.Issue]convert.Choice{convert.IssueUnreadable: convert.ChoiceNull}
	whole(t, s, d, spec)
	if got := d.text(t, `SELECT STRING_AGG(CONCAT(id, CONVERT(NVARCHAR(MAX), body)), ' ') WITHIN GROUP (ORDER BY id) FROM {s}.docs`); got != `1{"a":1} 2[5] 3 4 5 6 7 8 9{"b":[1.50]}` {
		t.Errorf("the copy holds %s", got)
	}
}
