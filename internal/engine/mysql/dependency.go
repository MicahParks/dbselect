package mysql

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.DependencyReader = (*MySQL)(nil)

const (
	recorded = dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED
	named    = dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED

	stops   = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS
	goes    = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_GOES
	breaks  = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_BREAKS
	unknown = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNKNOWN
	works   = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNSPECIFIED

	kindTable     = dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE
	kindView      = dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW
	kindKey       = dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY
	kindForeign   = dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY
	kindCheck     = dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK
	kindIndex     = dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX
	kindTrigger   = dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER
	kindGenerated = dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN
	kindFunction  = dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION
	kindProcedure = dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE
	kindEvent     = dbselectv1.DependencyKind_DEPENDENCY_KIND_EVENT
	kindSequence  = dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE
	kindOther     = dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER
)

const (
	// pointingSQL lists the foreign keys that point at a table, a row per column. MariaDB hides their rules, and not
	// the keys, from a login that may only SELECT.
	pointingSQL = `
SELECT k.CONSTRAINT_NAME, k.TABLE_SCHEMA, k.TABLE_NAME, k.COLUMN_NAME, k.REFERENCED_COLUMN_NAME, COALESCE(r.DELETE_RULE, ''), COALESCE(r.UPDATE_RULE, '')
FROM information_schema.KEY_COLUMN_USAGE k
LEFT JOIN information_schema.REFERENTIAL_CONSTRAINTS r
  ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND r.TABLE_NAME = k.TABLE_NAME
WHERE k.REFERENCED_TABLE_SCHEMA = ? AND k.REFERENCED_TABLE_NAME = ?
ORDER BY k.TABLE_SCHEMA, k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION`

	// viewsOfSQL and viewsCallingSQL are MySQL's record of the views that read a relation and that call a function.
	viewsOfSQL = `
SELECT u.VIEW_SCHEMA, u.VIEW_NAME, COALESCE(v.VIEW_DEFINITION, '')
FROM information_schema.VIEW_TABLE_USAGE u
JOIN information_schema.VIEWS v ON v.TABLE_SCHEMA = u.VIEW_SCHEMA AND v.TABLE_NAME = u.VIEW_NAME
WHERE u.TABLE_SCHEMA = ? AND u.TABLE_NAME = ?`
	viewsCallingSQL = `
SELECT u.TABLE_SCHEMA, u.TABLE_NAME, ''
FROM information_schema.VIEW_ROUTINE_USAGE u
WHERE u.SPECIFIC_SCHEMA = ? AND u.SPECIFIC_NAME = ?`

	// viewReadsSQL and viewCallsSQL are what one view reads and calls.
	viewReadsSQL = `SELECT TABLE_SCHEMA, TABLE_NAME FROM information_schema.VIEW_TABLE_USAGE WHERE VIEW_SCHEMA = ? AND VIEW_NAME = ?`
	viewCallsSQL = `SELECT SPECIFIC_SCHEMA, SPECIFIC_NAME FROM information_schema.VIEW_ROUTINE_USAGE WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`

	// The sources that hold a name, whatever its case, and those the server hides from the login. %[1]s is the
	// system databases. A routine's hidden source is NULL, and a view's is empty. The conversion gives the UNION's
	// columns one collation.
	routineSourcesSQL = `
SELECT CONVERT(ROUTINE_TYPE USING utf8mb4), CONVERT(ROUTINE_SCHEMA USING utf8mb4), CONVERT(ROUTINE_NAME USING utf8mb4), CONVERT('' USING utf8mb4), CONVERT('' USING utf8mb4), CONVERT(ROUTINE_DEFINITION USING utf8mb4), CONVERT(SQL_MODE USING utf8mb4)
FROM information_schema.ROUTINES
WHERE ROUTINE_SCHEMA NOT IN (%[1]s) AND (ROUTINE_DEFINITION IS NULL OR LOCATE(LOWER(?), LOWER(ROUTINE_DEFINITION)) > 0)`
	triggerSourcesSQL = `
SELECT CONVERT(CONCAT_WS(' ', ACTION_TIMING, EVENT_MANIPULATION) USING utf8mb4), CONVERT(TRIGGER_SCHEMA USING utf8mb4), CONVERT(TRIGGER_NAME USING utf8mb4), CONVERT(EVENT_OBJECT_SCHEMA USING utf8mb4), CONVERT(EVENT_OBJECT_TABLE USING utf8mb4), CONVERT(ACTION_STATEMENT USING utf8mb4), CONVERT(SQL_MODE USING utf8mb4)
FROM information_schema.TRIGGERS
WHERE TRIGGER_SCHEMA NOT IN (%[1]s) AND (LOCATE(LOWER(?), LOWER(ACTION_STATEMENT)) > 0 OR EVENT_OBJECT_SCHEMA = ? AND EVENT_OBJECT_TABLE = ?)`
	eventSourcesSQL = `
SELECT CONVERT('EVENT' USING utf8mb4), CONVERT(EVENT_SCHEMA USING utf8mb4), CONVERT(EVENT_NAME USING utf8mb4), CONVERT('' USING utf8mb4), CONVERT('' USING utf8mb4), CONVERT(EVENT_DEFINITION USING utf8mb4), CONVERT(SQL_MODE USING utf8mb4)
FROM information_schema.EVENTS
WHERE EVENT_SCHEMA NOT IN (%[1]s) AND LOCATE(LOWER(?), LOWER(EVENT_DEFINITION)) > 0`
	// MariaDB's views are found by their text, and MySQL's by its record, but for those it hides: %[2]s is the text's
	// condition.
	viewSourcesSQL = `
SELECT CONVERT('VIEW' USING utf8mb4), CONVERT(TABLE_SCHEMA USING utf8mb4), CONVERT(TABLE_NAME USING utf8mb4), CONVERT('' USING utf8mb4), CONVERT('' USING utf8mb4), CONVERT(NULLIF(VIEW_DEFINITION, '') USING utf8mb4), CONVERT('' USING utf8mb4)
FROM information_schema.VIEWS
WHERE TABLE_SCHEMA NOT IN (%[1]s) AND (COALESCE(VIEW_DEFINITION, '') = ''%[2]s)`
	viewNamesSQL = ` OR LOCATE(LOWER(?), LOWER(VIEW_DEFINITION)) > 0`

	oneTriggerSQL = `
SELECT ACTION_STATEMENT, SQL_MODE FROM information_schema.TRIGGERS
WHERE TRIGGER_SCHEMA = ? AND TRIGGER_NAME = ?`
	// heldSQL is the relations and routines whose name a text holds, its names alone: MariaDB opens each table to read
	// more, and so heldRelationSQL reads one, its type first and then its columns.
	heldSQL = `
SELECT TABLE_SCHEMA, TABLE_NAME, '' FROM information_schema.TABLES%s AND LOCATE(LOWER(TABLE_NAME), LOWER(?)) > 0
UNION ALL
SELECT ROUTINE_SCHEMA, ROUTINE_NAME, ROUTINE_TYPE FROM information_schema.ROUTINES%s
  AND ROUTINE_TYPE IN ('FUNCTION', 'PROCEDURE') AND LOCATE(LOWER(ROUTINE_NAME), LOWER(?)) > 0`

	heldRelationSQL = `
SELECT 0 AS place, TABLE_TYPE FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
UNION ALL
SELECT ORDINAL_POSITION, COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
ORDER BY place`

	oneEventSQL   = `SELECT EVENT_DEFINITION, SQL_MODE FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ? AND EVENT_NAME = ?`
	oneRoutineSQL = `
SELECT ROUTINE_DEFINITION, SQL_MODE FROM information_schema.ROUTINES
WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = ? AND ROUTINE_NAME = ?`

	// keyPartsSQL is a table's indexes a column at a time; %s is a part's expression, which MySQL alone has.
	keyPartsSQL = `
SELECT INDEX_NAME, NON_UNIQUE, INDEX_TYPE, COALESCE(COLUMN_NAME, ''), COALESCE(SUB_PART, 0), %s
FROM information_schema.STATISTICS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
ORDER BY INDEX_NAME, SEQ_IN_INDEX`

	partitionSQL = `
SELECT DISTINCT PARTITION_METHOD, COALESCE(PARTITION_EXPRESSION, ''), COALESCE(SUBPARTITION_METHOD, ''), COALESCE(SUBPARTITION_EXPRESSION, '')
FROM information_schema.PARTITIONS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND PARTITION_METHOD IS NOT NULL`

	// collationsSQL is a table's collation, which a new type written without one takes, and a column's own.
	collationsSQL = `
SELECT COALESCE(t.TABLE_COLLATION, ''), COALESCE(c.COLLATION_NAME, '')
FROM information_schema.TABLES t
JOIN information_schema.COLUMNS c ON c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME
WHERE t.TABLE_SCHEMA = ? AND t.TABLE_NAME = ? AND c.COLUMN_NAME = ?`

	sequenceDefaultsSQL = `
SELECT TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, COLUMN_DEFAULT FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA NOT IN (%s) AND LOCATE('nextval(', COLUMN_DEFAULT) > 0 AND LOCATE(LOWER(?), LOWER(COLUMN_DEFAULT)) > 0`

	mariaDBRecords = "MariaDB records foreign keys only. Views, triggers, and routines are found by reading their source."
)

