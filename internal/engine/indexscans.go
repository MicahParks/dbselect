package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// QueryPlanner is an engine whose plans show which indexes its queries miss. It plans and runs nothing: what it reads is
// judged by one set of rules (candidates), alike on every engine.
type QueryPlanner interface {
	IndexReporter
	// PlanScans plans a query and returns the tables its plan reads whole, or reads many rows of by an index. What keeps
	// one from being planned, or its plan from being read for certain, is a *PassedOver.
	PlanScans(ctx context.Context, q PlannedQuery) ([]TableScan, error)
	// ColumnFacts is what the engine's statistics say of the columns given.
	ColumnFacts(ctx context.Context, columns map[TableName][]string) (map[TableName]map[string]ColumnFact, error)
}

// IndexTrier is an engine that may plan a query with an index that is not there.
type IndexTrier interface {
	// Untried says what the server lacks to try an index with, where no trial failed, a sentence.
	Untried() string
	// TryIndex plans the query without the index and with it. A nil trial is a server that has nothing to try it with.
	TryIndex(ctx context.Context, q PlannedQuery, x NewIndex) (*IndexTrial, error)
}

// IndexTrial is a query planned with an index that is not there.
type IndexTrial struct {
	// With is what made the trial, as a reader knows it.
	With string
	// Used is a plan that reads the index, and Before and After the planner's estimates of the query's cost, zero where it
	// gives none.
	Used          bool
	Before, After float64
}

// PlannedQuery is a query to plan: one of the server's own list, or one the customer typed.
type PlannedQuery struct {
	*dbselectv1.QueryStatistic
	Typed bool
}

// Returned is how many rows a call returned or changed on average, zero where that is not known.
func (q PlannedQuery) Returned() float64 {
	if q.GetCalls() == 0 {
		return 0
	}
	return float64(q.GetRows()) / float64(q.GetCalls())
}

// PassedOver is why a query has no finding.
type PassedOver struct {
	// Reason is a sentence, and Remedy a statement that would let the query be judged, for the customer to run.
	Reason, Remedy string
	// Runs is a query left out since planning it could run another login's code.
	Runs bool
}

func (p *PassedOver) Error() string { return p.Reason }

// TableScan is a table that a plan reads whole, or many rows of.
type TableScan struct {
	TableName
	// System is a table of the server's own.
	System bool
	// Operation is the plan's own word for it.
	Operation string
	// Rows is how many rows the table has, and Kept how many its conditions leave, zero where that is not known.
	Rows, Kept float64
	// Read is how many of the rows it reads, those its index finds or those before the query has enough, zero for all.
	Read float64
	// Alone is a scan whose rows kept are the rows the query returns, or changes: what the server counted says how many.
	Alone bool
	// Loops is how often one call of the query reads it.
	Loops float64
	// Until is how many rows the query wants of it before it stops, where Read does not say so.
	Until float64
	// Share is the part of the plan's cost it is, or of the rows the plan reads, zero where the engine gives neither.
	Share float64
	// Predicates are the conditions every row must meet that an index could serve, and Rest how many it could not.
	Predicates []ScanPredicate
	Rest       int
	// Mismatches are the comparisons no index on their column serves, for its type or collation.
	Mismatches []ColumnMismatch
	// Joins are what the table is joined to, where looking its rows up for each of the other's would do.
	Joins []ScanJoin
	// Sort is what the rows are sorted by, where that is by the table's columns alone and Limit rows are wanted of it.
	Sort  []IndexPart
	Limit float64
	// measured is a Kept the server counted.
	measured bool
}

// ScanPredicate is a condition on a column.
type ScanPredicate struct {
	Column string
	Kind   ConditionKind
	// Values is how many values a ConditionIn lists, zero where that is not known.
	Values int
	// Unseen is a comparison with a parameter, whose value the planner does not know.
	Unseen bool
}

// ScanJoin is the other side of a join: about Rows rows, each of which looks for the table's rows whose Columns equal
// its own. Other is the table they come from and Key its columns, where each is a plain one.
type ScanJoin struct {
	Columns []string
	Rows    float64
	Other   TableName
	Key     []string
	// Part is the part of Other's rows that look, where the plan does not say how many they are, and Filters the columns of
	// Other that they were chosen by: without statistics of one, how many is a guess.
	Part    float64
	Filters []string
}

