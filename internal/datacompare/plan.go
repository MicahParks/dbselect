// Package datacompare compares the rows of two schemas, of one engine or of two, and writes one to match the other.
// It reads both sides in the order of a key they share and merges the two, a batch of each in memory at a time.
package datacompare

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

// planners is how many tables are read from the catalogs at once.
const planners = 4

// Side is one schema of a compare.
type Side struct {
	DB     engine.DataSource
	Schema string
}

// database is the side's own, where it is one and not files.
func (s Side) database() engine.DataComparer { return s.DB.(engine.DataComparer) }

// written is the side's files, nil where it is a database.
func (s Side) written() engine.WrittenSource {
	w, _ := s.DB.(engine.WrittenSource)
	return w
}

// openings are the files of a pair as they are open now.
func (p *Plan) openings(t *Table) (out [2]any) {
	if w := p.Source.written(); w != nil && t.Source != nil {
		out[0] = w.Opening(t.Source.Name)
	}
	if w := p.Target.written(); w != nil && t.Target != nil {
		out[1] = w.Opening(t.Target.Name)
	}
	return out
}

func (s Side) tables(ctx context.Context) ([]string, error) {
	if w := s.written(); w != nil {
		return w.DataTables(), nil
	}
	d, err := s.database().SchemaDiagram(ctx, s.Schema)
	if err != nil {
		return nil, fmt.Errorf("failed to list the tables of %s: %w", s.Schema, err)
	}
	var names []string
	for _, t := range d.GetTables() {
		names = append(names, t.GetName())
	}
	return names, nil
}

func (s Side) relation(name string) string {
	return s.database().DataDialect().Quote(s.Schema, name)
}

// from is what the table's own rows are read from and changed in.
func (s Side) from(t *engine.DataTable) string {
	if t.Only {
		return "ONLY " + s.relation(t.Name)
	}
	return s.relation(t.Name)
}

// Spec is what the customer asks of one pair of tables.
type Spec struct {
	Source, Target string
	// Columns pair a source's column with a target's; a column not among them is paired by its name.
	Columns []ColumnPair
	// Leave are the target's columns left out.
	Leave []string
	// Key is the target's columns that name one row, the key both tables have where empty.
	Key []string
	// SourceWhere and TargetWhere are the conditions of the rows compared.
	SourceWhere, TargetWhere string
	// Whole compares whole rows, each as often as it is there, and none of them can be synced. Rules say how a column's
	// values are compared, and between tables say nothing of the key's.
	Whole bool
	Rules []Rule
	// Overwrite writes the file's edits and deletes over rows the database changed since they were exported.
	Overwrite bool
}

// Rule is how the values of the target's column are compared with the source's: as numbers or moments no farther
// apart than these, nil where they are as they are written, or without their case or the white space at their ends.
type Rule struct {
	Target                string
	Numbers               *float64
	Dates                 *time.Duration
	IgnoreCase, TrimSpace bool
}

type ColumnPair struct{ Source, Target string }

// Table is a pair of tables, or a table only one side has.
type Table struct {
	// Source and Target are nil on the side that lacks the table.
	Source, Target *engine.DataTable
	Columns        []Column
	// Key is the places in Columns of the columns that name one row.
	Key []int
	// Why says why the pair is not compared; empty where it is.
	Why string
	// NoKey is a pair whose columns are to be picked before it is compared.
	NoKey bool

	SourceWhere, TargetWhere string

	// Exported is what the source's file says of the table it was exported from to be edited, nil in any other. Only
	// what was edited since is then a difference.
	Exported *engine.Exported
	// Unrecorded says why the file is compared as any other, though it was exported to be edited.
	Unrecorded string
	overwrite  bool
	// Unseen are the target's columns whose values an exported file cannot tell a change of, for each row it deletes.
	Unseen []string
	// beside are the pairs of columns that the file was exported with and that are not compared, and later the target's
	// columns that it has had since. Only a delete asks for them: it takes their values too.
	beside []*Column
	later  []*engine.DataColumn

	// compared are the places in Columns of the columns compared, the order both sides are read in, and keys the
	// places in compared of the key's.
	compared []int
	keys     []int
	// whole and rules are the spec's, a rule for each column compared.
	whole bool
	rules []Rule
}

