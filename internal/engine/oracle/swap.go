package oracle

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// servedSQL is the index a key has: its name, whether it is unique, and whether it serves that key alone, and so goes
// with it. Oracle leaves one that is not unique, or that was there before the key. An index of another name that is not
// unique is its table's own.
const servedSQL = `SELECT '"' || i.owner || '"."' || i.index_name || '"' AS name, i.uniqueness AS kind,
      CASE WHEN (i.uniqueness = 'UNIQUE' OR i.index_name = c.constraint_name)
        AND NOT EXISTS (SELECT 1 FROM sys.all_ind_columns x WHERE x.index_owner = i.owner AND x.index_name = i.index_name AND x.column_name NOT IN
          (SELECT k.column_name FROM sys.all_cons_columns k WHERE k.owner = c.owner AND k.constraint_name = c.constraint_name))
        AND NOT EXISTS (SELECT 1 FROM sys.all_constraints o WHERE o.owner = c.owner AND o.table_name = c.table_name AND o.constraint_name <> c.constraint_name
          AND o.index_name = i.index_name AND NVL(o.index_owner, o.owner) = i.owner)
      THEN 1 ELSE 0 END AS alone
    FROM sys.all_constraints c JOIN sys.all_indexes i ON i.owner = NVL(c.index_owner, c.owner) AND i.index_name = c.index_name
    WHERE c.owner = %s AND c.table_name = %s AND c.constraint_name = %s`

// runningSwap is run as running has it, but that a busy table is the answer before anything has changed.
var runningSwap = strings.NewReplacer("EXECUTE IMMEDIATE statement;\n", "EXECUTE IMMEDIATE statement;\n    changed := TRUE;\n",
	"WHEN busy THEN\n", "WHEN busy THEN\n    IF NOT changed THEN RAISE; END IF;\n").Replace(running)

// servesAlone reports a key whose index goes with it.
func (d *DB) servesAlone(ctx context.Context, schema, table, key string) (bool, error) {
	var alone sql.NullInt64
	if err := d.one(ctx, "SELECT MAX(x.alone) FROM ("+fmt.Sprintf(servedSQL, ":1", ":2", ":3")+") x", schema, table, key).Scan(&alone); err != nil {
		return false, fmt.Errorf("failed to read the key's index: %w", err)
	}
	return alone.Int64 == 1, nil
}

// nameOf is a constraint's name in a block: one that is known, or the variable it is in, with its quotes.
type nameOf struct{ known, variable string }

// swapped is a constraint that a swap replaces.
type swapped struct {
	table      string
	again, now *dbselectv1.ConstraintSpec
	// old, back, and fresh are the names of the old one, of the old one made again, and of the new one.
	old, back, fresh nameOf
}

// swap is a block that replaces a constraint of which a table takes no two, or a key and the foreign keys that hold it.
// Oracle stops a block whose client is gone, and runs none of its handlers. So what takes long runs before the old one
// goes, as the new key's index does, or once the new one holds, as the look at the rows that are there does.
type swap struct {
	d      *DB
	schema string
	// declared and found are the block's variables, and what reads them as it begins.
	declared, found []string
	// prepared runs before anything of the table's goes, and steps after, which undone takes back.
	prepared, steps, undone []string
	// hidden is a new index made beside one on the same columns, of which a table has one that is visible.
	hidden bool
}

