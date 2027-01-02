package oracle

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/sijms/go-ora/v3/network"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.CommentAlterer  = (*DB)(nil)
	_ engine.ViewAlterer     = (*DB)(nil)
	_ engine.TriggerAlterer  = (*DB)(nil)
	_ engine.TriggerDisabler = (*DB)(nil)
	_ engine.SequenceAlterer = (*DB)(nil)
	_ engine.ViewCreator     = (*DB)(nil)
	_ engine.SequenceCreator = (*DB)(nil)
)

func (*DB) AltersComments()   {}
func (*DB) AltersViews()      {}
func (*DB) AltersTriggers()   {}
func (*DB) DisablesTriggers() {}

const viewDDLSQL = `SELECT SYS.DBMS_METADATA.GET_DDL('VIEW', :1, :2) FROM sys.dual`

// objects are the Alterer's hooks for comments, a view's query, and triggers, among a relation's changes. Each DDL
// statement commits, so a trigger is dropped by a block that finds none no refusal, and Apply again after a refused
// CREATE goes on. What it returns has what each block of them owes.
func (d *DB) objects(ctx context.Context, a *engine.Alterer, schema, name string, changes []*dbselectv1.TableChange) (map[string][]engine.Owed, error) {
	rel, owed := a.Rel, map[string][]engine.Owed{}
	owners, err := d.ownersOf(ctx, schema, name, changes)
	if err != nil {
		return nil, err
	}
	a.Syntax = sqlsplit.Oracle
	a.Comment = func(column, comment string) ([]string, error) {
		target := "COLUMN " + rel + "." + quote(column)
		if column == "" {
			target = "TABLE " + rel
			// A relation the schema change being planned makes is a table or a view, which COMMENT ON TABLE takes.
			if _, _, ok := engine.Planned(ctx, schema, name); !ok {
				found, err := d.lookup(ctx, schema, name)
				if err != nil {
					return nil, err
				}
				if found.kind == "MATERIALIZED VIEW" {
					target = "MATERIALIZED VIEW " + rel
				}
			}
		}
		// Oracle's empty string is NULL, which drops the comment.
		return []string{"COMMENT ON " + target + " IS " + engine.Literal(comment)}, nil
	}
	a.ViewQuery = func(query string, kept *dbselectv1.ViewHead) ([]string, error) {
		found, err := d.lookup(ctx, schema, name)
		if err != nil {
			return nil, err
		}
		if found.kind != "VIEW" {
			return nil, errors.New("only a view's query can be replaced: replacing a materialized view's drops it")
		}
		if d.plan != nil {
			was, err := d.makesAll(schema, d.plan.Relation(name))
			if err != nil {
				return nil, err
			}
			now := d.plannedView("CREATE OR REPLACE ", schema, name, query)
			if kept != nil {
				now = keptView(rel, kept, query)
			}
			return []string{replaceView(ctx, schema, name, was, changes, now, viewOf("CREATE OR REPLACE FORCE ", schema, name, was, was.GetViewQuery()), nil)}, nil
		}
		was, err := d.Relation(ctx, schema, name)
		if err != nil {
			return nil, err
		}
		if was, err = d.makesAll(schema, was); err != nil {
			return nil, err
		}
		ddl, err := d.metadata(ctx, viewDDLSQL, name, schema)
		if err != nil {
			return nil, fmt.Errorf("failed to read the view's definition: %w", err)
		}
		// Oracle writes FORCE itself, with which a view that no longer compiles is made again too.
		with := func(now string, keys []string) []string {
			block := replaceView(ctx, schema, name, was, changes, now, ddl, keys)
			owed[block] = viewOwes(ctx, schema, name, was, changes, keys)
			return []string{block}
		}
		replaced := func(now string) []string { return with(now, viewKeys(rel, ddl)) }
		if kept != nil {
			return replaced(keptView(rel, kept, query)), nil
		}
		head, _, found2 := sqlsplit.CutWord(ddl, sqlsplit.Oracle, "AS")
		if !found2 {
			return nil, errors.New("the view's definition has no AS")
		}
		// FORCE would make a view of a query that does not compile, and report nothing.
		if before, after, ok := sqlsplit.CutWord(head, sqlsplit.Oracle, "FORCE"); ok && !sqlsplit.HasWord(before, sqlsplit.Oracle, "VIEW") {
			head = before + after
		}
		// It names every view's columns, whose new query may have others.
		named, err := d.namedColumns(ctx, schema, name)
		if err != nil {
			return nil, err
		}
		if len(named) > 0 {
			// Its keys are among them.
			return with(strings.TrimSpace(head)+" AS\n"+strings.TrimRight(strings.TrimSpace(query), ";"), nil), nil
		}
		head = withoutColumns(head)
		return replaced(strings.TrimSpace(head) + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")), nil
	}
	of := func(trigger string) string { return quote(cmp.Or(owners[trigger], schema), trigger) }
	a.DropTrigger = func(trigger string) string { return dropTrigger(of(trigger)) }
	a.EnableTrigger = func(trigger string, enabled bool) string {
		if enabled {
			return "ALTER TRIGGER " + of(trigger) + " ENABLE"
		}
		return "ALTER TRIGGER " + of(trigger) + " DISABLE"
	}
	// A trigger that does not compile is made anyway, invalid, and every write to its table fails until it is
	// fixed: so a new trigger is checked, and dropped with its errors named where it did not compile.
	a.TriggerName = func(definition string) string {
		_, name, _ := triggerName(definition)
		return name
	}
	a.ReplaceTrigger = func(trigger, definition string) ([]string, error) {
		definition = d.triggerOf(schema, definition)
		was, err := d.triggerNow(ctx, schema, name, trigger)
		if err != nil {
			return nil, err
		}
		if block, owes, ok := replaceTrigger(schema, name, was, definition, changes); ok {
			owed[block] = owes
			return []string{block}, nil
		}
		stmts := []string{dropTrigger(quote(schema, trigger)), definition}
		return append(stmts, compiled(schema, definition)...), nil
	}
	a.AddTrigger = func(definition string) ([]string, error) {
		definition = d.triggerOf(schema, definition)
		// One that says OR REPLACE may take the place of one that is there.
		head, _, _ := sqlsplit.CutWord(definition, sqlsplit.Oracle, "TRIGGER")
		if owner, trigger, ok := triggerName(definition); ok && (owner == "" || owner == schema) && sqlsplit.HasWord(head, sqlsplit.Oracle, "REPLACE") {
			was, err := d.triggerNow(ctx, schema, name, trigger)
			if err != nil {
				return nil, err
			}
			if block, owes, ok := replaceTrigger(schema, name, was, definition, changes); ok {
				owed[block] = owes
				return []string{block}, nil
			}
		}
		return append([]string{definition}, compiled(schema, definition)...), nil
	}
	return owed, nil
}

// queryFirst is changes with a view's new query before the others, since the view's triggers go with the old one, and
// the place each had.
func queryFirst(changes []*dbselectv1.TableChange) ([]*dbselectv1.TableChange, []int) {
	places := make([]int, len(changes))
	for i := range places {
		places[i] = i
	}
	slices.SortStableFunc(places, func(x, y int) int {
		return cmp.Compare(boolOrder(changes[x].HasSetViewQuery()), boolOrder(changes[y].HasSetViewQuery()))
	})
	out := make([]*dbselectv1.TableChange, len(changes))
	for i, place := range places {
		out[i] = changes[place]
	}
	return out, places
}

func boolOrder(first bool) int {
	if first {
		return 0
	}
	return 1
}

func keptView(rel string, kept *dbselectv1.ViewHead, query string) string {
	return "CREATE OR REPLACE VIEW " + rel + viewColumns(kept.GetColumns(), kept.GetOptions()) + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")
}

// putsBack begins a block that replaces what it drops and makes the old one again where it cannot, which is not cut
// short.
const putsBack = "DECLARE\n  errors VARCHAR2(4000);\n  uncompiled EXCEPTION;\n  PRAGMA EXCEPTION_INIT(uncompiled, -24344);\n"

// longText is text as an expression of PL/SQL, whose literals are no longer than 32,767 bytes.
func longText(text string) string {
	const longest, part = 32000, 7000
	if whole := engine.Literal(text); len(whole) <= longest {
		return whole
	}
	var parts []string
	for r := []rune(text); len(r) > 0; r = r[min(part, len(r)):] {
		parts = append(parts, "TO_CLOB("+engine.Literal(string(r[:min(part, len(r))]))+")")
	}
	return strings.Join(parts, " || ")
}

// runs is a statement of a block that runs sql, which may make what does not compile.
func runs(sql, indent string) string {
	return "BEGIN\n" + indent + "  EXECUTE IMMEDIATE " + longText(sql) + ";\n" + indent + "EXCEPTION WHEN uncompiled THEN NULL;\n" + indent + "END;"
}

// replaceView is the statement that gives a view its new query, and makes again what Oracle drops with the old one:
// its comments, its keys, and its triggers. Where one of them cannot be, the old view is made again with all it had.
func replaceView(ctx context.Context, schema, name string, was *dbselectv1.RelationDetails, changes []*dbselectv1.TableChange, now, again string, keys []string) string {
	rel := quote(schema, name)
	var notes []string
	if was.GetComment() != "" {
		notes = append(notes, "EXECUTE IMMEDIATE "+longText("COMMENT ON TABLE "+rel+" IS "+engine.Literal(was.GetComment()))+";")
	}
	// A column may not be in the new query.
	ofColumns := func(statement string) string {
		return "BEGIN\n      EXECUTE IMMEDIATE " + longText(statement) + ";\n    EXCEPTION WHEN OTHERS THEN\n      IF SQLCODE != -904 THEN RAISE; END IF;\n    END;"
	}
	for _, c := range was.GetColumns() {
		if c.GetComment() != "" {
			notes = append(notes, ofColumns("COMMENT ON COLUMN "+rel+"."+quote(c.GetName())+" IS "+engine.Literal(c.GetComment())))
		}
	}
	added, back := slices.Clone(notes), notes
	for _, key := range keys {
		added = append(added, ofColumns(key))
	}
	var names []string
	for _, t := range was.GetTriggers() {
		if !engine.Remains(ctx, name, t.GetName()) {
			continue
		}
		made := []string{runs(t.GetDefinition(), "    ")}
		if !t.GetEnabled() {
			made = append(made, "EXECUTE IMMEDIATE "+engine.Literal("ALTER TRIGGER "+quote(schema, t.GetName())+" DISABLE")+";")
		}
		back = append(back, made...)
		if slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool { return c.GetDropTrigger() == t.GetName() }) {
			continue
		}
		added = append(added, made...)
		if engine.Replaced(ctx, name, t.GetName()) || slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool { return c.GetReplaceTrigger().GetName() == t.GetName() }) {
			continue
		}
		names = append(names, engine.Literal(t.GetName()))
		added = append(added, triggerErrors(schema, t.GetName()),
			"IF errors IS NOT NULL AND INSTR(broken, "+engine.Literal("/"+t.GetName()+"/")+") = 0 THEN\n      RAISE_APPLICATION_ERROR(-20000, SUBSTR("+
				engine.Literal("The view's trigger "+t.GetName()+" does not compile with the new query, so nothing was changed: ")+" || errors, 1, 2000));\n    END IF;")
	}
	if len(added) == 0 && len(back) == 0 {
		return now
	}
	declared, first := "", ""
	if len(names) > 0 {
		// A trigger that did not compile before is made again as it was.
		declared = "  broken VARCHAR2(32767) := '/';\n"
		first = "FOR t IN (SELECT DISTINCT name FROM sys.all_errors WHERE owner = " + engine.Literal(schema) + " AND type = 'TRIGGER' AND name IN (" + strings.Join(names, ", ") + ")) LOOP\n    broken := broken || t.name || '/';\n  END LOOP;\n  "
	}
	inner := func(steps []string) string { return strings.Join(steps, "\n    ") }
	return putsBack + declared + "BEGIN\n  " + first + "EXECUTE IMMEDIATE " + longText(now) + ";\n  BEGIN\n    " + inner(added) +
		"\n  EXCEPTION WHEN OTHERS THEN\n    " + inner(append([]string{runs(again, "    ")}, back...)) + "\n    RAISE;\n  END;\nEND;"
}

