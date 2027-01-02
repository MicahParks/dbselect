package postgres

import (
	"strings"
	"testing"
)

// The statements are as pg_stat_statements keeps them on PostgreSQL 14 to 19, and the place is the one the server
// names: the parameter it cannot parse.
func TestRecast(t *testing.T) {
	for name, tt := range map[string]struct {
		sql, want string
		// nth is which parameter the server stops at, from 0.
		nth int
	}{
		"an interval":               {sql: "SELECT id FROM t WHERE at > now() - interval $1", want: "SELECT id FROM t WHERE at > now() - CAST($1 AS interval)"},
		"an interval's field":       {sql: "SELECT id FROM t WHERE at > now() - interval $1 hour AND a = $2", want: "SELECT id FROM t WHERE at > now() - CAST($1 AS interval hour) AND a = $2"},
		"an interval's two fields":  {sql: "SELECT now() - interval $1 day to minute", want: "SELECT now() - CAST($1 AS interval day to minute)"},
		"an interval's seconds":     {sql: "SELECT now() - INTERVAL $1 second(2) * $2", want: "SELECT now() - CAST($1 AS INTERVAL second(2)) * $2"},
		"an interval's precision":   {sql: "SELECT now() - interval(3) $1", want: "SELECT now() - CAST($1 AS interval(3))"},
		"a quoted name":             {sql: `SELECT now() - "interval" $1`, want: `SELECT now() - CAST($1 AS "interval")`},
		"the second of two":         {sql: "SELECT id FROM t WHERE at BETWEEN CAST($1 AS timestamptz) AND timestamptz $2 + interval $3 * $4", nth: 1, want: "SELECT id FROM t WHERE at BETWEEN CAST($1 AS timestamptz) AND CAST($2 AS timestamptz) + interval $3 * $4"},
		"a time zone":               {sql: "SELECT id FROM t WHERE at > timestamp(3) with time zone $1", want: "SELECT id FROM t WHERE at > CAST($1 AS timestamp(3) with time zone)"},
		"no time zone":              {sql: "SELECT id FROM t WHERE ts > timestamp without time zone $12", want: "SELECT id FROM t WHERE ts > CAST($12 AS timestamp without time zone)"},
		"two words":                 {sql: "SELECT id FROM t WHERE f = double precision $1", want: "SELECT id FROM t WHERE f = CAST($1 AS double precision)"},
		"three words and a length":  {sql: "SELECT id FROM t WHERE t = national character varying (10) $1", want: "SELECT id FROM t WHERE t = CAST($1 AS national character varying (10))"},
		"a scale":                   {sql: "SELECT id FROM t WHERE n = numeric(10,2) $1", want: "SELECT id FROM t WHERE n = CAST($1 AS numeric(10,2))"},
		"a schema":                  {sql: `SELECT id FROM t WHERE e = public."Stage" $1`, want: `SELECT id FROM t WHERE e = CAST($1 AS public."Stage")`},
		"after a comment":           {sql: "SELECT /* é */ id FROM t WHERE d > date $1 - $2", want: "SELECT /* é */ id FROM t WHERE d > CAST($1 AS date) - $2"},
		"a field to extract":        {sql: "SELECT id FROM t WHERE EXTRACT($1 FROM now() - at) > $2", want: `SELECT id FROM t WHERE pg_catalog."extract"($1, now() - at) > $2`},
		"no type before it":         {sql: "SELECT id FROM t WHERE ($1)"},
		"no parameter at the place": {sql: "SELECT id FROM t WHERE interval", nth: -1},
	} {
		t.Run(name, func(t *testing.T) {
			at := strings.Index(tt.sql, "interval")
			if tt.nth >= 0 {
				at = 0
				for range tt.nth + 1 {
					at += strings.Index(tt.sql[at:], "$") + 1
				}
				// The server counts characters, not bytes.
				at = len([]rune(tt.sql[:at-1]))
			}
			got, parameter, ok := recast(tt.sql, at)
			if got != tt.want || ok != (tt.want != "") || parameter != (tt.nth >= 0) {
				t.Errorf("recast as %q, %v, %v", got, parameter, ok)
			}
		})
	}
}
