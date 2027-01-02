package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// An Aurora cluster's readers hold every DROP back until each was counted.
func TestAuroraReadersHoldTheDrop(t *testing.T) {
	writer := AuroraInstance{Name: "orders-1", Session: auroraWriter}
	second := AuroraInstance{Name: "orders-2", Session: "uuid-2"}
	third := AuroraInstance{Name: "orders-3", Session: "uuid-3"}
	abroad := func(x AuroraInstance, region string) AuroraInstance { x.Region = region; return x }
	// The same names, as in a staging account made from a snapshot of production's.
	staging := []AuroraInstance{writer, {Name: "orders-2", Session: "uuid-staging"}}
	type server struct {
		own             string
		cluster, global []AuroraInstance
		instance        string
		follows         string
	}
	one := []AuroraInstance{writer, second}
	two := []AuroraInstance{writer, second, third}
	everywhere := []AuroraInstance{abroad(writer, "eu-west-1"), abroad(second, "eu-west-1"), abroad(AuroraInstance{Name: "orders-2", Session: "uuid-far"}, "us-east-1")}
	tests := map[string]struct {
		servers []server
		refused error
		held    string
		counsel []string
	}{
		"no reader":                {servers: []server{{own: "orders-1", cluster: []AuroraInstance{writer}}}},
		"a reader":                 {servers: []server{{own: "orders-1", cluster: one}}, held: "1 replica attached", counsel: []string{"orders-2"}},
		"one of two":               {servers: []server{{own: "orders-1", cluster: two}, {own: "orders-2", cluster: two}}, held: "1 of the 2", counsel: []string{"orders-2, orders-3"}},
		"both":                     {servers: []server{{own: "orders-1", cluster: two}, {own: "orders-2", cluster: two}, {own: "orders-3", cluster: two}}},
		"the same reader twice":    {servers: []server{{own: "orders-1", cluster: two}, {own: "orders-2", cluster: two}, {own: "orders-2", cluster: two}}, refused: ErrCounted, held: "1 of the 2", counsel: []string{"orders-3"}},
		"the writer twice":         {servers: []server{{own: "orders-1", cluster: one}, {own: "orders-1", cluster: one}}, refused: ErrCounted, held: "none is counted", counsel: []string{"orders-2"}},
		"from a reader":            {servers: []server{{own: "orders-2", cluster: two}}, held: "standby", counsel: []string{"orders-1 (the writer), orders-3"}},
		"from a reader, its like":  {servers: []server{{own: "orders-2", cluster: two}, {own: "orders-3", cluster: two}}, held: "standby", counsel: []string{"orders-1 (the writer)"}},
		"from a reader, its all":   {servers: []server{{own: "orders-2", cluster: two}, {own: "orders-3", cluster: two}, {own: "orders-1", cluster: two}}},
		"from a reader, one short": {servers: []server{{own: "orders-2", cluster: two}, {own: "orders-1", cluster: two}}, held: "1 of the 2", counsel: []string{"orders-3"}},
		"another cluster's reader of the same name": {
			servers: []server{{own: "orders-1", cluster: one}, {own: "orders-2", cluster: staging, instance: "elsewhere"}},
			refused: ErrNotReplica, held: "none is counted", counsel: []string{"orders-2"},
		},
		"a reader in another region": {
			servers: []server{{own: "orders-1", cluster: one, global: everywhere}, {own: "orders-2", cluster: one, global: everywhere}},
			held:    "1 of the 2", counsel: []string{"orders-2 in eu-west-1, orders-2 in us-east-1"},
		},
		"a reader that restarted": {
			servers: []server{{own: "orders-1", cluster: []AuroraInstance{writer, {Name: "orders-2", Session: "uuid-old"}, second}}, {own: "orders-2", cluster: one}},
		},
		"a reader with no session": {servers: []server{{own: "orders-1", cluster: []AuroraInstance{writer, {Name: "orders-2"}}}}, held: "could not be listed"},
		"a list without this one":  {servers: []server{{own: "orders-9", cluster: two}}, held: "could not be listed"},
		"an empty list":            {servers: []server{{own: "orders-1"}}, held: "could not be listed"},
		"a name not told":          {servers: []server{{cluster: []AuroraInstance{{Session: auroraWriter}}}}, held: "could not be listed"},
		"a reader that can't list": {servers: []server{{own: "orders-1", cluster: one}, {own: "", cluster: one, follows: "orders-1"}}, held: "replica: The servers that read beside"},
		"a cluster that follows this one": {
			servers: []server{{own: "orders-1", cluster: one}, {own: "orders-2", cluster: one}, {own: "copy-1", follows: "orders-1", cluster: []AuroraInstance{{Name: "copy-1", Session: auroraWriter}, {Name: "copy-2", Session: "uuid-copy"}}}},
			held:    "2 of the 3", counsel: []string{"orders-2"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			facts := func(s server) *IndexFacts {
				f := reportFacts(btree("x", 0, key("a")), btree("y", 3, key("b")), btree("z", 3, key("b")))
				// Instances of a cluster, and of one restored from it, may share the name a replica knows its primary by.
				f.Server, f.Instance = "orders", s.own+s.instance
				f.Standby = s.follows != ""
				if name == "a cluster that follows this one" && s.own == "orders-1" {
					f.Replicas = 1
				}
				if err := f.Aurora(s.own, s.cluster, s.global); err != nil {
					f.MissReplicas(dbselectv1.ReportGap_builder{Message: new(err.Error())}.Build())
				}
				return f
			}
			f := facts(tt.servers[0])
			var refused error
			for _, s := range tt.servers[1:] {
				if err := f.AddServer("replica", facts(s)); err != nil {
					refused = err
				}
			}
			if !errors.Is(refused, tt.refused) {
				t.Errorf("refused: %v, want %v", refused, tt.refused)
			}
			found := told(judge(f, testSpelling))
			if got := f.uncounted(); (got == "") != (tt.held == "") || !strings.Contains(got, tt.held) {
				t.Errorf("held since %q, want %q", got, tt.held)
			}
			want := []string{"+duplicate z for y", "+unused x"}
			if tt.held != "" {
				want = []string{"duplicate z for y", "unused x"}
			}
			if !slices.Equal(found, want) {
				t.Errorf("found %q, want %q", found, want)
			}
			counsel := f.counsel()
			if (counsel == "") != (tt.counsel == nil) {
				t.Errorf("says %q, want %q", counsel, tt.counsel)
			}
			for _, name := range tt.counsel {
				if !strings.Contains(counsel, name) {
					t.Errorf("says %q, want %q", counsel, name)
				}
			}
		})
	}
}
