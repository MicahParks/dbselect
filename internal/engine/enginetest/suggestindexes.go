package enginetest

import (
	"maps"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Planned is a schema whose queries need an index, or nearly, for the suite of what their plans show is missing.
type Planned struct {
	// DB plans the queries, and Owner makes the schema and the indexes: DB where nil.
	DB, Owner engine.DB
	// Make makes the schema and Drop removes it, one refused before the suite being no failure.
	Make, Drop []string
	Schemas    []string
	// Table begins the names of its tables, where the schema holds others.
	Table   string
	Queries map[string]PlannedQuery
	// Reads runs a query and returns how many rows of its tables it read, and the indexes it read them by.
	Reads func(t *testing.T, sql string) (rows float64, indexes []string)
	// Tried is what tries an index that is not there, empty where the server has nothing that could.
	Tried string
	// Unchanged reads what no planning may change.
	Unchanged func(t *testing.T) string
}

// PlannedQuery is a query as the server lists it, and what its plan is to show.
type PlannedQuery struct {
	// SQL is its text, with its values left out where the server does so, Sample as it once ran, and Run as the suite is
	// to run it: SQL where empty.
	SQL, Sample, Run string
	// Database is where it ran, whose tables it names alone.
	Database string
	Typed    bool
	// Calls and Returned are what the server counted: how often it ran, and the rows each call returned.
	Calls, Returned uint64
	// Want is the columns of each index suggested, and what follows a mismatch's "mismatch " or an index to widen's
	// " widens ". None is a query passed over.
	Want []string
	// Passed is how the reason begins that it is passed over for, and Remedy what its remedy holds.
	Passed, Remedy string
	// Untried is a query whose index the server cannot try.
	Untried bool
}

func (q PlannedQuery) statistic() engine.PlannedQuery {
	return engine.PlannedQuery{Typed: q.Typed, QueryStatistic: dbselectv1.QueryStatistic_builder{
		Query: new(q.SQL), Sample: new(q.Sample), Database: new(q.Database), Calls: new(q.Calls), Rows: new(q.Calls * q.Returned), TotalMillis: new(float64(1000)),
	}.Build()}
}

// Suggest plans the queries, as one request would.
func Suggest(t *testing.T, db engine.DB, queries ...engine.PlannedQuery) *dbselectv1.IndexSuggestions {
	t.Helper()
	done := 0
	out, err := engine.SuggestIndexes(t.Context(), db, db.(engine.QueryPlanner), queries, func(n int) { done = n })
	if err != nil {
		t.Fatal(err)
	}
	if done != len(queries) || out.GetPlanned() != uint32(len(queries)) {
		t.Errorf("%d of %d queries are told planned, and %d returned", done, len(queries), out.GetPlanned())
	}
	return out
}

// SuggestIndexes plans each query and checks what its plan shows is missing. Each index suggested is made for real: the
// server must then read fewer rows, by it, and what takes it back must leave the catalog as it was.
func SuggestIndexes(t *testing.T, p Planned) {
	owner := p.Owner
	if owner == nil {
		owner = p.DB
	}
	Try(t, owner, p.Drop...)
	ExecCommitted(t, owner, p.Make...)
	t.Cleanup(func() { Try(t, owner, p.Drop...) })
	unchanged := ""
	if p.Unchanged != nil {
		unchanged = p.Unchanged(t)
	}
	before := catalogOf(t, Reported{DB: p.DB, Schemas: p.Schemas, Table: p.Table}, true)
	made := map[string][]suggested{}
	for _, name := range slices.Sorted(maps.Keys(p.Queries)) {
		q := p.Queries[name]
		t.Run(name, func(t *testing.T) {
			out := Suggest(t, p.DB, q.statistic())
			var got []string
			for _, f := range out.GetFindings() {
				said := strings.Join(f.GetColumns(), ", ")
				if f.GetKind() == dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_MISMATCH {
					said = "mismatch " + said
				}
				if f.GetWidensIndex() != "" {
					said += " widens " + f.GetWidensIndex()
				}
				got = append(got, f.GetTable()+": "+said)
			}
			if !slices.Equal(got, q.Want) {
				t.Fatalf("suggested %q, want %q: passed %v, findings %v", got, q.Want, out.GetPassed(), out.GetFindings())
			}
			switch {
			case len(q.Want) > 0 && len(out.GetPassed()) > 0:
				t.Errorf("passed over too: %v", out.GetPassed())
			case len(q.Want) == 0 && (len(out.GetPassed()) != 1 || !strings.HasPrefix(out.GetPassed()[0].GetReason(), q.Passed) || q.Passed == "" || !strings.Contains(out.GetPassed()[0].GetRemedy(), q.Remedy)):
				t.Errorf("passed over for %v, want %q, %q", out.GetPassed(), q.Passed, q.Remedy)
			}
			run := q.SQL
			if q.Run != "" {
				run = q.Run
			}
			for _, f := range out.GetFindings() {
				if f.GetKind() != dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_MISSING {
					if len(f.GetStatements()) > 0 || len(f.GetCautions()) == 0 {
						t.Errorf("%v", f)
					}
					continue
				}
				p.checks(t, q, f)
				for _, s := range f.GetStatements() {
					made[s.GetSql()] = append(made[s.GetSql()], suggested{query: name, run: run, index: f.GetIndex(), undo: s.GetUndo()})
				}
			}
		})
	}
	for _, create := range slices.Sorted(maps.Keys(made)) {
		t.Run(create, func(t *testing.T) { p.proves(t, owner, create, made[create]) })
	}
	if p.Unchanged != nil {
		if now := p.Unchanged(t); now != unchanged {
			t.Errorf("planning changed what the database holds: %s was %s", now, unchanged)
		}
	}
	after := catalogOf(t, Reported{DB: p.DB, Schemas: p.Schemas, Table: p.Table}, true)
	if !maps.Equal(before, after) {
		t.Errorf("the indexes became\n%v\nwant\n%v", after, before)
	}
}

// suggested is a query an index was suggested for, and what takes the index back.
type suggested struct{ query, run, index, undo string }

// checks that a finding says all it should of where it came from.
func (p Planned) checks(t *testing.T, q PlannedQuery, f *dbselectv1.IndexFinding) {
	t.Helper()
	if len(f.GetReasons()) != len(f.GetColumns()) || len(f.GetQueries()) != 1 || len(f.GetStatements()) == 0 {
		t.Fatalf("a finding without its reasons, its query, or its statements: %v", f)
	}
	from := f.GetQueries()[0]
	if from.GetOperation() == "" || from.GetRowsRead()*from.GetLoops() < 10_000 || from.GetRowsFound() >= from.GetRowsRead() {
		t.Errorf("the scan it replaces: %v", from)
	}
	tried := p.Tried
	if q.Untried {
		tried = ""
	}
	if f.GetTriedWith() != tried || from.HasCostBefore() && from.GetCostAfter() >= from.GetCostBefore() {
		t.Errorf("tried with %q, want %q: %v", f.GetTriedWith(), tried, from)
	}
}

// proves makes an index suggested, and checks that the server reads it for each query it was suggested for, and fewer
// rows than without it.
func (p Planned) proves(t *testing.T, owner engine.DB, create string, queries []suggested) {
	without := make([]float64, len(queries))
	for i, q := range queries {
		without[i], _ = p.Reads(t, q.run)
	}
	ExecCommitted(t, owner, create)
	defer ExecCommitted(t, owner, queries[0].undo)
	for i, q := range queries {
		with, indexes := p.Reads(t, q.run)
		if !slices.ContainsFunc(indexes, func(x string) bool { return strings.EqualFold(x, q.index) }) || with >= without[i] {
			t.Errorf("%s: read %.0f rows without it, %.0f with it, by %q", q.query, without[i], with, indexes)
		} else {
			t.Logf("%s: %.0f rows, then %.0f", q.query, without[i], with)
		}
	}
}