// swap plans r, a change of more than a constraint's state. was is the old key's index, and notNull are the columns
// that are to take no NULL without the old key.
func (d *DB) swap(ctx context.Context, schema, table string, r engine.Replacement, was *dbselectv1.Index, notNull []string) ([]engine.Statement, error) {
	s := &swap{d: d, schema: schema, declared: []string{"changed BOOLEAN := FALSE", "old_gone BOOLEAN := FALSE", "new_there BOOLEAN := FALSE"}}
	var checks []engine.Statement
	beside := isKey(r.New.GetKind()) && standsBeside(r.Again, r.New)
	if check, ok := d.PlanFits(schema, table, r.New); ok && !beside {
		checks = append(checks, check)
	}
	key := s.constraint(table, "key", r.Was, r.Again, r.New)
	var held []swapped
	for i, h := range r.Held {
		if check, ok := fitsKey(schema, h.Table, h.New); ok {
			checks = append(checks, check)
		}
		held = append(held, s.constraint(h.Table, "held"+strconv.Itoa(i+1), h.Was, h.Again, h.New))
	}
	if isKey(r.Was.GetKind()) {
		s.declared = append(s.declared, "old_index VARCHAR2(600)", "kind VARCHAR2(10)", "alone NUMBER", "index_gone BOOLEAN := FALSE")
		s.found = append(s.found, "SELECT MAX(x.name), MAX(x.kind), MAX(x.alone) INTO old_index, kind, alone FROM (\n    "+
			fmt.Sprintf(servedSQL, engine.Literal(schema), engine.Literal(table), key.old.bare())+") x")
	}
	if err := s.prepare(table, &key, r, was, beside); err != nil {
		return nil, err
	}
	if len(notNull) > 0 {
		s.declared = append(s.declared, "added VARCHAR2(32767)")
	}
	for _, c := range notNull {
		s.step("BEGIN\n      run(" + s.alter(table, "MODIFY ("+quote(c)+" NOT NULL)") + ");\n      added := added || " + engine.Literal(", "+quote(c)+" NULL") +
			";\n    EXCEPTION WHEN OTHERS THEN\n      IF SQLCODE != -1442 THEN RAISE; END IF;\n    END")
	}
	for i, h := range held {
		s.step(s.on(h.table, "DROP CONSTRAINT ", h.old, ""), fmt.Sprintf("gone := %d", i+1))
	}
	s.step(s.on(table, "DROP CONSTRAINT ", key.old, keeping(r.Again)), "old_gone := TRUE")
	if !beside {
		using := ""
		if isKey(r.New.GetKind()) && isEnabled(r.New) {
			using = "with_index"
		}
		add, err := s.add(table, r.New, key.fresh, using)
		if err != nil {
			return nil, err
		}
		s.step(slices.Insert(add, 1, "new_there := TRUE")...)
	}
	for _, h := range held {
		add, err := s.add(h.table, h.now, h.fresh, "")
		if err != nil {
			return nil, err
		}
		s.step(add...)
	}
	s.settle(table, key, r, beside)
	if !beside {
		s.step(s.validate(table, r.New, key.fresh)...)
	}
	for _, h := range held {
		s.step(s.validate(h.table, h.now, h.fresh)...)
	}
	if err := s.back(key, held, r, was); err != nil {
		return nil, err
	}
	if len(notNull) > 0 {
		s.undone = append(s.undone, "IF added IS NOT NULL THEN\n      run("+s.alter(table, "MODIFY (")+" || SUBSTR(added, 3) || ')');\n    END IF")
	}
	if len(held) > 0 {
		s.declared = append(s.declared, "gone PLS_INTEGER := 0")
	}
	st := s.statement()
	if isKey(r.New.GetKind()) && isEnabled(r.New) {
		deferrable, _ := divided(r.New.GetBeyond())
		unique := beside || deferrable == ""
		// It takes the old one's index where that serves it.
		if !slices.Equal(r.Again.GetColumns(), r.New.GetColumns()) || was.GetUnique() != unique {
			var err error
			if st.Loses, err = d.indexLoses(ctx, schema, was, r.New.GetColumns(), unique); err != nil {
				return nil, err
			}
		}
	}
	st.Owed = []engine.Owed{owes(schema, table, r.Was, r.Again, r.New)}
	for _, h := range r.Held {
		st.Owed = append(st.Owed, owes(schema, h.Table, h.Was, h.Again, h.New))
	}
	return append(checks, st), nil
}

func isEnabled(c *dbselectv1.ConstraintSpec) bool {
	_, state := divided(c.GetBeyond())
	return !strings.HasPrefix(state, "DISABLE")
}

// keeping is how a constraint is dropped whose index has a statement of its own.
func keeping(c *dbselectv1.ConstraintSpec) string {
	if isKey(c.GetKind()) && isEnabled(c) {
		return " KEEP INDEX"
	}
	return ""
}

