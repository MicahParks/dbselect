package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// scanning is a query of one scan of public.t, 100,000 rows of it.
func scanning(text string, with ...func(*TableScan)) queryScans {
	s := TableScan{TableName: TableName{"public", "t"}, Operation: "Seq Scan", Rows: 100_000}
	for _, w := range with {
		w(&s)
	}
	return queryScans{
		query: PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(text), TotalMillis: new(float64(len(text)))}.Build()},
		scans: []TableScan{s},
	}
}

func by(kind ConditionKind, columns ...string) func(*TableScan) {
	return func(s *TableScan) {
		for _, c := range columns {
			s.Predicates = append(s.Predicates, ScanPredicate{Column: c, Kind: kind})
		}
	}
}

func equals(columns ...string) func(*TableScan) { return by(ConditionEqual, columns...) }
func ranges(columns ...string) func(*TableScan) { return by(ConditionRange, columns...) }
func keeping(rows float64) func(*TableScan)     { return func(s *TableScan) { s.Kept = rows } }
func counting(rows float64) func(*TableScan) {
	return func(s *TableScan) { s.Kept, s.measured = rows, true }
}
func otherConditions(n int) func(*TableScan) { return func(s *TableScan) { s.Rest = n } }
func holding(rows float64) func(*TableScan)  { return func(s *TableScan) { s.Rows = rows } }
func looping(n float64) func(*TableScan)     { return func(s *TableScan) { s.Loops = n } }
func costing(part float64) func(*TableScan)  { return func(s *TableScan) { s.Share = part } }
func unseenValues(s *TableScan) {
	for i := range s.Predicates {
		s.Predicates[i].Unseen = true
	}
}
func wanting(rows float64, columns ...string) func(*TableScan) {
	return func(s *TableScan) {
		s.Limit = rows
		for _, c := range columns {
			name, order, _ := strings.Cut(c, " ")
			s.Sort = append(s.Sort, IndexPart{Column: name, Order: order})
		}
	}
}
func joins(rows float64, columns ...string) func(*TableScan) {
	return func(s *TableScan) { s.Joins = append(s.Joins, ScanJoin{Columns: columns, Rows: rows}) }
}
func joinsParent(rows float64, column string) func(*TableScan) {
	return func(s *TableScan) {
		s.Joins = append(s.Joins, ScanJoin{Columns: []string{column}, Rows: rows, Other: TableName{"public", "parent"}, Key: []string{"id"}})
	}
}

// joinsPart is a join whose other side a plan gives a part of its rows for, by what it compares of them.
func joinsPart(part float64, filter string) func(*TableScan) {
	return func(s *TableScan) {
		s.Joins = append(s.Joins, ScanJoin{Columns: []string{"customer"}, Part: part, Other: TableName{"public", "parent"}, Key: []string{"id"}, Filters: []string{filter}})
	}
}
func until(rows float64) func(*TableScan) { return func(s *TableScan) { s.Until = rows } }

// columnsOfT are public.t's: customer finds 10 rows, day 100, kind 20,000, flag half of them, code 1,000 of one value,
// gone is NULL but for one row in a hundred, and blank holds no statistics.
var columnsOfT = map[string]ColumnFact{
	"customer": {Distinct: 10_000, Bytes: 8},
	"day":      {Distinct: 1_000, Bytes: 8},
	"kind":     {Distinct: 5, Bytes: 8},
	"flag":     {Distinct: 2, Bytes: 1},
	"code":     {Distinct: 100, Bytes: 40},
	"at":       {Distinct: 100_000, Bytes: 8},
	"gone":     {Distinct: 10, Nulls: 0.99, Bytes: 8},
	"rare":     {Distinct: 10, Nulls: 0.001, Bytes: 8},
	"blank":    {Bytes: 8, Remedy: "ANALYZE t;"},
	"body":     {Distinct: 100_000, Refused: true},
	"wide":     {Distinct: 100_000, Bytes: 4000},
	"half":     {Distinct: 1_000, Bytes: 2000},
}

var columnsOfAll = map[TableName]map[string]ColumnFact{
	{"public", "t"}:      columnsOfT,
	{"public", "parent"}: {"id": {Distinct: 20_000}, "email": {Remedy: "ANALYZE parent;"}},
}

