package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.Replacer = (*DB)(nil)

const (
	ofPrimary = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
	ofUnique  = dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
	ofForeign = dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
)

// running is run, which waits for a table whose rows another session has changed: Oracle refuses a change of its
// structure at once then, and half of a replacement would be left.
const running = `  PROCEDURE run(statement VARCHAR2) IS
    busy EXCEPTION;
    PRAGMA EXCEPTION_INIT(busy, -54);
  BEGIN
    EXECUTE IMMEDIATE statement;
  EXCEPTION WHEN busy THEN
    EXECUTE IMMEDIATE 'CALL SYS.DBMS_SESSION.SLEEP(1)';
    run(statement);
  END;
`

// PlanReplace is one block, which puts back what it did where a statement of it is refused, and is not cut short, since
// no handler of PL/SQL's hears a cancel. The new one is made beside the old, which goes after. Where the table takes no
// two such, the rows are checked for the new one before, by a statement that can be canceled, and the old is made again
// where the new is refused all the same. Only a constraint's state changes in place.
func (d *DB) PlanReplace(ctx context.Context, schema, table string, r engine.Replacement) ([]engine.Statement, error) {
	if r.WasIndex != nil {
		return d.replaceIndex(ctx, schema, table, r)
	}
	state, inPlace := "", false
	if r.New != nil {
		state, inPlace = newState(r.Again, r.New)
	}
	if inPlace && len(r.Held) > 0 {
		return d.replaceEach(ctx, schema, table, r)
	}
	b := replaceBlock{d: d, schema: schema, table: table, was: r.Was}
	notNull, err := d.keysAlone(ctx, schema, table, r.NotNull)
	if err != nil {
		return nil, err
	}
	if r.New == nil {
		if b.lookedUp() || d.plan != nil && isEnabled(r.Again) {
			b.ownIndex()
		} else if d.plan == nil {
			alone, err := d.servesAlone(ctx, schema, table, r.Was.GetName())
			if err != nil {
				return nil, err
			}
			if alone {
				b.index = " DROP INDEX"
			}
		}
		if len(notNull) == 0 && len(b.steps) == 0 && !b.lookedUp() {
			return []engine.Statement{engine.DDL("ALTER TABLE " + quote(schema, table) + " DROP CONSTRAINT " + quote(r.Was.GetName()) + b.index)}, nil
		}
		b.keep(notNull)
		b.orBack("EXECUTE IMMEDIATE " + b.dropOld())
		return b.statement(), nil
	}
	if inPlace {
		if r.New.GetName() != "" && r.New.GetName() != r.Was.GetName() {
			b.step("EXECUTE IMMEDIATE " + b.onOld("RENAME CONSTRAINT ", " TO "+quote(r.New.GetName())))
			b.orBack("run("+b.alter("MODIFY CONSTRAINT "+quote(r.New.GetName())+" "+state)+")", "run("+b.onOld("RENAME CONSTRAINT "+quote(r.New.GetName())+" TO ", "")+")")
			return b.statement(), nil
		}
		if !b.lookedUp() {
			return []engine.Statement{engine.DDL("ALTER TABLE " + quote(schema, table) + " MODIFY CONSTRAINT " + quote(r.Was.GetName()) + " " + state)}, nil
		}
		b.step("EXECUTE IMMEDIATE " + b.onOld("MODIFY CONSTRAINT ", " "+state))
		return b.statement(), nil
	}
	var was *dbselectv1.Index
	if isKey(r.Was.GetKind()) {
		if was, err = d.keyIndex(ctx, schema, table, r.Was.GetName()); err != nil {
			return nil, err
		}
	}
	if isKey(r.New.GetKind()) || !standsBeside(r.Again, r.New) {
		return d.swap(ctx, schema, table, r, was, notNull)
	}
	beside := r.New
	if r.New.GetName() == r.Was.GetName() {
		beside = renamed(r.New, nameBeside(r.New.GetName()))
	}
	add, err := dialect.ConstraintClause(beside)
	if err != nil {
		return nil, err
	}
	b.step("EXECUTE IMMEDIATE " + b.alter("ADD "+add))
	b.keep(notNull)
	if beside.GetName() == "" {
		b.orBack("run(" + b.dropOld() + ")")
		return b.statement(), nil
	}
	b.orBack("run("+b.dropOld()+")", "run("+b.alter("DROP CONSTRAINT "+quote(beside.GetName()))+")")
	if beside != r.New {
		b.step("run(" + b.alter("RENAME CONSTRAINT "+quote(beside.GetName())+" TO "+quote(r.New.GetName())) + ")")
	}
	return b.statement(), nil
}