func (d *MySQL) Dependencies(ctx context.Context, q engine.DependencyQuery) (*dbselectv1.DependencyLevel, error) {
	r := &dependencyReader{MySQL: d, q: q, level: &dbselectv1.DependencyLevel{}}
	r.level.SetNotSeen("MySQL shows a login only what it has rights on.")
	if d.mariaDB() {
		r.level.SetNotSeen("MariaDB shows a login only what it has rights on.")
		r.level.SetRecords(mariaDBRecords)
	}
	var fold int
	if err := d.db.QueryRowContext(ctx, "SELECT @@lower_case_table_names").Scan(&fold); err != nil {
		return nil, fmt.Errorf("failed to read how the server compares names: %w", err)
	}
	r.folds = fold != 0
	read := map[dbselectv1.DependencyKind]func(context.Context) error{
		kindTable: r.relationUsers, kindView: r.relationUsers, kindFunction: r.routineUsers, kindProcedure: r.routineUsers,
		kindKey: r.keyUsers, kindIndex: r.keyUsers, kindSequence: r.sequenceUsers,
	}
	if q.Direction == dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES {
		read = map[dbselectv1.DependencyKind]func(context.Context) error{
			kindTable: r.tableUses, kindView: r.viewUses, kindFunction: r.sourceUses, kindProcedure: r.sourceUses,
			kindTrigger: r.sourceUses, kindEvent: r.sourceUses, kindSequence: func(context.Context) error { return nil },
		}
	}
	of := read[q.Object.GetKind()]
	if of == nil || q.Object.GetKind() == kindSequence && !d.mariaDB() {
		return nil, fmt.Errorf("%w a list for this kind of object", engine.ErrUnsupported)
	}
	if err := of(ctx); err != nil {
		return nil, err
	}
	return r.level, nil
}

// dependencyReader reads one level.
type dependencyReader struct {
	*MySQL
	q     engine.DependencyQuery
	level *dbselectv1.DependencyLevel
	// folds is a server that compares the names of tables and databases whatever their case.
	folds bool
}

func (r *dependencyReader) add(object *dbselectv1.DependencyObject, columns []string, evidence dbselectv1.DependencyEvidence, effect dbselectv1.DependencyEffect, source, note string) {
	d := dbselectv1.Dependency_builder{Object: object, Columns: columns, Evidence: evidence.Enum()}.Build()
	if effect != works {
		d.SetEffect(effect)
	}
	if source != "" {
		d.SetSource(source)
	}
	if note != "" {
		d.SetNote(note)
	}
	r.level.SetDependencies(append(r.level.GetDependencies(), d))
}

func (r *dependencyReader) unread(sentence string) {
	r.level.SetUnread(append(r.level.GetUnread(), sentence))
}

func (r *dependencyReader) changes() bool { return r.q.Change != engine.DependencyChange{} }

// left is what becomes of a source that names what the change is of: the server keeps it, and reads it again when
// it is next used.
func (r *dependencyReader) left() dbselectv1.DependencyEffect {
	switch {
	case r.q.Change.Drop:
		return breaks
	case r.changes():
		return unknown
	}
	return works
}

// sameTable compares two names of tables, or of databases.
func (r *dependencyReader) sameTable(a, b string) bool {
	return a == b || r.folds && strings.EqualFold(a, b)
}

// scan finds names in a source by the sql_mode it was made under. tables compares names as the server does a table's,
// where a column's and a routine's are alike in any case.
func (r *dependencyReader) scan(mode string, tables bool) engine.NameScan {
	syntax := sqlsplit.MySQL
	syntax.StringQuotes = !strings.Contains(mode, "ANSI_QUOTES")
	syntax.BackslashEscapes = !strings.Contains(mode, "NO_BACKSLASH_ESCAPES")
	return engine.NameScan{Syntax: syntax, Same: func(n sqlsplit.Name, want string) bool {
		return n.Text == want || (!tables || r.folds) && strings.EqualFold(n.Text, want)
	}}
}

// written is a source as the server keeps it.
type written struct {
	object *dbselectv1.DependencyObject
	// schema is the database its unqualified names are of, and on the table a trigger is on.
	schema, on string
	text, mode string
	// shown is the text to show of what opens to no level of its own.
	shown string
}

// names reports whether the source names an object of kind: a function where it is called, a procedure after CALL,
// and the rest anywhere outside its strings and comments.
func (r *dependencyReader) names(chains [][]sqlsplit.Name, w written, kind dbselectv1.DependencyKind, schema, name string) bool {
	bare := r.sameTable(w.schema, schema)
	if kind != kindFunction && kind != kindProcedure {
		return r.scan(w.mode, true).Mentions(chains, schema, name, bare)
	}
	for i, chain := range chains {
		last := chain[len(chain)-1]
		if !strings.EqualFold(last.Text, name) || len(chain) > 2 || len(chain) == 1 && !bare || len(chain) == 2 && !r.sameTable(chain[0].Text, schema) {
			continue
		}
		called := i > 0 && len(chains[i-1]) == 1 && !chains[i-1][0].Quoted && strings.EqualFold(chains[i-1][0].Text, "CALL")
		if called == (kind == kindProcedure) && (called || last.Called) {
			return true
		}
	}
	return false
}

