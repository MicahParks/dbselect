package engine

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var reportNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// key is an index's key of plain columns.
func key(columns ...string) []IndexPart {
	out := make([]IndexPart, len(columns))
	for i, c := range columns {
		out[i] = IndexPart{Column: c}
	}
	return out
}

// btree is an index of public.t read uses times.
func btree(name string, uses uint64, keys []IndexPart, with ...func(*IndexFact)) *IndexFact {
	x := &IndexFact{Schema: "public", Table: "t", Name: name, Method: "btree", Shape: IndexOrdered, Keys: keys, Uses: new(uses), Writes: new(uint64(7)), Bytes: new(uint64(8192))}
	for _, w := range with {
		w(x)
	}
	return x
}

func unique(x *IndexFact)                  { x.Unique = true }
func owned(x *IndexFact)                   { x.Unique, x.Owner = true, "the primary key" }
func needed(x *IndexFact)                  { x.Owner = "the foreign key k, which references its columns" }
func invalid(x *IndexFact)                 { x.Invalid = "Its build did not finish." }
func hidden(x *IndexFact)                  { x.Hidden = true }
func attached(x *IndexFact)                { x.Attached = true }
func gin(x *IndexFact)                     { x.Method, x.Shape = "gin", IndexOther }
func hashed(x *IndexFact)                  { x.Method, x.Shape = "hash", IndexHash }
func where(f string) func(*IndexFact)      { return func(x *IndexFact) { x.Filter = f } }
func include(c ...string) func(*IndexFact) { return func(x *IndexFact) { x.Include = c } }

func reportFacts(indexes ...*IndexFact) *IndexFacts {
	return &IndexFacts{
		ReadTime: reportNow,
		Indexes:  indexes,
		Tables:   map[TableName]*TableFact{{"public", "t"}: {Schema: "public", Name: "t", Rows: new(uint64(1000)), Reads: new(uint64(9))}},
		UseKept:  true,
		UseRead:  true,
		UseSince: reportNow.Add(-90 * 24 * time.Hour),
	}
}

func fk(name string, columns ...string) KeyFact {
	return KeyFact{Schema: "public", Table: "t", Name: name, Columns: columns, RefSchema: "public", RefTable: "parent"}
}

var testSpelling = IndexSpelling{NameLimit: 63, NoMadeDate: "no date", ExpressionCaution: "feeds the planner"}

// told is a finding in a word a test can read: its kind, its index, the one kept, and + where it drops or makes.
func told(found []*finding) []string {
	out := make([]string, len(found))
	for i, f := range found {
		s := strings.ToLower(strings.TrimPrefix(f.kind.String(), "INDEX_FINDING_KIND_")) + " " + *f.b.Index
		if f.keeper != nil {
			s += " for " + f.keeper.Name
		}
		if f.held == "" {
			s = "+" + s
		}
		out[i] = s
	}
	slices.Sort(out)
	return out
}