// bare is the name without its quotes, as an expression.
func (n nameOf) bare() string {
	if n.variable == "" {
		return engine.Literal(n.known)
	}
	return "TRIM('\"' FROM " + n.variable + ")"
}

// quoted is the name with them.
func (n nameOf) quoted() string {
	if n.variable == "" {
		return engine.Literal(quote(n.known))
	}
	return n.variable
}

func (s *swap) step(statements ...string) { s.steps = append(s.steps, statements...) }

func (s *swap) alter(table, change string) string {
	return engine.Literal("ALTER TABLE " + quote(s.schema, table) + " " + change)
}

// on runs a change of a constraint, what comes before its name and after.
func (s *swap) on(table, before string, n nameOf, after string) string {
	if n.variable == "" {
		return "run(" + s.alter(table, before+quote(n.known)+after) + ")"
	}
	change := s.alter(table, before) + " || " + n.variable
	if after != "" {
		change += " || " + engine.Literal(after)
	}
	return "run(" + change + ")"
}

// constraint is one that changes. The names that only the block can know are in variables that begin with prefix.
func (s *swap) constraint(table, prefix string, was *dbselectv1.Constraint, again, now *dbselectv1.ConstraintSpec) swapped {
	named := func(name, what string) nameOf {
		if name != "" {
			return nameOf{known: name}
		}
		s.declared = append(s.declared, prefix+what+" VARCHAR2(130)")
		return nameOf{variable: prefix + what}
	}
	old := was.GetName()
	if s.d.plan != nil && generatedName.MatchString(old) {
		old = ""
		s.found = append(s.found, "SELECT '\"' || MIN(c.constraint_name) || '\"' INTO "+prefix+"_old FROM sys.all_constraints c\n  WHERE "+foundWhere(s.schema, table, was))
	}
	return swapped{table: table, again: again, now: now, old: named(old, "_old"), back: named(again.GetName(), "_back"), fresh: named(now.GetName(), "_new")}
}

