package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	disabled = "DISABLED"
	storedOn = "ON "
	ofParts  = " ON PARTITIONS ("
)

// settled are a table's indexes with their settings, where changes of the table make one again or move its rows.
func (d *DB) settled(ctx context.Context, schema, table string, changes []*dbselectv1.TableChange) ([]*dbselectv1.Index, error) {
	if !slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool {
		return c.HasAddIndex() || c.HasDropIndex() || keyed(c.GetAddConstraint()) || isKeyKind(c.GetDropConstraint().GetKind())
	}) {
		return nil, nil
	}
	if d.plan != nil {
		indexes := d.plan.Relation(table).GetIndexes()
		return indexes, settingsOnly(indexes)
	}
	var object sql.NullInt64
	if err := d.row(ctx, "SELECT OBJECT_ID(@p1)", quote(schema, table)).Scan(&object); err != nil {
		return nil, fmt.Errorf("failed to look up the table: %w", err)
	}
	placed, err := d.placedIndexes(ctx, object.Int64)
	if err != nil {
		return nil, fmt.Errorf("failed to read the indexes' settings: %w", err)
	}
	var out []*dbselectv1.Index
	for _, x := range placed {
		if x.kind != heap {
			out = append(out, dbselectv1.Index_builder{Name: new(x.name), Primary: new(x.primary), Method: new(x.method), Settings: x.settings(placed)}.Build())
		}
	}
	return out, nil
}

// settle gives a relation's indexes their settings. Only an index of rows has any.
func (d *DB) settle(ctx context.Context, indexes []*dbselectv1.Index, object int64) error {
	if !slices.ContainsFunc(indexes, func(i *dbselectv1.Index) bool { return i.GetMethod() == "clustered" || i.GetMethod() == "nonclustered" }) {
		return nil
	}
	placed, err := d.placedIndexes(ctx, object)
	if err != nil {
		return fmt.Errorf("failed to read the indexes' settings: %w", err)
	}
	for _, i := range indexes {
		if at := slices.IndexFunc(placed, func(x *placedIndex) bool { return x.name == i.GetName() }); at >= 0 {
			i.SetSettings(placed[at].settings(placed))
		}
	}
	return nil
}

func keyed(c *dbselectv1.ConstraintSpec) bool { return isKeyKind(c.GetKind()) }

func isKeyKind(kind dbselectv1.ConstraintKind) bool {
	return kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY || kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
}

// withSettings is a statement that makes an index, with settings. unique are the columns of one that refuses a value it
// has, which takes the place of a partitioned index only with the column that divides it.
func withSettings(create string, settings, unique []string) string {
	create, ignores := strings.CutSuffix(create, " "+IgnoresDuplicates)
	var with []string
	if ignores {
		with = append(with, skipsCopies)
	}
	place := ""
	for _, s := range settings {
		if strings.HasPrefix(s, storedOn) {
			place = " " + s
		}
	}
	whole := strings.HasSuffix(place, ")") && len(unique) > 0 && !slices.ContainsFunc(unique, func(c string) bool { return strings.HasSuffix(place, "("+quote(c)+")") })
	if whole {
		place = ""
	}
	for _, s := range settings {
		if s != disabled && !strings.HasPrefix(s, storedOn) && (!whole || !strings.Contains(s, ofParts)) {
			with = append(with, s)
		}
	}
	if len(with) > 0 {
		create += " WITH (" + strings.Join(with, ", ") + ")"
	}
	return create + place
}

// aSetting is one of an index's settings as placedIndex has them.
var aSetting = regexp.MustCompile(`^(?:DISABLED|[A-Z_]+ = (?:\d+|[A-Z_]+)(?: ON PARTITIONS \([\d, ]+\))?|ON ` + quotedName + `(?:\(` + quotedName + `\))?)$`)

const quotedName = `\[(?:[^\]]|\]\])*\]`

// settingsOnly is an error for an index that a snapshot gives a setting which is not one.
func settingsOnly(indexes []*dbselectv1.Index) error {
	for _, i := range indexes {
		for _, s := range i.GetSettings() {
			if !aSetting.MatchString(s) {
				return fmt.Errorf("%q, of the index %s, is not a setting of an index", s, i.GetName())
			}
		}
	}
	return nil
}