func TestIndexRules(t *testing.T) {
	desc := IndexPart{Column: "b", Order: "DESC"}
	tests := map[string]struct {
		facts *IndexFacts
		want  []string
	}{
		"an index no query reads":           {reportFacts(btree("x", 0, key("a"))), []string{"+unused x"}},
		"one read once":                     {reportFacts(btree("x", 1, key("a"))), nil},
		"one last read two months ago":      {reportFacts(btree("x", 5, key("a"), func(x *IndexFact) { x.LastUsed = reportNow.Add(-61 * 24 * time.Hour) })), []string{"+unused x"}},
		"one last read a week ago":          {reportFacts(btree("x", 5, key("a"), func(x *IndexFact) { x.LastUsed = reportNow.Add(-7 * 24 * time.Hour) })), nil},
		"one whose use is not known":        {reportFacts(btree("x", 0, key("a"), func(x *IndexFact) { x.Uses = nil })), nil},
		"a unique one":                      {reportFacts(btree("x", 0, key("a"), unique)), nil},
		"a primary key's":                   {reportFacts(btree("x", 0, key("a"), owned)), nil},
		"a partition's part":                {reportFacts(btree("x", 0, key("a"), attached)), nil},
		"one made last week":                {reportFacts(btree("x", 0, key("a"), func(x *IndexFact) { x.Made = reportNow.Add(-7 * 24 * time.Hour) })), []string{"unused x"}},
		"twins":                             {reportFacts(btree("x", 3, key("a")), btree("y", 3, key("a"))), []string{"+duplicate y for x"}},
		"twins, the read one kept":          {reportFacts(btree("x", 0, key("a")), btree("y", 3, key("a"))), []string{"+duplicate x for y"}},
		"twins, one a constraint's":         {reportFacts(btree("x", 3, key("a")), btree("y", 0, key("a"), owned)), []string{"+duplicate x for y"}},
		"twins, one unique":                 {reportFacts(btree("x", 3, key("a")), btree("y", 0, key("a"), unique)), []string{"+duplicate x for y"}},
		"twins, neither read":               {reportFacts(btree("x", 0, key("a")), btree("y", 0, key("a"))), []string{"+duplicate y for x", "unused x"}},
		"twins, both a constraint's":        {reportFacts(btree("x", 3, key("a"), owned), btree("y", 0, key("a"), owned)), []string{"duplicate y for x"}},
		"triplets":                          {reportFacts(btree("x", 3, key("a")), btree("y", 3, key("a")), btree("z", 3, key("a"))), []string{"+duplicate y for x", "+duplicate z for x"}},
		"the start of another":              {reportFacts(btree("x", 3, key("a")), btree("y", 3, key("a", "b"))), []string{"+redundant x for y"}},
		"the start of another none reads":   {reportFacts(btree("x", 3, key("a")), btree("y", 0, key("a", "b"))), []string{"+unused y"}},
		"a chain":                           {reportFacts(btree("x", 3, key("a")), btree("y", 3, key("a", "b")), btree("z", 3, key("a", "b", "c"))), []string{"+redundant x for z", "+redundant y for z"}},
		"a unique start of another":         {reportFacts(btree("x", 3, key("a"), unique), btree("y", 3, key("a", "b"))), nil},
		"a later part of another":           {reportFacts(btree("x", 3, key("b")), btree("y", 3, key("a", "b"))), nil},
		"another order of the same columns": {reportFacts(btree("x", 3, key("a", "b")), btree("y", 3, key("b", "a"))), nil},
		"another direction":                 {reportFacts(btree("x", 3, key("a", "b")), btree("y", 3, []IndexPart{{Column: "a"}, desc, {Column: "c"}})), nil},
		"a prefix length":                   {reportFacts(btree("x", 3, []IndexPart{{Column: "a", Prefix: 10}}), btree("y", 3, key("a", "b"))), nil},
		"another collation":                 {reportFacts(btree("x", 3, []IndexPart{{Column: "a", Collation: "C"}}), btree("y", 3, key("a", "b"))), nil},
		"another operator class":            {reportFacts(btree("x", 3, []IndexPart{{Column: "a", Class: "text_pattern_ops"}}), btree("y", 3, key("a", "b"))), nil},
		"other options":                     {reportFacts(btree("x", 3, key("a"), func(x *IndexFact) { x.Options = "NULLS NOT DISTINCT" }), btree("y", 3, key("a", "b"))), nil},
		"another ordered structure":         {reportFacts(btree("x", 3, key("a"), func(x *IndexFact) { x.Method = "other" }), btree("y", 3, key("a", "b"))), nil},
		"the start of a hidden one":         {reportFacts(btree("x", 3, key("a")), btree("y", 3, key("a", "b"), hidden)), nil},
		"the start of another, clustered":   {reportFacts(btree("x", 3, key("a"), func(x *IndexFact) { x.Whole = true }), btree("y", 3, key("a", "b"))), nil},
		"a unique twin of a key's":          {reportFacts(btree("x", 3, key("a"), unique), btree("y", 3, key("a"), needed)), nil},
		"one a key needs, not unique":       {reportFacts(btree("x", 0, key("a"), needed)), nil},
		"another condition":                 {reportFacts(btree("x", 3, key("a"), where("b > 1")), btree("y", 3, key("a", "b"))), nil},
		"the same condition":                {reportFacts(btree("x", 3, key("a"), where("b > 1")), btree("y", 3, key("a", "b"), where("b > 1"))), []string{"+redundant x for y"}},
		"another expression":                {reportFacts(btree("x", 3, []IndexPart{{Expression: "lower(a)"}}), btree("y", 3, key("a"))), nil},
		"another structure":                 {reportFacts(btree("x", 3, key("a"), hashed), btree("y", 3, key("a"))), nil},
		"the start of a GIN":                {reportFacts(btree("x", 3, key("a"), gin), btree("y", 3, key("a", "b"), gin)), nil},
		"twin GINs":                         {reportFacts(btree("x", 3, key("a"), gin), btree("y", 3, key("a"), gin)), []string{"+duplicate y for x"}},
		"columns it alone carries":          {reportFacts(btree("x", 3, key("a"), include("c")), btree("y", 3, key("a", "b"))), nil},
		"columns the other carries too":     {reportFacts(btree("x", 3, key("a"), include("b")), btree("y", 3, key("a", "b"))), []string{"+redundant x for y"}},
		"twins that carry columns":          {reportFacts(btree("x", 3, key("a"), include("b", "c")), btree("y", 3, key("a"), include("c", "b"))), []string{"+duplicate y for x"}},
		"another's invalid twin":            {reportFacts(btree("x", 0, key("a"), invalid), btree("y", 3, key("a"))), []string{"+invalid x"}},
		"a hidden twin":                     {reportFacts(btree("x", 3, key("a")), btree("w", 0, key("a"), hidden)), []string{"+duplicate w for x"}},
		"an index being built":              {reportFacts(btree("x", 0, key("a"), invalid, func(x *IndexFact) { x.Wait = "A statement is building it now." })), []string{"invalid x"}},
		"unread, and the last of a foreign key": {func() *IndexFacts {
			f := reportFacts(btree("x", 0, key("a")))
			f.Keys = []KeyFact{fk("k", "a")}
			return f
		}(), nil},
		"unread, two of a foreign key": {func() *IndexFacts {
			f := reportFacts(btree("x", 0, key("a", "b")), btree("y", 0, key("a", "c")))
			f.Keys = []KeyFact{fk("k", "a")}
			return f
		}(), []string{"+unused y"}},
		"unread beside a partial one of the foreign key": {func() *IndexFacts {
			f := reportFacts(btree("x", 0, key("a")), btree("y", 4, key("a"), where("b > 1")))
			f.Keys = []KeyFact{fk("k", "a")}
			return f
		}(), nil},
		"unread, partial, and the last of a foreign key": {func() *IndexFacts {
			f := reportFacts(btree("x", 0, key("a"), where("b > 1")))
			f.Keys = []KeyFact{fk("k", "a")}
			return f
		}(), []string{"+foreign_key t_a_idx"}},
		"a foreign key whose index sorts otherwise": {func() *IndexFacts {
			f := reportFacts(btree("x", 3, []IndexPart{{Column: "a", Collation: "C"}}))
			f.Keys = []KeyFact{fk("k", "a")}
			return f
		}(), []string{"+foreign_key t_a_idx"}},
		"a foreign key with no index": {func() *IndexFacts {
			f := reportFacts(btree("x", 3, key("b", "a")), btree("y", 3, key("a"), where("b > 1")), btree("z", 3, []IndexPart{{Column: "a", Prefix: 5}}), btree("w", 3, key("a"), invalid))
			f.Keys = []KeyFact{fk("k", "a")}
			return f
		}(), []string{"+foreign_key t_a_idx", "+invalid w"}},
		"a foreign key of two columns, its index in the other order": {func() *IndexFacts {
			f := reportFacts(btree("x", 3, key("b", "a", "c")))
			f.Keys = []KeyFact{fk("k", "a", "b")}
			return f
		}(), nil},
		"a foreign key whose index leaves out only NULL": {func() *IndexFacts {
			f := reportFacts(btree("x", 3, key("a"), where("(a IS NOT NULL)")))
			f.Keys = []KeyFact{fk("k", "a")}
			return f
		}(), nil},
		"foreign keys one index would serve": {func() *IndexFacts {
			f := reportFacts()
			f.Keys = []KeyFact{fk("one", "a"), fk("two", "a", "b"), fk("three", "a")}
			return f
		}(), []string{"+foreign_key t_a_b_idx"}},
		"the server's suggestions": {func() *IndexFacts {
			f := reportFacts(btree("x", 3, key("d", "e"), include("f")))
			f.Missing = []MissingIndex{
				{Schema: "public", Table: "t", Equality: []string{"a", "b"}, Include: []string{"c"}, Seeks: 10, Cost: 2, Impact: 90},
				{Schema: "public", Table: "t", Equality: []string{"b", "a"}, Inequality: []string{"d"}, Seeks: 1, Cost: 2, Impact: 90},
				{Schema: "public", Table: "t", Equality: []string{"d"}, Inequality: []string{"e"}, Include: []string{"f"}, Seeks: 99, Cost: 9, Impact: 90},
			}
			return f
		}(), []string{"+missing t_a_b_d_idx"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := told(judge(tt.facts, testSpelling)); !slices.Equal(got, tt.want) {
				t.Errorf("found %q, want %q", got, tt.want)
			}
		})
	}
}

