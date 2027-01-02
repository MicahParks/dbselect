package engine

import "testing"

func TestSpelled(t *testing.T) {
	plain := Dialect{Quote: numbered.Quote}
	exact := Dialect{Quote: numbered.Quote, Builtin: "sys"}
	functions := Dialect{Quote: numbered.Quote, Builtin: "sys", BareOperators: true}
	tests := map[string]struct {
		got, want string
	}{
		"an operator":                       {plain.Op("ext", "="), "="},
		"an operator of a schema":           {exact.Op("ext", "="), `OPERATOR("ext".=)`},
		"an operator of the engine's":       {exact.Op("", "<"), `OPERATOR("sys".<)`},
		"an operator no other login can":    {functions.Op("ext", "="), "="},
		"a function":                        {plain.Func("count"), "count"},
		"a function of the engine's":        {functions.Func("count"), "sys.count"},
		"one of several":                    {plain.OneOf("c", Compared{Schema: "ext", Type: "ext.t"}, []string{"1", "2"}, nil), "c IN (1, 2)"},
		"one of several of a type":          {exact.OneOf("c", Compared{Schema: "ext", Type: "ext.t"}, []string{"1", "2"}, nil), `c OPERATOR("ext".=) ANY (ARRAY[1, 2]::ext.t[])`},
		"one of several without an array":   {exact.OneOf("c", Compared{}, []string{"1", "2"}, nil), `(c OPERATOR("sys".=) 1 OR c OPERATOR("sys".=) 2)`},
		"a range":                           {plain.Between("c", "1", "2"), "c BETWEEN 1 AND 2"},
		"a range by the engine's operators": {exact.Between("c", "1", "2"), `(c OPERATOR("sys".>=) 1 AND c OPERATOR("sys".<=) 2)`},
		"a query":                           {plain.Within("c", "ext", "SELECT 1"), "c IN (SELECT 1)"},
		"a query by a schema's operator":    {exact.Within("c", "ext", "SELECT 1"), `c OPERATOR("ext".=) ANY (SELECT 1)`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %s, want %s", tt.got, tt.want)
			}
		})
	}
}