// replaceEach replaces a key that stays where it is, and each of the foreign keys that hold it.
func (d *DB) replaceEach(ctx context.Context, schema, table string, r engine.Replacement) ([]engine.Statement, error) {
	held := r.Held
	r.Held = nil
	out, err := d.PlanReplace(ctx, schema, table, r)
	if err != nil {
		return nil, err
	}
	for _, h := range held {
		stmts, err := d.PlanReplace(ctx, schema, h.Table, engine.Replacement{Was: h.Was, Again: h.Again, New: h.New})
		if err != nil {
			return nil, err
		}
		out = append(out, stmts...)
	}
	return out, nil
}

// fitsKey checks the rows before anything of a plan that a foreign key is in goes. A row with no value in one of its
// columns is none of its.
func fitsKey(schema, table string, key *dbselectv1.ConstraintSpec) (engine.Statement, bool) {
	if _, state := divided(key.GetBeyond()); state != "" || len(key.GetColumns()) != len(key.GetReferencedColumns()) {
		return engine.Statement{}, false
	}
	of := key.GetReferencedSchema()
	if of == "" {
		of = schema
	}
	var has, alike []string
	for i, c := range key.GetColumns() {
		has = append(has, "c."+quote(c)+" IS NOT NULL")
		alike = append(alike, "p."+quote(key.GetReferencedColumns()[i])+" = c."+quote(c))
	}
	st := engine.DDL("DECLARE\n  found NUMBER;\nBEGIN\n  SELECT COUNT(*) INTO found FROM sys.dual WHERE EXISTS (SELECT 1 FROM " + quote(schema, table) + " c WHERE " + strings.Join(has, " AND ") +
		"\n    AND NOT EXISTS (SELECT 1 FROM " + quote(of, key.GetReferencedTable()) + " p WHERE " + strings.Join(alike, " AND ") + "));\n  IF found > 0 THEN\n    RAISE_APPLICATION_ERROR(-20000, " +
		engine.Literal(fmt.Sprintf("The rows of %s do not fit the foreign key (%s): one has a value that no row of %s has in (%s). Nothing was changed.",
			table, strings.Join(key.GetColumns(), ", "), key.GetReferencedTable(), strings.Join(key.GetReferencedColumns(), ", "))) + ");\n  END IF;\nEND;")
	st.Checks = true
	return st, true
}

// replaceIndex makes the new index before the old goes. One on the same columns is made invisible, since a table has no
// two visible ones.
func (d *DB) replaceIndex(ctx context.Context, schema, table string, r engine.Replacement) ([]engine.Statement, error) {
	plan := func(c *dbselectv1.TableChange) (string, error) {
		stmts, err := d.PlanAlter(ctx, schema, table, []*dbselectv1.TableChange{c})
		if err != nil {
			return "", err
		}
		return stmts[0].SQL, nil
	}
	name := engine.AddedIndexName(table, r.NewIndex)
	beside := dbselectv1.IndexSpec_builder{Name: new(name), Columns: r.NewIndex.GetColumns(), Unique: new(r.NewIndex.GetUnique()),
		Descending: r.NewIndex.GetDescending(), Beyond: new(r.NewIndex.GetBeyond())}.Build()
	if name == r.WasIndex.GetName() {
		beside.SetName(nameBeside(name))
	}
	create, err := plan(dbselectv1.TableChange_builder{AddIndex: beside}.Build())
	if err != nil {
		return nil, err
	}
	drop, err := plan(dbselectv1.TableChange_builder{DropIndex: new(r.WasIndex.GetName())}.Build())
	if err != nil {
		return nil, err
	}
	index := "ALTER INDEX " + quote(schema, beside.GetName()) + " "
	settings := indexClauses(r.WasIndex, r.NewIndex.GetColumns(), r.NewIndex.GetUnique(), false)
	stays := slices.Contains(settings, unseen)
	if len(settings) > 0 {
		create += " " + strings.Join(settings, " ")
	}
	hidden := sameParts(r.WasIndex, r.NewIndex)
	if hidden && r.WasIndex.GetUnique() == r.NewIndex.GetUnique() && slices.Contains([]string{"normal", "function-based normal"}, strings.ToLower(r.WasIndex.GetMethod())) {
		// Oracle takes no two that are so alike. The old one's settings are the new one's, so only the name can differ.
		change := "RENAME TO " + quote(name)
		if name == r.WasIndex.GetName() {
			change = "REBUILD"
		}
		return []engine.Statement{engine.DDL("ALTER INDEX " + quote(schema, r.WasIndex.GetName()) + " " + change)}, nil
	}
	if hidden && !stays {
		create += " " + unseen
	}
	b := replaceBlock{d: d, schema: schema, table: table}
	b.step("EXECUTE IMMEDIATE " + engine.Literal(create))
	b.orBack("run("+engine.Literal(drop)+")", "run("+engine.Literal("DROP INDEX "+quote(schema, beside.GetName()))+")")
	if hidden && !stays {
		b.step("run(" + engine.Literal(index+"VISIBLE") + ")")
	}
	if beside.GetName() != name {
		b.step("run(" + engine.Literal(index+"RENAME TO "+quote(name)) + ")")
	}
	out := b.statement()
	out[0].Loses, err = d.indexLoses(ctx, schema, r.WasIndex, r.NewIndex.GetColumns(), r.NewIndex.GetUnique())
	return out, err
}