// prepare makes a new key beside the old one, where the table takes both, and else the new one's index.
func (s *swap) prepare(table string, key *swapped, r engine.Replacement, was *dbselectv1.Index, beside bool) error {
	if !isKey(r.New.GetKind()) || !isEnabled(r.New) && !beside {
		return nil
	}
	name := nameBeside(cmp.Or(r.New.GetName(), table))
	s.declared = append(s.declared, "index_made BOOLEAN := FALSE", "new_index VARCHAR2(600)", "found NUMBER")
	if beside {
		first := r.New
		if first.GetName() == r.Was.GetName() {
			first = renamed(first, name)
			s.declared = append(s.declared, "key_new VARCHAR2(130) := "+engine.Literal(quote(name)))
			key.fresh = nameOf{variable: "key_new"}
		}
		clause, err := dialect.ConstraintClause(first)
		if err != nil {
			return err
		}
		s.prepared = append(s.prepared, "run("+s.alter(table, "ADD "+usingIndex(clause, was, first))+")")
		if first.GetName() == "" {
			s.prepared = append(s.prepared, s.newest(table, first, key.fresh))
		}
		s.prepared = append(s.prepared, "new_there := TRUE", "new_index := "+engine.Literal(quote(s.schema)+".")+" || "+key.fresh.quoted(),
			// The key may have taken an index that was there.
			"SELECT COUNT(*) INTO found FROM sys.all_constraints c WHERE c.owner = "+engine.Literal(s.schema)+" AND c.table_name = "+engine.Literal(table)+
				"\n  AND c.constraint_name = "+key.fresh.bare()+" AND c.index_name = c.constraint_name", "index_made := found = 1")
		if degree := degree(was); degree != "" {
			s.prepared = append(s.prepared, "IF index_made THEN run('ALTER INDEX ' || new_index || "+engine.Literal(" "+degree)+"); END IF")
		}
		return nil
	}
	s.declared = append(s.declared, "with_index VARCHAR2(700)")
	kind, create := "UNIQUE", "CREATE UNIQUE INDEX "
	if deferrable, _ := divided(r.New.GetBeyond()); deferrable != "" {
		kind, create = "NONUNIQUE", "CREATE INDEX "
	}
	settings := indexClauses(was, r.New.GetColumns(), kind == "UNIQUE", false)
	again := isKey(r.Again.GetKind()) && slices.Equal(r.Again.GetColumns(), r.New.GetColumns())
	if again && !slices.Contains(settings, unseen) {
		settings, s.hidden = append(settings, unseen), true
	}
	visibility := "VISIBLE"
	if slices.Contains(settings, unseen) {
		visibility = "INVISIBLE"
	}
	create += quote(s.schema, name) + " ON " + quote(s.schema, table) + " (" + dialect.Columns(r.New.GetColumns()) + ")"
	if len(settings) > 0 {
		create += " " + strings.Join(settings, " ")
	}
	// A lost connection can have left the index, and Oracle takes another that the table has on the same columns itself.
	made := "BEGIN\n    SELECT COUNT(*) INTO found FROM sys.all_indexes i WHERE i.owner = " + engine.Literal(s.schema) + " AND i.index_name = " + engine.Literal(name) +
		"\n      AND i.table_owner = i.owner AND i.table_name = " + engine.Literal(table) + " AND i.uniqueness = '" + kind + "' AND i.visibility = '" + visibility + "' AND " + engine.Literal(dialect.Columns(r.New.GetColumns())) +
		" = (\n        SELECT LISTAGG('\"' || k.column_name || '\"', ', ') WITHIN GROUP (ORDER BY k.column_position) FROM sys.all_ind_columns k WHERE k.index_owner = i.owner AND k.index_name = i.index_name)" +
		"\n      AND NOT EXISTS (SELECT 1 FROM sys.all_constraints c WHERE c.owner = i.owner AND c.index_name = i.index_name);" +
		"\n    IF found = 0 THEN run(" + engine.Literal(create) + "); END IF;\n    index_made := TRUE;\n    new_index := " + engine.Literal(quote(s.schema, name)) +
		";\n    with_index := ' USING INDEX ' || new_index;\n  EXCEPTION WHEN OTHERS THEN\n    IF SQLCODE != -1408 THEN RAISE; END IF;\n  END"
	if again {
		fits := "kind = '" + kind + "'"
		if kind == "UNIQUE" {
			fits += " OR alone = 0"
		}
		made = "IF " + fits + " THEN\n    with_index := ' USING INDEX ' || old_index;\n    alone := 0;\n  ELSE\n    " + strings.ReplaceAll(made, "\n", "\n  ") + ";\n  END IF"
	}
	s.prepared = append(s.prepared, made)
	return nil
}

// newest puts the name Oracle gave the constraint just made in its variable.
func (s *swap) newest(table string, c *dbselectv1.ConstraintSpec, n nameOf) string {
	kind := map[dbselectv1.ConstraintKind]string{ofPrimary: "P", ofUnique: "U", ofForeign: "R"}[c.GetKind()]
	return "SELECT '\"' || MAX(c.constraint_name) KEEP (DENSE_RANK LAST ORDER BY LENGTH(c.constraint_name), c.constraint_name) || '\"' INTO " + n.variable +
		"\n      FROM sys.all_constraints c WHERE c.owner = " + engine.Literal(s.schema) + " AND c.table_name = " + engine.Literal(table) + " AND c.constraint_type = '" + kind + "' AND c.generated = 'GENERATED NAME'"
}

// add makes a constraint without a look at the rows that are there, which validate takes. using is an expression.
func (s *swap) add(table string, c *dbselectv1.ConstraintSpec, n nameOf, using string) ([]string, error) {
	clause, err := dialect.ConstraintClause(c)
	if err != nil {
		return nil, err
	}
	_, state := divided(c.GetBeyond())
	if state != "" {
		clause = strings.TrimSuffix(clause, " "+state)
	}
	state = " " + cmp.Or(state, "ENABLE NOVALIDATE")
	add := s.alter(table, "ADD "+clause+state)
	if using != "" {
		add = s.alter(table, "ADD "+clause) + " || " + using + " || " + engine.Literal(state)
	}
	out := []string{"run(" + add + ")"}
	if n.variable != "" {
		out = append(out, s.newest(table, c, n))
	}
	return out, nil
}

