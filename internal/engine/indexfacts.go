package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// IndexReporter reads what an index report judges: CAPABILITY_INDEX_REPORT. It reads the catalog and the counters the
// database already keeps, never a table's rows, and changes nothing. The judging is JudgeIndexes', alike on every
// engine.
type IndexReporter interface {
	// IndexFacts reads the schemas' indexes, foreign keys, and counters, telling step each part as it begins. A part
	// the login or a setting keeps from being read is a gap, not an error.
	IndexFacts(ctx context.Context, schemas []string, step func(dbselectv1.IndexReportStep)) (*IndexFacts, error)
	// DefineIndexes sets each index's Definition: the statement that makes it again as it is.
	DefineIndexes(ctx context.Context, indexes []*IndexFact) error
	// IndexSpelling is how the engine writes the statements of a finding.
	IndexSpelling() IndexSpelling
}

// IndexSpelling writes a finding's statements, one for each form that applies, the plain one first.
type IndexSpelling struct {
	// Forms are the forms an engine's statements come in.
	Forms []dbselectv1.IndexStatementForm
	// NameLimit is the most bytes an index's name may hold, and KeyLimit its key's, zero for no limit worth a check.
	NameLimit, KeyLimit int
	// LooksUp is an engine that reads the table a page for each row an index finds, in the index's order.
	LooksUp bool
	// Create makes a new index of plain columns.
	Create func(NewIndex) []*dbselectv1.IndexStatement
	// Drop drops an index whose Definition is set, its undo that definition.
	Drop func(*IndexFact) []*dbselectv1.IndexStatement
	// Repair is what an invalid index takes: Drop where nil.
	Repair func(*IndexFact) []*dbselectv1.IndexStatement
	// Show lets queries read a hidden index again, nil where none can be hidden.
	Show func(*IndexFact) string
	// ExpressionCaution is what an index on an expression does beside serving queries, empty where nothing.
	ExpressionCaution string
	// NoMadeDate is what is said of an unused index on an engine that keeps no date an index was made, and NoClearDate on
	// one whose counters can begin again with no trace.
	NoMadeDate, NoClearDate string
}

// The forms of a finding's statements.
const (
	PlainForm        = dbselectv1.IndexStatementForm_INDEX_STATEMENT_FORM_PLAIN
	ConcurrentlyForm = dbselectv1.IndexStatementForm_INDEX_STATEMENT_FORM_CONCURRENTLY
	OnlineForm       = dbselectv1.IndexStatementForm_INDEX_STATEMENT_FORM_ONLINE
	HideForm         = dbselectv1.IndexStatementForm_INDEX_STATEMENT_FORM_HIDE
)

// CreatesIndex, ChangesIndex, and DropsIndex are a finding's statement in a form, and what takes it back.
func CreatesIndex(form dbselectv1.IndexStatementForm, sql, undo string) *dbselectv1.IndexStatement {
	return indexStatement(form, dbselectv1.IndexAction_INDEX_ACTION_CREATE, sql, undo)
}

func ChangesIndex(form dbselectv1.IndexStatementForm, sql, undo string) *dbselectv1.IndexStatement {
	return indexStatement(form, dbselectv1.IndexAction_INDEX_ACTION_CHANGE, sql, undo)
}

func DropsIndex(form dbselectv1.IndexStatementForm, sql, undo string) *dbselectv1.IndexStatement {
	return indexStatement(form, dbselectv1.IndexAction_INDEX_ACTION_DROP, sql, undo)
}

func indexStatement(form dbselectv1.IndexStatementForm, action dbselectv1.IndexAction, sql, undo string) *dbselectv1.IndexStatement {
	return dbselectv1.IndexStatement_builder{Form: form.Enum(), Action: action.Enum(), Sql: new(sql), Undo: new(undo)}.Build()
}

// UnreadPart is a part of an index report the database refused, or did not finish in time, in its own words.
func UnreadPart(db DB, step dbselectv1.IndexReportStep, err error) *dbselectv1.ReportGap {
	message := err.Error()
	if qe := db.Describe(err); qe != nil {
		message = qe.GetMessage()
	}
	return dbselectv1.ReportGap_builder{Step: step.Enum(), Message: new(message)}.Build()
}

// NewIndex is an index to make: Columns its key and Include what it carries beside it.
type NewIndex struct {
	Schema, Table, Name string
	Columns, Include    []string
	// Orders are the words that follow each column where its direction is not the engine's default, none where nil.
	Orders []string
	// Partitioned is an index of a partitioned table.
	Partitioned bool
}