// sameParts reports an index on the same columns in the same order.
func sameParts(was *dbselectv1.Index, now *dbselectv1.IndexSpec) bool {
	columns := make([]string, len(now.GetColumns()))
	for i, c := range now.GetColumns() {
		columns[i] = quote(c)
		if slices.Contains(now.GetDescending(), c) {
			columns[i] += " DESC"
		}
	}
	return strings.Contains(was.GetDefinition(), "("+strings.Join(columns, ", ")+")")
}

// PlanFits checks the rows before anything of a plan that the key is in goes.
func (d *DB) PlanFits(schema, table string, key *dbselectv1.ConstraintSpec) (engine.Statement, bool) {
	if key.GetKind() == ofForeign {
		return fitsKey(schema, table, key)
	}
	check, ok := fits(schema, table, key)
	st := engine.DDL("DECLARE\n  found NUMBER;\nBEGIN\n  " + check + ";\nEND;")
	st.Checks = true
	return st, ok
}

func isKey(kind dbselectv1.ConstraintKind) bool { return kind == ofPrimary || kind == ofUnique }

// fits are the statements of a block that refuse the rows which a key would refuse. A row with no value in any column of
// a unique key is none of its.
func fits(schema, table string, key *dbselectv1.ConstraintSpec) (string, bool) {
	deferrable, state := divided(key.GetBeyond())
	if !isKey(key.GetKind()) || state == "DISABLE" || state == "ENABLE NOVALIDATE" && deferrable != "" {
		return "", false
	}
	columns, rel := dialect.Columns(key.GetColumns()), quote(schema, table)
	null := make([]string, len(key.GetColumns()))
	for i, c := range key.GetColumns() {
		null[i] = quote(c) + " IS NULL"
	}
	twice := "EXISTS (SELECT 1 FROM " + rel + " GROUP BY " + columns + " HAVING COUNT(*) > 1)"
	what, why := "unique key", "two have the same value there"
	switch {
	case key.GetKind() == ofUnique:
		twice = "EXISTS (SELECT 1 FROM " + rel + " WHERE NOT (" + strings.Join(null, " AND ") + ") GROUP BY " + columns + " HAVING COUNT(*) > 1)"
	case state == "ENABLE NOVALIDATE":
		what = "primary key"
	default:
		what, why = "primary key", "two have the same value there, or one has none"
		twice += "\n    OR EXISTS (SELECT 1 FROM " + rel + " WHERE " + strings.Join(null, " OR ") + ")"
	}
	return "SELECT COUNT(*) INTO found FROM sys.dual WHERE " + twice + ";\n  IF found > 0 THEN\n    RAISE_APPLICATION_ERROR(-20000, " +
		engine.Literal(fmt.Sprintf("The rows of %s do not fit the %s (%s): %s. Nothing was changed.", table, what, strings.Join(key.GetColumns(), ", "), why)) + ");\n  END IF", true
}

