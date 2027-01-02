package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// judgeAfter is how long the counters must have run, and an index gone unread, before it is called unused.
const judgeAfter = 30 * 24 * time.Hour

// finding is what a rule found, before its statements are written.
type finding struct {
	kind  dbselectv1.IndexFindingKind
	b     dbselectv1.IndexFinding_builder
	early bool
	// held says why it has no statement.
	held  string
	index *IndexFact
	// keeper is the index kept in its place.
	keeper *IndexFact
	create *NewIndex
	// size orders the findings of a kind, the largest first.
	size float64
}

func (f *finding) hold(why string) {
	if f.held == "" {
		f.held = why
	}
}

// ReportIndexes reads schemas' facts from db and judges them, with the index use of the replicas given, each named as
// its saved connection.
func ReportIndexes(ctx context.Context, db IndexReporter, facts *IndexFacts, schemas []string) (*dbselectv1.IndexReport, error) {
	facts.begin()
	spelling := db.IndexSpelling()
	found := judge(facts, spelling)
	var define []*IndexFact
	seen := map[*IndexFact]bool{}
	for _, f := range found {
		for _, x := range []*IndexFact{f.index, f.keeper} {
			if x != nil && !seen[x] {
				seen[x] = true
				define = append(define, x)
			}
		}
	}
	if len(define) > 0 {
		if err := db.DefineIndexes(ctx, define); err != nil {
			return nil, err
		}
	}
	if said := facts.counsel(); said != "" {
		facts.Notes = append(facts.Notes, said)
	}
	report := dbselectv1.IndexReport_builder{
		ReadTime:   timestamppb.New(facts.ReadTime),
		Schemas:    schemas,
		Findings:   make([]*dbselectv1.IndexFinding, len(found)),
		Gaps:       facts.Gaps,
		Notes:      facts.Notes,
		TableCount: new(uint32(len(facts.Tables))),
		IndexCount: new(uint32(len(facts.Indexes))),
		Forms:      spelling.Forms,
	}
	use := dbselectv1.IndexUse_builder{
		Kept:     new(facts.UseKept),
		Read:     new(facts.UseRead),
		Counted:  new(uint32(facts.counted)),
		Replicas: new(uint32(facts.attached)),
	}
	for _, r := range facts.LogReaders {
		use.LogReaders = append(use.LogReaders, dbselectv1.LogReader_builder{Name: new(r.Name), Replica: new(r.Replica)}.Build())
	}
	if facts.UseKept && facts.UseRead {
		if !facts.UseSince.IsZero() {
			use.SinceTime = timestamppb.New(facts.UseSince)
		}
		use.Young = new(facts.young())
		if why := facts.held(); why != "" {
			use.Held = new(why)
		}
	}
	report.IndexUse = use.Build()
	for i, f := range found {
		if f.index != nil {
			f.b.Definition = new(f.index.Definition)
		}
		if f.keeper != nil {
			f.b.CoveringDefinition = new(f.keeper.Definition)
		}
		switch {
		case f.held != "":
		case f.create != nil:
			f.b.Statements = spelling.Create(*f.create)
		case f.index.Definition == "" && f.kind != dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_INVALID:
			f.hold("The statement that would make this index again could not be read, so none that drops it is written.")
		case f.index.Invalid != "" && spelling.Repair != nil:
			f.b.Statements = spelling.Repair(f.index)
		default:
			f.b.Statements = spelling.Drop(f.index)
		}
		f.b.Kind, f.b.Early, f.b.Held = f.kind.Enum(), new(f.early), new(f.held)
		report.Findings[i] = f.b.Build()
	}
	return report.Build(), nil
}

// young is counters too young to call an index unused by.
func (f *IndexFacts) young() bool {
	return !f.UseSince.IsZero() && f.ReadTime.Sub(f.UseSince) < judgeAfter
}

// held says why no DROP may rest on the counters, whatever they say of one index.
func (f *IndexFacts) held() string {
	switch {
	case f.UseHeld != "":
		return f.UseHeld
	case f.UseSince.IsZero():
		return "The server does not say when its counters began."
	case f.young():
		return fmt.Sprintf("The counters are %s old.", days(f.ReadTime.Sub(f.UseSince)))
	}
	return f.uncounted()
}