// ColumnMismatch is a column that a query compares in a way no index on it serves. Why is a sentence that says what to
// change.
type ColumnMismatch struct{ Column, Why string }

// ColumnFact is what an engine knows of a column.
type ColumnFact struct {
	// Distinct is how many values it holds, zero where the engine keeps no statistics of it, and Nulls the part of its rows
	// that has none.
	Distinct, Nulls float64
	// Bytes is the most a value of it takes in an index's key.
	Bytes int
	// KeyLimit is the most bytes a key of its table holds, zero where that is the engine's own (IndexSpelling.KeyLimit).
	KeyLimit int
	// Refused is a column no ordered index can hold whole.
	Refused bool
	// Remedy is the statement that has the engine gather its statistics, empty where none does, and Caution what an index
	// on it would refuse, a sentence.
	Remedy, Caution string
}

// PlansOnly reports a query that may be planned: one that only reads, or a plain UPDATE or DELETE with a WHERE, which
// planning changes nothing by.
func PlansOnly(sql string, syntax sqlsplit.Syntax, onlyReads func(string) bool) *PassedOver {
	if statements, err := sqlsplit.Split(sql, syntax); err != nil || len(statements) != 1 {
		return &PassedOver{Reason: "It is not one statement."}
	}
	words := sqlsplit.Words(sql, syntax, 1<<20)
	if len(words) == 0 {
		return &PassedOver{Reason: "It is not one statement."}
	}
	lead := strings.ToUpper(words[0])
	if lead == "SELECT" || lead == "WITH" {
		if onlyReads(sql) {
			return nil
		}
		return &PassedOver{Reason: "It may write or lock rows, so it was not planned."}
	}
	if lead != "UPDATE" && lead != "DELETE" {
		return &PassedOver{Reason: "It is neither a query nor a plain UPDATE or DELETE."}
	}
	where := slices.ContainsFunc(sqlsplit.Tokens(sql, syntax), func(t sqlsplit.Token) bool {
		return t.Kind == sqlsplit.Word && t.Depth == 0 && strings.EqualFold(t.Text, "WHERE")
	})
	plain := !takesNext(words) && !sqlsplit.HidesCode(sql, syntax) && !slices.ContainsFunc(words[1:], func(w string) bool { return slices.Contains(writes, strings.ToUpper(w)) })
	if !where || !plain {
		return &PassedOver{Reason: "It is not a plain UPDATE or DELETE with a WHERE, so it was not planned."}
	}
	return nil
}

// LimitOf is the number of rows a query asks for at most, where its own LIMIT says it as a number: zero where it has
// none, or one that is not for the whole of it.
func LimitOf(sql string, syntax sqlsplit.Syntax) float64 {
	tokens := sqlsplit.Tokens(sql, syntax)
	number := func(i int) float64 {
		if i >= len(tokens) || tokens[i].Kind != sqlsplit.Literal {
			return 0
		}
		n := 0.0
		for _, c := range tokens[i].Text {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + float64(c-'0')
		}
		return n
	}
	for i := len(tokens) - 1; i >= 0; i-- {
		t := tokens[i]
		if t.Kind != sqlsplit.Word || t.Depth != 0 || !strings.EqualFold(t.Text, "LIMIT") {
			continue
		}
		first := number(i + 1)
		if i+2 < len(tokens) && first > 0 {
			// LIMIT offset, count, or LIMIT count OFFSET offset: the rows skipped are read too.
			if next := tokens[i+2].Text; next == "," || strings.EqualFold(next, "OFFSET") {
				if i+3 >= len(tokens) || tokens[i+3].Kind != sqlsplit.Literal {
					return 0
				}
				return first + number(i+3)
			}
		}
		return first
	}
	return 0
}

// mostTried is how many of a candidate's queries it is tried on.
const mostTried = 5