// Key is the index's columns as d spells them, each with its direction.
func (x NewIndex) Key(d Dialect) string {
	out := make([]string, len(x.Columns))
	for i, c := range x.Columns {
		out[i] = d.Quote(c)
		if i < len(x.Orders) && x.Orders[i] != "" {
			out[i] += " " + x.Orders[i]
		}
	}
	return strings.Join(out, ", ")
}

// IndexShape is what an index's structure can serve.
type IndexShape int

const (
	// IndexOther is a structure of its own (a GIN, a full text, a bitmap index): only its exact like replaces it.
	IndexOther IndexShape = iota
	// IndexOrdered is a B-tree, read from the start of its key: a longer key that starts alike serves what it serves.
	IndexOrdered
	// IndexHash finds a whole key alone.
	IndexHash
)

// IndexPart is a part of an index's key. Two parts that differ in any field are not alike.
type IndexPart struct {
	// Column is empty for an expression.
	Column     string
	Expression string
	// Prefix is the length of the column's start that is indexed, zero for the whole.
	Prefix int
	// Order is empty for the engine's default, ascending; else the words that say otherwise.
	Order string
	// Collation and Class are named only where they are not the column's own.
	Collation string
	Class     string
}

func (p IndexPart) String() string {
	name := p.Column
	if name == "" {
		name = p.Expression
	}
	if p.Prefix > 0 {
		name = fmt.Sprintf("%s(%d)", name, p.Prefix)
	}
	if p.Order != "" {
		name += " " + p.Order
	}
	return name
}

// IndexFact is an index as the catalog and the counters give it.
type IndexFact struct {
	Schema, Table, Name string
	// Method is the engine's word for the structure.
	Method string
	Shape  IndexShape
	Keys   []IndexPart
	// Include are the columns carried beside the key, and Whole an index that carries the whole row.
	Include []string
	Whole   bool
	// Filter is a partial index's condition, and Options whatever else sets two indexes of one key apart.
	Filter  string
	Options string
	Unique  bool
	// Owner is what needs the index, as "the primary key": it is never dropped. Empty is nothing.
	Owner string
	// Attached is a partition's part of its parent's index, which only the parent's findings speak of.
	Attached bool
	// Partitioned is a partitioned table's own index, the parent of its partitions'.
	Partitioned bool
	// Invalid says why no query can read it, a sentence, empty where one can.
	Invalid string
	// Wait says why an invalid index is not to be dropped, a sentence, empty where it may be.
	Wait string
	// Hidden is an index the planner is told to leave out.
	Hidden bool
	Bytes  *uint64
	// Uses is how often a query read it, nil where that is not known, and Writes how often a change of a row kept it.
	Uses, Writes *uint64
	LastUsed     time.Time
	// Made is when it was made, zero on an engine that does not say.
	Made       time.Time
	Definition string
	// ID is the engine's own for the index.
	ID uint64
}

func (x *IndexFact) columns() []string {
	out := make([]string, len(x.Keys))
	for i, k := range x.Keys {
		out[i] = k.String()
	}
	return out
}

// TableFact is a table of the report, its numbers nil where they are not known.
type TableFact struct {
	Schema, Name string
	Rows, Bytes  *uint64
	// Reads is how often anything read the table since the counters began.
	Reads *uint64
	// Deletes is how many rows were deleted from it since then, and Writes how many changes an index of it was kept for.
	Deletes, Writes *uint64
	// Partitioned is a partitioned table, its numbers its partitions' together.
	Partitioned bool
}

// KeyFact is a foreign key of a table of the report.
type KeyFact struct {
	Schema, Table, Name string
	Columns             []string
	// RefTable is empty where the login may not see the table, and RefSchema may be.
	RefSchema, RefTable string
}

// MissingIndex is an index the server itself says it would have used.
type MissingIndex struct {
	Schema, Table                 string
	Equality, Inequality, Include []string
	Seeks                         uint64
	// Cost is the average cost of the statements it would serve, and Impact the percent of it the index would take
	// off, as the server estimated them.
	Cost, Impact float64
}

func (m MissingIndex) benefit() float64 {
	return float64(m.Seeks) * m.Cost * m.Impact / 100
}

// TableName is a table and its schema.
type TableName struct{ Schema, Name string }