func candidateFacts(indexes ...*IndexFact) *IndexFacts {
	f := reportFacts(indexes...)
	f.Tables[TableName{"public", "t"}].Rows = new(uint64(100_000))
	f.Tables[TableName{"public", "parent"}] = &TableFact{Schema: "public", Name: "parent", Rows: new(uint64(20_000))}
	f.Indexes = append(f.Indexes, &IndexFact{Schema: "public", Table: "parent", Name: "parent_pkey", Shape: IndexOrdered, Unique: true, Owner: "the primary key", Keys: key("id")})
	return f
}

// toldOf is what is found, in words a test can read: each candidate's columns, the index it widens, and its queries,
// each mismatch, and why each query is passed over.
func toldOf(found []*dbselectv1.IndexFinding, passed passedQueries) []string {
	var out []string
	for _, f := range found {
		said := strings.Join(f.GetColumns(), ", ")
		if f.GetKind() == dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_MISMATCH {
			said = "mismatch " + said
		}
		if f.GetWidensIndex() != "" {
			said += " widens " + f.GetWidensIndex()
		}
		if len(f.GetForeignKeys()) > 0 {
			said += " serves " + strings.Join(f.GetForeignKeys(), ", ")
		}
		if n := len(f.GetQueries()); n > 1 {
			said += fmt.Sprintf(" for %d queries", n)
		}
		out = append(out, said)
	}
	for why := range passed {
		said := "passed: " + why.Reason
		if why.Remedy != "" {
			said += " " + why.Remedy
		}
		out = append(out, said)
	}
	return out
}