// A finding that rests on the counters has no statement where they cannot be judged by, and says why.
func TestIndexRulesHold(t *testing.T) {
	standby := func() *IndexFacts {
		f := reportFacts(btree("x", 0, key("a")))
		f.Standby = true
		return f
	}
	primary := func(replicas int, uses ...uint64) *IndexFacts {
		f := reportFacts(btree("x", 0, key("a")), btree("y", 3, key("b")), btree("z", 3, key("b")))
		f.Replicas = replicas
		for _, u := range uses {
			other := standby()
			other.Indexes = []*IndexFact{btree("x", u, key("a")), btree("y", 0, key("b")), btree("z", 0, key("b"))}
			if err := f.AddServer("replica", other); err != nil {
				t.Fatal(err)
			}
		}
		return f
	}
	with := func(f *IndexFacts, change func(*IndexFacts)) *IndexFacts {
		change(f)
		return f
	}
	tests := map[string]struct {
		facts *IndexFacts
		want  []string
		why   string
	}{
		"young counters": {with(reportFacts(btree("x", 0, key("a"))), func(f *IndexFacts) { f.UseSince = reportNow.Add(-9 * 24 * time.Hour) }), []string{"unused x"}, "The counters are 9 days old."},
		"no date":        {with(reportFacts(btree("x", 0, key("a"))), func(f *IndexFacts) { f.UseSince = time.Time{} }), []string{"unused x"}, "does not say when"},
		"a table nobody read": {with(reportFacts(btree("x", 0, key("a"))), func(f *IndexFacts) {
			f.Tables[TableName{"public", "t"}].Reads = new(uint64(0))
		}), []string{"unused x"}, "Nothing has read this table"},
		"counters turned on at some time":          {with(reportFacts(btree("x", 0, key("a"))), func(f *IndexFacts) { f.UseHeld = "No date." }), []string{"unused x"}, "No date."},
		"counters not read":                        {with(reportFacts(btree("x", 0, key("a"))), func(f *IndexFacts) { f.UseRead = false }), []string{}, ""},
		"a standby":                                {standby(), []string{"unused x"}, "standby"},
		"a replica that is not counted":            {primary(1), []string{"duplicate z for y", "unused x"}, "1 replica attached"},
		"a replica that reads it":                  {primary(1, 4), []string{"+duplicate z for y"}, ""},
		"a replica that does not":                  {primary(1, 0), []string{"+duplicate z for y", "+unused x"}, ""},
		"one replica of two counted":               {primary(2, 0), []string{"duplicate z for y", "unused x"}, "1 of the 2 replicas"},
		"both replicas counted, one that reads it": {primary(2, 0, 1), []string{"+duplicate z for y"}, ""},
		"a replica that could not be read":         {with(primary(1, 0), func(f *IndexFacts) { f.MissServer("other", "It is down.") }), []string{"duplicate z for y", "unused x"}, "other"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			found := judge(tt.facts, testSpelling)
			if got := told(found); !slices.Equal(got, tt.want) {
				t.Errorf("found %q, want %q", got, tt.want)
			}
			for _, f := range found {
				if f.held != "" && !strings.Contains(f.held, tt.why) {
					t.Errorf("held since %q, want %q", f.held, tt.why)
				}
			}
		})
	}
	if err := with(reportFacts(), func(f *IndexFacts) { f.Server = "1" }).AddServer("other", with(reportFacts(), func(f *IndexFacts) { f.Server = "2" })); err == nil {
		t.Error("another cluster's server was counted")
	}
}