// viewKeys are the statements that give a view the keys its definition has among its columns.
func viewKeys(rel, ddl string) []string {
	head, _, _ := sqlsplit.CutWord(ddl, sqlsplit.Oracle, "AS")
	tokens, runes := sqlsplit.Tokens(head, sqlsplit.Oracle), []rune(head)
	var out []string
	for _, t := range tokens {
		if t.Kind == sqlsplit.Mark && t.Depth == 0 && t.Text == ")" {
			break
		}
		if t.Kind != sqlsplit.Mark || (t.Depth != 0 || t.Text != "(") && (t.Depth != 1 || t.Text != ",") {
			continue
		}
		from, end := t.End, len(runes)
		for _, next := range tokens {
			if next.Offset >= from && next.Kind == sqlsplit.Mark && (next.Depth == 1 && next.Text == "," || next.Depth == 0 && next.Text == ")") {
				end = next.Offset
				break
			}
		}
		part := strings.TrimSpace(string(runes[from:end]))
		if word, _, _ := strings.Cut(strings.ToUpper(part), " "); word == "CONSTRAINT" || word == "PRIMARY" || word == "UNIQUE" {
			out = append(out, "ALTER VIEW "+rel+" ADD "+part)
		}
	}
	return out
}

// namedColumns are the names a view gives its columns apart from its query, none where its query does.
func (d *DB) namedColumns(ctx context.Context, schema, name string) ([]string, error) {
	var text sql.NullString
	if err := d.one(ctx, viewSQL, schema, name).Scan(&text); err != nil {
		return nil, fmt.Errorf("failed to read the view's query: %w", err)
	}
	columns, err := d.describeColumns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	names, err := d.queryOrder(ctx, schema, name, columns)
	if err != nil {
		return nil, err
	}
	return namedApart(text.String, names, invisibleOf(columns) != ""), nil
}

