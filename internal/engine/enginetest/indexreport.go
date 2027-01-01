package enginetest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Reported is a schema of planted findings, and near misses, for the index report suite.
type Reported struct {
	// DB reads the report, as a login that may read every counter, and Schemas are its.
	DB      engine.DB
	Schemas []string
	// Table is how the names of the tables planted begin, in a schema that has others.
	Table string
	// Owner makes the schema and runs the report's statements: DB where nil.
	Owner engine.DB
	// Make makes the schema and Drop removes it, one refused before the suite being no failure.
	Make, Drop []string
	// Read are the statements that read the indexes the report must not call unused.
	Read []string
	// Want is what the report finds once its counters are sixty days old, as Told words it.
	Want []string
	// Used are the starts of the names of indexes to take as read, which only their likeness to another could name.
	Used []string
	// Plain reads the report as a login without the grant its counters need, nil where every login may read them:
	// it finds PlainWant, and says so in a gap whose remedy holds Grant.
	Plain     engine.DB
	PlainWant []string
	Grant     string
	// Gaps is a server on which a part is off: a word of the gap that says so for each.
	Gaps []string
	// Lock locks a table of the schema against every reader until its console closes, empty where nothing can.
	Lock []string
	// Change is a schema change of a table of the schema that gives up at once on a lock another session holds, run
	// again and again beside the report.
	Change []string
}