// IndexFacts is what an engine read for an index report. The times are on the server's clock.
type IndexFacts struct {
	ReadTime time.Time
	Indexes  []*IndexFact
	Tables   map[TableName]*TableFact
	Keys     []KeyFact
	Missing  []MissingIndex
	// Suggests is an engine that suggests indexes itself: Missing.
	Suggests bool
	// UseKept is an engine that counts what reads an index, and UseRead those counters read here.
	UseKept, UseRead bool
	// UseSince is when the counters began, zero where the server does not say.
	UseSince time.Time
	// UseHeld says why no DROP may rest on the counters though they were read, a sentence.
	UseHeld string
	// Server names what the server and its replicas share, empty where the engine gives no such name: of two such
	// servers one must be a standby.
	Server string
	// Instance names this one server, which no other shares, empty where the engine gives no such name.
	Instance string
	// Standby is a replica, and Replicas how many are attached.
	Standby  bool
	Replicas int
	// Group names a cluster or an availability group whose members each serve reads, empty outside one, and Peers is
	// how many others it has. Every member counts the same others, where a replica's own replicas are its alone.
	Group string
	Peers int
	// Readers are the sessions of an Aurora cluster's readers, this server's own among them where it is one. They are its
	// Group: the cluster has no name of its own that no other shares.
	Readers []string
	// LogReaders are what the server took for its replicas, by name, where it can say. Each it names is one of Replicas.
	LogReaders []LogReader
	Gaps       []*dbselectv1.ReportGap
	Notes      []string

	counted  int
	primary  bool
	attached int
	// peers are the most others any member named, already in attached, and instances the servers counted.
	peers     int
	instances []string
	// notReplicas are the readers the customer said are none.
	notReplicas []string
	// missed says a replica that was asked for could not be counted, and unlisted that there may be others.
	missed, unlisted string
	// others names the other instances of an Aurora cluster.
	others []string
}

// LogReader is a session that reads the server's log of changes, as a replica does. Its Name is that session's alone: a
// word on one must not let go of a replica attached later.
type LogReader struct {
	Name    string
	Replica bool
}

// NotReplicas takes the customer's word that the readers named are no replicas, before any other server is counted:
// those of the servers counted after are let go of by it too, each named with its server (AddServer).
func (f *IndexFacts) NotReplicas(names []string) {
	f.notReplicas = names
	for i, r := range f.LogReaders {
		if r.Replica && slices.Contains(names, r.Name) {
			f.LogReaders[i].Replica = false
			f.Replicas = max(0, f.Replicas-1)
		}
	}
}

// ErrNotReplica is a saved connection chosen as a replica of a server it does not follow, and ErrCounted one that leads
// to a server the report has counted already.
var (
	ErrNotReplica = errors.New("it is not a replica of this server")
	ErrCounted    = errors.New("it leads to a server this report already counts")
)

// ErrServersMixed is a connection that led to another server halfway, as an address that several share does.
var ErrServersMixed = errors.New("this connection leads to more than one server, as a cluster's reader endpoint does, and each counts its own reads: connect by one server's own address")

// Table is a table's fact, an empty one where it was not read.
func (f *IndexFacts) Table(schema, name string) *TableFact {
	if t, ok := f.Tables[TableName{schema, name}]; ok {
		return t
	}
	return &TableFact{Schema: schema, Name: name}
}

// Gap records a part that could not be read.
func (f *IndexFacts) Gap(gap *dbselectv1.ReportGap) {
	f.Gaps = append(f.Gaps, gap)
}

func (f *IndexFacts) begin() {
	if f.counted > 0 {
		return
	}
	f.primary, f.attached, f.peers, f.instances = !f.Standby, f.Replicas+f.Peers, f.Peers, []string{f.Instance}
	if f.UseRead {
		f.counted = 1
	}
}

