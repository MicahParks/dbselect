package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// A rebuild's statements around its own: foreign keys off and on, which ApplyDDL runs outside the transaction,
// and the checks it reads.
const (
	foreignKeysOff = "PRAGMA foreign_keys = OFF"
	foreignKeysOn  = "PRAGMA foreign_keys = ON"
	keyCheck       = "PRAGMA foreign_key_check("
	viewCheckStart = "SELECT * FROM "
	viewCheckEnd   = " LIMIT 0"
)

const (
	tableSQL = `SELECT name, sql FROM main.sqlite_master WHERE type = 'table' AND name = ?`

	// hidden is 1 for a virtual table's hidden column, 2 and 3 for a generated one.
	tableColumnsSQL = `SELECT name, hidden FROM pragma_table_xinfo(?, 'main') ORDER BY cid`

	indexColumnsSQL = `
SELECT l.name, l.origin, COALESCE(i.name, '')
FROM pragma_index_list(?, 'main') l
JOIN pragma_index_info(l.name, 'main') i
ORDER BY l.name, i.seqno`

	savedSQL = `
SELECT type, name, sql FROM main.sqlite_master
WHERE type IN ('index', 'trigger') AND tbl_name = ? COLLATE NOCASE AND sql IS NOT NULL
ORDER BY rowid`

	referencingTablesSQL = `
SELECT DISTINCT m.name
FROM main.sqlite_master m, pragma_foreign_key_list(m.name, 'main') f
WHERE m.type = 'table' AND f."table" = ?1 COLLATE NOCASE AND m.name <> ?1
ORDER BY m.name`

	viewsSQL = `SELECT name, sql FROM main.sqlite_master WHERE type = 'view' ORDER BY rowid`

	// keyedColumnsSQL are the columns a key, an index, or a foreign key names, each with its index's name where it
	// has one: SQLite's DROP COLUMN refuses them.
	keyedColumnsSQL = `
SELECT l.name, i.name FROM pragma_index_list(?1, 'main') l JOIN pragma_index_info(l.name, 'main') i WHERE i.name IS NOT NULL
UNION ALL SELECT '', "from" FROM pragma_foreign_key_list(?1, 'main')
UNION ALL SELECT '', name FROM pragma_table_info(?1, 'main') WHERE pk > 0`

	nameTakenSQL = `SELECT COUNT(*) FROM main.sqlite_master WHERE name = ? COLLATE NOCASE`
)

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// saved is an index or a trigger, kept as its text to make again.
type saved struct {
	name, sql string
	// columns are an index's.
	columns []string
}

type tableColumn struct {
	name   string
	hidden int
}

// table is what a rebuild reads of a table and the schema around it.
type table struct {
	// name is the table's as sqlite_schema holds it.
	name     string
	def      *definition
	columns  []tableColumn
	indexes  []saved
	triggers []saved
	// keys are the columns of each index behind a key, by the index's name in lower case.
	keys        map[string][]string
	referencing []string
}

