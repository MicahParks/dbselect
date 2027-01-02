package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// relationChange is what the app's statements do to a relation: its drop, a column's, or a column's new type.
type relationChange struct {
	r       *dependencyReader
	details *dbselectv1.RelationDetails
	// def is the table's definition, nil for a view and for one this package cannot read.
	def *definition
	// drop is the whole's, and dropped the column's, which rebuilt makes the table again for: SQLite's own DROP
	// COLUMN refuses what the app's does not, and the reverse.
	drop, dropped, rebuilt bool
	// from and to are the affinities of a column given another type.
	from, to string
}

func (r *dependencyReader) change(ctx context.Context, details *dbselectv1.RelationDetails) (*relationChange, error) {
	c := &relationChange{r: r, details: details}
	table := details.GetKind() == dbselectv1.RelationKind_RELATION_KIND_TABLE
	if def, err := parseDefinition(strings.TrimSuffix(details.GetDefinition(), ";")); table && err == nil {
		def.label(details.GetName())
		c.def = def
	}
	change, column := r.q.Change, r.q.Column
	switch {
	case column == "":
		c.drop = change.Drop
	case !table:
	case change.Drop:
		c.dropped = true
		var err error
		c.rebuilt, err = r.rebuilds(ctx, details.GetName(), []*dbselectv1.TableChange{dbselectv1.TableChange_builder{DropColumn: proto.String(column)}.Build()})
		return c, err
	case change.DataType != "":
		c.to = affinity(change.DataType)
		for _, x := range details.GetColumns() {
			if x.GetName() == column {
				c.from = affinity(x.GetDataType())
			}
		}
	}
	return c, nil
}

// parts are what is on the table but its triggers, which are compiled as every other's.
func (c *relationChange) parts(column string) []*dbselectv1.Dependency {
	details := proto.CloneOf(c.details)
	details.SetTriggers(nil)
	if c.def != nil {
		for _, clause := range c.def.constraints(generatedClause) {
			for _, x := range details.GetColumns() {
				if clause.column != nil && x.GetName() == clause.column.name {
					x.SetGenerated(c.def.text[clause.start:clause.end])
				}
			}
		}
	}
	return scan().Parts(details, column)
}

// recast reports a new type that keeps and compares values by other rules.
func (c *relationChange) recast() bool {
	return c.from != c.to
}

func (c *relationChange) part(ctx context.Context, d *dbselectv1.Dependency) (dbselectv1.DependencyEffect, string, error) {
	kind, name, column := d.GetObject().GetKind(), d.GetObject().GetName(), c.r.q.Column
	unique := kind == kindKey
	var on []string
	for _, x := range c.details.GetIndexes() {
		if kind == kindIndex && x.GetName() == name {
			unique, on = x.GetUnique(), x.GetColumns()
		}
	}
	switch {
	case c.drop:
		return goes, "", nil
	case c.dropped && kind == kindCheck && !c.rebuilt:
		if c.def != nil && slices.ContainsFunc(c.def.constraints(checkClause), func(x *clause) bool {
			return x.label == name && x.column != nil && x.column.name == column
		}) {
			return goes, "", nil
		}
		return stops, "", nil
	case c.dropped && (kind == kindGenerated || kind == kindIndex && !containsFold(on, column)):
		// An index's expression or condition names it.
		return stops, "", nil
	case c.dropped:
		if len(d.GetColumns()) > 1 {
			return goes, "whole, with its other columns", nil
		}
		return goes, "", nil
	case !c.recast():
		return works, "", nil
	case kind == kindCheck:
		return unknown, "checked again on every row, by the new type", nil
	case kind == kindForeign:
		return c.retypedChild(ctx, name)
	case unique && c.to != "none":
		return works, "the change is refused if two rows are then alike", nil
	}
	return works, "", nil
}

const matchesNone = "the change is refused if a row then matches none it references"