const queryOrderSQL = `
SELECT column_name FROM sys.all_tab_cols WHERE owner = :1 AND table_name = :2 AND (hidden_column = 'NO' OR user_generated = 'YES')
ORDER BY internal_column_id`

// queryOrder are the names of a view's columns in the order its query gives them, where columns has the invisible last.
func (d *DB) queryOrder(ctx context.Context, schema, name string, columns []*dbselectv1.ColumnDetails) ([]string, error) {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.GetName()
	}
	if invisibleOf(columns) == "" {
		return names, nil
	}
	names = names[:0]
	err := d.each(ctx, queryOrderSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var column string
		if err := rows.Scan(&column); err != nil {
			return err
		}
		names = append(names, column)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the order of the view's columns: %w", err)
	}
	return names, nil
}

// namedApart is has, the names of a view's columns, where its query does not give them or one is invisible.
func namedApart(query string, has []string, hidden bool) []string {
	if names, named := queryNames(query); !hidden && named && (names == nil || slices.Equal(names, has)) {
		return nil
	}
	return has
}

// withoutColumns is a view's head without its columns' names.
func withoutColumns(head string) string {
	tokens, runes := sqlsplit.Tokens(head, sqlsplit.Oracle), []rune(head)
	is := func(mark string) func(sqlsplit.Token) bool {
		return func(t sqlsplit.Token) bool { return t.Kind == sqlsplit.Mark && t.Depth == 0 && t.Text == mark }
	}
	from, to := slices.IndexFunc(tokens, is("(")), slices.IndexFunc(tokens, is(")"))
	if from < 0 || to < from {
		return head
	}
	return string(runes[:tokens[from].Offset]) + string(runes[tokens[to].End:])
}