func (s *swap) validate(table string, c *dbselectv1.ConstraintSpec, n nameOf) []string {
	if _, state := divided(c.GetBeyond()); state != "" {
		return nil
	}
	return []string{s.on(table, "MODIFY CONSTRAINT ", n, " ENABLE VALIDATE")}
}

// settle drops the old key's index, and gives the new key and its index their own names.
func (s *swap) settle(table string, key swapped, r engine.Replacement, beside bool) {
	if isKey(r.Was.GetKind()) {
		s.step("IF alone = 1 THEN\n      run('DROP INDEX ' || old_index);\n      index_gone := TRUE;\n    END IF")
	}
	if !isKey(r.New.GetKind()) || !isEnabled(r.New) && !beside {
		return
	}
	if s.hidden {
		s.step("IF index_made AND index_gone THEN\n      run('ALTER INDEX ' || new_index || ' VISIBLE');\n    END IF")
	}
	if beside && key.fresh.variable != "" && r.New.GetName() != "" {
		s.step(s.on(table, "RENAME CONSTRAINT ", key.fresh, " TO "+quote(r.New.GetName())), key.fresh.variable+" := "+engine.Literal(quote(r.New.GetName())))
	}
	s.step("SELECT COUNT(*) INTO found FROM sys.all_indexes i WHERE i.owner = "+engine.Literal(s.schema)+" AND i.index_name = "+key.fresh.bare(),
		"IF index_made AND found = 0 THEN\n      run('ALTER INDEX ' || new_index || ' RENAME TO ' || "+key.fresh.quoted()+");\n      new_index := "+
			engine.Literal(quote(s.schema)+".")+" || "+key.fresh.quoted()+";\n    END IF")
}

// back is what a refusal takes back. An old key whose index is there takes it again.
func (s *swap) back(key swapped, held []swapped, r engine.Replacement, was *dbselectv1.Index) error {
	then := func(condition string, statements ...string) {
		if len(statements) > 0 {
			s.undone = append(s.undone, "IF "+condition+" THEN\n      "+strings.Join(statements, ";\n      ")+";\n    END IF")
		}
	}
	cascade := ""
	if isKey(r.New.GetKind()) {
		cascade = " CASCADE"
	}
	then("new_there", s.on(key.table, "DROP CONSTRAINT ", key.fresh, cascade+keeping(r.New)))
	if slices.Contains(s.declared, "index_made BOOLEAN := FALSE") {
		then("index_made", "run('DROP INDEX ' || new_index)")
	}
	clause, err := dialect.ConstraintClause(r.Again)
	if err != nil {
		return err
	}
	whole := "run(" + s.alter(key.table, "ADD "+usingIndex(clause, was, r.Again)) + ")"
	again, err := s.add(key.table, r.Again, key.back, "")
	if keeping(r.Again) != "" {
		again, err = s.add(key.table, r.Again, key.back, "' USING INDEX ' || old_index")
		again[0] = "IF old_index IS NULL OR index_gone THEN\n        " + whole + ";\n      ELSE\n        " + again[0] + ";\n      END IF"
	}
	if err != nil {
		return err
	}
	then("old_gone", again...)
	for i, h := range held {
		add, err := s.add(h.table, h.again, h.back, "")
		if err != nil {
			return err
		}
		then(fmt.Sprintf("gone >= %d", i+1), add...)
	}
	then("old_gone", s.validate(key.table, r.Again, key.back)...)
	for i, h := range held {
		then(fmt.Sprintf("gone >= %d", i+1), s.validate(h.table, h.again, h.back)...)
	}
	return nil
}

func (s *swap) statement() engine.Statement {
	lines := func(statements []string, indent string) string {
		if len(statements) == 0 {
			return ""
		}
		return indent + strings.Join(statements, ";\n"+indent) + ";\n"
	}
	st := engine.DDL("DECLARE\n" + lines(s.declared, "  ") + runningSwap + "BEGIN\n" + lines(s.found, "  ") + lines(s.prepared, "  ") + "  BEGIN\n" + lines(s.steps, "    ") +
		"  EXCEPTION WHEN OTHERS THEN\n" + lines(s.undone, "    ") + "    RAISE;\n  END;\nEND;")
	st.Uncut = true
	return st
}