// retypedChild is what a new type of a column does to its own foreign key. SQLite compares by the affinity of the
// column referenced.
func (c *relationChange) retypedChild(ctx context.Context, name string) (dbselectv1.DependencyEffect, string, error) {
	for _, k := range c.details.GetConstraints() {
		at := slices.Index(k.GetColumns(), c.r.q.Column)
		if k.GetName() != name || at < 0 || at >= len(k.GetReferencedColumns()) {
			continue
		}
		columns, err := c.r.columns(ctx, k.GetReferencedTable())
		if err != nil {
			return unknown, "", err
		}
		for _, x := range columns {
			if strings.EqualFold(x.name, k.GetReferencedColumns()[at]) && (c.to == "none" || c.to == affinity(x.declared)) {
				return works, "", nil
			}
		}
	}
	return unknown, matchesNone, nil
}

// pointing is what the change does to a foreign key that references the table. rows ends when its rows have been
// looked through for long enough.
func (c *relationChange) pointing(ctx, rows context.Context, k *foreignKey) (dbselectv1.DependencyEffect, string, error) {
	name := c.details.GetName()
	own := strings.EqualFold(k.table, name)
	switch {
	case c.drop && own:
		return goes, "", nil
	case c.drop:
		return c.r.unreferenced(rows, k, name)
	case c.dropped && !c.rebuilt:
		return unknown, "it references no key, so it is broken as it is", nil
	case c.dropped:
		return stops, "", nil
	case !c.recast():
		return works, "", nil
	}
	columns, err := c.r.columns(ctx, k.table)
	if err != nil {
		return unknown, "", err
	}
	at := slices.IndexFunc(k.referenced, func(x string) bool { return strings.EqualFold(x, c.r.q.Column) })
	for _, x := range columns {
		if strings.EqualFold(x.name, k.columns[at]) && affinity(x.declared) == c.from {
			return works, "", nil
		}
	}
	return unknown, matchesNone, nil
}

// namedBy reports a trigger whose text names the column, whichever table's: planRebuild refuses a drop for one that
// is on the table.
func (c *relationChange) namedBy(s *source) bool {
	_, ok := names(s.text, []string{c.r.q.Column})
	return ok
}

const asItIs = "it does not compile as it is"

// source is what the change does to a view or a trigger. reads is one that reads the column, where another only
// writes it; needs are the relations its compiling needs; broken is why it does not compile.
func (c *relationChange) source(ctx context.Context, s *source, own, reads bool, needs []string, broken error) (dbselectv1.DependencyEffect, string, error) {
	column := c.r.q.Column
	switch {
	case c.drop && own:
		return goes, "", nil
	case c.drop && broken != nil:
		return unknown, asItIs, nil
	case c.drop:
		return breaks, "", nil
	case c.to != "" && broken != nil:
		return unknown, asItIs, nil
	case c.to != "" && c.recast():
		return works, "it then compares and sorts the column by its new type", nil
	case !c.dropped:
		return works, "", nil
	}
	if c.rebuilt && own && c.namedBy(s) {
		return stops, "", nil
	}
	switch {
	case broken != nil && c.rebuilt:
		return unknown, asItIs, nil
	case broken != nil:
		return stops, asItIs + ", and SQLite then drops no column", nil
	}
	survives, err := c.survives(ctx, s, needs)
	switch {
	case errors.Is(err, errNeverFires):
		return breaks, "it never runs again: " + column + " is the only column it waits for", nil
	case errors.Is(err, errNotCopied):
		return unknown, "", nil
	case err != nil:
		return unknown, "", err
	case !survives && s.trigger && (c.rebuilt || !reads):
		// SQLite's check of the triggers looks at what they read, and the app's own at the table's alone.
		return breaks, "", nil
	case !survives:
		return stops, "", nil
	case s.trigger:
		return works, "", nil
	}
	over, err := c.over(ctx, s.name)
	switch {
	case err != nil:
		return unknown, "", err
	case over == "":
		return works, "", nil
	case c.rebuilt:
		return works, over + " reads the column through it, and is left broken", nil
	}
	return stops, over + " reads the column through it", nil
}

