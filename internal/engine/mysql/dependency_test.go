package mysql

import (
	"slices"
	"strings"
	"testing"
)

// TestViewReadings follows views' texts as the servers keep them.
func TestViewReadings(t *testing.T) {
	tests := map[string]struct {
		text string
		want []string
	}{
		"in full": {
			text: "select `s`.`t`.`id` AS `id` from `s`.`t` where `s`.`t`.`a` > 1",
			want: []string{"s.t: id, a"},
		},
		"alias": {
			text: "select `o`.`id` AS `id`,`c`.`name` AS `name` from (`s`.`t` `o` join `s`.`c` on(`c`.`id` = `o`.`c_id`))",
			want: []string{"s.t: id, c_id", "s.c: name, id"},
		},
		"the same alias in a subquery": {
			text: "select `x`.`id` AS `id` from `s`.`t` `x` where exists(select 1 from `s`.`u` `x` where `x`.`n` = 2)",
			want: []string{"s.t: id", "s.u: n"},
		},
		"the outer query's alias": {
			text: "select `x`.`id` AS `id` from `s`.`t` `x` where exists(select 1 from `s`.`u` `y` where `y`.`n` = `x`.`m`)",
			want: []string{"s.t: id, m", "s.u: n"},
		},
		"a name in a string": {
			text: "select '`s`.`t`' AS `what`,`s`.`u`.`n` AS `n` from `s`.`u`",
			want: []string{"s.u: n"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, r := range viewReadings(tc.text) {
				var columns []string
				for _, c := range r.columns {
					if !slices.Contains(columns, c.Text) {
						columns = append(columns, c.Text)
					}
				}
				got = append(got, r.schema+"."+r.name+": "+strings.Join(columns, ", "))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseType(t *testing.T) {
	tests := map[string]struct {
		text, base string
		bytes      int
	}{
		"plain":     {"BIGINT", "bigint", 8},
		"sized":     {"varchar(20)", "varchar", 80},
		"unsigned":  {"int(10) unsigned", "int", 4},
		"unbounded": {"TEXT", "text", 1 << 16},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := parseType(tc.text)
			if got.base != tc.base || got.bytes(0, 4) != tc.bytes {
				t.Errorf("%s: %q of %d bytes", tc.text, got.base, got.bytes(0, 4))
			}
		})
	}
}