// triggerNow is a trigger as its table has it, nil where it is not there, as a table the same change makes is not.
func (d *DB) triggerNow(ctx context.Context, schema, table, trigger string) (*dbselectv1.Trigger, error) {
	r := d.plan.Relation(table)
	if d.plan == nil {
		var err error
		if r, err = d.Relation(ctx, schema, table); err != nil && !errors.Is(err, engine.ErrRelationNotFound) {
			return nil, err
		}
	}
	// Another schema's may be on the table too, under the name of its own.
	var refused error
	for _, t := range r.GetTriggers() {
		if t.GetName() != trigger {
			continue
		}
		made, err := d.makesAgain(schema, t)
		if err == nil {
			return made, nil
		}
		refused = err
	}
	return nil, refused
}

// replaceTrigger is a block that replaces a trigger, and makes the old one again where the new one is refused or does
// not compile. It leaves a trigger that has the new one's name alone. ok is false where there is none to replace, or
// the new one's name cannot be read. owed is what the table is without where the block is cut short.
func replaceTrigger(schema, table string, was *dbselectv1.Trigger, definition string, changes []*dbselectv1.TableChange) (block string, owed []engine.Owed, ok bool) {
	owner, trigger, named := triggerName(definition)
	if owner == "" {
		owner = schema
	}
	if was == nil || !named {
		return "", nil, false
	}
	back, taken, off := "", "", ""
	disable := "\n    EXECUTE IMMEDIATE " + engine.Literal("ALTER TRIGGER "+quote(owner, trigger)+" DISABLE") + ";"
	if slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool {
		enabled := c.GetSetTriggerEnabled()
		return (enabled.GetName() == trigger || enabled.GetName() == was.GetName()) && !enabled.GetEnabled()
	}) {
		off = disable
	}
	if !was.GetEnabled() {
		back = "\n    EXECUTE IMMEDIATE " + engine.Literal("ALTER TRIGGER "+quote(schema, was.GetName())+" DISABLE") + ";"
	}
	if owner != schema || trigger != was.GetName() {
		taken = "SELECT MAX(owner || '.' || trigger_name) INTO errors FROM sys.all_triggers WHERE owner = " + engine.Literal(owner) + " AND trigger_name = " + engine.Literal(trigger) +
			";\n  IF errors IS NOT NULL THEN\n    RAISE_APPLICATION_ERROR(-20000, 'There is a trigger ' || errors || ' already, so nothing was changed.');\n  END IF;\n  "
	}
	return putsBack + "  made BOOLEAN := FALSE;\nBEGIN\n  " + taken + strings.ReplaceAll(dropTrigger(quote(schema, was.GetName())), "\n", "\n  ") + `
  BEGIN
    ` + runs(definition, "    ") + `
    made := TRUE;
    ` + triggerErrors(owner, trigger) + `
    IF errors IS NOT NULL THEN
      RAISE_APPLICATION_ERROR(-20000, SUBSTR('The new trigger did not compile, so the one it replaces is still there: ' || errors, 1, 2000));
    END IF;` + off + `
  EXCEPTION WHEN OTHERS THEN
    IF made THEN
      EXECUTE IMMEDIATE ` + engine.Literal("DROP TRIGGER "+quote(owner, trigger)) + `;
    END IF;
    ` + runs(was.GetDefinition(), "    ") + back + `
    RAISE;
  END;
END;`, triggerOwes(schema, table, was, definition, off != ""), true
}