// AddServer counts another server's index use beside f's: an index's uses are the sum of both, and since is the
// younger counters'. An index the other does not list is one whose use is not known. name is the saved connection,
// which the gaps the other carries are marked by.
func (f *IndexFacts) AddServer(name string, other *IndexFacts) error {
	f.begin()
	if other.Instance != "" && slices.Contains(f.instances, other.Instance) {
		return ErrCounted
	}
	// Two primaries that share a name are one server, or one that was made a primary of its own since.
	peer := f.Group != "" && f.Group == other.Group || f.clustered(other)
	if !peer && (f.Server != other.Server || f.primary && !other.Standby) {
		return ErrNotReplica
	}
	for i := range other.LogReaders {
		other.LogReaders[i].Name += " on " + name
	}
	other.NotReplicas(f.notReplicas)
	f.LogReaders = append(f.LogReaders, other.LogReaders...)
	for _, gap := range other.Gaps {
		if gap.GetStep() == dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE {
			gap.SetServer(name)
			f.Gap(gap)
		}
	}
	if !other.UseRead {
		return nil
	}
	if other.UseHeld != "" && f.UseHeld == "" {
		f.UseHeld = name + ": " + other.UseHeld
	}
	if other.unlisted != "" && f.unlisted == "" {
		f.unlisted = name + ": " + other.unlisted
	}
	f.counted++
	f.primary = f.primary || !other.Standby
	f.instances = append(f.instances, other.Instance)
	f.attached += other.Replicas + other.Peers
	if peer {
		f.attached -= min(f.peers, other.Peers)
	}
	f.peers = max(f.peers, other.Peers)
	f.Readers = append(f.Readers, other.Readers...)
	if other.UseSince.IsZero() || f.UseSince.IsZero() {
		f.UseSince = time.Time{}
	} else if other.UseSince.After(f.UseSince) {
		f.UseSince = other.UseSince
	}
	type key struct{ schema, table, name string }
	theirs := make(map[key]*IndexFact, len(other.Indexes))
	for _, x := range other.Indexes {
		theirs[key{x.Schema, x.Table, x.Name}] = x
	}
	for _, x := range f.Indexes {
		y, ok := theirs[key{x.Schema, x.Table, x.Name}]
		if !ok || x.Uses == nil || y.Uses == nil {
			x.Uses = nil
			continue
		}
		switch {
		case *x.Uses == 0:
			x.LastUsed = y.LastUsed
		case *y.Uses == 0:
		case x.LastUsed.IsZero() || y.LastUsed.IsZero():
			x.LastUsed = time.Time{}
		case y.LastUsed.After(x.LastUsed):
			x.LastUsed = y.LastUsed
		}
		x.Uses = new(*x.Uses + *y.Uses)
	}
	for name, t := range f.Tables {
		u, ok := other.Tables[name]
		if !ok || t.Reads == nil || u.Reads == nil {
			t.Reads = nil
			continue
		}
		t.Reads = new(*t.Reads + *u.Reads)
	}
	return nil
}

// MissServer records a replica that was asked for and could not be counted, which holds back every DROP.
func (f *IndexFacts) MissServer(name, why string) {
	f.Gap(dbselectv1.ReportGap_builder{
		Step:    dbselectv1.IndexReportStep_INDEX_REPORT_STEP_REPLICA.Enum(),
		Server:  new(name),
		Message: new(why),
	}.Build())
	if f.missed == "" {
		f.missed = "The replica " + name + " could not be counted: an index read only there looks unused here."
	}
}

// QueryLister is an engine that counts the statements it has run.
type QueryLister interface {
	// QueryCounters reads every statement's counters, with no text. live asks for the counters that move as a
	// statement ends, where the engine also keeps a slower history.
	QueryCounters(ctx context.Context, live bool) (*QueryCounters, error)
	// QueryTexts sets the text of the statements given. Given none, it asks the server nothing.
	QueryTexts(ctx context.Context, live bool, queries []*QueryCounter) error
}

// QueryCounters is a server's counters of its statements.
type QueryCounters struct {
	ReadTime time.Time
	// Since is when they began, zero where the server does not say.
	Since   time.Time
	Queries []*QueryCounter
	// Dropped is how often the server let go of statements to keep others, and Unlisted the calls it counts under
	// no text.
	Dropped, Unlisted uint64
	Source            string
	// WholeServer is a list of every database's statements.
	WholeServer bool
	// All is the milliseconds that every statement counted took, the ones not kept too.
	All  float64
	Gaps []*dbselectv1.ReportGap
}

// QueryCounter is one statement's counters.
type QueryCounter struct {
	// ID is the server's own for the statement, and Key it with whatever else its counters are kept by: when they began,
	// where a server lets go of them and says so.
	ID, Key            string
	Database, Username string
	Calls, Rows        uint64
	// Total is the milliseconds its calls took, and Max the longest's, nil where it is not kept.
	Total   float64
	Max     *float64
	LastRun time.Time
	Text    string
	Sample  string
}