// uncounted says which servers' reads the counters leave out, empty where none.
func (f *IndexFacts) uncounted() string {
	replicas := f.counted
	if f.primary {
		replicas--
	}
	switch {
	case f.missed != "":
		return f.missed
	case f.unlisted != "":
		return f.unlisted
	case !f.primary:
		return "This server is a standby, and what its primary reads is not counted."
	case f.attached == 0 || replicas >= f.attached:
		return ""
	case replicas <= 0:
		return fmt.Sprintf("This server has %s attached, and none is counted: an index read only there looks unused here.", counted(f.attached, "replica"))
	}
	return fmt.Sprintf("%d of the %d replicas attached to this server are counted: an index read only on another looks unused here.", replicas, f.attached)
}

func counted(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

func days(d time.Duration) string {
	n := int(d.Hours() / 24)
	if n < 1 {
		return "less than a day"
	}
	return counted(n, "day")
}

// judge finds what the facts show, each kind's largest first. Nothing it finds drops an index that something needs,
// the last index of a foreign key, or the index another finding says is kept.
func judge(f *IndexFacts, spelling IndexSpelling) []*finding {
	f.begin()
	byTable := map[TableName][]*IndexFact{}
	for _, x := range f.Indexes {
		name := TableName{x.Schema, x.Table}
		byTable[name] = append(byTable[name], x)
	}
	keys := map[TableName][]KeyFact{}
	for _, k := range f.Keys {
		name := TableName{k.Schema, k.Table}
		keys[name] = append(keys[name], k)
	}

	var found []*finding
	for _, name := range sortedTables(byTable) {
		indexes := byTable[name]
		unused := f.unused(indexes, keys[name], spelling)
		covered := f.covered(indexes, unused)
		for _, x := range indexes {
			switch {
			case x.Attached:
			case x.Invalid != "":
				found = append(found, f.invalid(x))
			case covered[x] != nil:
				found = append(found, covered[x])
				delete(unused, x)
			}
		}
		for _, x := range indexes {
			u, ok := unused[x]
			if !ok {
				continue
			}
			for _, c := range covered {
				if c.keeper == x {
					u.hold(fmt.Sprintf("It is the one kept in place of %s: drop that one first, and see whether this one is read then.", c.index.Name))
				}
			}
			found = append(found, u)
		}
	}
	// A server with replicas that are not counted, or a standby, writes no DROP at all.
	if why := f.uncounted(); why != "" && f.UseKept && f.UseRead {
		for _, d := range found {
			if d.create == nil {
				d.hold(why)
			}
		}
	}
	found = append(found, f.unindexed(byTable, spelling)...)
	found = append(found, f.suggested(byTable, spelling)...)
	slices.SortStableFunc(found, func(a, b *finding) int {
		if a.kind != b.kind {
			return int(a.kind) - int(b.kind)
		}
		if a.early != b.early {
			if a.early {
				return 1
			}
			return -1
		}
		return descending(a.size, b.size)
	})
	return found
}

func sortedTables[V any](m map[TableName]V) []TableName {
	out := make([]TableName, 0, len(m))
	for name := range m {
		out = append(out, name)
	}
	slices.SortFunc(out, func(a, b TableName) int {
		if a.Schema != b.Schema {
			return strings.Compare(a.Schema, b.Schema)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func (f *IndexFacts) of(x *IndexFact, kind dbselectv1.IndexFindingKind) *finding {
	t := f.Table(x.Schema, x.Table)
	d := &finding{kind: kind, index: x, b: dbselectv1.IndexFinding_builder{
		Schema:     new(x.Schema),
		Table:      new(x.Table),
		Index:      new(x.Name),
		Columns:    x.columns(),
		Included:   x.Include,
		SizeBytes:  x.Bytes,
		TableRows:  t.Rows,
		TableBytes: t.Bytes,
		Uses:       x.Uses,
		Writes:     x.Writes,
	}}
	if !x.LastUsed.IsZero() {
		d.b.LastUseTime = timestamppb.New(x.LastUsed)
	}
	if x.Bytes != nil {
		d.size = float64(*x.Bytes)
	}
	return d
}

func (f *IndexFacts) invalid(x *IndexFact) *finding {
	d := f.of(x, dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_INVALID)
	d.b.Cautions = []string{x.Invalid}
	switch {
	case x.Wait != "":
		d.hold(x.Wait)
	case x.Owner != "":
		d.hold("It belongs to " + x.Owner + ".")
	}
	return d
}

// unused are the indexes of a table no query read, or none for judgeAfter, by index: not one something needs, a
// unique one, which refuses rows whether or not it is read, or the last to serve a foreign key.
func (f *IndexFacts) unused(indexes []*IndexFact, keys []KeyFact, spelling IndexSpelling) map[*IndexFact]*finding {
	out := map[*IndexFact]*finding{}
	if !f.UseKept || !f.UseRead {
		return out
	}
	for _, x := range indexes {
		if x.Uses == nil || x.Owner != "" || x.Unique || x.Attached || x.Invalid != "" {
			continue
		}
		if *x.Uses > 0 && (x.LastUsed.IsZero() || f.ReadTime.Sub(x.LastUsed) < judgeAfter) {
			continue
		}
		d := f.of(x, dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_UNUSED)
		reads := f.Table(x.Schema, x.Table).Reads
		why := f.held()
		switch {
		case why != "":
		case !x.Made.IsZero() && f.ReadTime.Sub(x.Made) < judgeAfter:
			why = fmt.Sprintf("It was made %s ago.", days(f.ReadTime.Sub(x.Made)))
		case reads != nil && *reads == 0:
			why = "Nothing has read this table since the counters began."
		}
		if why != "" {
			d.early = true
			d.hold(why)
		}
		if reads == nil {
			d.b.Cautions = append(d.b.Cautions, "How often its table is read is not kept, so an index of a table nobody reads looks the same.")
		}
		if x.Made.IsZero() && spelling.NoMadeDate != "" {
			d.b.Cautions = append(d.b.Cautions, spelling.NoMadeDate)
		}
		if spelling.NoClearDate != "" {
			d.b.Cautions = append(d.b.Cautions, spelling.NoClearDate)
		}
		if spelling.ExpressionCaution != "" && slices.ContainsFunc(x.Keys, func(k IndexPart) bool { return k.Column == "" }) {
			d.b.Cautions = append(d.b.Cautions, spelling.ExpressionCaution)
		}
		if x.Hidden {
			d.b.Cautions = append(d.b.Cautions, "It is hidden from the planner already, so no query reads it.")
		}
		out[x] = d
	}
	// A foreign key keeps one index that begins with its columns, the shortest.
	for _, k := range keys {
		serving := slices.DeleteFunc(slices.Clone(indexes), func(x *IndexFact) bool { return !serves(x, k.Columns) })
		if len(serving) == 0 {
			// A partial one serves some of its lookups, and is better than none.
			serving = slices.DeleteFunc(slices.Clone(indexes), func(x *IndexFact) bool { return x.Invalid != "" || !begins(x, k.Columns) })
		}
		if len(serving) == 0 || slices.ContainsFunc(serving, func(x *IndexFact) bool { return out[x] == nil }) {
			continue
		}
		slices.SortStableFunc(serving, func(a, b *IndexFact) int {
			if len(a.Keys) != len(b.Keys) {
				return len(a.Keys) - len(b.Keys)
			}
			return strings.Compare(a.Name, b.Name)
		})
		delete(out, serving[0])
	}
	return out
}

// begins reports an index whose first columns are columns, in any order: a foreign key looks up all of them.
func begins(x *IndexFact, columns []string) bool {
	switch {
	case len(columns) == 0 || len(x.Keys) < len(columns) || x.Shape == IndexOther:
		return false
	case x.Shape == IndexHash && len(x.Keys) != len(columns):
		return false
	}
	for _, k := range x.Keys[:len(columns)] {
		if k.Column == "" || k.Prefix > 0 || !slices.Contains(columns, k.Column) {
			return false
		}
	}
	return true
}

// serves reports an index a lookup by columns uses: it begins with them, holds every row that has them, and sorts
// them as the columns do.
func serves(x *IndexFact, columns []string) bool {
	return x.Invalid == "" && begins(x, columns) && (x.Filter == "" || notNull(x.Filter, columns)) &&
		!slices.ContainsFunc(x.Keys[:len(columns)], func(k IndexPart) bool { return k.Collation != "" })
}

// covered finds each index of a table that another serves for: its exact twin, or an ordered one whose key starts
// with the whole of its own.
func (f *IndexFacts) covered(indexes []*IndexFact, unused map[*IndexFact]*finding) map[*IndexFact]*finding {
	keepers := map[*IndexFact]*IndexFact{}
	// idle is an index its own finding drops: it is no keeper of one that is read.
	idle := func(x *IndexFact) bool { return unused[x] != nil && unused[x].held == "" }
	for _, x := range indexes {
		if x.Attached || x.Invalid != "" {
			continue
		}
		for _, k := range indexes {
			if k == x || !replaces(k, x) || idle(k) && !idle(x) && !twins(k, x) || twins(k, x) && !preferred(k, x) {
				continue
			}
			if best := keepers[x]; best == nil || better(k, best) {
				keepers[x] = k
			}
		}
	}
	out := map[*IndexFact]*finding{}
	for x, k := range keepers {
		// The one kept is one that no other finding drops for a third.
		for seen := map[*IndexFact]bool{x: true}; keepers[k] != nil && !seen[k]; k = keepers[k] {
			seen[k] = true
		}
		if k == x {
			continue
		}
		kind := dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_REDUNDANT
		if twins(k, x) {
			kind = dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_DUPLICATE
		}
		d := f.of(x, kind)
		d.keeper = k
		d.b.CoveringIndex = new(k.Name)
		if x.Owner != "" {
			d.hold("It belongs to " + x.Owner + ".")
		}
		if order := keptBy(indexes, x, k); order != "" {
			d.b.Cautions = append(d.b.Cautions, fmt.Sprintf("It also gives the rows of one value in the order of the table's key, %s, which %s does not: a query that sorts by it after these columns may slow down.", order, k.Name))
		}
		out[x] = d
	}
	return out
}

// keptBy is the key a table's rows are kept by, which ends every index of it unseen, where k, in place of x, gives
// other columns before it: empty where nothing is lost.
func keptBy(indexes []*IndexFact, x, k *IndexFact) string {
	i := slices.IndexFunc(indexes, func(w *IndexFact) bool { return w.Whole })
	if i < 0 || k.Whole || x.Shape != IndexOrdered || len(k.Keys) == len(x.Keys) {
		return ""
	}
	key := indexes[i].Keys
	after := k.Keys[len(x.Keys):]
	if slices.Equal(after[:min(len(after), len(key))], key[:min(len(after), len(key))]) {
		return ""
	}
	return strings.Join(indexes[i].columns(), ", ")
}

// replaces reports that k serves whatever x does, and refuses no less: two indexes of one structure, condition, and
// options, k's key starting with x's.
func replaces(k, x *IndexFact) bool {
	if k.Invalid != "" || k.Hidden && !x.Hidden || x.Whole && !k.Whole || k.Method != x.Method || k.Shape != x.Shape || k.Filter != x.Filter || k.Options != x.Options {
		return false
	}
	if twins(k, x) {
		return k.Unique || !x.Unique
	}
	if x.Shape != IndexOrdered || x.Unique || len(k.Keys) < len(x.Keys) || !slices.Equal(k.Keys[:len(x.Keys)], x.Keys) {
		return false
	}
	if k.Whole {
		return true
	}
	return !slices.ContainsFunc(x.Include, func(c string) bool {
		return !slices.Contains(k.Include, c) && !slices.ContainsFunc(k.Keys, func(p IndexPart) bool { return p.Column == c && p.Prefix == 0 })
	})
}

// twins are two indexes of one key that carry the same columns.
func twins(a, b *IndexFact) bool {
	return slices.Equal(a.Keys, b.Keys) && a.Whole == b.Whole && len(a.Include) == len(b.Include) &&
		!slices.ContainsFunc(a.Include, func(c string) bool { return !slices.Contains(b.Include, c) })
}

// preferred orders twins, so one of them is kept: the one something needs, a unique one, the one that is read, then
// the first by name.
func preferred(a, b *IndexFact) bool {
	for _, by := range []func(*IndexFact) bool{
		func(x *IndexFact) bool { return x.Owner != "" },
		func(x *IndexFact) bool { return x.Attached },
		func(x *IndexFact) bool { return x.Unique },
		func(x *IndexFact) bool { return x.Uses != nil && *x.Uses > 0 },
	} {
		if by(a) != by(b) {
			return by(a)
		}
	}
	return a.Name < b.Name
}

// better picks which of two indexes that serve for a third is named: the shorter key, then the preferred.
func better(a, b *IndexFact) bool {
	if len(a.Keys) != len(b.Keys) {
		return len(a.Keys) < len(b.Keys)
	}
	return preferred(a, b)
}

// unindexed are the foreign keys whose columns begin no index, one finding for the keys of the same columns.
func (f *IndexFacts) unindexed(byTable map[TableName][]*IndexFact, spelling IndexSpelling) []*finding {
	taken := f.names()
	var out []*finding
	keys := slices.Clone(f.Keys)
	// The longest first, so an index made for (a, b) is found to serve a key of (a) too.
	slices.SortStableFunc(keys, func(a, b KeyFact) int { return len(b.Columns) - len(a.Columns) })
	for _, k := range keys {
		if len(k.Columns) == 0 || slices.ContainsFunc(byTable[TableName{k.Schema, k.Table}], func(x *IndexFact) bool { return serves(x, k.Columns) }) {
			continue
		}
		at := slices.IndexFunc(out, func(d *finding) bool {
			return d.create.Schema == k.Schema && d.create.Table == k.Table && len(d.create.Columns) >= len(k.Columns) &&
				!slices.ContainsFunc(d.create.Columns[:len(k.Columns)], func(c string) bool { return !slices.Contains(k.Columns, c) })
		})
		if at >= 0 {
			out[at].b.ForeignKeys = append(out[at].b.ForeignKeys, k.Name)
			continue
		}
		t, parent := f.Table(k.Schema, k.Table), f.Table(k.RefSchema, k.RefTable)
		made := taken.index(NewIndex{Schema: k.Schema, Table: k.Table, Columns: k.Columns, Partitioned: t.Partitioned}, spelling)
		d := &finding{kind: dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_FOREIGN_KEY, create: &made, b: dbselectv1.IndexFinding_builder{
			Schema:           new(k.Schema),
			Table:            new(k.Table),
			Index:            new(made.Name),
			Columns:          k.Columns,
			TableRows:        t.Rows,
			TableBytes:       t.Bytes,
			ForeignKeys:      []string{k.Name},
			ReferencedSchema: new(k.RefSchema),
			ReferencedTable:  new(k.RefTable),
			ParentDeletes:    parent.Deletes,
		}}
		switch {
		case t.Bytes != nil:
			d.size = float64(*t.Bytes)
		case t.Rows != nil:
			d.size = float64(*t.Rows)
		}
		out = append(out, d)
	}
	return out
}

// suggested are the server's own suggestions: those of one table and the same equality columns are one, and one that
// an index already serves is left out.
func (f *IndexFacts) suggested(byTable map[TableName][]*IndexFact, spelling IndexSpelling) []*finding {
	taken := f.names()
	missing := slices.Clone(f.Missing)
	slices.SortStableFunc(missing, func(a, b MissingIndex) int { return descending(a.benefit(), b.benefit()) })
	type merged struct {
		MissingIndex
		sum float64
	}
	var all []*merged
	for _, m := range missing {
		i := slices.IndexFunc(all, func(o *merged) bool {
			return o.Schema == m.Schema && o.Table == m.Table && sameSet(o.Equality, m.Equality) && (len(m.Equality) > 0 || sameSet(o.Inequality, m.Inequality))
		})
		if i < 0 {
			all = append(all, &merged{MissingIndex: m, sum: m.benefit()})
			continue
		}
		o := all[i]
		o.Seeks += m.Seeks
		o.sum += m.benefit()
		// Only one range narrows a seek, the most useful suggestion's: the other's columns are carried.
		if len(o.Inequality) == 0 {
			o.Inequality = m.Inequality
		}
		for _, c := range slices.Concat(m.Inequality, m.Include) {
			if !slices.Contains(o.Include, c) {
				o.Include = append(slices.Clone(o.Include), c)
			}
		}
	}
	var out []*finding
	for _, m := range all {
		key := slices.Concat(m.Equality, m.Inequality)
		include := slices.DeleteFunc(slices.Clone(m.Include), func(c string) bool { return slices.Contains(key, c) })
		var starts string
		served := slices.ContainsFunc(byTable[TableName{m.Schema, m.Table}], func(x *IndexFact) bool {
			if x.Invalid != "" || x.Filter != "" || !begins(x, m.Equality) && (len(m.Equality) > 0 || !begins(x, m.Inequality)) {
				return false
			}
			next := x.Keys[len(m.Equality):]
			if len(m.Inequality) > 0 && (len(next) == 0 || !slices.Contains(m.Inequality, next[0].Column)) || !carries(x, slices.Concat(key, include)) {
				if starts == "" && !x.Whole {
					starts = x.Name
				}
				return false
			}
			return true
		})
		if served {
			continue
		}
		made := taken.index(NewIndex{Schema: m.Schema, Table: m.Table, Columns: key, Include: include}, spelling)
		t := f.Table(m.Schema, m.Table)
		d := &finding{kind: dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_MISSING, create: &made, size: m.sum, b: dbselectv1.IndexFinding_builder{
			Schema:     new(m.Schema),
			Table:      new(m.Table),
			Index:      new(made.Name),
			Columns:    key,
			Included:   include,
			TableRows:  t.Rows,
			TableBytes: t.Bytes,
			Seeks:      new(m.Seeks),
			Benefit:    new(m.sum),
		}}
		if len(key) > 1 {
			d.b.Cautions = append(d.b.Cautions, "The order of the key columns is a guess.")
		}
		if starts != "" {
			d.b.Cautions = append(d.b.Cautions, starts+" starts with the same columns: one index may do in place of the two.")
		}
		out = append(out, d)
	}
	return out
}

// carries reports an index that holds every one of columns.
func carries(x *IndexFact, columns []string) bool {
	return x.Whole || !slices.ContainsFunc(columns, func(c string) bool {
		return !slices.Contains(x.Include, c) && !slices.ContainsFunc(x.Keys, func(k IndexPart) bool { return k.Column == c && k.Prefix == 0 })
	})
}

func sameSet(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(c string) bool { return !slices.Contains(b, c) })
}

// takenNames are the names a schema's new index may not take, its tables' and its indexes' alike, in lower case: some
// engines keep both in one space.
type takenNames map[string]bool

func (f *IndexFacts) names() takenNames {
	out := takenNames{}
	for _, x := range f.Indexes {
		out[strings.ToLower(x.Schema+"."+x.Name)] = true
	}
	for t := range f.Tables {
		out[strings.ToLower(t.Schema+"."+t.Name)] = true
	}
	return out
}

// index names a new index after its table and columns, in the table's case, cut to the engine's limit.
func (n takenNames) index(x NewIndex, spelling IndexSpelling) NewIndex {
	suffix := "_idx"
	if x.Table == strings.ToUpper(x.Table) && x.Table != strings.ToLower(x.Table) {
		suffix = "_IDX"
	}
	stem := x.Table + "_" + strings.Join(x.Columns, "_")
	for i := 0; ; i++ {
		end := suffix
		if i > 0 {
			end = suffix + fmt.Sprint(i)
		}
		cut := stem
		for len(cut)+len(end) > spelling.NameLimit {
			_, size := utf8.DecodeLastRuneInString(cut)
			cut = cut[:len(cut)-size]
		}
		x.Name = cut + end
		if name := strings.ToLower(x.Schema + "." + x.Name); !n[name] {
			n[name] = true
			return x
		}
	}
}