// triggerErrors reads what the compiler says of a trigger.
func triggerErrors(owner, trigger string) string {
	return `SELECT LISTAGG('line ' || line || ': ' || text, '; ') WITHIN GROUP (ORDER BY sequence) INTO errors
  FROM sys.all_errors WHERE owner = ` + engine.Literal(owner) + ` AND name = ` + engine.Literal(trigger) + ` AND type = 'TRIGGER';`
}

// dropTrigger drops a trigger, and finds no refusal in one that is not there.
func dropTrigger(trigger string) string {
	return "BEGIN\n  EXECUTE IMMEDIATE " + engine.Literal("DROP TRIGGER "+trigger) + ";\nEXCEPTION WHEN OTHERS THEN\n  IF SQLCODE != -4080 THEN RAISE; END IF;\nEND;"
}

// compiled is the block that checks the trigger a definition makes, in schema where it names none: one that did
// not compile is dropped, refused with its errors. None where the definition's trigger cannot be read.
func compiled(schema, definition string) []string {
	owner, trigger, ok := triggerName(definition)
	if !ok {
		return nil
	}
	if owner == "" {
		owner = schema
	}
	return []string{`DECLARE
  errors VARCHAR2(4000);
BEGIN
  ` + triggerErrors(owner, trigger) + `
  IF errors IS NOT NULL THEN
    EXECUTE IMMEDIATE ` + engine.Literal("DROP TRIGGER "+quote(owner, trigger)) + `;
    RAISE_APPLICATION_ERROR(-20000, SUBSTR(` + engine.Literal(uncompiled) + ` || errors, 1, 2000));
  END IF;
END;`}
}