func readTable(ctx context.Context, q querier, name string) (*table, error) {
	t := &table{keys: map[string][]string{}}
	var text sql.NullString
	err := q.QueryRowContext(ctx, tableSQL, name).Scan(&t.name, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound(Schema, name)
	}
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(strings.ToUpper(text.String), "CREATE VIRTUAL") {
		return nil, errors.New("a virtual table cannot be made again: its module keeps its structure")
	}
	if t.def, err = parseDefinition(text.String); err != nil {
		return nil, err
	}
	t.def.label(t.name)
	err = sqldb.Each(ctx, q, tableColumnsSQL, []any{t.name}, func(rows *sql.Rows) error {
		var c tableColumn
		if err := rows.Scan(&c.name, &c.hidden); err != nil {
			return err
		}
		t.columns = append(t.columns, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	indexColumns := map[string][]string{}
	err = sqldb.Each(ctx, q, indexColumnsSQL, []any{t.name}, func(rows *sql.Rows) error {
		var index, origin, column string
		if err := rows.Scan(&index, &origin, &column); err != nil {
			return err
		}
		key := strings.ToLower(index)
		indexColumns[key] = append(indexColumns[key], column)
		if origin != "c" {
			t.keys[key] = indexColumns[key]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = sqldb.Each(ctx, q, savedSQL, []any{t.name}, func(rows *sql.Rows) error {
		var kind string
		var s saved
		if err := rows.Scan(&kind, &s.name, &s.sql); err != nil {
			return err
		}
		if kind == "index" {
			s.columns = indexColumns[strings.ToLower(s.name)]
			t.indexes = append(t.indexes, s)
		} else {
			t.triggers = append(t.triggers, s)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = sqldb.Each(ctx, q, referencingTablesSQL, []any{t.name}, func(rows *sql.Rows) error {
		var child string
		err := rows.Scan(&child)
		t.referencing = append(t.referencing, child)
		return err
	})
	return t, err
}

// rowID is the name the table's row id goes by where no column takes it, empty for a table without one.
func (t *table) rowID() string {
	if t.def.withoutRowID() {
		return ""
	}
	for _, alias := range rowIDNames {
		if !slices.ContainsFunc(t.columns, func(c tableColumn) bool { return strings.EqualFold(c.name, alias) }) {
			return alias
		}
	}
	return ""
}

// withoutRowID reports a definition whose options after its body hold WITHOUT ROWID.
func (d *definition) withoutRowID() bool {
	tokens, err := tokenize(d.text[d.close:])
	if err != nil {
		return false
	}
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].is("WITHOUT") && tokens[i+1].is("ROWID") {
			return true
		}
	}
	return false
}

// rebuilds reports changes that ALTER TABLE cannot make: a column's type, nullability, or default; a key, a
// foreign key, or a check added or dropped; a column dropped that a key, a foreign key, or an index the changes
// keep names.
func (d *DB) rebuilds(ctx context.Context, name string, changes []*dbselectv1.TableChange) (bool, error) {
	var drops, droppedIndexes []string
	for _, c := range changes {
		switch c.WhichChange() {
		case dbselectv1.TableChange_AlterColumn_case, dbselectv1.TableChange_AddConstraint_case, dbselectv1.TableChange_DropConstraint_case:
			return true, nil
		case dbselectv1.TableChange_DropColumn_case:
			drops = append(drops, c.GetDropColumn())
		case dbselectv1.TableChange_DropIndex_case:
			droppedIndexes = append(droppedIndexes, c.GetDropIndex())
		}
	}
	if len(drops) == 0 {
		return false, nil
	}
	keyed := map[string]bool{}
	err := sqldb.Each(ctx, d.db, keyedColumnsSQL, []any{name}, func(rows *sql.Rows) error {
		var index, column string
		if err := rows.Scan(&index, &column); err != nil {
			return err
		}
		if index == "" || !containsFold(droppedIndexes, index) {
			keyed[strings.ToLower(column)] = true
		}
		return nil
	})
	return slices.ContainsFunc(drops, func(c string) bool { return keyed[strings.ToLower(c)] }), err
}

// planRebuild plans changes that make the table again, by SQLite's own procedure: what ALTER TABLE does runs
// first (an index's drop, a column's rename and addition), then the rebuild, planned from the definition those
// leave, read in a transaction rolled back, then a new index and the table's rename. The statements are framed by
// foreign keys turned off and on.
func (d *DB) planRebuild(ctx context.Context, a engine.Alterer, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	var before, rebuilt, after []*dbselectv1.TableChange
	renames := map[string]string{}
	for _, c := range changes {
		switch c.WhichChange() {
		case dbselectv1.TableChange_RenameColumn_case:
			renames[strings.ToLower(c.GetRenameColumn().GetName())] = c.GetRenameColumn().GetNewName()
			before = append(before, c)
		case dbselectv1.TableChange_DropIndex_case, dbselectv1.TableChange_AddColumn_case, dbselectv1.TableChange_DropTrigger_case:
			// A trigger dropped first is one the rebuild does not make again, nor refuse for a column it names.
			before = append(before, c)
		case dbselectv1.TableChange_AddIndex_case, dbselectv1.TableChange_RenameTable_case,
			dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_ReplaceTrigger_case:
			// A trigger added or replaced after the rebuild names the columns it leaves.
			after = append(after, c)
		default:
			rebuilt = append(rebuilt, c)
		}
	}
	first, err := plan(a, before)
	if err != nil {
		return nil, err
	}
	last, err := plan(a, after)
	if err != nil {
		return nil, err
	}

	conn, err := d.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	// A table the schema change being planned makes is made first, to be read.
	if made, _, ok := engine.Planned(ctx, Schema, name); ok {
		for _, st := range made {
			if _, err := tx.ExecContext(ctx, st.SQL); err != nil {
				return nil, err
			}
		}
	}
	t, err := readTable(ctx, tx, name)
	if err != nil {
		return nil, err
	}
	targets := map[*dbselectv1.TableChange]target{}
	for _, c := range rebuilt {
		if c.WhichChange() == dbselectv1.TableChange_DropConstraint_case {
			if targets[c], err = t.target(c.GetDropConstraint(), renames); err != nil {
				return nil, err
			}
		}
	}
	if len(first) > 0 {
		for _, st := range first {
			if _, err := tx.ExecContext(ctx, st.SQL); err != nil {
				return nil, err
			}
		}
		if t, err = readTable(ctx, tx, name); err != nil {
			return nil, err
		}
	}

	r := newRewrite(t.def)
	var dropped []string
	renamed := func(column string) string {
		if to, ok := renames[strings.ToLower(column)]; ok {
			return to
		}
		return column
	}
	for _, c := range rebuilt {
		switch c.WhichChange() {
		case dbselectv1.TableChange_DropConstraint_case:
			if err := r.drop(targets[c]); err != nil {
				return nil, err
			}
		case dbselectv1.TableChange_DropColumn_case:
			column := t.def.column(c.GetDropColumn())
			if column == nil {
				return nil, fmt.Errorf("%s has no column %s", t.name, c.GetDropColumn())
			}
			r.dropColumn(column)
			dropped = append(dropped, column.name)
		case dbselectv1.TableChange_AlterColumn_case:
			change := c.GetAlterColumn()
			column := t.def.column(renamed(change.GetName()))
			if column == nil || r.dropped[column.part] {
				return nil, fmt.Errorf("%s has no column %s", t.name, change.GetName())
			}
			if err := r.alterColumn(column, change); err != nil {
				return nil, err
			}
		case dbselectv1.TableChange_AddConstraint_case:
			clause, err := constraintClause(c.GetAddConstraint())
			if err != nil {
				return nil, err
			}
			r.added = append(r.added, clause)
		default:
			return nil, errors.New("a change is empty")
		}
	}
	for _, trigger := range t.triggers {
		if column, ok := names(trigger.sql, dropped); ok {
			return nil, fmt.Errorf("trigger %s names column %s: change or drop the trigger first", trigger.name, column)
		}
	}
	var views []string
	if len(dropped) > 0 {
		if views, err = viewsNaming(ctx, tx, t.name); err != nil {
			return nil, err
		}
	}
	temp, err := unusedName(ctx, tx, "new_"+t.name)
	if err != nil {
		return nil, err
	}

	stmts := []engine.Statement{engine.DDL(foreignKeysOff)}
	stmts = append(stmts, first...)
	stmts = append(stmts, t.rebuild(r, temp, dropped, views)...)
	stmts = append(stmts, last...)
	return append(stmts, engine.DDL(foreignKeysOn)), nil
}

func plan(a engine.Alterer, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	return a.Plan(changes)
}

// rebuild is the procedure's own statements: the new table made and filled, the old one dropped, the new one
// renamed in its place with legacy_alter_table on, so a view or a trigger that names the old table is left as it
// is, and its indexes and triggers made again. AUTOINCREMENT's count, the rows' ids, and the foreign keys to and
// from the table are kept and checked. The fill aborts on a row the new table refuses: a key declared ON CONFLICT
// REPLACE or IGNORE would leave the row out and say nothing.
func (t *table) rebuild(r *rewrite, temp string, dropped, views []string) []engine.Statement {
	var columns []string
	if id := t.rowID(); id != "" {
		columns = append(columns, id)
	}
	for _, c := range t.columns {
		if c.hidden == 0 && !containsFold(dropped, c.name) {
			columns = append(columns, quote(c.name))
		}
	}
	listed := strings.Join(columns, ", ")
	stmts := []engine.Statement{
		engine.DDL(r.render(temp)),
		engine.DDL("INSERT OR ABORT INTO " + quote(temp) + " (" + listed + ") SELECT " + listed + " FROM " + quote(t.name)),
	}
	if r.keepsAutoincrement() {
		stmts = append(stmts,
			engine.DDL("DELETE FROM sqlite_sequence WHERE name = "+engine.Literal(temp)),
			engine.DDL("INSERT INTO sqlite_sequence (name, seq) SELECT "+engine.Literal(temp)+", seq FROM sqlite_sequence WHERE name = "+engine.Literal(t.name)),
		)
	}
	stmts = append(stmts,
		engine.DDL("DROP TABLE "+quote(t.name)),
		engine.DDL("PRAGMA legacy_alter_table = ON"),
		engine.DDL("ALTER TABLE "+quote(temp)+" RENAME TO "+quote(t.name)),
		engine.DDL("PRAGMA legacy_alter_table = OFF"),
	)
	for _, index := range t.indexes {
		if !slices.ContainsFunc(index.columns, func(c string) bool { return containsFold(dropped, c) }) {
			stmts = append(stmts, engine.DDL(index.sql))
		}
	}
	for _, trigger := range t.triggers {
		stmts = append(stmts, engine.DDL(trigger.sql))
	}
	for _, view := range views {
		stmts = append(stmts, engine.DDL(viewCheckStart+quote(view)+viewCheckEnd))
	}
	stmts = append(stmts, engine.DDL(keyCheck+quote(t.name)+")"))
	for _, child := range t.referencing {
		stmts = append(stmts, engine.DDL(keyCheck+quote(child)+")"))
	}
	return stmts
}

// target is a constraint to drop, found before any change runs: a foreign key or a check by its place among the
// definition's of its kind, which a column's rename or addition leaves where it was, and a unique key by its
// columns as the changes leave them.
type target struct {
	kind    clauseKind
	place   int
	columns []string
	name    string
}

func (t *table) target(drop *dbselectv1.DropConstraint, renames map[string]string) (target, error) {
	name := drop.GetName()
	switch drop.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
		return target{kind: primaryKeyClause, name: name}, nil
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		columns, ok := t.keys[strings.ToLower(name)]
		if !ok {
			for _, c := range t.def.constraints(uniqueClause) {
				if c.label == name {
					columns, ok = c.columns, true
					break
				}
			}
		}
		if !ok {
			return target{}, fmt.Errorf("%s has no unique key %s", t.name, name)
		}
		renamed := make([]string, len(columns))
		for i, c := range columns {
			renamed[i] = c
			if to, ok := renames[strings.ToLower(c)]; ok {
				renamed[i] = to
			}
		}
		return target{kind: uniqueClause, columns: renamed, name: name}, nil
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		kind := foreignKeyClause
		if drop.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
			kind = checkClause
		}
		for place, c := range t.def.constraints(kind) {
			if c.label == name {
				return target{kind: kind, place: place, name: name}, nil
			}
		}
		return target{}, fmt.Errorf("%s has no constraint %s", t.name, name)
	}
	return target{}, errors.New("a constraint to drop is a primary key, a unique key, a foreign key, or a check")
}

// drop takes a target out of the definition as the changes before the rebuild left it.
func (r *rewrite) drop(t target) error {
	found := false
	for place, c := range r.d.constraints(t.kind) {
		switch t.kind {
		case uniqueClause:
			if !slices.EqualFunc(c.columns, t.columns, strings.EqualFold) {
				continue
			}
		case foreignKeyClause, checkClause:
			if place != t.place {
				continue
			}
		}
		r.cutClause(c)
		found = true
	}
	if !found {
		return fmt.Errorf("the table has no constraint %s", t.name)
	}
	return nil
}

// alterColumn changes what is set of a column's type, nullability, and default, and keeps the rest of it.
func (r *rewrite) alterColumn(c *columnDef, change *dbselectv1.AlterColumn) error {
	if !change.HasDataType() && !change.HasNullable() && !change.HasDefaultValue() {
		return errors.New("a column to change needs what changes")
	}
	if change.HasDataType() {
		if strings.TrimSpace(change.GetDataType()) == "" {
			return fmt.Errorf("column %s needs a type", c.name)
		}
		r.types[c] = strings.TrimSpace(change.GetDataType())
	}
	if change.HasDefaultValue() {
		r.cutKinds(c, defaultClause)
		if v := strings.TrimSpace(change.GetDefaultValue()); v != "" {
			r.appended[c] = append(r.appended[c], "DEFAULT "+v)
		}
	}
	if change.HasNullable() {
		r.cutKinds(c, notNullClause, nullClause)
		if !change.GetNullable() {
			r.appended[c] = append(r.appended[c], "NOT NULL")
		}
	}
	return nil
}

func (r *rewrite) cutKinds(c *columnDef, kinds ...clauseKind) {
	for _, cl := range c.part.clauses {
		if slices.Contains(kinds, cl.kind) {
			r.cut[cl] = true
		}
	}
}

// keepsAutoincrement reports a primary key with AUTOINCREMENT that the changes keep.
func (r *rewrite) keepsAutoincrement() bool {
	return slices.ContainsFunc(r.d.constraints(primaryKeyClause), func(c *clause) bool { return c.autoincrement && r.kept(c) })
}

// constraintClause is a constraint to add as CREATE TABLE writes it. A foreign key names its table alone: SQLite's
// references the same file's.
func constraintClause(c *dbselectv1.ConstraintSpec) (string, error) {
	clause, err := dialect.ConstraintClause(c)
	if err != nil || c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
		return clause, err
	}
	if c.GetReferencedSchema() != Schema {
		return "", errors.New("a foreign key references a table of the same file")
	}
	clause = "FOREIGN KEY (" + dialect.Columns(c.GetColumns()) + ") REFERENCES " + quote(c.GetReferencedTable()) +
		" (" + dialect.Columns(c.GetReferencedColumns()) + ")"
	if action := strings.ToUpper(strings.TrimSpace(c.GetOnDelete())); action != "" {
		clause += " ON DELETE " + action
	}
	clause += engine.OnUpdate(c.GetOnUpdate())
	if c.GetBeyond() != "" {
		clause += " " + c.GetBeyond()
	}
	if c.GetName() != "" {
		clause = "CONSTRAINT " + quote(c.GetName()) + " " + clause
	}
	return clause, nil
}

// viewsNaming are the views whose text names the table and which read as they stand: after a column's drop, each
// is read again, and one the drop breaks refuses the change, as SQLite's own DROP COLUMN does.
func viewsNaming(ctx context.Context, q querier, name string) ([]string, error) {
	var named []saved
	err := sqldb.Each(ctx, q, viewsSQL, nil, func(rows *sql.Rows) error {
		var v saved
		if err := rows.Scan(&v.name, &v.sql); err != nil {
			return err
		}
		if _, ok := names(v.sql, []string{name}); ok {
			named = append(named, v)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range named {
		if _, err := q.ExecContext(ctx, viewCheckStart+quote(v.name)+viewCheckEnd); err == nil {
			out = append(out, v.name)
		}
	}
	return out, nil
}

// names reports the first of words that text names as a word or a quoted name, in any case.
func names(text string, words []string) (string, bool) {
	tokens, err := tokenize(text)
	if err != nil {
		return "", false
	}
	for _, t := range tokens {
		if t.kind != wordToken && t.kind != quotedToken {
			continue
		}
		for _, w := range words {
			if strings.EqualFold(t.name(), w) {
				return w, true
			}
		}
	}
	return "", false
}

// unusedName is base, or base and a number, that names nothing in the file.
func unusedName(ctx context.Context, q querier, base string) (string, error) {
	name := base
	for n := 2; ; n++ {
		var taken int
		if err := q.QueryRowContext(ctx, nameTakenSQL, name).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return name, nil
		}
		name = base + "_" + strconv.Itoa(n)
	}
}

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(e string) bool { return strings.EqualFold(e, s) })
}