// divided is a constraint's state as stateOf says it: whether its check can wait, and whether it holds.
func divided(beyond string) (deferrable, state string) {
	for _, state := range []string{"DISABLE VALIDATE", "DISABLE", "ENABLE NOVALIDATE"} {
		if rest, ok := strings.CutSuffix(beyond, state); ok {
			return strings.TrimSpace(rest), state
		}
	}
	return beyond, ""
}

// same reports one constraint but for its name and its state.
func same(one, other *dbselectv1.ConstraintSpec) bool {
	return one.GetKind() == other.GetKind() && sameSubject(one, other) && one.GetCheck() == other.GetCheck() &&
		strings.EqualFold(one.GetOnDelete(), other.GetOnDelete())
}

func sameSubject(one, other *dbselectv1.ConstraintSpec) bool {
	return slices.Equal(one.GetColumns(), other.GetColumns()) && one.GetReferencedSchema() == other.GetReferencedSchema() &&
		one.GetReferencedTable() == other.GetReferencedTable() && slices.Equal(one.GetReferencedColumns(), other.GetReferencedColumns())
}

// newState is what MODIFY CONSTRAINT takes where only a constraint's state changes, and nothing that Oracle sets as it
// makes one.
func newState(was, now *dbselectv1.ConstraintSpec) (string, bool) {
	before, _ := divided(was.GetBeyond())
	after, state := divided(now.GetBeyond())
	if !same(was, now) || (before == "") != (after == "") {
		return "", false
	}
	switch state {
	case "":
		state = "ENABLE VALIDATE"
	case "DISABLE":
		state = "DISABLE NOVALIDATE"
	}
	switch {
	case after == "":
		return state, true
	case strings.Contains(after, "DEFERRED"):
		return "INITIALLY DEFERRED " + state, true
	}
	return "INITIALLY IMMEDIATE " + state, true
}

// standsBeside reports two that a table takes at once. It has one primary key, no two keys of the same columns, and no
// two foreign keys of the same columns to the same.
func standsBeside(was, now *dbselectv1.ConstraintSpec) bool {
	switch {
	case isKey(was.GetKind()) && isKey(now.GetKind()):
		return !slices.Equal(was.GetColumns(), now.GetColumns()) && (was.GetKind() != ofPrimary || now.GetKind() != ofPrimary)
	case was.GetKind() == ofForeign && now.GetKind() == ofForeign:
		return !sameSubject(was, now)
	}
	return true
}

func renamed(c *dbselectv1.ConstraintSpec, name string) *dbselectv1.ConstraintSpec {
	return dbselectv1.ConstraintSpec_builder{Name: new(name), Kind: c.GetKind().Enum(), Columns: c.GetColumns(), ReferencedSchema: new(c.GetReferencedSchema()),
		ReferencedTable: new(c.GetReferencedTable()), ReferencedColumns: c.GetReferencedColumns(), OnDelete: new(c.GetOnDelete()), OnUpdate: new(c.GetOnUpdate()),
		Check: new(c.GetCheck()), Beyond: new(c.GetBeyond())}.Build()
}