// Column is a pair of columns, or a column only one side has.
type Column struct {
	// Source and Target are nil on the side that lacks the column.
	Source, Target *engine.DataColumn
	// Why says why the column is not compared; empty where it is.
	Why string
	// Left is a column left out as the customer asked.
	Left bool

	pair, key valuePair
}

// of is the column of one side.
func (c *Column) of(source bool) *engine.DataColumn {
	if source {
		return c.Source
	}
	return c.Target
}

// Plan is the tables of two schemas, paired.
type Plan struct {
	Source, Target Side
	Tables         []*Table
}

// SpecError is a spec the two schemas cannot be compared by.
type SpecError struct{ reason string }

func (e *SpecError) Error() string { return e.reason }

func specError(format string, args ...any) error {
	return &SpecError{reason: fmt.Sprintf(format, args...)}
}

// NewPlan pairs the schemas' tables by name, and each pair of specs as it asks. With only, it plans the pairs of
// specs and no other table.
func NewPlan(ctx context.Context, source, target Side, specs []Spec, only bool) (*Plan, error) {
	files := source.written() != nil && target.written() != nil
	if target.written() != nil && !files {
		return nil, specError("a file is never written, so it is the source of a compare with a table: swap the sides")
	}
	for _, s := range specs {
		for _, r := range s.Rules {
			if err := r.check(); err != nil {
				return nil, err
			}
			if s.Whole && (r.Numbers != nil || r.Dates != nil) {
				return nil, specError("%s: whole rows are the same or not, with no distance between them", r.Target)
			}
		}
	}
	names := make([][]string, 2)
	g, gctx := crash.WithContext(ctx)
	for i, side := range []Side{source, target} {
		g.Go(func() (err error) {
			names[i], err = side.tables(gctx)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	pairs, err := pairTables(names[0], names[1], specs, only)
	if err != nil {
		return nil, err
	}
	p := &Plan{Source: source, Target: target, Tables: make([]*Table, len(pairs))}
	oneEngine := source.DB.Info().Engine == target.DB.Info().Engine
	g, gctx = crash.WithContext(ctx)
	g.SetLimit(planners)
	for i, spec := range pairs {
		g.Go(func() (err error) {
			var sides [2]*engine.DataTable
			for n, side := range []Side{source, target} {
				name := []string{spec.Source, spec.Target}[n]
				if name == "" {
					continue
				}
				if spec.Source == "" || spec.Target == "" {
					sides[n] = &engine.DataTable{Schema: side.Schema, Name: name, Rows: -1}
					continue
				}
				t, err := side.DB.DataTable(gctx, side.Schema, name)
				if err != nil {
					return fmt.Errorf("failed to read %s.%s: %w", side.Schema, name, err)
				}
				sides[n] = &t
			}
			if sides[1] != nil && source.written() != nil && !files {
				shown := sides[1].ForFile()
				sides[1] = &shown
			}
			var exported *engine.Exported
			unrecorded := ""
			if e, ok := source.DB.(engine.EditedSource); ok && !files && sides[0] != nil && sides[1] != nil {
				var err error
				if exported, err = e.Exported(gctx, spec.Source); gctx.Err() != nil {
					return context.Cause(gctx)
				}
				if err != nil {
					unrecorded = err.Error()
				}
				if spec.Whole && (exported != nil || unrecorded != "") {
					// No key, so nothing tells which exported row one is: it is read as any other sheet.
					exported, unrecorded = nil, "whole rows are compared, so what was edited since is not told from what the database changed"
				}
				if exported != nil && strings.TrimSpace(spec.SourceWhere) != "" {
					return specError("a file that was exported to be edited is compared whole: clear its condition")
				}
			}
			if exported != nil {
				editedColumns(sides[0], exported, target.DB.Info().Engine, sides[1], spec.Columns)
			}
			t := planTable(sides[0], sides[1], spec, oneEngine, target.DB.Info().Engine)
			t.Exported, t.Unrecorded, t.overwrite = exported, unrecorded, spec.Overwrite
			switch {
			case exported == nil:
			case exported.Refused != "":
				t.Why, t.NoKey = exported.Refused, false
			case t.Why == "":
				t.besides(target.DB.Info().Engine)
			}
			p.Tables[i] = t
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return p, nil
}

// pairTables pairs the two lists as specs ask, then by name, then by a name alike in all but its case where one
// table on each side has it. The pairs come in the target's order, and the source's tables without a pair last.
func pairTables(source, target []string, specs []Spec, only bool) ([]Spec, error) {
	asked := map[string]Spec{}
	used := map[string]bool{}
	for _, s := range specs {
		if !slices.Contains(source, s.Source) {
			return nil, specError("the source has no table %q", s.Source)
		}
		if !slices.Contains(target, s.Target) {
			return nil, specError("the target has no table %q", s.Target)
		}
		if _, again := asked[s.Target]; again || used[s.Source] {
			return nil, specError("a table is paired with one other alone: %q with %q", s.Source, s.Target)
		}
		asked[s.Target], used[s.Source] = s, true
	}
	if only {
		return specs, nil
	}
	var free []string
	for _, name := range source {
		if !used[name] {
			free = append(free, name)
		}
	}
	var rest []string
	for _, name := range target {
		if _, ok := asked[name]; !ok {
			rest = append(rest, name)
		}
	}
	pairs := pairNames(free, rest)
	out := make([]Spec, 0, len(target))
	for _, name := range target {
		spec, ok := asked[name]
		if !ok {
			spec = Spec{Source: pairs[name], Target: name}
			used[spec.Source] = true
		}
		out = append(out, spec)
	}
	for _, name := range source {
		if !used[name] {
			out = append(out, Spec{Source: name})
		}
	}
	return out, nil
}

// pairNames is the source's name for each of the target's: the same, else the one alike in all but its case.
func pairNames(source, target []string) map[string]string {
	out := make(map[string]string, len(target))
	taken := map[string]bool{}
	for _, name := range target {
		if slices.Contains(source, name) {
			out[name], taken[name] = name, true
		}
	}
	folded := map[string][]string{}
	for _, name := range source {
		if !taken[name] {
			folded[strings.ToLower(name)] = append(folded[strings.ToLower(name)], name)
		}
	}
	wanted := map[string]int{}
	for _, name := range target {
		if _, ok := out[name]; !ok {
			wanted[strings.ToLower(name)]++
		}
	}
	for _, name := range target {
		if _, ok := out[name]; ok {
			continue
		}
		if like := folded[strings.ToLower(name)]; len(like) == 1 && wanted[strings.ToLower(name)] == 1 {
			out[name] = like[0]
		}
	}
	return out
}

func planTable(source, target *engine.DataTable, spec Spec, oneEngine bool, engineOf dbselectv1.Engine) *Table {
	t := &Table{Source: source, Target: target, SourceWhere: spec.SourceWhere, TargetWhere: spec.TargetWhere}
	switch {
	case source == nil:
		t.Why = "the source has no such table"
		return t
	case target == nil:
		t.Why = "the target has no such table"
		return t
	}
	t.pairColumns(spec, oneEngine, engineOf)
	for i, c := range t.Columns {
		if c.Why == "" {
			t.compared = append(t.compared, i)
		}
	}
	if len(t.compared) == 0 {
		t.Why = "no column of one can be compared with a column of the other"
		return t
	}
	t.whole = spec.Whole
	for i := range t.compared {
		at := slices.IndexFunc(spec.Rules, func(r Rule) bool { return r.Target == t.column(i).Target.Name })
		if at < 0 {
			t.rules = append(t.rules, Rule{})
			continue
		}
		t.rules = append(t.rules, spec.Rules[at])
	}
	if t.whole {
		return t
	}
	key := spec.Key
	if len(key) == 0 {
		key = t.sharedKey()
	}
	if len(key) == 0 {
		t.Why, t.NoKey = "the tables have no key both sides share: pick the columns that name one row, or compare whole rows", true
		if t.column(0).Target.Type.Kind == engine.KindWritten {
			t.Why = "a file has no key: pick the columns that name one row, or compare whole rows"
		}
		return t
	}
	if why := t.keyBy(key); why != "" {
		t.Why, t.NoKey = why, true
	}
	if t.column(0).Target.Type.Kind != engine.KindWritten {
		t.keepKeys()
	}
	return t
}

func (t *Table) pairColumns(spec Spec, oneEngine bool, engineOf dbselectv1.Engine) {
	asked := map[string]string{}
	used := map[string]bool{}
	for _, c := range spec.Columns {
		if c.Target != "" && c.Source != "" {
			asked[c.Target], used[c.Source] = c.Source, true
		}
	}
	names := func(d *engine.DataTable, skip func(string) bool) []string {
		var out []string
		for _, c := range d.Columns {
			if !skip(c.Name) {
				out = append(out, c.Name)
			}
		}
		return out
	}
	byName := pairNames(
		names(t.Source, func(n string) bool { return used[n] }),
		names(t.Target, func(n string) bool { _, ok := asked[n]; return ok }))
	paired := map[string]bool{}
	for i := range t.Target.Columns {
		target := &t.Target.Columns[i]
		name, ok := asked[target.Name]
		if !ok {
			name, ok = byName[target.Name]
		}
		c := Column{Target: target}
		if at := slices.IndexFunc(t.Source.Columns, func(s engine.DataColumn) bool { return s.Name == name }); ok && at >= 0 {
			c.Source = &t.Source.Columns[at]
			paired[name] = true
		}
		own := false
		inKey := slices.Contains(spec.Key, target.Name) || (len(spec.Key) == 0 && slices.Contains(t.Target.Key, target.Name))
		switch {
		case c.Source == nil:
			c.Why = "the source has no such column"
		case slices.Contains(spec.Leave, target.Name):
			c.Why, c.Left = "left out", true
		case target.Computed != "":
			c.Why = target.Computed
		case target.Fixed != "" && !inKey:
			c.Why = target.Fixed
		default:
			if n := c.Source.Native; n != nil && n.Engine == engineOf && target.Type.Kind == engine.KindOwn && n.Own == target.Type.Own {
				// The text of the target's own type, as its own engine wrote it.
				same := *c.Source
				same.Type = target.Type
				c.Source, own = &same, true
			}
			if s, t := c.Source.Exact, target.Exact; oneEngine && s != nil && t != nil {
				if s.Type.Own == t.Type.Own {
					c.Source, c.Target = s, t
				} else if c.Source.Type.Kind != engine.KindOwn && target.Type.Kind != engine.KindOwn {
					source, target := c.Source.AsShown(), target.AsShown()
					c.Source, c.Target = &source, &target
				}
			}
			c.Why = unreadable(c.Source.Type, c.Target.Type, oneEngine || own)
		}
		if c.Why == "" {
			c.pair, c.key = pairOf(c.Source.Type, c.Target.Type), keyPairOf(c.Source.Type, c.Target.Type)
		}
		t.Columns = append(t.Columns, c)
	}
	for i := range t.Source.Columns {
		if s := &t.Source.Columns[i]; !paired[s.Name] {
			t.Columns = append(t.Columns, Column{Source: s, Why: "the target has no such column"})
		}
	}
}

// sharedKey is the target's key where the source has a column for each of its columns, else the source's.
func (t *Table) sharedKey() []string {
	complete := func(key []string, side func(Column) *engine.DataColumn) []string {
		var out []string
		for _, name := range key {
			i := slices.IndexFunc(t.Columns, func(c Column) bool { return side(c) != nil && side(c).Name == name })
			if i < 0 || t.Columns[i].Why != "" {
				return nil
			}
			out = append(out, t.Columns[i].Target.Name)
		}
		return out
	}
	if key := complete(t.Target.Key, func(c Column) *engine.DataColumn { return c.Target }); len(key) > 0 {
		return key
	}
	return complete(t.Source.Key, func(c Column) *engine.DataColumn { return c.Source })
}

// keyBy keys the pair by the target's columns named, or says why it cannot.
func (t *Table) keyBy(key []string) string {
	for _, name := range key {
		i := slices.IndexFunc(t.Columns, func(c Column) bool { return c.Target != nil && c.Target.Name == name })
		switch {
		case i < 0:
			return fmt.Sprintf("the target has no column %s to name a row by", name)
		case t.Columns[i].Why != "":
			return fmt.Sprintf("%s cannot name a row: %s", name, t.Columns[i].Why)
		case t.Columns[i].Target.Type.Kind == engine.KindJSON || t.Columns[i].Source.Type.Kind == engine.KindJSON:
			return fmt.Sprintf("%s cannot name a row: JSON has no order", name)
		}
		t.Key = append(t.Key, i)
		t.keys = append(t.keys, slices.Index(t.compared, i))
	}
	return ""
}

// column is the pair at place i of the columns compared.
func (t *Table) column(i int) *Column { return &t.Columns[t.compared[i]] }

// isKey reports whether place i of the columns compared is of the key.
func (t *Table) isKey(i int) bool { return slices.Contains(t.keys, i) }

// KeyNames are the target's names for the key's columns.
func (t *Table) KeyNames() []string {
	out := make([]string, len(t.Key))
	for i, k := range t.Key {
		out[i] = t.Columns[k].Target.Name
	}
	return out
}

// read is the statement that reads one side's rows in the key's order, or in any where there is no key, and the
// columns it selects. clause is one that begins with WHERE, for a table that has no condition of its own.
func (t *Table) read(side Side, source bool, keys []int, clause string) (engine.DataStatement, []engine.DataColumn) {
	table, where := t.Target, t.TargetWhere
	if source {
		table, where = t.Source, t.SourceWhere
	}
	d := side.database().DataDialect()
	var columns []engine.DataColumn
	for i := range t.compared {
		columns = append(columns, *t.column(i).of(source))
	}
	if !source {
		for _, c := range t.beside {
			columns = append(columns, *c.Target)
		}
		for _, c := range t.later {
			columns = append(columns, *c)
		}
	}
	selected := make([]string, len(columns))
	for i, c := range columns {
		selected[i] = render(c.Read, d.Quote(c.Name))
	}
	order := make([]string, len(keys))
	for i, k := range keys {
		order[i] = render(columns[k].Order, d.Quote(columns[k].Name))
	}
	if strings.TrimSpace(where) != "" {
		// On a line of its own, so a comment that ends it does not take what follows.
		clause = " WHERE (" + where + "\n)"
	}
	sql := "SELECT " + strings.Join(selected, ", ") + " FROM " + side.from(table) + clause
	switch sorted := strings.Join(order, ", "); {
	case sorted != "" && table.Sorted != nil:
		sql = table.Sorted(strings.Join(selected, ", "), side.from(table), clause, sorted)
	case sorted != "":
		sql += " ORDER BY " + sorted
	}
	rows := &engine.DataRows{Table: table.Name, Where: where, Columns: make([]string, len(columns))}
	for i, c := range columns {
		rows.Columns[i] = c.Name
	}
	if len(keys) > 0 {
		sorted := t.sortedBy(source)
		rows.Key = func(out []byte, values [][]byte) []byte {
			return sorted(out, func(k int) []byte {
				if as := columns[k].As; as != nil {
					v, _ := as(values[k])
					return v
				}
				return values[k]
			})
		}
	}
	return engine.DataStatement{SQL: sql, Rows: rows}, columns
}

func render(with func(string) string, expr string) string {
	if with == nil {
		return expr
	}
	return with(expr)
}