// A DROP waits for every server that serves reads, however the customer's saved connections reach them.
func TestAddServerCountsEach(t *testing.T) {
	type server struct {
		name     string
		instance string
		group    string
		standby  bool
		replicas int
		peers    int
		readers  []string
	}
	facts := func(s server) *IndexFacts {
		f := reportFacts(btree("x", 0, key("a")))
		f.Server, f.Instance, f.Group, f.Standby, f.Replicas, f.Peers = "cluster", s.instance, s.group, s.standby, s.replicas, s.peers
		for _, r := range s.readers {
			f.LogReaders = append(f.LogReaders, LogReader{Name: r, Replica: true})
		}
		return f
	}
	tests := map[string]struct {
		servers     []server
		notReplicas []string
		refused     error
		held        string
	}{
		"its replica":                       {servers: []server{{instance: "p", replicas: 1}, {instance: "r", standby: true}}},
		"the primary again":                 {servers: []server{{instance: "p", replicas: 1}, {instance: "p", replicas: 1}}, refused: ErrCounted, held: "none is counted"},
		"the primary again, unnamed":        {servers: []server{{replicas: 1}, {replicas: 1}}, refused: ErrNotReplica, held: "none is counted"},
		"one replica twice":                 {servers: []server{{instance: "p", replicas: 2}, {instance: "r", standby: true}, {instance: "r", standby: true}}, refused: ErrCounted, held: "1 of the 2"},
		"a replica with one of its own":     {servers: []server{{instance: "p", replicas: 1}, {instance: "r", standby: true, replicas: 1}}, held: "1 of the 2"},
		"and that one too":                  {servers: []server{{instance: "p", replicas: 1}, {instance: "r", standby: true, replicas: 1}, {instance: "q", standby: true}}},
		"from a replica, its primary":       {servers: []server{{instance: "r", standby: true}, {instance: "p", replicas: 2}}, held: "1 of the 2"},
		"a member alone":                    {servers: []server{{instance: "a", group: "g", peers: 2}}, held: "2 replicas attached"},
		"one member of two others":          {servers: []server{{instance: "a", group: "g", peers: 2}, {instance: "b", group: "g", peers: 2}}, held: "1 of the 2"},
		"every member":                      {servers: []server{{instance: "a", group: "g", peers: 2}, {instance: "b", group: "g", peers: 2}, {instance: "c", group: "g", peers: 2}}},
		"a backup of the primary's":         {servers: []server{{instance: "p", replicas: 1, readers: []string{"b, session 1"}}}, notReplicas: []string{"b, session 1"}},
		"its name on a replica":             {servers: []server{{instance: "p", replicas: 2, readers: []string{"b, session 1", "r, session 2"}}, {instance: "r", standby: true, replicas: 1, readers: []string{"b, session 1"}}}, notReplicas: []string{"b, session 1"}, held: "1 of the 2"},
		"a backup of the replica's as well": {servers: []server{{instance: "p", replicas: 2, readers: []string{"b, session 1", "r, session 2"}}, {instance: "r", name: "east", standby: true, replicas: 1, readers: []string{"b, session 1"}}}, notReplicas: []string{"b, session 1", "b, session 1 on east"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := facts(tt.servers[0])
			f.NotReplicas(tt.notReplicas)
			var refused error
			for _, s := range tt.servers[1:] {
				if err := f.AddServer(s.name, facts(s)); err != nil {
					refused = err
				}
			}
			if !errors.Is(refused, tt.refused) {
				t.Errorf("refused: %v, want %v", refused, tt.refused)
			}
			f.begin()
			if got := f.uncounted(); (got == "") != (tt.held == "") || !strings.Contains(got, tt.held) {
				t.Errorf("held since %q, want %q", got, tt.held)
			}
		})
	}
}

