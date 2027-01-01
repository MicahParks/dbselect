package oracle

import (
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

const viewDDLSQL = `SELECT DBMS_METADATA.GET_DDL('VIEW', :1, :2) FROM dual`

// objects are the Alterer's hooks for comments, a view's query, and triggers. Each DDL statement commits, so a
// trigger is dropped by a block that finds none no refusal, and Apply again after a refused CREATE goes on.
func (d *DB) objects(ctx context.Context, a *engine.Alterer, schema, name string) {
	rel := a.Rel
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
		triggers, err := d.viewTriggers(ctx, a, schema, name)
		if err != nil {
			return nil, err
		}
		if kept != nil {
			return append([]string{"CREATE OR REPLACE VIEW " + rel + dialect.ViewColumns(kept.GetColumns()) + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")}, triggers...), nil
		}
		if d.plan != nil {
			return append([]string{d.plannedView("CREATE OR REPLACE ", schema, name, query)}, triggers...), nil
		}
		ddl, err := d.metadata(ctx, viewDDLSQL, name, schema)
		if err != nil {
			return nil, fmt.Errorf("failed to read the view's definition: %w", err)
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
		named, err := d.viewColumns(ctx, schema, name)
		if err != nil {
			return nil, err
		}
		if len(named) == 0 {
			head = withoutColumns(head)
		}
		return append([]string{strings.TrimSpace(head) + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")}, triggers...), nil
	}
	a.DropTrigger = func(trigger string) string { return dropTrigger(quote(schema, trigger)) }
	a.EnableTrigger = func(trigger string, enabled bool) string {
		if enabled {
			return "ALTER TRIGGER " + quote(schema, trigger) + " ENABLE"
		}
		return "ALTER TRIGGER " + quote(schema, trigger) + " DISABLE"
	}
	// A trigger that does not compile is made anyway, invalid, and every write to its table fails until it is
	// fixed: so a new trigger is checked, and dropped with its errors named where it did not compile.
	a.ReplaceTrigger = func(trigger, definition string) []string {
		stmts := []string{dropTrigger(quote(schema, trigger)), definition}
		return append(stmts, compiled(schema, definition)...)
	}
	a.AddTrigger = func(definition string) []string {
		return append([]string{definition}, compiled(schema, definition)...)
	}
}

// viewTriggers are the statements that make a view's triggers again, which go with its old query.
func (d *DB) viewTriggers(ctx context.Context, a *engine.Alterer, schema, name string) ([]string, error) {
	r := d.plan.Relation(name)
	if d.plan == nil {
		var err error
		if r, err = d.Relation(ctx, schema, name); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, t := range r.GetTriggers() {
		if !engine.Remains(ctx, name, t.GetName()) {
			continue
		}
		out = append(out, a.AddTrigger(t.GetDefinition())...)
		if !t.GetEnabled() {
			out = append(out, a.EnableTrigger(t.GetName(), false))
		}
	}
	return out, nil
}

// viewColumns are the names a view gives its columns apart from its query, none where its query does.
func (d *DB) viewColumns(ctx context.Context, schema, name string) ([]string, error) {
	var text sql.NullString
	if err := d.db.QueryRowContext(ctx, viewSQL, schema, name).Scan(&text); err != nil {
		return nil, fmt.Errorf("failed to read the view's query: %w", err)
	}
	columns, err := d.describeColumns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	return namedApart(text.String, columns), nil
}

func namedApart(query string, columns []*dbselectv1.ColumnDetails) []string {
	has := make([]string, len(columns))
	for i, c := range columns {
		has[i] = c.GetName()
	}
	if names, named := queryNames(query); named && (names == nil || slices.Equal(names, has)) {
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
  SELECT LISTAGG('line ' || line || ': ' || text, '; ') WITHIN GROUP (ORDER BY sequence) INTO errors
  FROM all_errors WHERE owner = ` + engine.Literal(owner) + ` AND name = ` + engine.Literal(trigger) + ` AND type = 'TRIGGER';
  IF errors IS NOT NULL THEN
    EXECUTE IMMEDIATE ` + engine.Literal("DROP TRIGGER "+quote(owner, trigger)) + `;
    RAISE_APPLICATION_ERROR(-20000, SUBSTR(` + engine.Literal(uncompiled) + ` || errors, 1, 2000));
  END IF;
END;`}
}

const uncompiled = "The trigger did not compile, so it was dropped: "

// ApplyDDL is the runner's, but for the check a trigger is followed by: its refusal has dropped the trigger the
// statement before it made, so that statement does not stay.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	applied, err := d.Runner.ApplyDDL(ctx, stmts)
	var refused *network.OracleError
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
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, metadataTransforms); err != nil {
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
FROM all_sequences s
LEFT JOIN all_tab_identity_cols i ON i.owner = s.sequence_owner AND i.sequence_name = s.sequence_name
WHERE s.sequence_owner = :1 AND s.sequence_name = :2`

func (d *DB) Sequence(ctx context.Context, schema, name string) (*dbselectv1.SequenceDetails, error) {
	var minValue, maxValue, increment, cycleFlag, cache, last string
	var ownedBy sql.NullString
	err := d.db.QueryRowContext(ctx, sequenceSQL, schema, name).Scan(&minValue, &maxValue, &increment, &cycleFlag, &cache, &last, &ownedBy)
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
	return []engine.Statement{engine.DDL("CREATE VIEW " + quote(schema, view.GetName()) + dialect.ViewColumns(view.GetColumns()) + " AS\n" + view.GetQuery())}, nil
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
