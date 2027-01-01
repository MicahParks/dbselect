package postgres

import "testing"

func TestUnbound(t *testing.T) {
	for name, test := range map[string]struct{ sql, want string }{
		"a slice by a name": {`SELECT a[1:"USER"], a[n:m], a[1:2]`, "SELECT a[1: \"USER\"], a[n: m], a[1:2];\n"},
		"a cast":            {`SELECT 'x'::"char", 1::text`, "SELECT 'x'::\"char\", 1::text;\n"},
		"text":              {"SELECT ':x', $$ :'x' $$ -- :x", "SELECT ':x', $$ :'x' $$ -- :x\n;\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := unbound(test.sql); got != test.want {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestZoned(t *testing.T) {
	for dataType, want := range map[string]bool{
		"timestamp(3) with time zone": true, "timestamptz": true, "TIMESTAMPTZ(3)[]": true, "time with time zone": true,
		"timestamp without time zone": false, "timestamp": false, "date": false, "text": false,
	} {
		if got := zoned(dataType); got != want {
			t.Errorf("%s: %v", dataType, got)
		}
	}
}