// SuggestIndexes plans queries and returns the indexes their plans show are missing, telling planned how many are done.
// It runs none of them and makes no index.
func SuggestIndexes(ctx context.Context, db DB, planner QueryPlanner, queries []PlannedQuery, planned func(int)) (*dbselectv1.IndexSuggestions, error) {
	read := make([]queryScans, 0, len(queries))
	passed := passedQueries{}
	schemas := map[string]bool{}
	for i, q := range queries {
		scans, err := planner.PlanScans(ctx, q)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		planned(i + 1)
		if err != nil {
			passed.add(q, why(db, err))
			continue
		}
		if len(scans) == 0 {
			passed.add(q, &PassedOver{Reason: "Its plan reads its tables by their indexes, or scans none that one could serve."})
			continue
		}
		for _, s := range scans {
			if !s.System {
				schemas[s.Schema] = true
			}
		}
		read = append(read, queryScans{query: q, scans: scans})
	}
	out := dbselectv1.IndexSuggestions_builder{Planned: new(uint32(len(queries))), Forms: planner.IndexSpelling().Forms}
	if len(schemas) > 0 {
		names := make([]string, 0, len(schemas))
		for s := range schemas {
			names = append(names, s)
		}
		slices.Sort(names)
		facts, err := planner.IndexFacts(ctx, names, func(dbselectv1.IndexReportStep) {})
		if err != nil {
			return nil, err
		}
		columns, err := planner.ColumnFacts(ctx, scannedColumns(read))
		if err != nil {
			return nil, err
		}
		out.ReadTime, out.Notes = timestamppb.New(facts.ReadTime), facts.Notes
		spelling := planner.IndexSpelling()
		found := findCandidates(facts, columns, read, spelling, passed)
		kept, tried, failed, err := tryCandidates(ctx, planner, found.candidates, facts, passed)
		if err != nil {
			return nil, err
		}
		switch trier, ok := planner.(IndexTrier); {
		case !ok || tried || len(kept) == 0:
		case failed != nil:
			out.Notes = append(out.Notes, "No index was tried, since planning with one that is not there failed. "+why(db, failed).Reason)
		default:
			out.Notes = append(out.Notes, trier.Untried())
		}
		found.candidates = kept
		var widened []*IndexFact
		for _, c := range kept {
			if c.widens != nil && !slices.Contains(widened, c.widens) {
				widened = append(widened, c.widens)
			}
		}
		if len(widened) > 0 {
			if err := planner.DefineIndexes(ctx, widened); err != nil {
				return nil, err
			}
		}
		out.Findings = found.findings(facts, spelling)
		for _, f := range out.Findings {
			for _, q := range f.GetQueries() {
				passed.drop(q.GetQuery())
			}
		}
	}
	if len(schemas) == 0 {
		for _, r := range read {
			passed.add(r.query, passedSystem)
		}
	}
	runs := 0
	for why, queries := range passed {
		if why.Runs {
			runs += len(queries)
		}
	}
	if runs > 0 {
		left := "1 query was"
		if runs > 1 {
			left = fmt.Sprintf("%d queries were", runs)
		}
		out.Notes = append(out.Notes, left+" not planned, since that could run another login's code with your rights. Which code, and whose, is with the queries passed over.")
	}
	out.Passed = passed.list()
	return out.Build(), nil
}

// why is what kept a query from being planned.
func why(db DB, err error) *PassedOver {
	var p *PassedOver
	if errors.As(err, &p) {
		return p
	}
	message := err.Error()
	if qe := db.Describe(err); qe != nil && qe.GetMessage() != "" {
		message = qe.GetMessage()
	}
	return &PassedOver{Reason: "The database could not plan it: " + strings.TrimSuffix(message, ".") + "."}
}