// Whatever a table's indexes are, running every DROP at once loses nothing: each index dropped as covered keeps the
// one named, no index something needs goes, and a foreign key that had an index has one still.
func TestIndexRulesDropNothingNeeded(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	columns := []string{"a", "b", "c"}
	pick := func() []string {
		p := r.Perm(len(columns))[:1+r.IntN(len(columns))]
		out := make([]string, len(p))
		for i, c := range p {
			out[i] = columns[c]
		}
		return out
	}
	dropped := 0
	for run := range 20000 {
		var indexes []*IndexFact
		for i := range 1 + r.IntN(6) {
			x := btree(fmt.Sprintf("x%d", i), uint64(r.IntN(2)), key(pick()...))
			switch r.IntN(8) {
			case 0:
				unique(x)
			case 1:
				owned(x)
			case 2:
				x.Filter = "a > 1"
			case 3:
				x.Include = []string{"d"}
			case 4:
				x.Uses = nil
			case 5:
				hidden(x)
			}
			indexes = append(indexes, x)
		}
		f := reportFacts(indexes...)
		f.Keys = []KeyFact{fk("one", pick()...), fk("two", pick()...)}
		gone := map[*IndexFact]*finding{}
		for _, d := range judge(f, testSpelling) {
			if d.create == nil && d.held == "" {
				if gone[d.index] != nil {
					t.Fatalf("run %d: %s is dropped twice", run, d.index.Name)
				}
				gone[d.index] = d
				dropped++
			}
		}
		for x, d := range gone {
			if x.Owner != "" || x.Unique && d.keeper == nil {
				t.Fatalf("run %d: %s is needed, and dropped: %+v", run, x.Name, x)
			}
			if d.keeper != nil && (gone[d.keeper] != nil || !replaces(d.keeper, x)) {
				t.Fatalf("run %d: %s is dropped for %s, which is dropped or does not serve", run, x.Name, d.keeper.Name)
			}
		}
		for _, k := range f.Keys {
			had, has := false, false
			for _, x := range indexes {
				had = had || serves(x, k.Columns)
				has = has || serves(x, k.Columns) && gone[x] == nil
			}
			if had && !has {
				t.Fatalf("run %d: every index of the foreign key on %v is dropped", run, k.Columns)
			}
		}
	}
	if dropped == 0 {
		t.Error("nothing was dropped")
	}
}

