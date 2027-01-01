package convert_test

import (
	"slices"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/convert"
)

// TestJulianDay checks a table that holds 29 February 1500, which Oracle's calendar has and no other's: the check
// finds its row, where it was once copied as 1 March.
func TestJulianDay(t *testing.T) {
	t.Parallel()
	at := func(name string) server {
		return servers[slices.IndexFunc(servers, func(s server) bool { return s.name == name })]
	}
	from, to := at("oracle"), at("postgres")
	if !from.set() || !to.set() {
		t.Skip("no server is set")
	}
	turn(t, from, to)
	source, target := from.place(t, "julian_s"), to.place(t, "julian_t")
	source.run(t, "CREATE TABLE {s}.days (id NUMBER(9) PRIMARY KEY, d DATE)",
		"INSERT INTO {s}.days SELECT 1, DATE '1500-02-28' FROM dual UNION ALL SELECT 2, DATE '1500-02-29' FROM dual UNION ALL SELECT 3, DATE '1500-03-01' FROM dual")
	plan, err := convert.NewPlan(t.Context(), source.source(), target.side(), convert.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	for again := true; again; {
		err = plan.Check(t.Context(), []int{0}, func(int, uint64) {}, func(_ int, c *convert.Checked) error {
			if again = c.Err != nil && young(c.Err); again {
				time.Sleep(time.Second)
				return nil
			}
			if c.Err != nil || len(c.Findings) != 1 {
				t.Fatalf("found %v, %v", c.Findings, c.Err)
			}
			if f := c.Findings[0]; f.Issue != convert.IssueUnreadable || f.Rows != 1 || !f.Blocks || string(f.Example) != "1500-02-29 00:00:00" {
				t.Errorf("found %s in %d rows, as %q", issues[f.Issue], f.Rows, f.Example)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