const uncompiled = "The trigger did not compile, so it was dropped: "

// ApplyDDL is the runner's, but that what a statement cut short took is put back, and for the check a trigger is followed
// by: its refusal has dropped the trigger the statement before it made, so that statement does not stay.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	var sent sentTo
	applied, err := d.Runner.ApplyDDL(context.WithValue(ctx, sentKey{}, &sent), stmts)
	var refused *network.OracleError
	if err != nil && applied < len(stmts) && len(stmts[applied].Owed) > 0 && sent.query == stmts[applied].SQL {
		if errors.As(err, &refused) {
			sent.session = ""
		}
		return applied, d.putBack(ctx, stmts[applied].Owed, sent.session, err)
	}
	if applied > 0 && errors.As(err, &refused) && refused.ErrCode == 20000 && strings.Contains(refused.ErrMsg, uncompiled) {
		applied--
	}
	return applied, err
}

// triggerName is the owner and the name a CREATE TRIGGER names after TRIGGER, a bare name in upper case as Oracle
// folds it; the owner is empty where it names none.
func triggerName(definition string) (string, string, bool) {
	r := []rune(definition)
	i := 0
	// The words before TRIGGER hold no quote.
	for {
		for i < len(r) && !unicode.IsLetter(r[i]) {
			i++
		}
		if i >= len(r) {
			return "", "", false
		}
		j := i
		for j < len(r) && (unicode.IsLetter(r[j]) || unicode.IsDigit(r[j]) || r[j] == '_') {
			j++
		}
		word := string(r[i:j])
		i = j
		if strings.EqualFold(word, "TRIGGER") {
			break
		}
	}
	part := func() (string, bool) {
		for i < len(r) && unicode.IsSpace(r[i]) {
			i++
		}
		if i < len(r) && r[i] == '"' {
			j := i + 1
			for j < len(r) && r[j] != '"' {
				j++
			}
			if j >= len(r) {
				return "", false
			}
			name := string(r[i+1 : j])
			i = j + 1
			return name, name != ""
		}
		j := i
		for j < len(r) && (unicode.IsLetter(r[j]) || unicode.IsDigit(r[j]) || r[j] == '_' || r[j] == '$' || r[j] == '#') {
			j++
		}
		name := strings.ToUpper(string(r[i:j]))
		i = j
		return name, name != ""
	}
	first, ok := part()
	if !ok {
		return "", "", false
	}
	if i < len(r) && r[i] == '.' {
		i++
		second, ok := part()
		return first, second, ok
	}
	return "", first, true
}

// metadata reads DBMS_METADATA's DDL on a connection that leaves out the storage and the terminator.
func (d *DB) metadata(ctx context.Context, query string, args ...any) (string, error) {
	conn, release, err := d.catalogConn(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	if _, err := conn.ExecContext(ctx, unplanted(metadataTransforms)); err != nil {
		return "", err
	}
	var ddl sql.NullString
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&ddl); err != nil {
		return "", err
	}
	return strings.TrimSpace(ddl.String), nil
}

// triggerDefinition is a trigger as CREATE OR REPLACE TRIGGER makes it again.
func triggerDefinition(description, when, body string) string {
	definition := "CREATE OR REPLACE TRIGGER " + strings.TrimSpace(description) + "\n"
	if strings.TrimSpace(when) != "" {
		definition += "WHEN (" + strings.TrimSpace(when) + ")\n"
	}
	return definition + strings.TrimSpace(body)
}

// sequenceSQL reads a sequence, and the identity column it is the sequence of, where it is one's.
const sequenceSQL = `
SELECT TO_CHAR(s.min_value), TO_CHAR(s.max_value), TO_CHAR(s.increment_by), s.cycle_flag, TO_CHAR(s.cache_size),
       TO_CHAR(s.last_number),
       CASE WHEN i.column_name IS NOT NULL THEN i.owner || '.' || i.table_name || '.' || i.column_name END
FROM sys.all_sequences s
LEFT JOIN sys.all_tab_identity_cols i ON i.owner = s.sequence_owner AND i.sequence_name = s.sequence_name
WHERE s.sequence_owner = :1 AND s.sequence_name = :2`