func TestNewIndexName(t *testing.T) {
	f := reportFacts(btree("t_a_idx", 1, key("b")))
	names := f.names()
	limited := IndexSpelling{NameLimit: 12}
	for _, tt := range []struct {
		x    NewIndex
		want string
	}{
		{NewIndex{Schema: "public", Table: "t", Columns: []string{"a"}}, "t_a_idx1"},
		{NewIndex{Schema: "public", Table: "T", Columns: []string{"A"}}, "T_A_IDX2"},
		{NewIndex{Schema: "public", Table: "orders", Columns: []string{"customer"}}, "orders_c_idx"},
		{NewIndex{Schema: "public", Table: "orders", Columns: []string{"cust"}}, "orders__idx1"},
	} {
		if got := names.index(tt.x, limited).Name; got != tt.want {
			t.Errorf("%s(%v) is named %q, want %q", tt.x.Table, tt.x.Columns, got, tt.want)
		}
	}
}

func TestQueriesBetween(t *testing.T) {
	before := &QueryCounters{ReadTime: reportNow, Dropped: 3, Queries: []*QueryCounter{
		{ID: "still", Key: "still", Calls: 5, Total: 50}, {ID: "ran", Key: "ran", Calls: 5, Rows: 5, Total: 50}, {ID: "evicted", Key: "evicted", Calls: 9, Total: 90},
		{ID: "compiled", Key: "compiled/1", Calls: 7, Total: 7}, {ID: "plans", Key: "plans/1", Calls: 1, Total: 1}, {ID: "plans", Key: "plans/2", Calls: 1, Total: 1},
	}}
	after := &QueryCounters{ReadTime: reportNow.Add(time.Minute), Dropped: 4, Queries: []*QueryCounter{
		{ID: "still", Key: "still", Calls: 5, Total: 50}, {ID: "ran", Key: "ran", Calls: 7, Rows: 9, Total: 80}, {ID: "evicted", Key: "evicted", Calls: 1, Total: 4}, {ID: "new", Key: "new", Calls: 2, Total: 6},
		{ID: "compiled", Key: "compiled/2", Calls: 7, Total: 8}, {ID: "plans", Key: "plans/1", Calls: 3, Total: 3}, {ID: "plans", Key: "plans/2", Calls: 2, Total: 5},
	}}
	got := before.Between(after)
	var ran []string
	for _, q := range got.Queries {
		ran = append(ran, fmt.Sprintf("%s %d %v", q.ID, q.Calls, q.Total))
	}
	if want := []string{"ran 2 30", "evicted 1 4", "new 2 6", "compiled 7 8", "plans 3 6"}; !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
	if got.Dropped != 1 || !got.Since.Equal(reportNow) {
		t.Errorf("dropped %d since %s", got.Dropped, got.Since)
	}
}

