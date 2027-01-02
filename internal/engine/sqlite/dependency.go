package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.DependencyReader = (*DB)(nil)

const (
	recorded = dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED
	inText   = dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED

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
)

const (
	dependencyRecords = "SQLite records foreign keys only. What a view or a trigger uses is what SQLite reports as it compiles it."
	dependencyNotSeen = "A program's own TEMP views and triggers are not in the file."

	sourcesSQL = `
SELECT type, name, tbl_name, sql FROM main.sqlite_master
WHERE type IN ('view', 'trigger') AND instr(lower(sql), lower(?)) > 0
ORDER BY rowid`

	// pointingSQL is every foreign key of the tables whose text holds a name: they are named in turn.
	pointingSQL = `
SELECT m.name, m.sql, f.id, f."table", f."from", COALESCE(f."to", ''), f.on_delete, f.on_update
FROM main.sqlite_master m, pragma_foreign_key_list(m.name, 'main') f
WHERE m.type = 'table' AND instr(lower(m.sql), lower(?)) > 0
ORDER BY m.name, f.id, f.seq`

	namesSQL = `SELECT name, type FROM main.sqlite_master WHERE type IN ('table', 'view') ORDER BY name`

	// madeSQL is what makes relations, their indexes among it.
	madeSQL = `
SELECT tbl_name, type, sql FROM main.sqlite_master
WHERE type IN ('table', 'index', 'view') AND sql IS NOT NULL AND lower(tbl_name) IN (SELECT lower(value) FROM json_each(?))
ORDER BY type = 'index', rowid`

	oneTriggerSQL = `SELECT name, tbl_name, sql FROM main.sqlite_master WHERE type = 'trigger' AND name = ?`

	// rowsFor is how long a drop's question looks through the rows of the tables that reference it.
	rowsFor = 2 * time.Second
)

// Dependencies reads a level from the file's own schema. SQLite's compiler names to its authorizer each table and
// column a view or a trigger reads: a connection of the level's own compiles those that hold the object's name.
func (d *DB) Dependencies(ctx context.Context, q engine.DependencyQuery) (*dbselectv1.DependencyLevel, error) {
	r := &dependencyReader{DB: d, q: q, level: &dbselectv1.DependencyLevel{}, heard: map[string]compiled{}, pointed: map[string][]*foreignKey{}}
	r.level.SetRecords(dependencyRecords)
	r.level.SetNotSeen(dependencyNotSeen)
	read := map[dbselectv1.DependencyKind]func(context.Context) error{
		kindTable: r.relationUsers, kindView: r.relationUsers, kindKey: r.keyUsers, kindIndex: r.keyUsers,
	}
	if q.Direction == dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES {
		read = map[dbselectv1.DependencyKind]func(context.Context) error{
			kindTable: r.tableUses, kindView: r.viewUses, kindTrigger: r.triggerUses,
		}
	}
	of := read[q.Object.GetKind()]
	if of == nil {
		return nil, fmt.Errorf("%w a list for this kind of object", engine.ErrUnsupported)
	}
	if q.Object.GetSchema() != Schema {
		return nil, notFound(q.Object.GetSchema(), cmp.Or(q.Object.GetTable(), q.Object.GetName()))
	}
	opened, err := connector{file: d.info.File, readOnly: true}.Connect(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = opened.Close() }()
	if r.file, err = newCompiler(ctx, opened.(*conn).raw); err != nil {
		return nil, err
	}
	defer func() {
		if r.copy != nil {
			_ = closeConn(r.copy.raw)
		}
	}()
	if err := of(ctx); err != nil {
		return nil, err
	}
	r.uncompiled()
	return r.level, nil
}