func TestIndexCandidates(t *testing.T) {
	passes := func(p *PassedOver) []string { return []string{"passed: " + p.Reason} }
	tests := map[string]struct {
		facts *IndexFacts
		read  []queryScans
		want  []string
		looks bool
	}{
		"one value":                       {read: []queryScans{scanning("q", equals("customer"))}, want: []string{"customer"}},
		"the one that finds fewest first": {read: []queryScans{scanning("q", equals("code", "day", "kind"), keeping(1))}, want: []string{"day, code"}},
		"one that is enough alone":        {read: []queryScans{scanning("q", equals("kind", "customer", "flag"))}, want: []string{"customer"}},
		"what every index carries is left off": {
			facts: candidateFacts(btree("t_pkey", 9, key("id"), func(x *IndexFact) { x.Owner, x.Whole = "the primary key", true })),
			read:  []queryScans{scanning("q", equals("customer"), wanting(10, "day", "id"), keeping(3000))}, want: []string{"customer, day"},
		},
		"an order an index carries already": {
			facts: candidateFacts(btree("t_pkey", 9, key("id"), func(x *IndexFact) { x.Owner, x.Whole = "the primary key", true }), btree("t_kind", 9, key("kind"))),
			read:  []queryScans{scanning("q", equals("kind"), wanting(10, "id"))}, want: passes(passedServed),
		},
		"enough rows before long":         {read: []queryScans{scanning("q", equals("kind"), until(10), keeping(20_000))}, want: passes(passedSmall)},
		"enough rows at last":             {read: []queryScans{scanning("q", equals("customer"), until(10), keeping(10))}, want: []string{"customer"}},
		"enough rows, by a guess":         {read: []queryScans{scanning("q", equals("blank"), until(10), keeping(20_000))}, want: []string{"passed: " + passedNoCounts + " ANALYZE t;"}},
		"the first rows of a table":       {read: []queryScans{scanning("q", until(10))}, want: passes(passedSmall)},
		"a join's other side by its part": {read: []queryScans{scanning("q", joinsPart(0.0005, "id"))}, want: []string{"customer"}},
		"a join's other side by a guess":  {read: []queryScans{scanning("q", joinsPart(0.1, "email"))}, want: []string{"passed: " + passedNoCounts + " ANALYZE parent;"}},
		"each keeps too many":             {read: []queryScans{scanning("q", equals("kind", "flag"))}, want: passes(passedMany)},
		"no value in most rows":           {read: []queryScans{scanning("q", by(ConditionNull, "gone"))}, want: passes(passedMany)},
		"no value in few rows":            {read: []queryScans{scanning("q", by(ConditionNull, "rare"))}, want: []string{"rare"}},
		"a list of values":                {read: []queryScans{scanning("q", by(ConditionIn, "customer"))}, want: []string{"customer"}},
		"a list of too many": {read: []queryScans{scanning("q", func(s *TableScan) {
			s.Predicates = []ScanPredicate{{Column: "code", Kind: ConditionIn, Values: 60}}
		})}, want: passes(passedMany)},

		"a range the plan can size":             {read: []queryScans{scanning("q", ranges("at"), keeping(100))}, want: []string{"at"}},
		"a range of most rows":                  {read: []queryScans{scanning("q", ranges("at"), keeping(60_000))}, want: passes(passedMany)},
		"a range it cannot size":                {read: []queryScans{scanning("q", ranges("at"), keeping(500), unseenValues)}, want: passes(passedRange)},
		"a value, then a range":                 {read: []queryScans{scanning("q", ranges("at"), equals("code"), keeping(10))}, want: []string{"code, at"}},
		"a value, then a range it cannot size":  {read: []queryScans{scanning("q", ranges("at"), equals("code"), keeping(333), unseenValues)}, want: []string{"code, at"}},
		"a value that is enough without it":     {read: []queryScans{scanning("q", ranges("at"), equals("customer"), keeping(3), unseenValues)}, want: []string{"customer"}},
		"two ranges, one in the key":            {read: []queryScans{scanning("q", ranges("at", "day"), equals("code"), keeping(300))}, want: []string{"code"}},
		"a range and a value of one column":     {read: []queryScans{scanning("q", ranges("customer"), equals("customer"))}, want: []string{"customer"}},
		"a low value beside a range that finds": {read: []queryScans{scanning("q", ranges("at"), equals("flag"), keeping(40))}, want: []string{"flag, at"}},

		"sorted, a few wanted":                       {read: []queryScans{scanning("q", wanting(10, "at DESC"))}, want: []string{"at"}},
		"sorted both ways":                           {read: []queryScans{scanning("q", wanting(10, "at DESC", "customer"))}, want: []string{"at DESC, customer"}},
		"a value that many rows have, then the sort": {read: []queryScans{scanning("q", equals("flag"), keeping(50_000), wanting(10, "at"))}, want: []string{"flag, at"}},
		"a value, then the sort":                     {read: []queryScans{scanning("q", equals("kind"), wanting(10, "at DESC"))}, want: []string{"kind, at"}},
		"sorted, every row wanted":                   {read: []queryScans{scanning("q", wanting(0, "at"))}, want: passes(passedWhole)},
		"sorted, too many wanted":                    {read: []queryScans{scanning("q", wanting(50_000, "at"))}, want: passes(passedMany)},
		"sorted, with a list of values":              {read: []queryScans{scanning("q", by(ConditionIn, "kind"), wanting(10, "at"))}, want: passes(passedMany)},
		"sorted, with a filter that keeps half":      {read: []queryScans{scanning("q", otherConditions(1), keeping(50_000), wanting(10, "at"))}, want: []string{"at"}},
		"sorted, with a filter that keeps few":       {read: []queryScans{scanning("q", otherConditions(1), keeping(20), wanting(10, "at"))}, want: passes(passedRest)},
		"sorted, with a filter not sized":            {read: []queryScans{scanning("q", otherConditions(1), wanting(10, "at"))}, want: passes(passedRest)},
		"sorted by the column of its range":          {read: []queryScans{scanning("q", ranges("at"), unseenValues, wanting(10, "at"))}, want: []string{"at"}},
		"sorted by another than its range":           {read: []queryScans{scanning("q", ranges("day"), unseenValues, wanting(10, "at"))}, want: passes(passedRange)},

		"joined to a few rows":           {read: []queryScans{scanning("q", joins(20, "customer"))}, want: []string{"customer"}},
		"joined to a few, with a filter": {read: []queryScans{scanning("q", joins(20, "code"), equals("day"))}, want: []string{"code, day"}},
		"joined to many rows":            {read: []queryScans{scanning("q", joins(50_000, "customer"))}, want: passes(passedMany)},
		"joined by a column not counted": {read: []queryScans{scanning("q", joins(20, "blank"))}, want: []string{"passed: " + passedNoCounts + " ANALYZE t;"}},
		"joined to the key of a table":   {read: []queryScans{scanning("q", joinsParent(20, "blank"))}, want: []string{"blank"}},
		"read for each row of another":   {read: []queryScans{scanning("q", holding(2000), looping(5000), joins(5000, "customer"))}, want: []string{"customer"}},
		"read once, and small":           {read: []queryScans{scanning("q", holding(2000), equals("customer"))}, want: passes(passedSmall)},
		"read often, and tiny":           {read: []queryScans{scanning("q", holding(50), looping(5000), joins(5000, "customer"))}, want: passes(passedSmall)},
		"a small part of the query":      {read: []queryScans{scanning("q", equals("customer"), costing(0.02))}, want: passes(passedShare)},

		"every row":                        {read: []queryScans{scanning("q")}, want: passes(passedWhole)},
		"an expression":                    {read: []queryScans{scanning("q", otherConditions(1))}, want: passes(passedRest)},
		"no statistics":                    {read: []queryScans{scanning("q", equals("blank"))}, want: []string{"passed: " + passedNoCounts + " ANALYZE t;"}},
		"no statistics, but counted":       {read: []queryScans{scanning("q", equals("blank"), counting(3))}, want: []string{"blank"}},
		"no statistics, and a guess":       {read: []queryScans{scanning("q", equals("blank"), keeping(3))}, want: []string{"passed: " + passedNoCounts + " ANALYZE t;"}},
		"no statistics beside one that is": {read: []queryScans{scanning("q", equals("blank", "customer"))}, want: []string{"customer"}},
		"a column no index holds":          {read: []queryScans{scanning("q", equals("body"))}, want: passes(passedWide)},
		"a column wider than a key":        {read: []queryScans{scanning("q", equals("wide"))}, want: passes(passedWide)},
		"two columns wider than a key":     {read: []queryScans{scanning("q", equals("half"), ranges("wide"), keeping(1))}, want: []string{"half"}},
		"a table it may not see": {read: []queryScans{scanning("q", equals("customer"), func(s *TableScan) { s.Name = "hidden" })},
			want: passes(passedUnseen)},
		"a comparison by another type": {read: []queryScans{scanning("q", func(s *TableScan) { s.Mismatches = []ColumnMismatch{{"customer", "why"}} }), scanning("r", func(s *TableScan) { s.Mismatches = []ColumnMismatch{{"customer", "why"}} })},
			want: []string{"mismatch customer for 2 queries"}},
		"a comparison by another type that another index makes up for": {read: []queryScans{scanning("q", equals("day"), func(s *TableScan) { s.Mismatches = []ColumnMismatch{{"customer", "why"}} })},
			want: []string{"day"}},

		"an index that serves":                  {facts: candidateFacts(btree("x", 3, key("customer", "at"))), read: []queryScans{scanning("q", equals("customer"))}, want: passes(passedServed)},
		"an index that serves in another order": {facts: candidateFacts(btree("x", 3, key("code", "day"))), read: []queryScans{scanning("q", equals("day", "code"), keeping(1))}, want: passes(passedServed)},
		"an index that sorts":                   {facts: candidateFacts(btree("x", 3, []IndexPart{{Column: "at", Order: "DESC"}})), read: []queryScans{scanning("q", wanting(5, "at"))}, want: passes(passedServed)},
		"an index that sorts another way":       {facts: candidateFacts(btree("x", 3, []IndexPart{{Column: "at", Order: "DESC NULLS LAST"}})), read: []queryScans{scanning("q", wanting(5, "at DESC"))}, want: []string{"at"}},
		"a partial index":                       {facts: candidateFacts(btree("x", 3, key("customer"), where("flag"))), read: []queryScans{scanning("q", equals("customer"))}, want: []string{"customer"}},
		"an index not finished": {facts: candidateFacts(btree("x", 3, key("customer"), invalid)), read: []queryScans{scanning("q", equals("customer"))},
			want: []string{"passed: The index x begins with the columns it filters by, and no query can read it. Its build did not finish. REPAIR x"}},
		"an index being built": {facts: candidateFacts(btree("x", 3, key("customer"), invalid, func(x *IndexFact) { x.Wait = "It is being built." })), read: []queryScans{scanning("q", equals("customer"))},
			want: []string{"passed: The index x begins with the columns it filters by, and no query can read it. It is being built."}},
		"an index that is hidden": {facts: candidateFacts(btree("x", 3, key("customer"), hidden)), read: []queryScans{scanning("q", equals("customer"))},
			want: []string{"passed: The index x begins with the columns it filters by, and is hidden from the planner. SHOW x"}},
		"a hidden index beside one that serves": {facts: candidateFacts(btree("x", 3, key("customer"), hidden), btree("y", 3, key("customer"))), read: []queryScans{scanning("q", equals("customer"))}, want: passes(passedServed)},
		"a hidden index that does not serve":    {facts: candidateFacts(btree("x", 3, key("day"), hidden)), read: []queryScans{scanning("q", equals("customer"))}, want: []string{"customer"}},
		"an index on the start of the text": {facts: candidateFacts(btree("x", 3, []IndexPart{{Column: "customer", Prefix: 3}})), read: []queryScans{scanning("q", equals("customer"))},
			want: []string{"customer"}},
		"an index to widen":                    {facts: candidateFacts(btree("x", 3, key("code"))), read: []queryScans{scanning("q", equals("day", "code"), keeping(1))}, want: []string{"code, day widens x"}},
		"an index to widen by a range":         {facts: candidateFacts(btree("x", 3, key("code"))), read: []queryScans{scanning("q", equals("code"), ranges("at"), keeping(1))}, want: []string{"code, at widens x"}},
		"one that carries more is not widened": {facts: candidateFacts(btree("x", 3, key("code"), include("flag"))), read: []queryScans{scanning("q", equals("code"), ranges("at"), keeping(1))}, want: []string{"code, at"}},
		"a unique index is not widened":        {facts: candidateFacts(btree("x", 3, key("code"), unique)), read: []queryScans{scanning("q", equals("code"), ranges("at"), keeping(1))}, want: []string{"code, at"}},
		"a constraint's is not widened":        {facts: candidateFacts(btree("x", 3, key("code"), needed)), read: []queryScans{scanning("q", equals("code"), ranges("at"), keeping(1))}, want: []string{"code, at"}},
		"an index the other way is no less":    {facts: candidateFacts(btree("x", 3, []IndexPart{{Column: "code", Order: "DESC"}})), read: []queryScans{scanning("q", equals("code"), ranges("at"), keeping(1))}, want: []string{"code, at"}},
		"a foreign key's too": {facts: func() *IndexFacts {
			f := candidateFacts()
			f.Keys = []KeyFact{fk("t_customer", "customer")}
			return f
		}(), read: []queryScans{scanning("q", equals("customer"))}, want: []string{"customer serves t_customer"}},

		"alike":                       {read: []queryScans{scanning("q", equals("customer")), scanning("longer", equals("customer"))}, want: []string{"customer for 2 queries"}},
		"one that begins another":     {read: []queryScans{scanning("q", equals("day")), scanning("r", equals("code", "day"), keeping(1))}, want: []string{"day, code for 2 queries"}},
		"one in the middle":           {read: []queryScans{scanning("q", equals("code")), scanning("r", equals("code", "day"), keeping(1))}, want: []string{"code, day for 2 queries"}},
		"the same with two endings":   {read: []queryScans{scanning("q", equals("code"), ranges("at"), keeping(1)), scanning("much longer", equals("code"), wanting(10, "day"))}, want: []string{"code, day for 2 queries"}},
		"two endings that both count": {read: []queryScans{scanning("q", equals("flag"), ranges("at"), keeping(40)), scanning("much longer", equals("flag"), wanting(10, "day"))}, want: []string{"flag, day", "flag, at"}},
		"two that are apart":          {read: []queryScans{scanning("q", equals("customer")), scanning("longer", equals("day"))}, want: []string{"day", "customer"}},

		"found in order, for a seek each row":     {looks: true, read: []queryScans{scanning("q", equals("customer"))}, want: []string{"customer"}},
		"too many to seek each, though few found": {looks: true, read: []queryScans{scanning("q", equals("code"))}, want: passes(passedMany)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			facts := tt.facts
			if facts == nil {
				facts = candidateFacts()
			}
			spelling := IndexSpelling{NameLimit: 63, KeyLimit: 2704, LooksUp: tt.looks, Create: func(NewIndex) []*dbselectv1.IndexStatement { return nil },
				Show: func(x *IndexFact) string { return "SHOW " + x.Name },
				Repair: func(x *IndexFact) []*dbselectv1.IndexStatement {
					return []*dbselectv1.IndexStatement{ChangesIndex(PlainForm, "REPAIR "+x.Name, "")}
				}}
			passed := passedQueries{}
			found := findCandidates(facts, columnsOfAll, tt.read, spelling, passed)
			if got := toldOf(found.findings(facts, spelling), passed); !slices.Equal(got, tt.want) {
				t.Errorf("found\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

// TestIndexCandidateMeasured: what the server counted is believed before what its planner guessed.
func TestIndexCandidateMeasured(t *testing.T) {
	q := scanning("q", ranges("at"), unseenValues, keeping(33_333), func(s *TableScan) { s.Alone = true })
	q.query.SetCalls(100)
	q.query.SetRows(500)
	passed := passedQueries{}
	facts := candidateFacts()
	spelling := IndexSpelling{NameLimit: 63, Create: func(NewIndex) []*dbselectv1.IndexStatement { return nil }}
	found := findCandidates(facts, columnsOfAll, []queryScans{q}, spelling, passed).findings(facts, spelling)
	if len(found) != 1 || found[0].GetQueries()[0].GetRowsFound() != 5 {
		t.Errorf("found %v, passed %v", found, passed)
	}
	q.query.SetRows(3_000_000)
	if found := findCandidates(facts, columnsOfAll, []queryScans{q}, spelling, passed).findings(facts, spelling); len(found) > 0 {
		t.Errorf("a query that returns most of its table has %v", found)
	}
}

// TestIndexReasonSaysThePlan: the planner knows how many rows have one value, where the statistics know a value like any other.
func TestIndexReasonSaysThePlan(t *testing.T) {
	facts := candidateFacts()
	spelling := IndexSpelling{NameLimit: 63, Create: func(NewIndex) []*dbselectv1.IndexStatement { return nil }}
	found := findCandidates(facts, columnsOfAll, []queryScans{scanning("q", equals("flag"), keeping(40))}, spelling, passedQueries{}).findings(facts, spelling)
	if len(found) != 1 || !strings.Contains(strings.Join(found[0].GetReasons(), " "), "about 40 rows of the table match") {
		t.Errorf("found %v", found)
	}
}

// untrying is an engine whose trials fail, or that has nothing to try an index with.
type untrying struct {
	QueryPlanner
	DB
	fails error
}

func (untrying) Describe(error) *dbselectv1.QueryError { return nil }
func (untrying) Untried() string                       { return "No HypoPG." }
func (u untrying) TryIndex(context.Context, PlannedQuery, NewIndex) (*IndexTrial, error) {
	return nil, u.fails
}
func (untrying) IndexSpelling() IndexSpelling {
	return IndexSpelling{NameLimit: 63, Create: func(NewIndex) []*dbselectv1.IndexStatement { return nil }}
}
func (untrying) PlanScans(context.Context, PlannedQuery) ([]TableScan, error) {
	return scanning("q", equals("customer")).scans, nil
}
func (untrying) IndexFacts(context.Context, []string, func(dbselectv1.IndexReportStep)) (*IndexFacts, error) {
	return candidateFacts(), nil
}
func (untrying) ColumnFacts(context.Context, map[TableName][]string) (map[TableName]map[string]ColumnFact, error) {
	return columnsOfAll, nil
}

func TestUntriedSaysWhy(t *testing.T) {
	for _, tt := range []struct {
		fails error
		want  string
	}{
		{nil, "No HypoPG."},
		{errors.New("cache lookup failed for index 7"), "No index was tried, since planning with one that is not there failed. The database could not plan it: cache lookup failed for index 7."},
	} {
		u := untrying{fails: tt.fails}
		got, err := SuggestIndexes(t.Context(), u, u, []PlannedQuery{scanning("q").query}, func(int) {})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.GetFindings()) != 1 || !slices.Equal(got.GetNotes(), []string{tt.want}) {
			t.Errorf("found %d, notes %q, want %q", len(got.GetFindings()), got.GetNotes(), tt.want)
		}
	}
}

func TestPlansOnly(t *testing.T) {
	for sql, plans := range map[string]bool{
		"SELECT * FROM t WHERE a = $1":                                      true,
		"WITH x AS (SELECT 1) SELECT * FROM x":                              true,
		"UPDATE t SET a = 1 WHERE b = 2":                                    true,
		"DELETE FROM t WHERE b = 2":                                         true,
		"update t set a = (select max(b) from u) where c = 'x; delete'":     true,
		"UPDATE t SET a = 1":                                                false,
		"DELETE FROM t":                                                     false,
		"UPDATE t SET a = (SELECT 1 FROM u WHERE b = 2)":                    false,
		"UPDATE t SET a = nextval('s') WHERE b = 2":                         false,
		"DELETE FROM t WHERE b = 2; DROP TABLE t":                           false,
		"SELECT 1; SELECT 2":                                                false,
		"INSERT INTO t SELECT * FROM u":                                     false,
		"WITH x AS (DELETE FROM t WHERE a = 1 RETURNING *) SELECT * FROM x": false,
		"WITH x AS (SELECT 1) DELETE FROM t WHERE a IN (SELECT * FROM x)":   false,
		"SELECT * INTO u FROM t":                                            false,
		"SELECT * FROM t WHERE a = 1 FOR UPDATE":                            false,
		"SELECT * FROM t WHERE a = 1 FOR SHARE":                             false,
		"EXPLAIN ANALYZE DELETE FROM t WHERE a = 1":                         false,
		"CALL f()":   false,
		"":           false,
		"-- nothing": false,
		"UPDATE t SET a = 1 WHERE b = 2 RETURNING *":                                             true,
		"DELETE FROM t WHERE b IN (SELECT c FROM (INSERT INTO u VALUES (1) RETURNING c) AS bad)": false,
	} {
		reads := func(sql string) bool {
			return !MayWrite(sql, sqlsplit.PostgreSQL) && !LocksRows(sql, sqlsplit.PostgreSQL)
		}
		if why := PlansOnly(sql, sqlsplit.PostgreSQL, reads); (why == nil) != plans {
			t.Errorf("%q: %v", sql, why)
		}
	}
	// MySQL runs what a versioned comment hides.
	if PlansOnly("DELETE FROM t WHERE a = 1 /*!50000 OR 1 */", sqlsplit.MySQL, nil) == nil {
		t.Error("code hidden in a comment is planned")
	}
}

func TestLimitOf(t *testing.T) {
	for sql, want := range map[string]float64{
		"SELECT * FROM t LIMIT 10":                           10,
		"SELECT * FROM t LIMIT 20, 10":                       30,
		"SELECT * FROM t LIMIT 10 OFFSET 20":                 30,
		"SELECT * FROM t LIMIT ?":                            0,
		"SELECT * FROM t LIMIT 10 OFFSET ?":                  0,
		"SELECT * FROM (SELECT * FROM t LIMIT 5) x":          0,
		"SELECT * FROM (SELECT * FROM t LIMIT 5) x LIMIT 7;": 7,
		"SELECT 'LIMIT 5' FROM t":                            0,
		"SELECT * FROM t LIMIT 1e3":                          0,
	} {
		if got := LimitOf(sql, sqlsplit.MySQL); got != want {
			t.Errorf("%q asks for %v, want %v", sql, got, want)
		}
	}
}

func TestIndexSuggestionsCarryTheirProof(t *testing.T) {
	facts := candidateFacts(btree("x", 3, key("code")))
	facts.Tables[TableName{"public", "t"}].Writes = new(uint64(77))
	spelling := IndexSpelling{NameLimit: 63, Create: func(x NewIndex) []*dbselectv1.IndexStatement {
		return []*dbselectv1.IndexStatement{CreatesIndex(PlainForm, "CREATE "+x.Name+" "+strings.Join(x.Columns, ","), "DROP "+x.Name)}
	}}
	read := []queryScans{scanning("q", equals("code"), ranges("at"), keeping(12), looping(1))}
	f := findCandidates(facts, columnsOfAll, read, spelling, passedQueries{}).findings(facts, spelling)[0]
	want := dbselectv1.IndexFinding_builder{
		Kind: dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_MISSING.Enum(), Schema: new("public"), Table: new("t"), Index: new("t_code_at_idx"),
		Columns: []string{"code", "at"}, TableRows: new(uint64(100_000)), TableWrites: new(uint64(77)),
		Reasons: []string{
			"code is compared with one value, which about 1,000 rows of the table match.",
			"at is compared with a range, so it comes after what is compared with one value.",
		},
		WidensIndex: new("x"), WidensDefinition: new(""),
		Statements: []*dbselectv1.IndexStatement{CreatesIndex(PlainForm, "CREATE t_code_at_idx code,at", "DROP t_code_at_idx")},
		Queries: []*dbselectv1.CandidateQuery{dbselectv1.CandidateQuery_builder{
			Query: read[0].query.QueryStatistic, Operation: new("Seq Scan"), RowsRead: new(float64(100_000)), RowsFound: new(float64(12)), Loops: new(float64(1)),
		}.Build()},
	}.Build()
	if !proto.Equal(f, want) {
		t.Errorf("found\n%v\nwant\n%v", f, want)
	}
}