// An index of a table kept by its key ends with that key unseen, which one that replaces it may not give.
func TestIndexRulesSayWhatOrderGoes(t *testing.T) {
	clustered := func(x *IndexFact) { x.Owner, x.Whole = "the primary key", true }
	for name, tt := range map[string]struct {
		indexes []*IndexFact
		says    bool
	}{
		"another column next":     {[]*IndexFact{btree("pk", 3, key("id"), clustered), btree("x", 3, key("a")), btree("y", 3, key("a", "b"))}, true},
		"the key next":            {[]*IndexFact{btree("pk", 3, key("id"), clustered), btree("x", 3, key("a")), btree("y", 3, key("a", "id"))}, false},
		"a part of the key next":  {[]*IndexFact{btree("pk", 3, key("id", "at"), clustered), btree("x", 3, key("a")), btree("y", 3, key("a", "id"))}, false},
		"twins":                   {[]*IndexFact{btree("pk", 3, key("id"), clustered), btree("x", 3, key("a")), btree("y", 3, key("a"))}, false},
		"a table not kept by one": {[]*IndexFact{btree("pk", 3, key("id"), owned), btree("x", 3, key("a")), btree("y", 3, key("a", "b"))}, false},
	} {
		t.Run(name, func(t *testing.T) {
			found := judge(reportFacts(tt.indexes...), testSpelling)
			if len(found) != 1 {
				t.Fatalf("found %q", told(found))
			}
			if said := strings.Contains(strings.Join(found[0].b.Cautions, " "), "in the order of the table's key, id"); said != tt.says {
				t.Errorf("says %q", found[0].b.Cautions)
			}
		})
	}
}

// No sentence of a finding calls a drop safe.
func TestIndexRulesWords(t *testing.T) {
	f := reportFacts(btree("x", 0, key("a")), btree("y", 0, key("a")), btree("z", 0, key("a", "b"), invalid))
	f.Replicas = 2
	for _, d := range judge(f, testSpelling) {
		for _, s := range append(d.b.Cautions, d.held) {
			if strings.Contains(strings.ToLower(s), "safe") {
				t.Errorf("%q", s)
			}
		}
	}
}

// undefined is an engine that could not read the statement that makes an index.
type undefined struct{ IndexReporter }

func (undefined) DefineIndexes(context.Context, []*IndexFact) error { return nil }

func (undefined) IndexSpelling() IndexSpelling {
	spelling := testSpelling
	spelling.Drop = func(x *IndexFact) []*dbselectv1.IndexStatement {
		return []*dbselectv1.IndexStatement{DropsIndex(PlainForm, "DROP INDEX "+x.Name, x.Definition)}
	}
	return spelling
}

// A DROP always has what takes it back beside it.
func TestReportIndexesNeedsADefinition(t *testing.T) {
	for definition, want := range map[string]int{"": 0, "CREATE INDEX x ON t (a)": 1} {
		facts := reportFacts(btree("x", 0, key("a"), func(x *IndexFact) { x.Definition = definition }))
		report, err := ReportIndexes(t.Context(), undefined{}, facts, []string{"public"})
		if err != nil {
			t.Fatal(err)
		}
		found := report.GetFindings()
		if len(found) != 1 || len(found[0].GetStatements()) != want || (found[0].GetHeld() == "") != (want == 1) {
			t.Errorf("with the definition %q: %v", definition, found)
		}
	}
}