// over is a view or a trigger that reads the column through a view that does without it, or empty.
func (c *relationChange) over(ctx context.Context, view string) (string, error) {
	r := c.r
	if r.every == nil {
		var err error
		if r.every, err = r.sources(ctx, ""); err != nil {
			return "", err
		}
	}
	held := strings.ToLower(needle(view))
	for _, s := range r.every {
		if !s.trigger && s.name == view || !strings.Contains(s.lower, held) {
			continue
		}
		all, needs, broken := r.uses(ctx, s)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		on := s.trigger && strings.EqualFold(s.on, view)
		if broken != nil || !on && all[strings.ToLower(view)] == nil {
			continue
		}
		survives, err := c.survives(ctx, s, needs)
		if err != nil && !errors.Is(err, errNotCopied) && !errors.Is(err, errNeverFires) {
			return "", err
		}
		if err == nil && !survives {
			return s.name, nil
		}
		if s.trigger {
			continue
		}
		if further, err := c.over(ctx, s.name); err != nil || further != "" {
			return further, err
		}
	}
	return "", nil
}

// schemaCopy is the file's schema in memory, with no rows, as a column's drop leaves it.
type schemaCopy struct {
	*compiler
	// made are the relations tried there, in lower case, each with whether it is there.
	made map[string]bool
}

// errNotCopied is a relation that memory cannot hold a copy of, as a virtual table whose module reads files.
var errNotCopied = errors.New("a relation it needs cannot be copied")

// survives compiles a source on the copy, which is given what the source needs.
func (c *relationChange) survives(ctx context.Context, s *source, needs []string) (bool, error) {
	if err := c.fill(ctx, needs); err != nil {
		return false, err
	}
	without := ""
	if strings.EqualFold(s.on, c.details.GetName()) {
		without = c.r.q.Column
	}
	statement, err := c.r.statement(ctx, s, without)
	if err != nil {
		return false, err
	}
	copied := c.r.copy
	if s.trigger {
		if err := copied.run(s.text); err != nil {
			return false, errNotCopied
		}
		defer func() { _ = copied.run("DROP TRIGGER " + quote(Schema, s.name)) }()
	}
	_, err = copied.compile(statement)
	return err == nil, ctx.Err()
}

func (c *relationChange) fill(ctx context.Context, needs []string) error {
	r := c.r
	if r.copy == nil {
		raw, err := openConn(":memory:", sqlite.OpenReadWrite)
		if err != nil {
			return refused(err, "")
		}
		opened, err := newCompiler(ctx, raw)
		if err != nil {
			return errors.Join(err, closeConn(raw))
		}
		r.copy = &schemaCopy{compiler: opened, made: map[string]bool{}}
	}
	made := r.copy.made
	var missing []string
	for _, n := range needs {
		if _, tried := made[strings.ToLower(n)]; !tried && !isSystem(n) {
			missing = append(missing, n)
			made[strings.ToLower(n)] = false
		}
	}
	var further []string
	if len(missing) > 0 {
		list, err := json.Marshal(missing)
		if err != nil {
			return err
		}
		err = r.each(ctx, madeSQL, []any{string(list)}, func(rows *sql.Rows) error {
			var name, kind, text string
			if err := rows.Scan(&name, &kind, &text); err != nil {
				return err
			}
			if kind == "table" && strings.EqualFold(name, c.details.GetName()) {
				text = c.without()
			}
			if kind == "view" && joins(text) {
				held, err := r.held(ctx, text)
				if err != nil {
					return err
				}
				for _, x := range held {
					further = append(further, x.name)
				}
			}
			// An index that names the column is not there after the drop.
			if err := r.copy.run(text); err == nil && kind != "index" {
				made[strings.ToLower(name)] = true
			}
			return ctx.Err()
		})
		if err != nil {
			return fmt.Errorf("failed to copy the schema: %w", err)
		}
	}
	if len(further) > 0 {
		if err := c.fill(ctx, further); err != nil && !errors.Is(err, errNotCopied) {
			return err
		}
	}
	for _, n := range needs {
		if !made[strings.ToLower(n)] && !isSystem(n) {
			return errNotCopied
		}
	}
	return nil
}

// without is the table's definition with the column dropped, one generated from it left as a column of its own.
func (c *relationChange) without() string {
	if c.def == nil {
		return ""
	}
	column := c.def.column(c.r.q.Column)
	if column == nil {
		return ""
	}
	r := newRewrite(c.def)
	r.dropColumn(column)
	for _, x := range c.def.constraints(generatedClause) {
		if containsFold(c.def.named(c.def.text[x.start:x.end]), column.name) {
			r.cut[x] = true
		}
	}
	return r.render(c.details.GetName())
}