// sources reads the sources that hold a name, and says which of them the login may not read. on is a table whose
// triggers are read whatever they name.
func (r *dependencyReader) sources(ctx context.Context, name, onSchema, onTable string) ([]written, error) {
	system := "'" + strings.Join(systemSchemas, "', '") + "'"
	// A name with a backtick in it is written in backticks, where it is doubled.
	name = strings.ReplaceAll(name, "`", "``")
	parts, args := []string{routineSourcesSQL, triggerSourcesSQL, eventSourcesSQL, viewSourcesSQL}, []any{name, name, onSchema, onTable, name}
	views := ""
	if r.mariaDB() {
		views, args = viewNamesSQL, append(args, name)
	}
	var out []written
	hidden := map[string]int{}
	err := r.each(ctx, fmt.Sprintf(strings.Join(parts, "\nUNION ALL"), system, views), args, func(rows *sql.Rows) error {
		var word, schema, name, onSchema, onTable, mode string
		var text sql.NullString
		if err := rows.Scan(&word, &schema, &name, &onSchema, &onTable, &text, &mode); err != nil {
			return err
		}
		if !text.Valid {
			hidden[map[bool]string{true: "view", false: "routine"}[word == "VIEW"]]++
			return nil
		}
		w := written{schema: schema, on: onTable, text: text.String, mode: mode}
		switch {
		case onTable != "":
			timing, event, _ := strings.Cut(word, " ")
			w.object, w.shown = engine.PartObject(kindTrigger, schema, onTable, name), triggerDefinition(schema, onTable, name, timing, event, text.String)
		case word == "EVENT":
			w.object, w.shown = object(kindEvent, schema, name), text.String
		case word == "VIEW":
			w.object = object(kindView, schema, name)
		case word == "FUNCTION" || word == "PROCEDURE":
			w.object = routineObject(word, schema, name)
		default:
			// MariaDB lists a package and its body beside the routines, and neither opens as one.
			w.object, w.shown = object(kindOther, schema, name), text.String
			w.object.SetType(strings.ToLower(word))
		}
		out = append(out, w)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the sources that name it: %w", err)
	}
	for _, kind := range []string{"routine", "view"} {
		if n := hidden[kind]; n > 0 {
			r.unread(engine.Unread(r.info.Username, n, kind, kind+"s"))
		}
	}
	return out, r.unlisted(ctx)
}

var grant = regexp.MustCompile("^GRANT (.*?) ON (\\*|[`\"](?:[^`\"]|``)*[`\"])\\.\\* TO ")

// rights are what a line of SHOW GRANTS gives on the whole of a database, which it may name by a pattern of LIKE's.
func rights(line, schema string) []string {
	m := grant.FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	given := strings.Split(m[1], ", ")
	if m[2] == "*" {
		return given
	}
	pattern := []rune(strings.ReplaceAll(m[2][1:len(m[2])-1], "``", "`"))
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case c == '\\' && i+1 < len(pattern):
			i++
			b.WriteString(regexp.QuoteMeta(string(pattern[i])))
		case c == '%':
			b.WriteString(".*")
		case c == '_':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if !regexp.MustCompile("(?is)^" + b.String() + "$").MatchString(schema) {
		return nil
	}
	return given
}

// grants are the lines of SHOW GRANTS, those of the login's roles among them.
func (r *dependencyReader) grants(ctx context.Context) ([]string, error) {
	var out []string
	err := r.each(ctx, "SHOW GRANTS", nil, func(rows *sql.Rows) error {
		var line string
		if err := rows.Scan(&line); err != nil {
			return err
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the login's rights: %w", err)
	}
	return out, nil
}

// hidesKeys says that MariaDB shows no key and no check of the table to a login that may only SELECT from it.
func (r *dependencyReader) hidesKeys(ctx context.Context, details *dbselectv1.RelationDetails) error {
	if !r.mariaDB() || len(details.GetConstraints()) > 0 {
		return nil
	}
	grants, err := r.grants(ctx)
	if err != nil {
		return err
	}
	for _, line := range grants {
		if slices.ContainsFunc(rights(line, details.GetSchema()), func(right string) bool { return right != "SELECT" && right != "USAGE" }) {
			return nil
		}
	}
	r.unread(fmt.Sprintf("%s has only the SELECT right on %s, so the keys and checks of its tables are not listed.", r.info.Username, details.GetSchema()))
	return nil
}

// unlisted says in which databases the server leaves the triggers or the events out of its lists: those where the
// login lacks the right of that name.
func (r *dependencyReader) unlisted(ctx context.Context) error {
	var schemas []string
	err := r.each(ctx, fmt.Sprintf(schemasSQL, userSchemas("SCHEMA_NAME", false)), nil, func(rows *sql.Rows) error {
		var schema string
		if err := rows.Scan(&schema); err != nil {
			return err
		}
		schemas = append(schemas, schema)
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to list the databases: %w", err)
	}
	return r.lacks(ctx, schemas, "TRIGGER", "EVENT")
}

// lacks says which of the databases the login has none of the rights on, each of which shows it what is named so.
func (r *dependencyReader) lacks(ctx context.Context, schemas []string, needed ...string) error {
	grants, err := r.grants(ctx)
	if err != nil {
		return err
	}
	for _, right := range needed {
		var lacking []string
		for _, schema := range schemas {
			if !slices.ContainsFunc(grants, func(line string) bool {
				given := rights(line, schema)
				return slices.Contains(given, right) || slices.Contains(given, "ALL PRIVILEGES")
			}) {
				lacking = append(lacking, schema)
			}
		}
		things := strings.ToLower(right) + "s"
		switch len(lacking) {
		case 0:
		case 1:
			r.unread(fmt.Sprintf("%s has no %s right on %s, so its %s are not listed.", r.info.Username, right, lacking[0], things))
		default:
			r.unread(fmt.Sprintf("%s has no %s right on %d databases, so their %s are not listed.", r.info.Username, right, len(lacking), things))
		}
	}
	return nil
}

func object(kind dbselectv1.DependencyKind, schema, name string) *dbselectv1.DependencyObject {
	return dbselectv1.DependencyObject_builder{Kind: kind.Enum(), Schema: proto.String(schema), Name: proto.String(name)}.Build()
}

func routineObject(routineType, schema, name string) *dbselectv1.DependencyObject {
	kind := dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
	if routineType == "PROCEDURE" {
		kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
	}
	return engine.RoutineObject(schema, name, routineID(routineType, name), kind)
}

// fkey is a foreign key of any table, on columns of its own that reference those of another or of its own.
type fkey struct {
	schema, table, name string
	columns, referenced []string
	source              string
}

// pointing are the foreign keys that point at a table.
func (r *dependencyReader) pointing(ctx context.Context, schema, table string) ([]fkey, error) {
	var out []fkey
	var onDelete, onUpdate []string
	err := r.each(ctx, pointingSQL, []any{schema, table}, func(rows *sql.Rows) error {
		var k fkey
		var column, referenced, deleteRule, updateRule string
		if err := rows.Scan(&k.name, &k.schema, &k.table, &column, &referenced, &deleteRule, &updateRule); err != nil {
			return err
		}
		if n := len(out); n == 0 || out[n-1].name != k.name || out[n-1].schema != k.schema || out[n-1].table != k.table {
			out, onDelete, onUpdate = append(out, k), append(onDelete, deleteRule), append(onUpdate, updateRule)
		}
		last := &out[len(out)-1]
		last.columns, last.referenced = append(last.columns, column), append(last.referenced, referenced)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the foreign keys that point at it: %w", err)
	}
	for i, k := range out {
		if onDelete[i] == "NO ACTION" || onDelete[i] == "RESTRICT" {
			onDelete[i] = ""
		}
		if onUpdate[i] == "RESTRICT" {
			onUpdate[i] = ""
		}
		out[i].source = dialect.Constraint(dbselectv1.Constraint_builder{
			Name: proto.String(k.name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: k.columns,
			ReferencedSchema: proto.String(schema), ReferencedTable: proto.String(table), ReferencedColumns: k.referenced,
		}.Build(), onDelete[i]) + engine.OnUpdate(onUpdate[i])
	}
	return out, nil
}

// tableIndex is an index of a table, or what stands for one of its keys.
type tableIndex struct {
	name, method string
	unique       bool
	parts        []indexPart
}

// indexPart is a column of an index, the first characters of one, or an expression.
type indexPart struct {
	column, expression string
	prefix             int
}

func (r *dependencyReader) indexes(ctx context.Context, schema, table string) ([]tableIndex, error) {
	expression := "COALESCE(EXPRESSION, '')"
	if r.mariaDB() {
		expression = "''"
	}
	var out []tableIndex
	err := r.each(ctx, fmt.Sprintf(keyPartsSQL, expression), []any{schema, table}, func(rows *sql.Rows) error {
		var x tableIndex
		var p indexPart
		var nonUnique bool
		if err := rows.Scan(&x.name, &nonUnique, &x.method, &p.column, &p.prefix, &p.expression); err != nil {
			return err
		}
		if n := len(out); n == 0 || out[n-1].name != x.name {
			x.unique = !nonUnique
			out = append(out, x)
		}
		out[len(out)-1].parts = append(out[len(out)-1].parts, p)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the indexes: %w", err)
	}
	return out, nil
}

// viewText is a view and its query as the server keeps it, empty where it hides it.
type viewText struct{ schema, name, text string }

func (r *dependencyReader) viewsBy(ctx context.Context, query string, args ...any) ([]viewText, error) {
	var out []viewText
	err := r.each(ctx, query, args, func(rows *sql.Rows) error {
		var v viewText
		if err := rows.Scan(&v.schema, &v.name, &v.text); err != nil {
			return err
		}
		if !isSystem(v.schema) {
			out = append(out, v)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the views that use it: %w", err)
	}
	return out, nil
}

// relationUsers lists what uses a table or a view, or a column of it.
func (r *dependencyReader) relationUsers(ctx context.Context) error {
	schema, name, column := r.q.Object.GetSchema(), r.q.Object.GetName(), r.q.Column
	var details *dbselectv1.RelationDetails
	var indexes []tableIndex
	var keys []fkey
	var views []viewText
	var sources []written
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		if r.q.Object.GetKind() == kindView {
			details, err = r.viewDetails(gctx, schema, name)
			return err
		}
		details, err = r.Relation(gctx, schema, name)
		return err
	})
	g.Go(func() (err error) {
		sources, err = r.sources(gctx, name, schema, name)
		return err
	})
	if r.q.Object.GetKind() != kindView {
		g.Go(func() (err error) {
			indexes, err = r.indexes(gctx, schema, name)
			return err
		})
		g.Go(func() (err error) {
			keys, err = r.pointing(gctx, schema, name)
			return err
		})
	}
	if !r.mariaDB() {
		g.Go(func() (err error) {
			views, err = r.viewsBy(gctx, viewsOfSQL, schema, name)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	columns := engine.ColumnsOf(details)
	if column != "" {
		i := slices.IndexFunc(columns, func(c string) bool { return strings.EqualFold(c, column) })
		if i < 0 {
			return fmt.Errorf("%w: %s.%s.%s", engine.ErrRelationNotFound, schema, name, column)
		}
		column = columns[i]
	}
	var t retype
	if r.q.Change.DataType != "" {
		var err error
		if t, err = r.retype(ctx, details, column); err != nil {
			return err
		}
		if t.same() {
			r.q.Change = engine.DependencyChange{}
		}
	}

	if details.GetKind() == dbselectv1.RelationKind_RELATION_KIND_TABLE {
		if err := r.parts(ctx, details, indexes, column, t); err != nil {
			return err
		}
	}
	for _, k := range keys {
		if column != "" && !slices.Contains(k.referenced, column) {
			continue
		}
		d := engine.ForeignKeyDependent(k.schema, k.table, k.name, k.referenced, k.source)
		own := k.schema == schema && k.table == name
		switch {
		case r.q.Change.Drop && column == "" && own:
			d.SetEffect(goes)
		case r.q.Change.Drop, r.changes() && !t.keeps(r.mariaDB()):
			d.SetEffect(stops)
		}
		r.level.SetDependencies(append(r.level.GetDependencies(), d))
	}

	view := func(v viewText, evidence dbselectv1.DependencyEvidence) {
		i := slices.IndexFunc(viewReadings(v.text), func(g reading) bool { return r.sameTable(g.schema, schema) && r.sameTable(g.name, name) })
		var used []string
		switch {
		case i < 0 && (evidence == named || column != ""):
			return
		case i >= 0:
			used = r.scan("", false).Columns([][]sqlsplit.Name{viewReadings(v.text)[i].columns}, columns)
		}
		if column != "" {
			if !slices.Contains(used, column) {
				return
			}
			used, evidence = []string{column}, named
		}
		effect := r.left()
		if effect == unknown && t.alike() {
			effect = works
		}
		r.add(object(kindView, v.schema, v.name), used, evidence, effect, "", "")
	}
	for _, v := range views {
		view(v, recorded)
	}
	for _, w := range sources {
		if w.object.GetKind() == kindView {
			view(viewText{w.schema, w.object.GetName(), w.text}, named)
			continue
		}
		scan := r.scan(w.mode, false)
		chains := scan.Chains(w.text)
		on := w.on != "" && w.schema == schema && w.on == name
		evidence, effect := named, r.left()
		var used []string
		if r.names(chains, w, kindTable, schema, name) {
			used = scan.Columns(columnNames(chains), columns)
		} else if !on {
			continue
		}
		if on {
			used = r.rowColumns(chains, columns, used)
			if column == "" {
				evidence = recorded
				if r.q.Change.Drop {
					effect = goes
				}
			}
		}
		if column != "" {
			if !slices.Contains(used, column) {
				continue
			}
			used = []string{column}
		}
		r.add(w.object, used, evidence, effect, w.shown, "")
	}
	return nil
}

// ofRow reports a column a trigger takes of the row it runs for: NEW.a or OLD.a.
func ofRow(chain []sqlsplit.Name) bool {
	return len(chain) == 2 && (strings.EqualFold(chain[0].Text, "NEW") || strings.EqualFold(chain[0].Text, "OLD"))
}

// reserved are the words of a statement that name a column only in quotes or after a dot.
var reserved = strings.Fields(`ALL AND AS ASC BETWEEN BY CALL CASE CHANGE CHECK COLUMN CONDITION CREATE CROSS CURSOR DATABASE
DECLARE DEFAULT DELETE DESC DISTINCT DIV EACH ELSE EXISTS EXIT FETCH FOR FROM GROUP HAVING IF IN INDEX INNER INSERT INTERVAL INTO
IS JOIN KEY KEYS LEFT LIKE LIMIT LOOP MATCH MOD NATURAL NOT NULL ON OR ORDER OUTER OVER PARTITION PRIMARY PROCEDURE RANGE READ REFERENCES
REPEAT REPLACE RETURN RIGHT ROW_NUMBER SCHEMA SELECT SET SIGNAL TABLE THEN TO TRIGGER UNION UNIQUE UPDATE USAGE USING VALUES WHEN
WHERE WHILE WITH WRITE`)

// columnNames are the chains that may name a table's column, without those of the row a trigger runs for.
func columnNames(chains [][]sqlsplit.Name) [][]sqlsplit.Name {
	return slices.DeleteFunc(slices.Clone(chains), func(chain []sqlsplit.Name) bool {
		return ofRow(chain) || len(chain) == 1 && !chain[0].Quoted && slices.Contains(reserved, strings.ToUpper(chain[0].Text))
	})
}

// rowColumns are used, and the columns a trigger takes of the row it runs for, in columns' order.
func (r *dependencyReader) rowColumns(chains [][]sqlsplit.Name, columns, used []string) []string {
	var row [][]sqlsplit.Name
	for _, chain := range chains {
		if ofRow(chain) {
			row = append(row, chain[1:])
		}
	}
	taken := r.scan("", false).Columns(row, columns)
	var out []string
	for _, c := range columns {
		if slices.Contains(used, c) || slices.Contains(taken, c) {
			out = append(out, c)
		}
	}
	return out
}

// viewDetails is a view's name, kind, and columns: SHOW CREATE VIEW takes a right that its columns do not.
func (r *dependencyReader) viewDetails(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	out := dbselectv1.RelationDetails_builder{Schema: proto.String(schema), Name: proto.String(name), Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum()}.Build()
	err := r.each(ctx, "SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION", []any{schema, name}, func(rows *sql.Rows) error {
		var column string
		if err := rows.Scan(&column); err != nil {
			return err
		}
		out.SetColumns(append(out.GetColumns(), dbselectv1.ColumnDetails_builder{Name: proto.String(column)}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the view's columns: %w", err)
	}
	if len(out.GetColumns()) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return out, nil
}

// parts lists what is on the table and uses it. Its triggers are among the sources.
func (r *dependencyReader) parts(ctx context.Context, details *dbselectv1.RelationDetails, indexes []tableIndex, column string, t retype) error {
	scan := r.scan("", false)
	columns := engine.ColumnsOf(details)
	details.SetTriggers(nil)
	if err := r.hidesKeys(ctx, details); err != nil {
		return err
	}
	byName := map[string]tableIndex{}
	// Relation names an expression's place in an index, and leaves it out of a key.
	for _, x := range indexes {
		byName[x.name] = x
		var parts, used []string
		for _, p := range x.parts {
			parts = append(parts, cmp.Or(p.column, p.expression))
			if p.expression != "" {
				used = append(used, scan.Columns(scan.Chains(p.expression), columns)...)
			}
		}
		for _, i := range details.GetIndexes() {
			if i.GetName() == x.name && len(used) > 0 {
				i.SetColumns(parts)
				i.SetDefinition(strings.Replace(createWord(x.unique), "INDEX", "KEY", 1) + quote(x.name) + " (" + strings.Join(parts, ", ") + ")")
			}
		}
		for _, c := range details.GetConstraints() {
			if c.GetName() == x.name && c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE {
				for _, u := range used {
					if !slices.Contains(c.GetColumns(), u) {
						c.SetColumns(append(c.GetColumns(), u))
					}
				}
			}
		}
	}
	for _, d := range scan.Parts(details, column) {
		effect, note := works, ""
		switch {
		case !r.changes():
		case column == "":
			effect = goes
		case r.q.Change.Drop:
			effect, note = r.dropped(d, byName[d.GetObject().GetName()], column)
		default:
			effect = r.retyped(d, byName[d.GetObject().GetName()], details, column, t)
		}
		if effect != works {
			d.SetEffect(effect)
		}
		if note != "" {
			d.SetNote(note)
		}
		r.level.SetDependencies(append(r.level.GetDependencies(), d))
	}
	if column == "" {
		return nil
	}

	// A default and the partitioning are no objects of their own, and each keeps a column from being dropped.
	other := func(word, name string, source string, effect dbselectv1.DependencyEffect) {
		o := engine.PartObject(kindOther, details.GetSchema(), details.GetName(), name)
		o.SetType(word)
		r.add(o, []string{column}, recorded, effect, source, "")
	}
	dropping := works
	if r.q.Change.Drop {
		dropping = stops
	}
	for _, c := range details.GetColumns() {
		if c.GetName() != column && c.GetGenerated() == "" && slices.Contains(quotedColumns(scan, c.GetDefaultValue(), columns), column) {
			other("default", c.GetName(), c.GetDefaultValue(), dropping)
		}
	}
	return r.each(ctx, partitionSQL, []any{details.GetSchema(), details.GetName()}, func(rows *sql.Rows) error {
		var method, expression, subMethod, subExpression string
		if err := rows.Scan(&method, &expression, &subMethod, &subExpression); err != nil {
			return err
		}
		for _, by := range [][2]string{{method, expression}, {subMethod, subExpression}} {
			if !slices.Contains(scan.Columns(scan.Chains(by[1]), columns), column) {
				continue
			}
			effect := dropping
			// KEY hashes a value of any type but a long one; the others read a number or a date from it.
			if r.q.Change.DataType != "" && (strings.HasSuffix(by[0], "KEY") && t.long() || !strings.HasSuffix(by[0], "KEY") && !t.alike()) {
				effect = stops
			}
			text := by[0] + " (" + by[1] + ")"
			other("partitioning", text, "PARTITION BY "+text, effect)
		}
		return nil
	})
}

func createWord(unique bool) string { return strings.TrimPrefix(engine.CreateIndex(unique), "CREATE ") }

// quotedColumns are the columns an expression names in quotes, as the server writes every one: a bare word is a
// function's.
func quotedColumns(scan engine.NameScan, expression string, columns []string) []string {
	var out [][]sqlsplit.Name
	for _, chain := range scan.Chains(expression) {
		if chain[len(chain)-1].Quoted {
			out = append(out, chain)
		}
	}
	return scan.Columns(out, columns)
}

// dropped is what dropping the column does to a part of its table.
func (r *dependencyReader) dropped(d *dbselectv1.Dependency, x tableIndex, column string) (dbselectv1.DependencyEffect, string) {
	switch d.GetObject().GetKind() {
	case kindCheck:
		if len(d.GetColumns()) > 1 {
			return stops, ""
		}
		return goes, ""
	case kindKey, kindIndex:
		switch {
		case !slices.ContainsFunc(x.parts, func(p indexPart) bool { return strings.EqualFold(p.column, column) }):
			// An index on an expression of the column.
			return stops, ""
		case len(x.parts) == 1:
			return goes, ""
		case x.unique && r.mariaDB():
			return stops, ""
		case x.unique:
			return works, "loses the column; the drop is refused if rows are then alike"
		}
		return works, "loses the column"
	}
	return stops, ""
}

// retyped is what the column's new type does to a part of its table.
func (r *dependencyReader) retyped(d *dbselectv1.Dependency, x tableIndex, details *dbselectv1.RelationDetails, column string, t retype) dbselectv1.DependencyEffect {
	switch d.GetObject().GetKind() {
	case kindForeign:
		if !t.keeps(r.mariaDB()) {
			return stops
		}
	case kindKey, kindIndex:
		if !t.indexed(x, details, column, r.mariaDB()) {
			return stops
		}
	}
	return works
}

// keyUsers lists the foreign keys that rest on a key or an index: their own columns', and those they reference.
func (r *dependencyReader) keyUsers(ctx context.Context) error {
	schema, table, name := r.q.Object.GetSchema(), r.q.Object.GetTable(), r.q.Object.GetName()
	details, err := r.Relation(ctx, schema, table)
	if err != nil {
		return err
	}
	if err := r.hidesKeys(ctx, details); err != nil {
		return err
	}
	indexes, err := r.indexes(ctx, schema, table)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(indexes, func(x tableIndex) bool { return x.name == name })
	if at < 0 {
		return fmt.Errorf("%w: %s.%s has no index %s", engine.ErrRelationNotFound, schema, table, name)
	}
	keys, err := r.pointing(ctx, schema, table)
	if err != nil {
		return err
	}
	exact, err := r.exactParent(ctx)
	if err != nil {
		return err
	}
	var primary []indexPart
	for _, x := range indexes {
		if x.name == "PRIMARY" {
			primary = x.parts
		}
	}
	needs := func(schema, table, name string, columns []string, source string, parent bool) {
		serves := func(x tableIndex) bool {
			parts := x.parts
			switch {
			case x.method != "BTREE":
				return false
			case parent && exact:
				if !x.unique || len(parts) != len(columns) {
					return false
				}
			case parent || r.mariaDB():
				// InnoDB ends each index with the primary key's columns.
				parts = slices.Concat(parts, primary)
			}
			return len(parts) >= len(columns) && slices.EqualFunc(parts[:len(columns)], columns, func(p indexPart, column string) bool {
				return strings.EqualFold(p.column, column) && p.prefix == 0
			})
		}
		// An index of an older server's may serve a key that a newer one would not let it.
		older := parent && exact && len(indexes[at].parts) >= len(columns) && strings.EqualFold(indexes[at].parts[0].column, columns[0])
		if !older && !serves(indexes[at]) {
			return
		}
		d := engine.ForeignKeyDependent(schema, table, name, columns, source)
		if r.q.Change.Drop && !slices.ContainsFunc(slices.Delete(slices.Clone(indexes), at, at+1), serves) {
			d.SetEffect(stops)
		}
		r.level.SetDependencies(append(r.level.GetDependencies(), d))
	}
	for _, c := range details.GetConstraints() {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			needs(schema, table, c.GetName(), c.GetColumns(), c.GetDefinition(), false)
		}
	}
	for _, k := range keys {
		needs(k.schema, k.table, k.name, k.referenced, k.source, true)
	}
	return nil
}

// exactParent is a server that lets a foreign key reference only a unique key's whole columns: MySQL from 8.4 on,
// unless it is set not to.
func (r *dependencyReader) exactParent(ctx context.Context) (bool, error) {
	major, rest, _ := strings.Cut(r.info.ServerVersion, ".")
	minor, _, _ := strings.Cut(rest, ".")
	m, _ := strconv.Atoi(major)
	n, _ := strconv.Atoi(minor)
	if r.mariaDB() || m < 8 || m == 8 && n < 4 {
		return false, nil
	}
	var exact bool
	err := r.db.QueryRowContext(ctx, "SELECT @@restrict_fk_on_non_standard_key").Scan(&exact)
	return exact, err
}

// routineUsers lists what calls a function or a procedure.
func (r *dependencyReader) routineUsers(ctx context.Context) error {
	schema, routineType, name := r.routine()
	var n int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = ? AND ROUTINE_NAME = ?", schema, routineType, name).Scan(&n); err != nil {
		return fmt.Errorf("failed to look up the routine: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s.%s", engine.ErrRoutineNotFound, schema, name)
	}
	kind := r.q.Object.GetKind()
	if !r.mariaDB() && kind == kindFunction {
		views, err := r.viewsBy(ctx, viewsCallingSQL, schema, name)
		if err != nil {
			return err
		}
		for _, v := range views {
			r.add(object(kindView, v.schema, v.name), nil, recorded, r.left(), "", "")
		}
	}
	return r.named(ctx, kind, schema, name)
}

// sequenceUsers lists the defaults, views, and sources that take a sequence's values.
func (r *dependencyReader) sequenceUsers(ctx context.Context) error {
	schema, name := r.q.Object.GetSchema(), r.q.Object.GetName()
	if _, err := r.wrap().(*MariaDB).Sequence(ctx, schema, name); err != nil {
		return err
	}
	err := r.each(ctx, fmt.Sprintf(sequenceDefaultsSQL, "'"+strings.Join(systemSchemas, "', '")+"'"), []any{name}, func(rows *sql.Rows) error {
		var tableSchema, table, column, value string
		if err := rows.Scan(&tableSchema, &table, &column, &value); err != nil {
			return err
		}
		if scan := r.scan("", true); scan.Mentions(scan.Chains(value), schema, name, tableSchema == schema) {
			o := engine.PartObject(kindOther, tableSchema, table, column)
			o.SetType("default")
			r.add(o, nil, recorded, r.left(), value, "")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read the defaults that use it: %w", err)
	}
	return r.named(ctx, kindSequence, schema, name)
}

// named lists the sources that name a routine or a sequence.
func (r *dependencyReader) named(ctx context.Context, kind dbselectv1.DependencyKind, schema, name string) error {
	sources, err := r.sources(ctx, name, "", "")
	if err != nil {
		return err
	}
	for _, w := range sources {
		if r.names(r.scan(w.mode, true).Chains(w.text), w, kind, schema, name) {
			r.add(w.object, nil, named, r.left(), w.shown, "")
		}
	}
	return nil
}

func (r *dependencyReader) routine() (schema, routineType, name string) {
	o := r.q.Object
	routineType, name, found := strings.Cut(o.GetId(), " ")
	if !found {
		routineType, name = "FUNCTION", o.GetName()
		if o.GetKind() == kindProcedure {
			routineType = "PROCEDURE"
		}
	}
	return o.GetSchema(), routineType, name
}

// tableUses lists the tables a table's foreign keys reference, and the routines and sequences its triggers and its
// defaults name.
func (r *dependencyReader) tableUses(ctx context.Context) error {
	schema, name := r.q.Object.GetSchema(), r.q.Object.GetName()
	details, err := r.Relation(ctx, schema, name)
	if err != nil {
		return err
	}
	for _, c := range details.GetConstraints() {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			r.add(object(kindTable, c.GetReferencedSchema(), c.GetReferencedTable()), c.GetReferencedColumns(), recorded, works, "", "by the foreign key "+c.GetName())
		}
	}
	for _, c := range details.GetColumns() {
		if _, sequence, ok := strings.Cut(c.GetDefaultValue(), "nextval("); ok && r.mariaDB() {
			if parts, _ := sqlsplit.CutName(sequence, sqlsplit.MySQL); len(parts) == 2 {
				r.add(object(kindSequence, parts[0].Text, parts[1].Text), nil, recorded, works, "", "by the default of "+c.GetName())
			}
		}
	}
	if err := r.hidesKeys(ctx, details); err != nil {
		return err
	}
	if err := r.lacks(ctx, []string{schema}, "TRIGGER"); err != nil {
		return err
	}
	if len(details.GetTriggers()) == 0 {
		return nil
	}
	for _, t := range details.GetTriggers() {
		text, mode, err := r.text(ctx, oneTriggerSQL, schema, t.GetName())
		if err != nil {
			return err
		}
		if err := r.uses(ctx, written{schema: schema, text: text.String, mode: mode}, false, "by the trigger "+t.GetName()); err != nil {
			return err
		}
	}
	return nil
}

// text is one source and its sql_mode.
func (r *dependencyReader) text(ctx context.Context, query string, args ...any) (sql.NullString, string, error) {
	var text sql.NullString
	var mode string
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&text, &mode)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return text, mode, fmt.Errorf("failed to read the source: %w", err)
	}
	return text, mode, err
}

// sourceUses lists what a routine's, a trigger's, or an event's source names.
func (r *dependencyReader) sourceUses(ctx context.Context) error {
	o := r.q.Object
	missing, query, args := engine.ErrRelationNotFound, oneEventSQL, []any{o.GetSchema(), o.GetName()}
	switch o.GetKind() {
	case kindTrigger:
		query = oneTriggerSQL
	case kindFunction, kindProcedure:
		schema, routineType, name := r.routine()
		missing, query, args = engine.ErrRoutineNotFound, oneRoutineSQL, []any{schema, routineType, name}
	}
	text, mode, err := r.text(ctx, query, args...)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s.%s", missing, o.GetSchema(), o.GetName())
	}
	if err != nil {
		return err
	}
	if !text.Valid {
		r.unread(engine.Unread(r.info.Username, 1, "routine", "routines"))
		return nil
	}
	return r.uses(ctx, written{schema: o.GetSchema(), text: text.String, mode: mode}, true, "")
}

// uses lists what of the catalog a source names, its tables and views only where relations is set.
func (r *dependencyReader) uses(ctx context.Context, w written, relations bool, note string) error {
	var held [][3]string
	query := fmt.Sprintf(heldSQL, userSchemas("TABLE_SCHEMA", false), userSchemas("ROUTINE_SCHEMA", false))
	err := r.each(ctx, query, []any{w.text, w.text}, func(rows *sql.Rows) error {
		var x [3]string
		err := rows.Scan(&x[0], &x[1], &x[2])
		held = append(held, x)
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to look up the names in the source: %w", err)
	}
	scan := r.scan(w.mode, false)
	chains := scan.Chains(w.text)
	for _, x := range held {
		schema, name, routineType := x[0], x[1], x[2]
		if routineType != "" {
			kind := kindFunction
			if routineType == "PROCEDURE" {
				kind = kindProcedure
			}
			if r.names(chains, w, kind, schema, name) {
				r.add(routineObject(routineType, schema, name), nil, named, works, "", note)
			}
			continue
		}
		if !r.names(chains, w, kindTable, schema, name) {
			continue
		}
		var tableType string
		var columns []string
		err := r.each(ctx, heldRelationSQL, []any{schema, name, schema, name}, func(rows *sql.Rows) error {
			var at int
			var value string
			if err := rows.Scan(&at, &value); err != nil {
				return err
			}
			if at == 0 {
				tableType = value
			} else {
				columns = append(columns, value)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to read a relation the source names: %w", err)
		}
		switch {
		case tableType == "SEQUENCE":
			r.add(object(kindSequence, schema, name), nil, named, works, "", note)
		case relations:
			r.add(engine.RelationObject(schema, name, relationKinds[tableType]), scan.Columns(columnNames(chains), columns), named, works, "", note)
		}
	}
	return nil
}

// viewUses lists what a view reads and calls: by MySQL's record, with the columns its text names, and by its text
// alone on MariaDB.
func (r *dependencyReader) viewUses(ctx context.Context) error {
	schema, name := r.q.Object.GetSchema(), r.q.Object.GetName()
	var text, check, security string
	if err := r.db.QueryRowContext(ctx, viewSQL, schema, name).Scan(&text, &check, &security); err != nil {
		return relationError(err, schema, name)
	}
	readings, evidence := viewReadings(text), named
	if r.mariaDB() {
		if text == "" {
			r.unread(engine.Unread(r.info.Username, 1, "view", "views"))
			return nil
		}
	} else {
		evidence = recorded
		var reads []reading
		for kind, query := range map[dbselectv1.DependencyKind]string{kindTable: viewReadsSQL, kindFunction: viewCallsSQL} {
			err := r.each(ctx, query, []any{schema, name}, func(rows *sql.Rows) error {
				g := reading{kind: kind}
				if err := rows.Scan(&g.schema, &g.name); err != nil {
					return err
				}
				for _, had := range readings {
					if had.kind == kind && r.sameTable(had.schema, g.schema) && r.sameTable(had.name, g.name) {
						g.columns = had.columns
					}
				}
				reads = append(reads, g)
				return nil
			})
			if err != nil {
				return fmt.Errorf("failed to read what the view uses: %w", err)
			}
		}
		readings = reads
	}
	var places []string
	var args []any
	for _, g := range readings {
		if g.kind == kindTable {
			places, args = append(places, "(?, ?)"), append(args, g.schema, g.name)
		}
	}
	kinds := map[[2]string]dbselectv1.RelationKind{}
	if len(places) > 0 {
		err := r.each(ctx, "SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE FROM information_schema.TABLES WHERE (TABLE_SCHEMA, TABLE_NAME) IN ("+strings.Join(places, ", ")+")", args, func(rows *sql.Rows) error {
			var schema, name, tableType string
			if err := rows.Scan(&schema, &name, &tableType); err != nil {
				return err
			}
			kinds[[2]string{schema, name}] = relationKinds[tableType]
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to look up what the view reads: %w", err)
		}
	}
	for _, g := range readings {
		switch g.kind {
		case kindTable:
			note := ""
			kind, found := kinds[[2]string{g.schema, g.name}]
			if !found {
				kind, note = dbselectv1.RelationKind_RELATION_KIND_TABLE, "gone, or this login has no rights on it"
			}
			columns := make([]string, 0, len(g.columns))
			for _, c := range g.columns {
				if !slices.Contains(columns, c.Text) {
					columns = append(columns, c.Text)
				}
			}
			r.add(engine.RelationObject(g.schema, g.name, kind), columns, evidence, works, "", note)
		case kindFunction:
			r.add(routineObject("FUNCTION", cmp.Or(g.schema, schema), g.name), nil, evidence, works, "", "")
		default:
			r.add(object(g.kind, g.schema, g.name), nil, evidence, works, "", "")
		}
	}
	return nil
}

// reading is what a view's text reads: a table or a view with the columns taken of it, a function, or a sequence. A
// function of the view's own database has no schema.
type reading struct {
	kind         dbselectv1.DependencyKind
	schema, name string
	columns      []sqlsplit.Name
}

// viewScope is one SELECT of a view's text: what its FROM names, each by its alias or its name. A subquery's
// result is there with no reading.
type viewScope struct {
	outer *viewScope
	from  map[string][]int
}

// viewReadings follows a view's text as both servers keep it: each table a FROM names in full, `schema`.`table`, and
// each column after its table in full, its table's name, or its alias, which is the nearest SELECT's that has it.
func viewReadings(text string) []reading {
	tokens := sqlsplit.Tokens(text, sqlsplit.MySQL)
	mark := func(i int, text string) bool {
		return i >= 0 && i < len(tokens) && tokens[i].Kind == sqlsplit.Mark && tokens[i].Text == text
	}
	word := func(i int, words ...string) bool {
		return i >= 0 && i < len(tokens) && tokens[i].Kind == sqlsplit.Word && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, tokens[i].Text) })
	}
	quoted := func(i int) bool { return i < len(tokens) && tokens[i].Kind == sqlsplit.Quoted }

	var out []reading
	add := func(kind dbselectv1.DependencyKind, schema, name string) int {
		for i, g := range out {
			if g.kind == kind && g.schema == schema && g.name == name {
				return i
			}
		}
		out = append(out, reading{kind: kind, schema: schema, name: name})
		return len(out) - 1
	}
	type column struct {
		scope *viewScope
		of    string
		name  sqlsplit.Name
	}
	var columns []column
	scope := &viewScope{from: map[string][]int{}}
	var open []*viewScope
	for i := 0; i < len(tokens); i++ {
		switch {
		case mark(i, "("):
			open = append(open, scope)
			continue
		case mark(i, ")"):
			if len(open) > 0 {
				scope, open = open[len(open)-1], open[:len(open)-1]
			}
			// A subquery in a FROM is followed by its alias alone.
			if quoted(i + 1) {
				i++
				scope.from[tokens[i].Name(sqlsplit.MySQL).Text] = nil
			}
			continue
		case word(i, "SELECT"):
			var outer *viewScope
			if len(open) > 0 {
				outer = open[len(open)-1]
			}
			scope = &viewScope{outer: outer, from: map[string][]int{}}
			continue
		case !quoted(i):
			continue
		}
		before := i - 1
		for mark(before, "(") {
			before--
		}
		chain := []sqlsplit.Name{tokens[i].Name(sqlsplit.MySQL)}
		for mark(i+1, ".") && quoted(i+2) {
			i += 2
			chain = append(chain, tokens[i].Name(sqlsplit.MySQL))
		}
		last := chain[len(chain)-1]
		switch {
		case word(before, "FROM", "JOIN", "STRAIGHT_JOIN"):
			var table []int
			if len(chain) == 2 {
				table = []int{add(kindTable, chain[0].Text, last.Text)}
			}
			if quoted(i + 1) {
				i++
				last = tokens[i].Name(sqlsplit.MySQL)
			}
			scope.from[last.Text] = append(scope.from[last.Text], table...)
		case mark(i+1, "(") && len(chain) <= 2:
			schema := ""
			if len(chain) == 2 {
				schema = chain[0].Text
			}
			add(kindFunction, schema, last.Text)
		case len(chain) == 3:
			at := add(kindTable, chain[0].Text, chain[1].Text)
			out[at].columns = append(out[at].columns, last)
		case len(chain) == 2 && word(before, "NEXTVAL", "LASTVAL", "SETVAL"):
			add(kindSequence, chain[0].Text, last.Text)
		case len(chain) == 2:
			columns = append(columns, column{scope, chain[0].Text, last})
		}
	}
	// A SELECT names its columns before the FROM that says what they are of.
	for _, c := range columns {
		for s := c.scope; s != nil; s = s.outer {
			tables, ok := s.from[c.of]
			if !ok {
				continue
			}
			for _, at := range tables {
				out[at].columns = append(out[at].columns, c.name)
			}
			break
		}
	}
	return out
}

// retype is a column's type and the one it is given.
type retype struct {
	from, to columnType
	// table and column are their collations: a new type of text keeps the column's, unless it names one.
	table, column string
}

// columnType is a type as MODIFY COLUMN takes it, its synonyms and defaults written one way.
type columnType struct {
	base string
	// size is the first number in its parentheses, and args all of them.
	size   int
	args   string
	labels []string
	rest   string
}

var typeSynonyms = map[string]string{
	"integer": "int", "int4": "int", "int8": "bigint", "int2": "smallint", "int1": "tinyint", "int3": "mediumint", "middleint": "mediumint",
	"bool": "tinyint", "boolean": "tinyint", "dec": "decimal", "numeric": "decimal", "fixed": "decimal", "real": "double", "float8": "double", "float4": "float",
	"character": "char",
}

// defaultSizes are what a type without a number in parentheses has.
var defaultSizes = map[string]string{"char": "1", "binary": "1", "bit": "1", "decimal": "10,0"}

func parseType(text string) columnType {
	words := attributes(strings.TrimSpace(text))
	if len(words) == 0 {
		return columnType{}
	}
	word, args, _ := strings.Cut(words[0], "(")
	rest := words[1:]
	if args == "" && len(rest) > 0 && strings.HasPrefix(rest[0], "(") {
		args, rest = rest[0][1:], rest[1:]
	}
	t := columnType{base: strings.ToLower(word), args: strings.ReplaceAll(strings.TrimSuffix(args, ")"), " ", ""), rest: strings.ToLower(strings.Join(rest, " "))}
	if s, ok := typeSynonyms[t.base]; ok {
		t.base = s
	}
	switch t.base {
	case "enum", "set":
		t.labels, t.args = enumLabels(t.base+"("+args), ""
	case "double":
		t.rest = strings.TrimSpace(strings.TrimPrefix(t.rest, "precision"))
	case "tinyint", "smallint", "mediumint", "int", "bigint", "year":
		// The number is a width to show it in.
		t.args = ""
	case "decimal":
		if t.args != "" && !strings.Contains(t.args, ",") {
			t.args += ",0"
		}
	}
	if t.args == "" {
		t.args = defaultSizes[t.base]
	}
	if t.args == "0" {
		t.args = ""
	}
	first, _, _ := strings.Cut(t.args, ",")
	t.size, _ = strconv.Atoi(first)
	return t
}

func (r *dependencyReader) retype(ctx context.Context, details *dbselectv1.RelationDetails, column string) (retype, error) {
	t := retype{to: parseType(r.q.Change.DataType)}
	for _, c := range details.GetColumns() {
		if c.GetName() == column {
			t.from = parseType(c.GetDataType())
		}
	}
	err := r.db.QueryRowContext(ctx, collationsSQL, details.GetSchema(), details.GetName(), column).Scan(&t.table, &t.column)
	if err != nil {
		return t, fmt.Errorf("failed to read the column's collation: %w", err)
	}
	if t.column != "" && takesCharset(r.q.Change.DataType) {
		t.table = t.column
	}
	return t, nil
}

// recollates is a new type that takes another collation than the column has.
func (t retype) recollates() bool { return t.column != "" && t.column != t.table }

// same is a new type that changes nothing.
func (t retype) same() bool {
	return !t.recollates() && t.from.base == t.to.base && t.from.args == t.to.args && t.from.rest == t.to.rest && slices.Equal(t.from.labels, t.to.labels)
}

// alike is a new type whose values a view reads as it read the old ones'.
func (t retype) alike() bool {
	category := categoryOf(t.from.base)
	return category == categoryOf(t.to.base) && category != dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER && !t.recollates()
}

// keeps is a new type a foreign key on either side of it lets the column take: the same one, a list of labels made
// longer at its end, and on MySQL a longer VARCHAR whose length still takes as many bytes to write.
func (t retype) keeps(mariaDB bool) bool {
	if t.same() {
		return true
	}
	if t.from.base != t.to.base || t.from.rest != t.to.rest || t.recollates() {
		return false
	}
	switch t.from.base {
	case "enum", "set":
		return len(t.from.labels) <= len(t.to.labels) && slices.Equal(t.from.labels, t.to.labels[:len(t.from.labels)])
	case "varchar", "varbinary":
		width := 1
		if t.from.base == "varchar" {
			width = collationBytes(t.table)
		}
		return !mariaDB && t.from.size <= t.to.size && (t.from.size*width > 255) == (t.to.size*width > 255)
	}
	return false
}

// long is a type an index takes only the first characters of.
func (t retype) long() bool { return long(t.to.base) || t.to.base == "json" }

func long(base string) bool {
	return strings.HasSuffix(base, "text") || strings.HasSuffix(base, "blob")
}

var spatialTypes = []string{"geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection", "geomcollection"}

// maxIndexBytes is what InnoDB's index holds of a row in the format it has by default.
const maxIndexBytes = 3072

// indexed reports whether an index of the column takes its new type. MariaDB cuts a value too long for an index, or
// keeps its hash, but for a primary key's.
func (t retype) indexed(x tableIndex, details *dbselectv1.RelationDetails, column string, mariaDB bool) bool {
	at := slices.IndexFunc(x.parts, func(p indexPart) bool { return strings.EqualFold(p.column, column) })
	switch {
	case at < 0:
		return true
	case x.method == "FULLTEXT":
		return strings.HasSuffix(t.to.base, "char") || strings.HasSuffix(t.to.base, "text")
	case x.method == "SPATIAL":
		return slices.Contains(spatialTypes, t.to.base)
	case mariaDB && x.name != "PRIMARY" && (x.unique || len(x.parts) == 1):
		// It cuts the one short, and keeps the other as a hash.
		return true
	case !mariaDB && (t.to.base == "json" || slices.Contains(spatialTypes, t.to.base)):
		return false
	case (!mariaDB || x.name == "PRIMARY") && t.long() && x.parts[at].prefix == 0:
		return false
	}
	total := 0
	for i, p := range x.parts {
		of := t.to
		if i != at {
			for _, c := range details.GetColumns() {
				if strings.EqualFold(c.GetName(), p.column) {
					of = parseType(c.GetDataType())
				}
			}
		}
		total += of.bytes(p.prefix, collationBytes(t.table))
	}
	return total <= maxIndexBytes
}

// bytes is what an index holds of a value: of its first characters alone where prefix is set.
func (t columnType) bytes(prefix, width int) int {
	size := t.size
	if prefix > 0 {
		size = prefix
	} else {
		switch t.base {
		case "tinytext", "tinyblob":
			return 255
		case "text", "mediumtext", "longtext", "json", "blob", "mediumblob", "longblob":
			return 1 << 16
		}
	}
	switch t.base {
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext":
		return size * width
	case "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob":
		return size
	case "tinyint", "year":
		return 1
	case "smallint", "enum":
		return 2
	case "mediumint", "date", "time":
		return 3
	case "int", "float", "timestamp":
		return 4
	}
	return 8
}

// collationBytes is the most a character takes in a collation's character set.
func collationBytes(collation string) int {
	set, _, _ := strings.Cut(collation, "_")
	switch set {
	case "utf8mb4", "utf16", "utf16le", "utf32", "gb18030":
		return 4
	case "utf8", "utf8mb3", "ujis", "eucjpms":
		return 3
	case "ucs2", "gbk", "gb2312", "big5", "sjis", "cp932", "euckr":
		return 2
	}
	return 1
}