// tryCandidates plans each candidate's queries with it, where the server can, and leaves out one that none would use.
func tryCandidates(ctx context.Context, planner QueryPlanner, all []*candidate, facts *IndexFacts, passed passedQueries) (kept []*candidate, tried bool, failed, err error) {
	trier, ok := planner.(IndexTrier)
	if !ok {
		return all, false, nil, nil
	}
	unused := &PassedOver{Reason: "An index was tried for it, and the planner would not use it."}
	for _, c := range all {
		var sources []source
		refused := 0
		for i, s := range c.sources {
			if i < mostTried {
				trial, err := trier.TryIndex(ctx, s.query, c.index(facts, "dbselect_candidate"))
				if ctx.Err() != nil {
					return nil, tried, failed, ctx.Err()
				}
				// One that could not be tried stays as it was, and so does one whose plan says nothing of a range it does
				// not know.
				if err != nil {
					failed = err
				} else if trial != nil {
					tried = true
					if trial.Used {
						s.trial = trial
					} else if !s.scan.unseenRange() {
						passed.add(s.query, unused)
						refused++
						continue
					}
				}
			}
			sources = append(sources, s)
		}
		if len(sources) == 0 || refused == min(len(c.sources), mostTried) {
			for _, s := range sources {
				passed.add(s.query, unused)
			}
			continue
		}
		c.sources = sources
		kept = append(kept, c)
	}
	return kept, tried, failed, nil
}

// measure puts what the server counted in place of what its planner guessed, and nothing in place of a guess at a range
// whose ends it was not given.
func (s *TableScan) measure(q PlannedQuery) {
	switch {
	case s.Alone && q.GetCalls() > 0:
		s.Kept, s.measured = max(1, q.Returned()), true
	case s.unseenRange():
		s.Kept = 0
	}
}

// unseenRange reports a range of values the planner does not know, and takes for a part of the table: what it says of an
// index by it says nothing.
func (s TableScan) unseenRange() bool {
	return slices.ContainsFunc(s.Predicates, func(p ScanPredicate) bool { return p.Kind == ConditionRange && p.Unseen })
}

// queryScans is a query and the tables its plan reads whole.
type queryScans struct {
	query PlannedQuery
	scans []TableScan
}

func scannedColumns(read []queryScans) map[TableName][]string {
	out := map[TableName][]string{}
	add := func(t TableName, columns ...string) {
		for _, c := range columns {
			if !slices.Contains(out[t], c) {
				out[t] = append(out[t], c)
			}
		}
	}
	for _, q := range read {
		for _, s := range q.scans {
			for _, p := range s.Predicates {
				add(s.TableName, p.Column)
			}
			for _, j := range s.Joins {
				add(s.TableName, j.Columns...)
				if j.Other.Name != "" {
					add(j.Other, j.Filters...)
				}
			}
			for _, part := range s.Sort {
				add(s.TableName, part.Column)
			}
		}
	}
	return out
}

// passedQueries are the queries no finding came from, by why.
type passedQueries map[PassedOver][]PlannedQuery

func (p passedQueries) add(q PlannedQuery, why *PassedOver) {
	if !slices.Contains(p[*why], q) {
		p[*why] = append(p[*why], q)
	}
}

// drop takes back what was said of a query that a finding came from after all.
func (p passedQueries) drop(q *dbselectv1.QueryStatistic) {
	for why, queries := range p {
		if queries = slices.DeleteFunc(queries, func(o PlannedQuery) bool { return o.QueryStatistic == q }); len(queries) == 0 {
			delete(p, why)
		} else {
			p[why] = queries
		}
	}
}

// list is a row a reason, the one of the most queries first.
func (p passedQueries) list() []*dbselectv1.PassedQueries {
	out := make([]*dbselectv1.PassedQueries, 0, len(p))
	for why, queries := range p {
		row := dbselectv1.PassedQueries_builder{Reason: new(why.Reason), Remedy: new(why.Remedy)}
		for _, q := range queries {
			row.Queries = append(row.Queries, q.QueryStatistic)
		}
		out = append(out, row.Build())
	}
	slices.SortFunc(out, func(a, b *dbselectv1.PassedQueries) int {
		return cmp.Or(len(b.GetQueries())-len(a.GetQueries()), strings.Compare(a.GetReason(), b.GetReason()), strings.Compare(a.GetRemedy(), b.GetRemedy()))
	})
	return out
}

// rounded is an estimate as a reader takes it, whole.
func rounded(n float64) *float64 {
	return new(math.Round(n))
}
