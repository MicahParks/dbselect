package convert_test

import (
	"maps"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/convert"
)

// TestRegionsKept: a time's zone named by its region is still that region in another Oracle, in a column that keeps
// fewer digits of a second too, and the proof tells it from the offset it has that day.
func TestRegionsKept(t *testing.T) {
	s, d := two(t, "oracle", "oracle", "regions")
	s.run(t, `CREATE TABLE {s}.MEETS (ID NUMBER(9) PRIMARY KEY, KEPT TIMESTAMP(9) WITH TIME ZONE, LESS TIMESTAMP(9) WITH TIME ZONE)`,
		`INSERT INTO {s}.MEETS VALUES (1, TIMESTAMP '2026-01-15 09:00:00.123456789 America/New_York', TIMESTAMP '2026-01-15 09:00:59.9996 America/New_York')`,
		`INSERT INTO {s}.MEETS VALUES (2, TO_TIMESTAMP_TZ('2026-11-01 01:30:00 America/New_York EST', 'YYYY-MM-DD HH24:MI:SS TZR TZD'), TIMESTAMP '2026-01-15 09:00:00 -05:00')`,
		`INSERT INTO {s}.MEETS VALUES (3, FROM_TZ(TIMESTAMP '2026-04-04 14:45:00', 'UTC') AT TIME ZONE 'Australia/Lord_Howe', NULL)`)
	spec := convert.Spec{Tables: []convert.TableSpec{{Source: "MEETS", Columns: []convert.ColumnSpec{
		{Source: "ID"},
		{Source: "KEPT", Choices: map[convert.Issue]convert.Choice{convert.IssueUnreadable: convert.ChoiceNull}},
		{Source: "LESS", Type: "TIMESTAMP(3) WITH TIME ZONE", Choices: map[convert.Issue]convert.Choice{convert.IssueRound: convert.ChoiceFit}},
	}}}}
	plan, err := convert.NewPlan(t.Context(), s.source(), d.side(), spec)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]uint64{}
	for again := true; again; {
		err = plan.Check(t.Context(), []int{0}, func(int, uint64) {}, func(_ int, c *convert.Checked) error {
			if again = c.Err != nil && young(c.Err); again {
				time.Sleep(time.Second)
				return nil
			}
			for _, f := range c.Findings {
				found[f.Column+" "+issues[f.Issue]] = f.Rows
			}
			return c.Err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if want := map[string]uint64{"KEPT unreadable": 1, "LESS rounded": 1}; !maps.Equal(found, want) {
		t.Errorf("the check found %v, want %v", found, want)
	}
	out := whole(t, s, d, spec)
	const held = `SELECT LISTAGG(ID || ' ' || UPPER(TO_CHAR(KEPT, 'YYYY-MM-DD HH24:MI:SS.FF9 TZR TZD') || ' ' || TO_CHAR(LESS, 'YYYY-MM-DD HH24:MI:SS.FF3 TZR')), ', ') WITHIN GROUP (ORDER BY ID) FROM {s}.MEETS`
	if got, want := d.text(t, held), "1 2026-01-15 09:00:00.123456789 AMERICA/NEW_YORK EST 2026-01-15 09:01:00.000 AMERICA/NEW_YORK, "+
		"2 2026-11-01 01:30:00.000000000 AMERICA/NEW_YORK EST 2026-01-15 09:00:00.000 -05:00, 3  "; got != want {
		t.Errorf("the copy holds\n%s\nwant\n%s", got, want)
	}
	s.run(t, `UPDATE {s}.MEETS SET LESS = TIMESTAMP '2026-01-15 09:00:00 America/New_York' WHERE ID = 2`)
	if prove(t, out).Tables[0].Same() {
		t.Error("a region became an offset, and the proof says the same")
	}
}
