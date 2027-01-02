package across

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// The plan says that a range is sent wider than it is written, and the answer holds only the rows asked for.
func TestWiderSaid(t *testing.T) {
	for i := range testServers {
		s := &testServers[i]
		if s.env == "" {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			p := s.place(t, "dbselect_across_wider")
			day, by, column, name := "DATE '2026-08-31'", "a day", "issued_on", "invoices"
			if s.engine != dbselectv1.Engine_ENGINE_ORACLE && s.engine != dbselectv1.Engine_ENGINE_POSTGRESQL {
				day = "'2026-08-31'"
			}
			if s.engine == dbselectv1.Engine_ENGINE_ORACLE {
				// Its DATE holds a time of day.
				by, column, name = "2 minutes", "ISSUED_ON", "INVOICES"
			}
			invoices := p.quoted("invoices")
			p.run(t,
				"CREATE TABLE "+invoices+" (id int, issued_on date)",
				"INSERT INTO "+invoices+" VALUES (1, "+day+")",
				"INSERT INTO "+invoices+" VALUES (2, "+strings.Replace(day, "08-31", "09-01", 1)+")",
			)
			sql := "SELECT id FROM " + s.name + "." + p.schema + "." + name + " WHERE " + column + " >= '2026-09-01'"
			c := s.connectionsOf(p.db)
			out, err := run(t, c, sql, false)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(out.rows, []string{"2"}) {
				t.Errorf("got %q, want the row of the first of September alone", out.rows)
			}
			want := column + " >= '2026-09-01' is sent " + by + " wider and checked by dbSelect: a server may round the value"
			for _, r := range out.reads {
				if !slices.Contains(r.GetKept(), want) {
					t.Errorf("it says %q of %s, want %q", r.GetKept(), r.GetSql(), want)
				}
				if by == "a day" && !strings.Contains(r.GetSql(), "2026-08-31") {
					t.Errorf("it asks %s, which is no day wider", r.GetSql())
				}
			}
			if len(out.reads) != 1 {
				t.Errorf("it read %d tables", len(out.reads))
			}
		})
	}
}