type dependencyReader struct {
	*DB
	q     engine.DependencyQuery
	level *dbselectv1.DependencyLevel
	file  *compiler
	// heard is what each statement used of the file, and why it did not compile.
	heard map[string]compiled
	// copy is the schema in memory without the column a change drops, filled as a source needs.
	copy *schemaCopy
	// every is the file's views and triggers, read once a change needs those over a view.
	every []*source
	// relations are the names of the file's tables and views, by those names in lower case.
	relations map[string]relationName
	// broken are the views and triggers listed that do not compile, each with why.
	broken  []string
	pointed map[string][]*foreignKey
}

type compiled struct {
	actions []sqlite.Action
	err     error
}

type relationName struct {
	name, kind string
}

// held are the tables and views a text may name, but for those names it gives its own expressions.
func (r *dependencyReader) held(ctx context.Context, text string) ([]relationName, error) {
	if r.relations == nil {
		r.relations = map[string]relationName{}
		err := r.each(ctx, namesSQL, nil, func(rows *sql.Rows) error {
			var x relationName
			if err := rows.Scan(&x.name, &x.kind); err != nil {
				return err
			}
			r.relations[strings.ToLower(x.name)] = x
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list relations: %w", err)
		}
	}
	with := withNames(text)
	var out []relationName
	for _, chain := range scan().Chains(text) {
		for _, n := range chain {
			if x, ok := r.relations[strings.ToLower(n.Text)]; ok && !containsFold(with, x.name) && !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
	}
	return out, nil
}

// joins reports a text that may join by the names of columns: SQLite names neither those nor a table read for them
// alone.
func joins(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "using") || strings.Contains(lower, "natural")
}

// compiler prepares statements, and hears what each uses.
type compiler struct {
	raw  *sqlite.Conn
	seen []sqlite.Action
}

// newCompiler takes a connection of its own: an authorizer hears every statement of its connection. Foreign keys
// are off, whose actions a write would compile with the triggers.
func newCompiler(ctx context.Context, raw *sqlite.Conn) (*compiler, error) {
	c := &compiler{raw: raw}
	if err := c.run(foreignKeysOff); err != nil {
		return nil, err
	}
	raw.SetInterrupt(ctx.Done())
	err := raw.SetAuthorizer(sqlite.AuthorizeFunc(func(a sqlite.Action) sqlite.AuthResult {
		c.seen = append(c.seen, a)
		return sqlite.AuthResultOK
	}))
	return c, err
}

func (c *compiler) run(statement string) error {
	stmt, _, err := c.raw.PrepareTransient(statement)
	if err != nil {
		return refused(err, statement)
	}
	if _, err = stmt.Step(); err != nil {
		err = refused(err, statement)
	}
	return errors.Join(err, stmt.Finalize())
}

// compile prepares a statement, and never runs it.
func (c *compiler) compile(statement string) ([]sqlite.Action, error) {
	c.seen = nil
	stmt, _, err := c.raw.PrepareTransient(statement)
	if err != nil {
		return nil, refused(err, statement)
	}
	return c.seen, stmt.Finalize()
}

// source is a view, or a trigger and the table or view it is on.
type source struct {
	trigger        bool
	name, on, text string
	// lower is its text in lower case.
	lower string
	// event is a trigger's DELETE, INSERT, or UPDATE, and eventColumns those of its UPDATE OF.
	event        string
	eventColumns []string
}

func (s *source) object() *dbselectv1.DependencyObject {
	if s.trigger {
		return engine.PartObject(kindTrigger, Schema, s.on, s.name)
	}
	return engine.RelationObject(Schema, s.name, dbselectv1.RelationKind_RELATION_KIND_VIEW)
}

// needle is what a text that names an object must hold, empty for a name whose quotes a text doubles.
func needle(name string) string {
	if strings.ContainsAny(name, "\"`[]'") {
		return ""
	}
	return name
}

// sources are the views and triggers whose text holds a name, or every one for an empty name.
func (d *DB) sources(ctx context.Context, name string) ([]*source, error) {
	out := []*source{}
	err := d.each(ctx, sourcesSQL, []any{name}, func(rows *sql.Rows) error {
		var kind string
		s := &source{}
		if err := rows.Scan(&kind, &s.name, &s.on, &s.text); err != nil {
			return err
		}
		s.trigger, s.lower = kind == "trigger", strings.ToLower(s.text)
		if s.trigger {
			s.readEvent()
		}
		out = append(out, s)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the views and triggers: %w", err)
	}
	return out, nil
}

// readEvent reads what fires a trigger: the words between its name and ON.
func (s *source) readEvent() {
	tokens, err := tokenize(s.text)
	if err != nil {
		return
	}
	for i, t := range tokens {
		if !t.is("DELETE", "INSERT", "UPDATE") || i > 0 && (tokens[i-1].is("TRIGGER", "EXISTS") || tokens[i-1].text == ".") {
			continue
		}
		s.event = strings.ToUpper(t.text)
		if i+1 < len(tokens) && tokens[i+1].is("OF") {
			for _, c := range tokens[i+2:] {
				if c.is("ON") {
					break
				}
				if c.kind != symbolToken {
					s.eventColumns = append(s.eventColumns, c.name())
				}
			}
		}
		return
	}
}

// statement is one that compiles a source: a read of the view, or a write that fires the trigger, of a column that
// is not without.
func (r *dependencyReader) statement(ctx context.Context, s *source, without string) (string, error) {
	switch {
	case !s.trigger:
		return "SELECT * FROM " + quote(Schema, s.name), nil
	case s.event == "DELETE":
		return "DELETE FROM " + quote(Schema, s.on), nil
	case s.event == "INSERT":
		return "INSERT INTO " + quote(Schema, s.on) + " DEFAULT VALUES", nil
	}
	columns, err := r.columns(ctx, s.on)
	if err != nil {
		return "", err
	}
	for _, c := range columns {
		if c.generated == 0 && !strings.EqualFold(c.name, without) && (s.eventColumns == nil || containsFold(s.eventColumns, c.name)) {
			return "UPDATE " + quote(Schema, s.on) + " SET " + quote(c.name) + " = NULL", nil
		}
	}
	return "", errNeverFires
}

// errNeverFires is a trigger on updates of columns its table does not have.
var errNeverFires = errors.New("its table has none of the columns it waits for")

// use is what a source does to one relation: the columns it reads and those it writes that SQLite names, and
// whether it inserts, whose columns SQLite does not name.
type use struct {
	reads, writes []string
	inserts       bool
	// named is a relation found in the text alone.
	named bool
}

// uses compiles a source against the file: what it uses itself, by each relation's name in lower case, and every relation its compiling
// needs, those of the views it reads among them. Its error is why it does not compile.
func (r *dependencyReader) uses(ctx context.Context, s *source) (map[string]*use, []string, error) {
	statement, err := r.statement(ctx, s, "")
	if err != nil {
		return nil, nil, err
	}
	had, ok := r.heard[statement]
	if !ok {
		had.actions, had.err = r.file.compile(statement)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		r.heard[statement] = had
	}
	if had.err != nil {
		return nil, nil, had.err
	}
	out, needs := map[string]*use{}, map[string]bool{s.on: true}
	with, chains := withNames(s.text), scan().Chains(s.text)
	for _, a := range had.actions {
		// A name with no database is a common table expression's.
		if a.Table() == "" || !strings.EqualFold(a.Database(), Schema) {
			continue
		}
		needs[a.Table()] = true
		// What a common table expression reads, SQLite says it reads, and not the view: a view beneath may have one of
		// the same name.
		if !strings.EqualFold(a.Accessor(), s.name) && (!containsFold(with, a.Accessor()) || !scan().Mentions(chains, Schema, a.Table(), true)) {
			continue
		}
		// A table read for no column is named as the text writes it.
		u := out[strings.ToLower(a.Table())]
		if u == nil {
			u = &use{}
			out[strings.ToLower(a.Table())] = u
		}
		switch a.Type() {
		case sqlite.OpRead:
			u.reads = append(u.reads, a.Column())
		case sqlite.OpUpdate:
			u.writes = append(u.writes, a.Column())
		case sqlite.OpInsert:
			u.inserts = true
		}
	}
	if joins(s.text) {
		held, err := r.held(ctx, s.text)
		if err != nil {
			return nil, nil, err
		}
		for _, x := range held {
			if key := strings.ToLower(x.name); out[key] == nil && x.name != s.name && scan().Mentions(chains, Schema, x.name, true) {
				out[key], needs[x.name] = &use{named: true}, true
			}
		}
	}
	return out, slices.Collect(maps.Keys(needs)), nil
}

// withNames are the names a text gives its common table expressions.
func withNames(text string) []string {
	tokens, err := tokenize(text)
	if err != nil {
		return nil
	}
	var out []string
	for i := 1; i+1 < len(tokens); i++ {
		if !tokens[i].is("AS") || tokens[i+1].text != "(" && !tokens[i+1].is("MATERIALIZED", "NOT") {
			continue
		}
		at := i - 1
		if tokens[at].text == ")" {
			for at > 0 && tokens[at].text != "(" {
				at--
			}
			at--
		}
		if at >= 0 && tokens[at].kind != symbolToken {
			out = append(out, tokens[at].name())
		}
	}
	return out
}

func scan() engine.NameScan {
	return engine.NameScan{
		Syntax: sqlsplit.SQLite,
		Same:   func(n sqlsplit.Name, want string) bool { return strings.EqualFold(n.Text, want) },
	}
}

// columnsNamed are those of columns the text names, a word of the statement's own apart.
func columnsNamed(text string, columns []string) []string {
	chains := slices.DeleteFunc(scan().Chains(text), func(chain []sqlsplit.Name) bool {
		return len(chain) == 1 && !chain[0].Quoted && slices.Contains(statementWords, strings.ToUpper(chain[0].Text))
	})
	return scan().Columns(chains, columns)
}

// statementWords name a column only in quotes or after a dot.
var statementWords = strings.Fields(`ALL AND AS BETWEEN CASE CREATE DEFAULT DELETE DISTINCT ELSE EXISTS FROM GROUP HAVING IN INDEX
INSERT INTO IS JOIN LIMIT NOT NULL ON OR ORDER PRIMARY REFERENCES SELECT SET TABLE THEN TO UNION UNIQUE UPDATE USING VALUES WHEN WHERE`)

// inserted are the columns a text's INSERTs into the table name, or all of columns for one that names none and so
// goes by their place.
func inserted(text, table string, columns []string) []string {
	tokens, err := tokenize(text)
	if err != nil {
		return nil
	}
	at := func(i int, symbol string) bool { return i < len(tokens) && tokens[i].text == symbol }
	var out []string
	for i, t := range tokens {
		if !t.is("INTO") {
			continue
		}
		i++
		if at(i+1, ".") {
			i += 2
		}
		if i >= len(tokens) || !strings.EqualFold(tokens[i].name(), table) {
			continue
		}
		if !at(i+1, "(") {
			return columns
		}
		for i += 2; i < len(tokens) && !at(i, ")"); i++ {
			if tokens[i].kind != symbolToken {
				out = append(out, tokens[i].name())
			}
		}
	}
	return those(columns, out)
}

// joined are the columns by which a text joins the table to another with USING or NATURAL, which SQLite does not name.
func (r *dependencyReader) joined(ctx context.Context, s *source, table string, columns []string, all map[string]*use) ([]string, error) {
	if !joins(s.text) {
		return nil, nil
	}
	tokens, err := tokenize(s.text)
	if err != nil {
		return nil, nil
	}
	var out []string
	natural := false
	for i, t := range tokens {
		natural = natural || t.is("NATURAL")
		if !t.is("USING") {
			continue
		}
		for _, c := range tokens[i+1:] {
			if c.text == ")" {
				break
			}
			if c.kind != symbolToken {
				out = append(out, c.name())
			}
		}
	}
	for other := range all {
		if !natural || strings.EqualFold(other, table) {
			continue
		}
		listed, err := r.columns(ctx, other)
		if err != nil {
			return nil, err
		}
		for _, c := range listed {
			out = append(out, c.name)
		}
	}
	return those(columns, out), nil
}

func (r *dependencyReader) add(object *dbselectv1.DependencyObject, columns []string, evidence dbselectv1.DependencyEvidence, effect dbselectv1.DependencyEffect, text, note string) {
	d := dbselectv1.Dependency_builder{Object: object, Columns: columns, Evidence: evidence.Enum()}.Build()
	if effect != works {
		d.SetEffect(effect)
	}
	if text != "" {
		d.SetSource(text)
	}
	if note != "" {
		d.SetNote(note)
	}
	r.level.SetDependencies(append(r.level.GetDependencies(), d))
}

func (r *dependencyReader) breaks(s *source, err error) {
	why := err.Error()
	if d := describe(err); d != nil {
		why = d.GetMessage()
	}
	r.broken = append(r.broken, fmt.Sprintf("%s (%s)", s.name, why))
}

func (r *dependencyReader) uncompiled() {
	n := len(r.broken)
	switch {
	case n == 0:
		return
	case n > 3:
		r.broken = append(r.broken[:3], fmt.Sprintf("and %d more", n-3))
	}
	what := "These views and triggers do not compile, so what they use is taken from their text: "
	if n == 1 {
		what = "This does not compile, so what it uses is taken from its text: "
	}
	r.level.SetUnread([]string{what + strings.Join(r.broken, ", ") + "."})
}

// relationUsers lists what uses a table, a view, or a column of one.
func (r *dependencyReader) relationUsers(ctx context.Context) error {
	details, err := r.Relation(ctx, Schema, r.q.Object.GetName())
	if err != nil {
		return err
	}
	name, columns, column := details.GetName(), engine.ColumnsOf(details), r.q.Column
	if column != "" && !slices.Contains(columns, column) {
		return fmt.Errorf("%w: %s has no column %s", engine.ErrRelationNotFound, name, column)
	}
	c, err := r.change(ctx, details)
	if err != nil {
		return err
	}
	for _, p := range c.parts(column) {
		effect, note, err := c.part(ctx, p)
		if err != nil {
			return err
		}
		r.add(p.GetObject(), p.GetColumns(), p.GetEvidence(), effect, p.GetSource(), note)
	}

	keys, err := r.pointing(ctx, name)
	if err != nil {
		return err
	}
	rows, cancel := context.WithTimeout(ctx, rowsFor)
	defer cancel()
	for _, k := range keys {
		if column != "" && !containsFold(k.referenced, column) {
			continue
		}
		effect, note, err := c.pointing(ctx, rows, k)
		if err != nil {
			return err
		}
		r.add(engine.PartObject(kindForeign, Schema, k.table, k.name), those(columns, k.referenced), recorded, effect, k.source, note)
	}

	sources, err := r.sources(ctx, needle(name))
	if err != nil {
		return err
	}
	if c.dropped {
		var every []string
		for _, s := range sources {
			if all, needs, err := r.uses(ctx, s); err == nil && all[strings.ToLower(name)] != nil {
				every = append(every, needs...)
			}
		}
		if err := c.fill(ctx, every); err != nil && !errors.Is(err, errNotCopied) {
			return err
		}
	}
	for _, s := range sources {
		if !s.trigger && strings.EqualFold(s.name, name) {
			continue
		}
		own := s.trigger && strings.EqualFold(s.on, name)
		all, needs, broken := r.uses(ctx, s)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var sure, likely []string
		var u use
		if broken != nil {
			if !own && !scan().Mentions(scan().Chains(s.text), Schema, name, true) {
				continue
			}
			likely = columnsNamed(s.text, columns)
		} else {
			found := all[strings.ToLower(name)]
			if found == nil && !own {
				continue
			}
			if found != nil {
				u = *found
			}
			sure = those(columns, slices.Concat(u.reads, u.writes))
			if own {
				likely = those(columns, s.eventColumns)
			}
			if u.inserts {
				likely = append(likely, inserted(s.text, name, columns)...)
			}
			shared, err := r.joined(ctx, s, name, columns, all)
			if err != nil {
				return err
			}
			likely = append(likely, shared...)
			if own && c.rebuilt && c.namedBy(s) {
				likely = append(likely, column)
			}
		}
		used, evidence := those(columns, slices.Concat(sure, likely)), recorded
		if (broken != nil || u.named) && !own {
			evidence = inText
		}
		if column != "" {
			if !slices.Contains(used, column) {
				continue
			}
			used, evidence = []string{column}, inText
			if slices.Contains(sure, column) {
				evidence = recorded
			}
		}
		if broken != nil {
			r.breaks(s, broken)
		}
		effect, note, err := c.source(ctx, s, own, containsFold(u.reads, column), needs, broken)
		if err != nil {
			return err
		}
		text := ""
		if s.trigger {
			text = s.text
		}
		r.add(s.object(), used, evidence, effect, text, note)
	}
	return nil
}

// those are the ones of columns that names hold, in columns' order.
func those(columns, names []string) []string {
	return slices.DeleteFunc(slices.Clone(columns), func(c string) bool { return !containsFold(names, c) })
}

// foreignKey is one that points at a table.
type foreignKey struct {
	table, name, source, onDelete string
	columns, referenced           []string
	// implicit is one that names no columns, and so needs the primary key.
	implicit bool
}

// pointing are the foreign keys that reference a table, its own among them.
func (r *dependencyReader) pointing(ctx context.Context, name string) ([]*foreignKey, error) {
	if had, ok := r.pointed[strings.ToLower(name)]; ok {
		return had, nil
	}
	type listed struct {
		key        *foreignKey
		text       string
		references string
		onUpdate   string
	}
	var all []*listed
	current := -1
	err := r.each(ctx, pointingSQL, []any{needle(name)}, func(rows *sql.Rows) error {
		var id int
		var from, to string
		l := &listed{key: &foreignKey{}}
		if err := rows.Scan(&l.key.table, &l.text, &id, &l.references, &from, &to, &l.key.onDelete, &l.onUpdate); err != nil {
			return err
		}
		if len(all) == 0 || all[len(all)-1].key.table != l.key.table || id != current {
			all, current = append(all, l), id
		}
		k := all[len(all)-1].key
		k.columns = append(k.columns, from)
		if to != "" {
			k.referenced = append(k.referenced, to)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the foreign keys: %w", err)
	}
	var out []*foreignKey
	var primary []string
	var names func(string, []string) string
	for i, l := range all {
		k := l.key
		if i == 0 || all[i-1].key.table != k.table {
			def, err := parseDefinition(l.text)
			if err != nil {
				def = &definition{}
			}
			def.label(k.table)
			names = def.foreignKeyNames()
		}
		k.name = names(l.references, k.columns)
		if !strings.EqualFold(l.references, name) {
			continue
		}
		if k.implicit = len(k.referenced) == 0; k.implicit {
			if primary == nil {
				columns, err := r.columns(ctx, name)
				if err != nil {
					return nil, err
				}
				primary = primaryKey(columns)
			}
			k.referenced = primary
		}
		action := k.onDelete
		if action == "NO ACTION" {
			action = ""
		}
		k.source = dialect.Constraint(dbselectv1.Constraint_builder{
			Kind:              dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
			Columns:           k.columns,
			ReferencedSchema:  proto.String(Schema),
			ReferencedTable:   proto.String(name),
			ReferencedColumns: k.referenced,
		}.Build(), action) + engine.OnUpdate(l.onUpdate)
		out = append(out, k)
	}
	r.pointed[strings.ToLower(name)] = out
	return out, nil
}

// unreferenced is what a table's drop does to a foreign key of another: SQLite deletes the table's rows first, so
// the rows that reference them decide, by the key's own ON DELETE.
func (r *dependencyReader) unreferenced(ctx context.Context, k *foreignKey, parent string) (dbselectv1.DependencyEffect, string, error) {
	const left = "its table then refuses every write"
	refuses, reached, err := r.refuses(ctx, k, "SELECT "+dialect.Columns(k.referenced)+" FROM "+quote(Schema, parent), []string{parent})
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return unknown, "its table has too many rows to look through for one that references the table", nil
	case err != nil:
		return unknown, "", err
	case refuses != "":
		return stops, refuses, nil
	case !reached:
		return breaks, left, nil
	case k.onDelete == "CASCADE":
		return breaks, "its rows that reference the table are deleted with it, and " + left, nil
	case k.onDelete == "SET DEFAULT":
		return breaks, "its rows that reference the table are given the default, and " + left, nil
	}
	return breaks, "its rows that reference the table are set to NULL, and " + left, nil
}

// refuses says why the deletion of the rows a query selects is refused by those of a foreign key's table, empty
// where it is not, and whether any row references them. over are the tables whose rows go already.
func (r *dependencyReader) refuses(ctx context.Context, k *foreignKey, deleted string, over []string) (string, bool, error) {
	from := " FROM " + quote(Schema, k.table) + " WHERE (" + dialect.Columns(k.columns) + ") IN (" + deleted + ")"
	var reached bool
	if err := r.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1"+from+")").Scan(&reached); err != nil || !reached {
		return "", false, err
	}
	switch k.onDelete {
	case "SET NULL", "SET DEFAULT":
		columns, err := r.columns(ctx, k.table)
		if err != nil {
			return "", true, err
		}
		for _, x := range columns {
			switch fallback := x.fallback.Valid && k.onDelete == "SET DEFAULT" && !strings.EqualFold(x.fallback.String, "NULL"); {
			case !containsFold(k.columns, x.name):
			case fallback:
				return "rows of its table reference the table, and their default would reference none", true, nil
			case x.notNull:
				return "rows of its table reference the table, and " + x.name + " takes no NULL", true, nil
			}
		}
		return "", true, nil
	case "CASCADE":
		further, err := r.pointing(ctx, k.table)
		if err != nil {
			return "", true, err
		}
		over = append(slices.Clone(over), k.table)
		for _, f := range further {
			if containsFold(over, f.table) {
				continue
			}
			refuses, _, err := r.refuses(ctx, f, "SELECT "+dialect.Columns(f.referenced)+from, over)
			if err != nil {
				return "", true, err
			}
			if refuses != "" {
				return "its rows would be deleted with the table's, and rows of " + f.table + " reference them", true, nil
			}
		}
		return "", true, nil
	}
	return "rows of its table reference the table", true, nil
}

// keyUsers lists the foreign keys that need a key or a unique index: SQLite takes any that has their columns, in
// any order.
func (r *dependencyReader) keyUsers(ctx context.Context) error {
	o := r.q.Object
	details, err := r.Relation(ctx, Schema, o.GetTable())
	if err != nil {
		return err
	}
	type key struct {
		name    string
		columns []string
		primary bool
	}
	var keys []key
	found := false
	for _, k := range details.GetConstraints() {
		primary := k.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
		if primary || k.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE {
			keys = append(keys, key{k.GetName(), k.GetColumns(), primary})
			found = found || k.GetName() == o.GetName()
		}
	}
	for _, x := range details.GetIndexes() {
		found = found || x.GetName() == o.GetName()
		_, _, partial := sqlsplit.CutWord(x.GetDefinition(), sqlsplit.SQLite, "WHERE")
		if x.GetUnique() && !partial && !slices.ContainsFunc(keys, func(k key) bool { return k.name == x.GetName() }) {
			keys = append(keys, key{name: x.GetName(), columns: x.GetColumns()})
		}
	}
	if !found {
		return fmt.Errorf("%w: %s has no key or index %s", engine.ErrRelationNotFound, o.GetTable(), o.GetName())
	}
	pointing, err := r.pointing(ctx, details.GetName())
	if err != nil {
		return err
	}
	for _, k := range pointing {
		serves := func(x key) bool {
			return (x.primary || !k.implicit) && len(x.columns) == len(k.referenced) && len(those(x.columns, k.referenced)) == len(x.columns)
		}
		if !slices.ContainsFunc(keys, func(x key) bool { return x.name == o.GetName() && serves(x) }) {
			continue
		}
		effect, note := works, ""
		if r.q.Change.Drop && !slices.ContainsFunc(keys, func(x key) bool { return x.name != o.GetName() && serves(x) }) {
			effect = stops
			if o.GetKind() == kindIndex {
				effect, note = breaks, "SQLite drops the index, and then refuses every write the foreign key checks"
			}
		}
		r.add(engine.PartObject(kindForeign, Schema, k.table, k.name), those(engine.ColumnsOf(details), k.referenced), recorded, effect, k.source, note)
	}
	return nil
}

func (r *dependencyReader) tableUses(ctx context.Context) error {
	details, err := r.Relation(ctx, Schema, r.q.Object.GetName())
	if err != nil {
		return err
	}
	for _, k := range details.GetConstraints() {
		if k.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			r.add(engine.RelationObject(Schema, k.GetReferencedTable(), dbselectv1.RelationKind_RELATION_KIND_TABLE), k.GetReferencedColumns(), recorded, works, "", "by the foreign key "+k.GetName())
		}
	}
	return nil
}