// nameBeside is what the new one is called until the old one of its name is gone. It is no longer than every release
// takes.
func nameBeside(name string) string {
	const longest = 30
	if len(name)+len("_NEW") <= longest {
		return name + "_NEW"
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	short := name[:longest-len("_NEW_12345678")]
	for !utf8.ValidString(short) {
		short = short[:len(short)-1]
	}
	return short + fmt.Sprintf("_NEW_%08X", h.Sum32())
}

// replaceBlock is a PL/SQL block that replaces a constraint or an index.
type replaceBlock struct {
	d             *DB
	schema, table string
	// was is the constraint replaced, whose name is looked up as a file runs where Oracle gave it.
	was *dbselectv1.Constraint
	// index is how the drop of a key takes its index, or not, and own that the block finds out.
	index string
	own   bool
	// kept is a block that keep has a statement in.
	kept  bool
	steps []string
}

func (b *replaceBlock) lookedUp() bool {
	return b.d.plan != nil && b.was != nil && generatedName.MatchString(b.was.GetName())
}

func (b *replaceBlock) alter(change string) string {
	return engine.Literal("ALTER TABLE " + quote(b.schema, b.table) + " " + change)
}

// onOld is a change of the constraint replaced, as an expression: what comes before its name, and after.
func (b *replaceBlock) onOld(before, after string) string {
	if !b.lookedUp() {
		return b.alter(before + quote(b.was.GetName()) + after)
	}
	return b.alter(before+`"`) + " || name || " + engine.Literal(`"`+after)
}

func (b *replaceBlock) step(statement string) { b.steps = append(b.steps, statement) }

// orBack runs a statement, and where it is refused, those that put the table back.
func (b *replaceBlock) orBack(statement string, back ...string) {
	if b.kept {
		back = append(back, "IF added IS NOT NULL THEN run("+b.alter("MODIFY (")+" || SUBSTR(added, 3) || ')'); END IF")
	}
	if len(back) == 0 {
		b.step(statement)
		return
	}
	b.step("BEGIN\n    " + statement + ";\n  EXCEPTION WHEN OTHERS THEN\n    " + strings.Join(back, ";\n    ") + ";\n    RAISE;\n  END")
}

// dropOld is the drop of the constraint replaced, and of a key's index with it.
func (b *replaceBlock) dropOld() string {
	drop := b.onOld("DROP CONSTRAINT ", b.index)
	if b.own {
		drop += " || own"
	}
	return drop
}

// ownIndex has the block find whether the key's index goes with it, which a file cannot know.
func (b *replaceBlock) ownIndex() {
	b.own = true
	name := engine.Literal(b.was.GetName())
	if b.lookedUp() {
		name = "name"
	}
	b.step("SELECT CASE MAX(x.alone) WHEN 1 THEN ' DROP INDEX' END INTO own FROM (\n    " + fmt.Sprintf(servedSQL, engine.Literal(b.schema), engine.Literal(b.table), name) + ") x")
}

// keep has columns take no NULL for their own sake. One that does already is refused.
func (b *replaceBlock) keep(columns []string) {
	b.kept = len(columns) > 0
	for _, c := range columns {
		b.step("BEGIN\n    EXECUTE IMMEDIATE " + b.alter("MODIFY ("+quote(c)+" NOT NULL)") + ";\n    added := added || " + engine.Literal(", "+quote(c)+" NULL") + ";\n  EXCEPTION WHEN OTHERS THEN\n    IF SQLCODE != -1442 THEN RAISE; END IF;\n  END")
	}
}

const ownNotNullSQL = `SELECT c.search_condition_vc FROM sys.all_constraints c
WHERE c.owner = :1 AND c.table_name = :2 AND c.constraint_type = 'C' AND c.status = 'ENABLED' AND c.search_condition_vc LIKE '%" IS NOT NULL'`

// keysAlone are those of a primary key's columns that take no NULL for the key's sake alone, and all of them where the
// database is not there to ask.
func (d *DB) keysAlone(ctx context.Context, schema, table string, columns []string) ([]string, error) {
	if len(columns) == 0 || d.plan != nil {
		return columns, nil
	}
	own := map[string]bool{}
	err := d.each(ctx, ownNotNullSQL, []any{schema, table}, func(rows *sql.Rows) error {
		var condition string
		if err := rows.Scan(&condition); err != nil {
			return err
		}
		own[condition] = true
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the columns that take no NULL: %w", err)
	}
	return slices.DeleteFunc(slices.Clone(columns), func(c string) bool { return own[quote(c)+" IS NOT NULL"] }), nil
}

func (b *replaceBlock) statement() []engine.Statement {
	var declared, first string
	if b.was != nil && b.lookedUp() {
		declared = "  name VARCHAR2(128);\n"
		first = "  SELECT MIN(c.constraint_name) INTO name FROM sys.all_constraints c\n  WHERE " + foundWhere(b.schema, b.table, b.was) + ";\n"
	}
	if b.own {
		declared += "  own VARCHAR2(11);\n"
	}
	if b.kept {
		declared += "  added VARCHAR2(32767);\n"
	}
	if slices.ContainsFunc(b.steps, func(s string) bool { return strings.Contains(s, "run(") }) {
		declared += running
	}
	if declared != "" {
		declared = "DECLARE\n" + declared
	}
	st := engine.DDL(declared + "BEGIN\n" + first + "  " + strings.Join(b.steps, ";\n  ") + ";\nEND;")
	st.Uncut = true
	return []engine.Statement{st}
}