// indexWords are the words of a view's index outside its names' brackets.
var indexWords = []string{"CREATE", "UNIQUE", "CLUSTERED", "NONCLUSTERED", "INDEX", "ON", "DESC", "INCLUDE", "WITH", "IGNORE_DUP_KEY"}

// indexOnly is an error for an index of a view's that a snapshot gives a definition which says more than one.
func indexOnly(i *dbselectv1.Index) error {
	for _, t := range sqlsplit.Tokens(i.GetDefinition(), sqlsplit.TSQL) {
		if t.Kind == sqlsplit.Literal || t.Kind == sqlsplit.Word && !slices.Contains(indexWords, t.Text) || t.Kind == sqlsplit.Mark && !strings.Contains("(),.=", t.Text) {
			return fmt.Errorf("the definition of the index %s has %s, which an index of a view has not", i.GetName(), t.Text)
		}
	}
	return settingsOnly([]*dbselectv1.Index{i})
}

func turnOff(rel, index string) string {
	return "ALTER INDEX " + quote(index) + " ON " + rel + " DISABLE"
}

// keepSettings has each index and key that a table's statements make again keep the settings of the one it replaces. An
// index that is turned off is turned on where the table's rows move, as the clustered one goes or comes: it is turned
// off again.
func (d *DB) keepSettings(ctx context.Context, schema, table string, changes []*dbselectv1.TableChange, stmts []engine.Statement) ([]engine.Statement, error) {
	indexes, err := d.settled(ctx, schema, table, changes)
	if err != nil {
		return nil, err
	}
	if len(indexes) == 0 {
		return d.described(ctx, schema, table, changes, stmts)
	}
	find := func(name string, primary bool) *dbselectv1.Index {
		for _, i := range indexes {
			if i.GetName() == name || primary && i.GetPrimary() {
				return i
			}
		}
		return nil
	}
	off := map[string]bool{}
	for _, i := range indexes {
		// A table whose own rows are in the index could not be read.
		if slices.Contains(i.GetSettings(), disabled) && i.GetMethod() != "clustered" {
			off[i.GetName()] = true
		}
	}
	turn := func(name string, change int) engine.Statement {
		st := engine.DDL(turnOff(quote(schema, table), name))
		st.Change = change
		return st
	}
	var out []engine.Statement
	moved := -1
	for _, st := range stmts {
		c := changes[st.Change]
		var unique []string
		var was *dbselectv1.Index
		switch {
		case c.HasAddIndex():
			if was = find(engine.AddedIndexName(table, c.GetAddIndex()), false); c.GetAddIndex().GetUnique() {
				unique = c.GetAddIndex().GetColumns()
			}
		case keyed(c.GetAddConstraint()):
			key := c.GetAddConstraint()
			primary := key.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
			was, unique = find(key.GetName(), primary), key.GetColumns()
			if primary || key.GetBeyond() == "CLUSTERED" {
				moved = st.Change
			}
		case c.HasDropIndex(), c.HasDropConstraint():
			gone := cmp.Or(c.GetDropIndex(), c.GetDropConstraint().GetName())
			delete(off, gone)
			if find(gone, false).GetMethod() == "clustered" {
				moved = st.Change
			}
		case c.HasRenameIndex():
			if rename := c.GetRenameIndex(); off[rename.GetName()] {
				delete(off, rename.GetName())
				off[rename.GetNewName()] = true
			}
		}
		if len(was.GetSettings()) == 0 {
			out = append(out, st)
			continue
		}
		made := engine.DDL(withSettings(st.SQL, was.GetSettings(), unique))
		made.Change, made.Also = st.Change, st.Also
		out = append(out, made)
		if c.HasAddIndex() && slices.Contains(was.GetSettings(), disabled) {
			out = append(out, turn(was.GetName(), st.Change))
			off[was.GetName()] = true
		}
	}
	if moved >= 0 {
		for _, name := range slices.Sorted(maps.Keys(off)) {
			out = append(out, turn(name, moved))
		}
	}
	return d.described(ctx, schema, table, changes, out)
}