func (d *DB) Sequence(ctx context.Context, schema, name string) (*dbselectv1.SequenceDetails, error) {
	var minValue, maxValue, increment, cycleFlag, cache, last string
	var ownedBy sql.NullString
	err := d.one(ctx, sequenceSQL, schema, name).Scan(&minValue, &maxValue, &increment, &cycleFlag, &cache, &last, &ownedBy)
	// The sequence of a dropped table's identity column goes with the table, which is in the recycle bin.
	if errors.Is(err, sql.ErrNoRows) || err == nil && recycled(strings.TrimPrefix(ownedBy.String, schema+".")) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrSequenceNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the sequence: %w", err)
	}
	cycle := cycleFlag == "Y"
	cacheClause, cycleClause := "CACHE "+cache, "NOCYCLE"
	if cache == "0" {
		cache, cacheClause = "", "NOCACHE"
	}
	if cycle {
		cycleClause = "CYCLE"
	}
	return dbselectv1.SequenceDetails_builder{
		Schema:       proto.String(schema),
		Name:         proto.String(name),
		DataType:     proto.String("NUMBER"),
		Increment:    proto.String(increment),
		MinValue:     proto.String(minValue),
		MaxValue:     proto.String(maxValue),
		Cache:        proto.String(cache),
		Cycle:        proto.Bool(cycle),
		NextUncached: proto.String(last),
		OwnedBy:      proto.String(ownedBy.String),
		Definition: proto.String("CREATE SEQUENCE " + quote(schema, name) +
			"\n    MINVALUE " + minValue + " MAXVALUE " + maxValue +
			"\n    INCREMENT BY " + increment + " START WITH " + last +
			"\n    " + cacheClause + " " + cycleClause + ";\n"),
	}.Build(), nil
}

// sequenceWords are Oracle's, which restarts from 18c on.
var sequenceWords = engine.SequenceWords{
	NoMin:   "NOMINVALUE",
	NoMax:   "NOMAXVALUE",
	NoCache: "NOCACHE",
	NoCycle: "NOCYCLE",
	Restart: "RESTART START WITH",
}

func (d *DB) PlanSequence(_ context.Context, schema, name string, change *dbselectv1.SequenceChange) ([]engine.Statement, error) {
	clauses, err := engine.SequenceClauses(change, sequenceWords)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL("ALTER SEQUENCE " + quote(schema, name) + " " + strings.Join(clauses, " "))}, nil
}

func (d *DB) PlanCreateView(schema string, view *dbselectv1.NewView) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("CREATE VIEW " + quote(schema, view.GetName()) + viewColumns(view.GetColumns(), view.GetOptions()) + " AS\n" + view.GetQuery())}, nil
}

// queryNames are the names a query gives its columns, and false where it leaves one to its view: an expression with no
// name after it.
func queryNames(query string) ([]string, bool) {
	tokens := sqlsplit.Tokens(query, sqlsplit.Oracle)
	at := slices.IndexFunc(tokens, func(t sqlsplit.Token) bool { return t.Depth == 0 && strings.EqualFold(t.Text, "SELECT") })
	if at < 0 {
		return nil, false
	}
	var names []string
	var last sqlsplit.Token
	for _, t := range append(tokens[at+1:], sqlsplit.Token{Text: "FROM"}) {
		if t.Depth > 0 {
			continue
		}
		ends := strings.EqualFold(t.Text, "FROM")
		if !ends && t.Text != "," {
			last = t
			continue
		}
		name := last.Text
		switch {
		case name == "" || name == "*" || name == ")" || name[0] == '\'':
			return nil, name == "*"
		case name[0] == '"':
			name = strings.Trim(name, `"`)
		default:
			name = strings.ToUpper(name)
		}
		names = append(names, name)
		if last = (sqlsplit.Token{}); ends {
			break
		}
	}
	return names, true
}

func (d *DB) PlanDropView(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP VIEW " + quote(schema, name))}, nil
}

func (d *DB) PlanCreateSequence(schema, name string, s *dbselectv1.SequenceDetails) ([]engine.Statement, error) {
	st, err := engine.CreateSequence(quote(schema, name), s, sequenceWords, false)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDropSequence(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP SEQUENCE " + quote(schema, name))}, nil
}