func (r *dependencyReader) viewUses(ctx context.Context) error {
	found, err := r.lookup(ctx, Schema, r.q.Object.GetName())
	if err != nil {
		return err
	}
	return r.sourceUses(ctx, &source{name: r.q.Object.GetName(), text: found.definition})
}

func (r *dependencyReader) triggerUses(ctx context.Context) error {
	s := &source{trigger: true}
	err := r.db.QueryRowContext(ctx, oneTriggerSQL, r.q.Object.GetName()).Scan(&s.name, &s.on, &s.text)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound(Schema, r.q.Object.GetName())
	}
	if err != nil {
		return fmt.Errorf("failed to read the trigger: %w", err)
	}
	s.readEvent()
	return r.sourceUses(ctx, s)
}

// sourceUses lists what a view or a trigger uses, by its text where it does not compile.
func (r *dependencyReader) sourceUses(ctx context.Context, s *source) error {
	all, _, broken := r.uses(ctx, s)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if broken != nil {
		if !s.trigger {
			return fmt.Errorf("the view does not compile: %w", broken)
		}
		r.breaks(s, broken)
	} else if s.trigger && all[strings.ToLower(s.on)] == nil {
		all[strings.ToLower(s.on)] = &use{}
	}
	relations, err := r.held(ctx, s.text)
	if err != nil {
		return err
	}
	chains := scan().Chains(s.text)
	for _, x := range relations {
		if broken != nil && !scan().Mentions(chains, Schema, x.name, true) || broken == nil && all[strings.ToLower(x.name)] == nil {
			continue
		}
		listed, err := r.columns(ctx, x.name)
		if err != nil && describe(err) == nil {
			return err
		}
		var columns []string
		for _, c := range listed {
			columns = append(columns, c.name)
		}
		used, evidence := columnsNamed(s.text, columns), inText
		if broken == nil {
			u := all[strings.ToLower(x.name)]
			shared, err := r.joined(ctx, s, x.name, columns, all)
			if err != nil {
				return err
			}
			used, evidence = slices.Concat(u.reads, u.writes, shared), recorded
			if u.named {
				evidence = inText
			}
			if u.inserts {
				used = append(used, inserted(s.text, x.name, columns)...)
			}
			if x.name == s.on {
				used = append(used, s.eventColumns...)
			}
			used = those(columns, used)
		}
		r.add(engine.RelationObject(Schema, x.name, relationKinds[x.kind]), used, evidence, works, "", "")
	}
	return nil
}