// Told words the findings of a report on the tables whose names begin so: the kind, the index, the one kept, and a + where it has a statement.
func Told(report *dbselectv1.IndexReport, table string) []string {
	var out []string
	for _, f := range report.GetFindings() {
		if !strings.HasPrefix(f.GetTable(), table) {
			continue
		}
		s := strings.ToLower(strings.TrimPrefix(f.GetKind().String(), "INDEX_FINDING_KIND_")) + " " + f.GetIndex()
		if f.HasCoveringIndex() {
			s += " for " + f.GetCoveringIndex()
		}
		if len(f.GetStatements()) > 0 {
			s = "+" + s
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func noStep(dbselectv1.IndexReportStep) {}

// Facts reads the schemas' facts.
func Facts(t *testing.T, db engine.DB, schemas []string) *engine.IndexFacts {
	t.Helper()
	facts, err := db.(engine.IndexReporter).IndexFacts(t.Context(), schemas, noStep)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// Judged is the report the facts make where everything in them began sixty days earlier, so the counters may be judged.
func Judged(t *testing.T, db engine.DB, schemas []string, facts *engine.IndexFacts) *dbselectv1.IndexReport {
	t.Helper()
	const age = 60 * 24 * time.Hour
	if !facts.UseSince.IsZero() {
		facts.UseSince = facts.UseSince.Add(-age)
	}
	for _, x := range facts.Indexes {
		if !x.Made.IsZero() {
			x.Made = x.Made.Add(-age)
		}
	}
	report, err := engine.ReportIndexes(t.Context(), db.(engine.IndexReporter), facts, schemas)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// IndexReport makes the schema and checks that the report finds exactly what was planted in it, that each statement it
// prints runs and what takes it back leaves the catalog as it was, that a table another session has locked delays it
// a few seconds at most, and that a schema change beside it is never refused for a lock of its own.
func IndexReport(t *testing.T, r Reported) {
	ctx := t.Context()
	owner := r.Owner
	if owner == nil {
		owner = r.DB
	}
	Try(t, owner, r.Drop...)
	ExecCommitted(t, owner, r.Make...)
	t.Cleanup(func() { Try(t, owner, r.Drop...) })
	ExecCommitted(t, owner, r.Read...)

	read := func() *dbselectv1.IndexReport {
		facts := Facts(t, r.DB, r.Schemas)
		if len(facts.Gaps) != len(r.Gaps) {
			t.Errorf("gaps %v, want %d", facts.Gaps, len(r.Gaps))
		}
		for i, gap := range facts.Gaps {
			if i < len(r.Gaps) && (!strings.Contains(gap.GetMessage(), r.Gaps[i]) || gap.GetRemedy() == "" || !gap.GetSetting()) {
				t.Errorf("gap %v, want one of %q and what turns it on", gap, r.Gaps[i])
			}
		}
		for _, x := range facts.Indexes {
			if x.Uses != nil && slices.ContainsFunc(r.Used, func(p string) bool { return strings.HasPrefix(strings.ToLower(x.Name), p) }) {
				x.Uses = new(uint64(1))
			}
		}
		return Judged(t, r.DB, r.Schemas, facts)
	}
	want := slices.Sorted(slices.Values(r.Want))
	var report *dbselectv1.IndexReport
	// A server may write a counter down a moment after the statement it counts.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if report = read(); slices.Equal(Told(report, r.Table), want) || time.Now().After(deadline) {
			break
		}
	}
	if got := Told(report, r.Table); !slices.Equal(got, want) {
		for _, f := range report.GetFindings() {
			t.Log(f)
		}
		t.Fatalf("found:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if r.Plain != nil {
		facts := Facts(t, r.Plain, r.Schemas)
		if len(facts.Gaps) == 0 || facts.UseRead {
			t.Errorf("a login without the grant: read %v, gaps %v", facts.UseRead, facts.Gaps)
		}
		for _, gap := range facts.Gaps {
			if !strings.Contains(gap.GetRemedy(), r.Grant) {
				t.Errorf("a login without the grant has the gap %v, want one whose remedy has %q", gap, r.Grant)
			}
		}
		if got, want := Told(Judged(t, r.Plain, r.Schemas, facts), r.Table), slices.Sorted(slices.Values(r.PlainWant)); !slices.Equal(got, want) {
			t.Errorf("a login without the grant found:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}

	// The catalog is read whole once every statement was run and taken back: a server compiles the reads again after
	// each schema change.
	before, undone := catalogOf(t, r, true), catalogOf(t, r, false)
	var run []string
	for _, f := range report.GetFindings() {
		if !strings.HasPrefix(f.GetTable(), r.Table) {
			continue
		}
		for _, s := range f.GetStatements() {
			ExecCommitted(t, owner, s.GetSql())
			if maps.Equal(undone, catalogOf(t, r, false)) {
				t.Errorf("%s changed nothing", s.GetSql())
			}
			ExecCommitted(t, owner, s.GetUndo())
			run = append(run, s.GetSql()+"\n"+s.GetUndo())
		}
	}
	after := catalogOf(t, r, true)
	for name, definition := range before {
		if after[name] != definition {
			t.Errorf("%s became\n%s\nwant\n%s", name, after[name], definition)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d indexes of %d are left", len(after), len(before))
	}
	if t.Failed() {
		t.Fatalf("after:\n%s", strings.Join(run, "\n"))
	}

	if len(r.Lock) > 0 {
		t.Run("beside a table's lock", func(t *testing.T) {
			holder, err := owner.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			for _, statement := range r.Lock {
				Run(t, holder, statement)
			}
			began := time.Now()
			facts := Facts(t, r.DB, r.Schemas)
			Judged(t, r.DB, r.Schemas, facts)
			if took := time.Since(began); took > 8*time.Second {
				t.Errorf("a table's lock held the report for %s", took)
			}
			if len(facts.Indexes) == 0 {
				t.Error("a table's lock hid every index")
			}
		})
	}
	if len(r.Change) > 0 {
		t.Run("beside a schema change", func(t *testing.T) {
			changer, err := owner.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer changer.Close()
			stop, done := context.WithCancel(ctx)
			reports := make(chan int)
			go func() {
				n := 0
				defer func() { reports <- n }()
				for stop.Err() == nil {
					facts, err := r.DB.(engine.IndexReporter).IndexFacts(ctx, r.Schemas, noStep)
					if err == nil {
						_, err = engine.ReportIndexes(ctx, r.DB.(engine.IndexReporter), facts, r.Schemas)
					}
					if err != nil {
						t.Error(err)
						return
					}
					n++
				}
			}()
			changes := 0
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && !t.Failed(); changes++ {
				for _, statement := range r.Change {
					Run(t, changer, statement)
				}
			}
			done()
			if n := <-reports; n == 0 || changes == 0 {
				t.Errorf("%d reports beside %d changes", n, changes)
			}
		})
	}
}

// catalogOf is each index of the schemas by its name, as what the catalog says of it and, if asked, the statement that
// makes it.
func catalogOf(t *testing.T, r Reported, define bool) map[string]string {
	t.Helper()
	facts := Facts(t, r.DB, r.Schemas)
	facts.Indexes = slices.DeleteFunc(facts.Indexes, func(x *engine.IndexFact) bool { return !strings.HasPrefix(x.Table, r.Table) })
	if define {
		if err := r.DB.(engine.IndexReporter).DefineIndexes(t.Context(), facts.Indexes); err != nil {
			t.Fatal(err)
		}
	}
	out := map[string]string{}
	for _, x := range facts.Indexes {
		out[x.Schema+"."+x.Table+"."+x.Name] = fmt.Sprintf("%s\n%+v include %v where %q %q unique %v owner %q invalid %q hidden %v attached %v",
			x.Definition, x.Keys, x.Include, x.Filter, x.Options, x.Unique, x.Owner, x.Invalid, x.Hidden, x.Attached)
	}
	return out
}

// Slow is an engine's statement counters.
type Slow struct {
	// DB reads the counters, as a login that may read them all.
	DB engine.DB
	// Query is a statement no other test runs, holding Marker, which its text keeps.
	Query, Marker string
	// Plain reads them as a login that may not, whose one gap has a remedy that holds Grant. Nil where every login may.
	Plain engine.DB
	Grant string
	// Off is a word of the gap of a server that keeps none.
	Off string
}

// SlowQueries runs a statement seven times between two reads of the counters and checks that the difference has it
// with seven calls, and its text.
func SlowQueries(t *testing.T, s Slow) {
	ctx := t.Context()
	lister := s.DB.(engine.QueryLister)
	before, err := lister.QueryCounters(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if s.Off != "" {
		if len(before.Gaps) != 1 || !strings.Contains(before.Gaps[0].GetMessage(), s.Off) || before.Gaps[0].GetRemedy() == "" || len(before.Queries) > 0 {
			t.Errorf("a server that keeps no counters: %v", before.Gaps)
		}
		if err := lister.QueryTexts(ctx, true, nil); err != nil {
			t.Errorf("the texts of no statement: %v", err)
		}
		return
	}
	if len(before.Gaps) > 0 {
		t.Fatalf("gaps %v", before.Gaps)
	}
	console, err := s.DB.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	for range 7 {
		Run(t, console, s.Query)
	}
	var found *engine.QueryCounter
	for deadline := time.Now().Add(10 * time.Second); found == nil && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		after, err := lister.QueryCounters(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		// Every statement that ran, not the slowest alone: other suites keep the server busy.
		ran := before.Between(after).Queries
		if len(ran) > 1000 {
			ran = ran[:1000]
		}
		if err := lister.QueryTexts(ctx, true, ran); err != nil {
			t.Fatal(err)
		}
		for _, q := range ran {
			if strings.Contains(q.Text+q.Sample, s.Marker) {
				found = q
			}
		}
	}
	if found == nil {
		t.Fatal("the statement is not listed")
	}
	if found.Calls != 7 || found.Total <= 0 {
		t.Errorf("the statement ran 7 times and is counted %d, %v ms", found.Calls, found.Total)
	}
	all, err := lister.QueryCounters(ctx, false)
	if err != nil || len(all.Gaps) > 0 || len(all.Queries) == 0 || all.ReadTime.IsZero() {
		t.Errorf("the report's list: %d queries, gaps %v, %v", len(all.Queries), all.Gaps, err)
	}
	if err := lister.QueryTexts(ctx, false, all.Slowest()); err != nil {
		t.Error(err)
	}
	if s.Plain != nil {
		plain, err := s.Plain.(engine.QueryLister).QueryCounters(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(plain.Gaps) != 1 || !strings.Contains(plain.Gaps[0].GetRemedy(), s.Grant) {
			t.Errorf("a login without the grant has the gaps %v, want one whose remedy has %q", plain.Gaps, s.Grant)
		}
	}
}