// Statistics are the statements whose text was read, and what the list leaves out.
func (c *QueryCounters) Statistics() *dbselectv1.QueryStatistics {
	b := dbselectv1.QueryStatistics_builder{
		ReadTime:    timestamppb.New(c.ReadTime),
		Dropped:     new(c.Dropped),
		Unlisted:    new(c.Unlisted),
		Source:      new(c.Source),
		WholeServer: new(c.WholeServer),
		AllMillis:   new(c.All),
	}
	if !c.Since.IsZero() {
		b.SinceTime = timestamppb.New(c.Since)
	}
	for _, q := range c.Queries {
		if q.Text == "" {
			continue
		}
		one := dbselectv1.QueryStatistic_builder{
			Id: new(q.ID), Query: new(q.Text), Sample: new(q.Sample), Database: new(q.Database), Username: new(q.Username),
			Calls: new(q.Calls), Rows: new(q.Rows), TotalMillis: new(q.Total), MeanMillis: new(q.mean()), MaxMillis: q.Max,
		}
		if !q.LastRun.IsZero() {
			one.LastRunTime = timestamppb.New(q.LastRun)
		}
		b.Queries = append(b.Queries, one.Build())
	}
	return b.Build()
}

func (q *QueryCounter) mean() float64 {
	if q.Calls == 0 {
		return 0
	}
	return q.Total / float64(q.Calls)
}

// slowest is how many statements a report keeps by each order.
const slowest = 50

// Slowest are the statements that took the most time in all, by the call, and that ran most often, each once.
func (c *QueryCounters) Slowest() []*QueryCounter {
	kept := map[*QueryCounter]bool{}
	for _, by := range []func(*QueryCounter) float64{
		func(q *QueryCounter) float64 { return q.Total },
		(*QueryCounter).mean,
		func(q *QueryCounter) float64 { return float64(q.Calls) },
	} {
		queries := slices.Clone(c.Queries)
		slices.SortStableFunc(queries, func(a, b *QueryCounter) int { return descending(by(a), by(b)) })
		for _, q := range queries[:min(slowest, len(queries))] {
			kept[q] = true
		}
	}
	var out []*QueryCounter
	for _, q := range c.Queries {
		if kept[q] && q.Calls > 0 {
			out = append(out, q)
		}
	}
	slices.SortStableFunc(out, func(a, b *QueryCounter) int { return descending(a.Total, b.Total) })
	return out
}

// Between are the counters of what ran between two reads of them. A statement whose counters went back was let go of
// and began again, so all it shows ran since. What a server counts of one statement by several keys is added up.
func (c *QueryCounters) Between(after *QueryCounters) *QueryCounters {
	type statement struct{ id, database, username string }
	listed := map[statement]*QueryCounter{}
	before := make(map[string]*QueryCounter, len(c.Queries))
	for _, q := range c.Queries {
		before[q.Key] = q
	}
	out := *after
	out.Since, out.Queries = c.ReadTime, nil
	out.Dropped, out.Unlisted = less(after.Dropped, c.Dropped), less(after.Unlisted, c.Unlisted)
	for _, q := range after.Queries {
		ran := *q
		// The longest call is since the counters began, not of the interval.
		ran.Max = nil
		if b, ok := before[q.Key]; ok && b.Calls <= q.Calls && b.Total <= q.Total {
			ran.Calls, ran.Rows, ran.Total = q.Calls-b.Calls, less(q.Rows, b.Rows), q.Total-b.Total
		}
		if ran.Calls == 0 {
			continue
		}
		name := statement{q.ID, q.Database, q.Username}
		if sum := listed[name]; sum != nil {
			sum.Calls, sum.Rows, sum.Total = sum.Calls+ran.Calls, sum.Rows+ran.Rows, sum.Total+ran.Total
			if ran.LastRun.After(sum.LastRun) {
				sum.LastRun = ran.LastRun
			}
			continue
		}
		listed[name] = &ran
		out.Queries = append(out.Queries, &ran)
	}
	return &out
}

// less is how far a counter moved from before, all of it where it went back.
func less(after, before uint64) uint64 {
	if after < before {
		return after
	}
	return after - before
}

func descending(a, b float64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}

// notNull reads a condition that is only that one of the columns is not NULL, however its engine quotes it.
func notNull(filter string, columns []string) bool {
	bare := strings.NewReplacer("(", "", ")", "", `"`, "", "[", "", "]", "", "`", "").Replace(filter)
	name, found := strings.CutSuffix(strings.ToUpper(strings.TrimSpace(bare)), " IS NOT NULL")
	return found && slices.ContainsFunc(columns, func(c string) bool { return strings.EqualFold(c, name) })
}
