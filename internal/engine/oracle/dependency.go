package oracle

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/sijms/go-ora/v3/network"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.DependencyReader = (*DB)(nil)

// The dictionary's views are written all_, which a dictionary reads as dba_ for a login that may. Each query is of
// one object, or of the named objects of one owner, where %s is their names: an unselective one can fill TEMP.
const (
	dbaSQL = `
SELECT 1 FROM sys.dba_dependencies WHERE 1 = 0 UNION ALL SELECT 1 FROM sys.dba_objects WHERE 1 = 0
UNION ALL SELECT 1 FROM sys.dba_source WHERE 1 = 0 UNION ALL SELECT 1 FROM sys.dba_views WHERE 1 = 0
UNION ALL SELECT 1 FROM sys.dba_mviews WHERE 1 = 0 UNION ALL SELECT 1 FROM sys.dba_mview_logs WHERE 1 = 0
UNION ALL SELECT 1 FROM sys.dba_constraints WHERE 1 = 0 UNION ALL SELECT 1 FROM sys.dba_cons_columns WHERE 1 = 0
UNION ALL SELECT 1 FROM sys.dba_synonyms WHERE 1 = 0 UNION ALL SELECT 1 FROM sys.dba_triggers WHERE 1 = 0
UNION ALL SELECT 1 FROM sys.dba_indexes WHERE 1 = 0 UNION ALL SELECT 1 FROM sys.dba_ind_columns WHERE 1 = 0
UNION ALL SELECT 1 FROM sys.dba_tab_cols WHERE 1 = 0 UNION ALL SELECT 1 FROM sys.dba_users WHERE 1 = 0`

	usersSQL = `
SELECT owner, name, type FROM sys.all_dependencies
WHERE referenced_owner = :1 AND referenced_name = :2 AND referenced_link_name IS NULL`

	synonymsOfSQL = `SELECT owner, synonym_name FROM sys.all_synonyms WHERE table_owner = :1 AND table_name = :2 AND db_link IS NULL`

	usesSQL = `
SELECT name, type, referenced_owner, referenced_name, referenced_type FROM sys.all_dependencies
WHERE referenced_link_name IS NULL AND referenced_type <> 'NON-EXISTENT' AND owner = :1 AND name IN (%s)`

	// A table that is dropped takes the record of what used it into the recycle bin. Made again, it has none until
	// each of its users is compiled, and those are invalid until then: so theirs are read by their text.
	invalidSQL = `
SELECT owner, object_name, object_type FROM sys.all_objects
WHERE status = 'INVALID' AND owner NOT IN (SELECT username FROM sys.all_users WHERE oracle_maintained = 'Y')
  AND object_type IN ('VIEW', 'MATERIALIZED VIEW', 'FUNCTION', 'PROCEDURE', 'PACKAGE', 'PACKAGE BODY', 'TRIGGER', 'TYPE', 'TYPE BODY')`

	objectsSQL = `
SELECT object_name, object_type, status FROM sys.all_objects
WHERE subobject_name IS NULL AND owner = :1 AND object_name IN (%s)`

	// The text of what holds a name, or any text where none is asked for, and of what is wrapped, whose first line
	// says so.
	textsSQL = `
SELECT name, type,
       CASE WHEN :1 IS NULL OR MAX(CASE WHEN INSTR(UPPER(text), UPPER(:2)) > 0 OR line = 1 AND INSTR(UPPER(text), 'WRAPPED') > 0 THEN 1 ELSE 0 END) = 1
            THEN JSON_ARRAYAGG(text ORDER BY line NULL ON NULL RETURNING CLOB) END
FROM sys.all_source WHERE owner = :3 AND name IN (%s)
GROUP BY name, type`

	// text_vc is a text's first 4,000 bytes; a longer one is read whole, from its LONG.
	viewTextsSQL = `
SELECT view_name, CASE WHEN LENGTH(text_vc) = text_length THEN 1 ELSE 0 END,
       CASE WHEN :1 IS NULL OR INSTR(UPPER(text_vc), UPPER(:2)) > 0 THEN text_vc END
FROM sys.all_views WHERE owner = :3 AND view_name IN (%s)`

	// 18c refuses a LONG read from DBA_VIEWS alone (ORA-01009), so the name comes with it.
	longViewTextsSQL = `SELECT view_name, text FROM sys.all_views WHERE owner = :1 AND view_name IN (%s)`

	mviewTextsSQL = `SELECT mview_name, query FROM sys.all_mviews WHERE owner = :1 AND mview_name IN (%s)`
	mviewLogsSQL  = `SELECT log_table FROM sys.all_mview_logs WHERE log_owner = :1 AND master = :2`

	foreignKeysSQL = `
SELECT c.owner, c.table_name, c.constraint_name, r.constraint_name, cc.column_name, rc.column_name, c.delete_rule
FROM sys.all_constraints c
JOIN sys.all_constraints r ON r.owner = c.r_owner AND r.constraint_name = c.r_constraint_name
JOIN sys.all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name AND cc.table_name = c.table_name
JOIN sys.all_cons_columns rc ON rc.owner = r.owner AND rc.constraint_name = r.constraint_name AND rc.position = cc.position
WHERE c.constraint_type = 'R' AND r.owner = :1 AND r.table_name = :2
ORDER BY c.owner, c.table_name, c.constraint_name, cc.position`

	triggerTablesSQL = `SELECT trigger_name, table_owner, table_name FROM sys.all_triggers WHERE owner = :1 AND trigger_name IN (%s)`
	indexTablesSQL   = `SELECT index_name, table_owner, table_name FROM sys.all_indexes WHERE owner = :1 AND index_name IN (%s)`
	triggerOwnerSQL  = `SELECT owner FROM sys.all_triggers WHERE table_owner = :1 AND table_name = :2 AND trigger_name = :3`

	// The catalog shows an index on a generated column by the column's expression.
	indexColumnsSQL = `SELECT index_name, column_name FROM sys.all_ind_columns WHERE table_owner = :1 AND table_name = :2`

	keysOfIndexSQL = `
SELECT constraint_name FROM sys.all_constraints
WHERE owner = :1 AND table_name = :2 AND index_name = :3 AND constraint_type IN ('P', 'U')`

	typedColumnsSQL = `
SELECT owner, table_name, column_name FROM sys.all_tab_cols
WHERE data_type_owner = :1 AND data_type = :2 AND (hidden_column = 'NO' OR user_generated = 'YES')`

	// A default is a LONG, which no condition takes, so DBMS_XMLGEN reads them as text. Oracle records no use of one.
	defaultsSQL = `
SELECT owner, table_name, column_name, generated, text
FROM XMLTABLE('/ROWSET/ROW' PASSING SYS.DBMS_XMLGEN.GETXMLTYPE(q'[
       SELECT owner, table_name, column_name, virtual_column, data_default FROM sys.all_tab_cols
       WHERE default_length IS NOT NULL AND (hidden_column = 'NO' OR user_generated = 'YES') AND table_name NOT LIKE 'BIN$%'
         AND owner NOT IN (SELECT username FROM sys.all_users WHERE oracle_maintained = 'Y')]')
     COLUMNS owner VARCHAR2(128) PATH 'OWNER', table_name VARCHAR2(128) PATH 'TABLE_NAME',
             column_name VARCHAR2(128) PATH 'COLUMN_NAME', generated VARCHAR2(3) PATH 'VIRTUAL_COLUMN',
             text VARCHAR2(4000) PATH 'substring(DATA_DEFAULT, 1, 1000)')
WHERE INSTR(UPPER(text), UPPER(:1)) > 0`

	// The triggers on a table, and the indexes on it that may call a function, by their own owners.
	callersOnSQL = `
SELECT owner, trigger_name, 'TRIGGER' FROM sys.all_triggers WHERE table_owner = :1 AND table_name = :2
UNION ALL
SELECT owner, index_name, 'INDEX' FROM sys.all_indexes
WHERE table_owner = :3 AND table_name = :4 AND index_type LIKE 'FUNCTION-BASED%'`

	synonymTargetsSQL = `SELECT synonym_name, table_owner, table_name, db_link FROM sys.all_synonyms WHERE owner = :1 AND synonym_name IN (%s)`

	accountsSQL = `SELECT username, oracle_maintained FROM sys.all_users`

	// A package that declares a routine has a body.
	hiddenBodiesSQL = `
SELECT COUNT(*) FROM sys.all_objects p
WHERE p.object_type = 'PACKAGE' AND p.owner <> USER
  AND p.owner NOT IN (SELECT username FROM sys.all_users WHERE oracle_maintained = 'Y')
  AND EXISTS (SELECT 1 FROM sys.all_procedures r WHERE r.owner = p.owner AND r.object_name = p.object_name
              AND r.object_type = 'PACKAGE' AND r.procedure_name IS NOT NULL)
  AND NOT EXISTS (SELECT 1 FROM sys.all_objects b WHERE b.owner = p.owner AND b.object_name = p.object_name
                  AND b.object_type = 'PACKAGE BODY')`
)

const (
	isRecorded = dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED
	isNamed    = dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED

	left    = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNSPECIFIED
	stops   = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS
	goes    = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_GOES
	breaks  = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_BREAKS
	unknown = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNKNOWN
)

const (
	// namesAtOnce is how many objects of one owner a query names, and queriesAtOnce how many run together.
	namesAtOnce   = 200
	queriesAtOnce = 4

	notSeen       = "Scheduler jobs and row security policies are not listed."
	notSeenStar   = "A routine that takes every column by SELECT * is listed for the whole, and not for one column."
	notSeenRights = "%s is shown only what it has rights to. A login with SELECT_CATALOG_ROLE is shown everything."
)

// names finds names in Oracle's SQL: a bare one is folded to upper case.
var names = engine.NameScan{Syntax: sqlsplit.Oracle, Same: func(n sqlsplit.Name, want string) bool {
	return folded(n) == want
}}

func folded(n sqlsplit.Name) string {
	if n.Quoted {
		return n.Text
	}
	return strings.ToUpper(n.Text)
}

// entry is an object as the dictionary names it, kind being its object_type.
type entry struct{ owner, name, kind string }

// whole is the object an entry is a part of, or itself: a package's body is the package's.
func (e entry) whole() entry {
	e.kind = strings.TrimSuffix(e.kind, " BODY")
	return e
}

// dictionary reads the dictionary's views, all of the database's objects where dba is set.
type dictionary struct {
	*DB
	dba bool
}

func (d *DB) dictionary(ctx context.Context) (dictionary, error) {
	err := d.each(ctx, dbaSQL, nil, func(*sql.Rows) error { return nil })
	var refused *network.OracleError
	if errors.As(err, &refused) && slices.Contains([]int{942, 1031, 41900}, refused.ErrCode) {
		return dictionary{DB: d}, nil
	}
	return dictionary{DB: d, dba: true}, err
}

func (d dictionary) sql(query string) string {
	if d.dba {
		return strings.ReplaceAll(query, "sys.all_", "sys.dba_")
	}
	return query
}

func (d dictionary) read(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return d.each(ctx, d.sql(query), args, fn)
}

// rows are those of a query whose columns are all names.
func (d dictionary) rows(ctx context.Context, query string, columns int, args ...any) ([][]string, error) {
	var out [][]string
	err := d.read(ctx, query, args, func(rows *sql.Rows) error {
		row, err := scanNames(rows, columns)
		out = append(out, row)
		return err
	})
	return out, err
}

func scanNames(rows *sql.Rows, columns int) ([]string, error) {
	values := make([]sql.NullString, columns)
	targets := make([]any, columns)
	for i := range values {
		targets[i] = &values[i]
	}
	if err := rows.Scan(targets...); err != nil {
		return nil, err
	}
	row := make([]string, columns)
	for i, v := range values {
		row[i] = v.String
	}
	return row, nil
}

// of runs a query on the named objects, one owner and so many names at a time. first are the arguments before the
// owner's. fn is called by one at a time.
func (d dictionary) of(ctx context.Context, query string, first []any, objects []entry, fn func(owner string, rows *sql.Rows) error) error {
	byOwner := map[string][]string{}
	for _, o := range objects {
		if !slices.Contains(byOwner[o.owner], o.name) {
			byOwner[o.owner] = append(byOwner[o.owner], o.name)
		}
	}
	g, gctx := crash.WithContext(ctx)
	g.SetLimit(queriesAtOnce)
	var mu sync.Mutex
	for _, owner := range slices.Sorted(maps.Keys(byOwner)) {
		for some := range slices.Chunk(byOwner[owner], namesAtOnce) {
			args := append(slices.Clone(first), owner)
			marks := make([]string, len(some))
			for i, name := range some {
				args = append(args, name)
				marks[i] = ":" + strconv.Itoa(len(args))
			}
			g.Go(func() error {
				return d.read(gctx, fmt.Sprintf(query, strings.Join(marks, ", ")), args, func(rows *sql.Rows) error {
					mu.Lock()
					defer mu.Unlock()
					return fn(owner, rows)
				})
			})
		}
	}
	return g.Wait()
}

// Dependencies reads ALL_DEPENDENCIES, which records what an object uses, whole, and nothing of a column, a default,
// or a generated column: those are found by their text. A synonym's users are its table's.
func (d *DB) Dependencies(ctx context.Context, q engine.DependencyQuery) (*dbselectv1.DependencyLevel, error) {
	dict, err := d.dictionary(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the dictionary: %w", err)
	}
	unseen := []string{notSeen}
	if q.Column != "" {
		unseen = append(unseen, notSeenStar)
	}
	if !dict.dba {
		unseen = append(unseen, fmt.Sprintf(notSeenRights, d.info.Username))
	}
	read := dict.usedBy
	if q.Direction == dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES {
		read = dict.uses
	}
	out, unread, err := read(ctx, q)
	if err != nil {
		return nil, err
	}
	return dbselectv1.DependencyLevel_builder{
		Dependencies: out,
		Unread:       unread,
		NotSeen:      proto.String(strings.Join(unseen, " ")),
	}.Build(), nil
}

// kindsOf are the dictionary's types of the kinds it has a record of.
var kindsOf = map[dbselectv1.DependencyKind][]string{
	dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE:             {"TABLE", "MATERIALIZED VIEW"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW:              {"VIEW", "MATERIALIZED VIEW"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW: {"MATERIALIZED VIEW"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION:          {"FUNCTION"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE:         {"PROCEDURE"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_PACKAGE:           {"PACKAGE", "PACKAGE BODY"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE:          {"SEQUENCE"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE:              {"TYPE", "TYPE BODY"},
	dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER:           {"TRIGGER"},
}

// subject is the object asked of as the dictionary has it, and the routine of a package it is, or empty. invalid is
// one whose record may be gone.
type subject struct {
	entry
	kinds   []string
	routine string
	invalid bool
}

func (d dictionary) subject(ctx context.Context, o *dbselectv1.DependencyObject) (subject, error) {
	s := subject{entry: entry{owner: o.GetSchema(), name: o.GetName()}, kinds: kindsOf[o.GetKind()]}
	missing := engine.ErrRoutineNotFound
	switch o.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW, dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW:
		missing = engine.ErrRelationNotFound
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE:
		missing = engine.ErrSequenceNotFound
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION, dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE:
		// A package's own routine is recorded as the package.
		id := cmp.Or(o.GetId(), o.GetName())
		if pkg := packageOf(dbselectv1.RoutineDetails_builder{Id: proto.String(id), Name: proto.String(o.GetName())}.Build()); pkg != "" {
			s.name, s.routine, s.kinds = pkg, o.GetName(), kindsOf[dbselectv1.DependencyKind_DEPENDENCY_KIND_PACKAGE]
		}
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER:
		if o.GetTable() != "" {
			owners, err := d.rows(ctx, triggerOwnerSQL, 1, o.GetSchema(), o.GetTable(), o.GetName())
			if err != nil {
				return s, err
			}
			if len(owners) > 0 {
				s.owner = owners[0][0]
			}
		}
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER:
		s.kinds = []string{strings.ToUpper(o.GetType())}
	}
	if len(s.kinds) == 0 {
		return s, fmt.Errorf("%w a list for this kind of object", engine.ErrUnsupported)
	}
	err := d.of(ctx, objectsSQL, nil, []entry{s.entry}, func(_ string, rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		if err == nil && slices.Contains(s.kinds, row[1]) {
			if s.kind == "" || row[1] == "MATERIALIZED VIEW" {
				s.kind = strings.TrimSuffix(row[1], " BODY")
			}
			s.invalid = s.invalid || row[2] == "INVALID"
		}
		return err
	})
	if err == nil && s.kind == "" {
		err = fmt.Errorf("%w: %s.%s", missing, o.GetSchema(), o.GetName())
	}
	return s, err
}

// texts are the entries' texts that hold a word, all of them where it is empty, by entry, and the entries whose text
// Oracle shows the login none of or holds wrapped. A materialized view's is there whatever it holds.
func (d dictionary) texts(ctx context.Context, entries []entry, word string) (texts map[entry]string, unread []entry, err error) {
	byKind := map[string][]entry{}
	for _, e := range entries {
		kind := e.kind
		if kind != "VIEW" && kind != "MATERIALIZED VIEW" {
			kind = "SOURCE"
		}
		byKind[kind] = append(byKind[kind], e)
	}
	texts = map[entry]string{}
	shown := map[entry]bool{}
	var long []entry
	err = d.of(ctx, textsSQL, []any{word, word}, byKind["SOURCE"], func(owner string, rows *sql.Rows) error {
		e := entry{owner: owner}
		var lines sql.NullString
		if err := rows.Scan(&e.name, &e.kind, &lines); err != nil {
			return err
		}
		var text []string
		if lines.Valid {
			if err := json.Unmarshal([]byte(lines.String), &text); err != nil {
				return err
			}
		}
		source := strings.Join(text, "")
		if wrapped(source) {
			return nil
		}
		shown[e] = true
		if source != "" {
			texts[e] = source
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the routines' source: %w", err)
	}
	err = d.of(ctx, viewTextsSQL, []any{word, word}, byKind["VIEW"], func(owner string, rows *sql.Rows) error {
		e := entry{owner: owner, kind: "VIEW"}
		var whole bool
		var text sql.NullString
		if err := rows.Scan(&e.name, &whole, &text); err != nil {
			return err
		}
		shown[e] = true
		if !whole {
			long = append(long, e)
		} else if text.Valid {
			texts[e] = text.String
		}
		return nil
	})
	if err == nil {
		err = d.of(ctx, longViewTextsSQL, nil, long, func(owner string, rows *sql.Rows) error {
			row, err := scanNames(rows, 2)
			if err == nil {
				texts[entry{owner: owner, name: row[0], kind: "VIEW"}] = row[1]
			}
			return err
		})
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the views' text: %w", err)
	}
	err = d.of(ctx, mviewTextsSQL, nil, byKind["MATERIALIZED VIEW"], func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 2)
		if err == nil {
			e := entry{owner: owner, name: row[0], kind: "MATERIALIZED VIEW"}
			shown[e], texts[e] = true, row[1]
		}
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the materialized views' queries: %w", err)
	}
	for _, e := range entries {
		if !shown[e] {
			unread = append(unread, e)
		}
	}
	return texts, unread, nil
}

// wrapped reports a source Oracle holds unreadable: WRAPPED follows its name.
func wrapped(source string) bool {
	_, rest := sqlsplit.CutLead(source, sqlsplit.Oracle, "FUNCTION", "PROCEDURE", "PACKAGE", "TYPE", "BODY")
	_, rest = sqlsplit.CutName(rest, sqlsplit.Oracle)
	words := sqlsplit.Words(rest, sqlsplit.Oracle, 1)
	return len(words) > 0 && strings.EqualFold(words[0], "WRAPPED")
}

// unread are the sentences for what the login could not read the text of.
func (d dictionary) unread(entries []entry) []string {
	count := map[string]map[entry]bool{}
	for _, e := range entries {
		e = e.whole()
		kind := e.kind
		if kind != "VIEW" && kind != "MATERIALIZED VIEW" && kind != "TRIGGER" {
			kind = "ROUTINE"
		}
		if count[kind] == nil {
			count[kind] = map[entry]bool{}
		}
		count[kind][e] = true
	}
	var out []string
	for _, kind := range slices.Sorted(maps.Keys(count)) {
		one := strings.ToLower(kind)
		out = append(out, engine.Unread(d.info.Username, len(count[kind]), one, one+"s"))
	}
	return out
}

// user is an object that uses another, by the synonym via or by its own name.
type user struct {
	entry
	via string
}

// through is the note of a use by a synonym.
func through(synonym string) string {
	if synonym == "" {
		return ""
	}
	return "through the synonym " + synonym
}

// usersOf are the synonyms of an object, and what is recorded to use it by its name or by one of them.
func (d dictionary) usersOf(ctx context.Context, of entry) ([]user, error) {
	targets := []user{{entry: of}}
	direct := map[entry]bool{}
	var out []user
	for i := 0; i < len(targets); i++ {
		at := targets[i]
		var users, synonyms [][]string
		g, gctx := crash.WithContext(ctx)
		g.Go(func() (err error) {
			users, err = d.rows(gctx, usersSQL, 3, at.owner, at.name)
			return err
		})
		g.Go(func() (err error) {
			synonyms, err = d.rows(gctx, synonymsOfSQL, 2, at.owner, at.name)
			return err
		})
		if err := g.Wait(); err != nil {
			return nil, fmt.Errorf("failed to read what uses the object: %w", err)
		}
		for _, row := range users {
			u := user{entry: entry{owner: row[0], name: row[1], kind: row[2]}, via: at.via}
			// A trigger and an index may have their table's name, and the rest share theirs with nothing.
			self := u.owner == of.owner && u.name == of.name && u.kind != "TRIGGER" && u.kind != "INDEX"
			if self || u.kind == "SYNONYM" || recycled(u.name) {
				continue
			}
			if at.via == "" {
				direct[u.whole()] = true
			} else if direct[u.whole()] {
				u.via = ""
			}
			out = append(out, u)
		}
		for _, row := range synonyms {
			s := entry{owner: row[0], name: row[1], kind: "SYNONYM"}
			if slices.ContainsFunc(targets, func(t user) bool { return t.owner == s.owner && t.name == s.name }) {
				continue
			}
			out = append(out, user{entry: s, via: at.via})
			targets = append(targets, user{entry: s, via: s.owner + "." + s.name})
		}
	}
	return out, nil
}

func recycled(name string) bool { return strings.HasPrefix(name, "BIN$") }

// tables are the tables that triggers and indexes are on, which a trigger of a schema or of the database has none of.
func (d dictionary) tables(ctx context.Context, entries []entry) (map[entry]entry, error) {
	on := map[entry]entry{}
	for kind, query := range map[string]string{"TRIGGER": triggerTablesSQL, "INDEX": indexTablesSQL} {
		some := slices.DeleteFunc(slices.Clone(entries), func(e entry) bool { return e.kind != kind })
		err := d.of(ctx, query, nil, some, func(owner string, rows *sql.Rows) error {
			row, err := scanNames(rows, 3)
			if err == nil && row[2] != "" {
				on[entry{owner: owner, name: row[0], kind: kind}] = entry{owner: row[1], name: row[2]}
			}
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("failed to read the tables the triggers and indexes are on: %w", err)
		}
	}
	return on, nil
}

// definitions are the statements that make the indexes among entries on their tables.
func (d dictionary) definitions(ctx context.Context, on map[entry]entry) (map[entry]string, error) {
	out := map[entry]string{}
	read := map[entry][]*dbselectv1.Index{}
	for e, table := range on {
		if e.kind != "INDEX" {
			continue
		}
		if _, ok := read[table]; !ok {
			indexes, err := d.indexes(ctx, table.owner, table.name, []any{table.owner, table.name})
			if err != nil {
				return nil, err
			}
			read[table] = indexes
		}
		for _, i := range read[table] {
			if i.GetName() == e.name {
				out[e] = i.GetDefinition()
			}
		}
	}
	return out, nil
}

// objectOf names an entry as a dependency. A trigger or an index is told by its table, on.
func objectOf(e, on entry) *dbselectv1.DependencyObject {
	e = e.whole()
	plain := func(kind dbselectv1.DependencyKind) *dbselectv1.DependencyObject {
		return dbselectv1.DependencyObject_builder{Kind: kind.Enum(), Schema: proto.String(e.owner), Name: proto.String(e.name)}.Build()
	}
	switch e.kind {
	case "TABLE", "VIEW", "MATERIALIZED VIEW":
		return engine.RelationObject(e.owner, e.name, relationKinds[e.kind])
	case "FUNCTION":
		return engine.RoutineObject(e.owner, e.name, e.name, dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION)
	case "PROCEDURE":
		return engine.RoutineObject(e.owner, e.name, e.name, dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE)
	case "PACKAGE":
		return engine.RoutineObject(e.owner, e.name, e.name, dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE)
	case "SEQUENCE":
		return plain(dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE)
	case "TYPE":
		return plain(dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE)
	case "TRIGGER", "INDEX":
		kind := dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER
		if e.kind == "INDEX" {
			kind = dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX
		}
		if on.name == "" {
			return plain(kind)
		}
		return engine.PartObject(kind, on.owner, on.name, e.name)
	}
	o := plain(dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER)
	o.SetType(strings.ToLower(e.kind))
	return o
}

// other names what is on a table and has no kind of its own: a column, a default, a materialized view log.
func other(word, schema, table, name string) *dbselectv1.DependencyObject {
	o := engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER, schema, table, name)
	o.SetType(word)
	return o
}

func isRelation(kind dbselectv1.DependencyKind) bool {
	return kind == dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE || kind == dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW ||
		kind == dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW
}

func (d dictionary) usedBy(ctx context.Context, q engine.DependencyQuery) ([]*dbselectv1.Dependency, []string, error) {
	switch q.Object.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY, dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX:
		out, err := d.keyUsers(ctx, q)
		return out, nil, err
	}
	of, err := d.subject(ctx, q.Object)
	if err != nil {
		return nil, nil, err
	}
	relation := isRelation(q.Object.GetKind())
	var (
		users         []user
		invalid       [][]string
		parts, others []*dbselectv1.Dependency
		rel           *dbselectv1.RelationDetails
		hidden        int
	)
	g, gctx := crash.WithContext(ctx)
	g.Go(func() (err error) {
		users, err = d.usersOf(gctx, of.entry)
		return err
	})
	g.Go(func() (err error) {
		if invalid, err = d.rows(gctx, invalidSQL, 3); err != nil {
			err = fmt.Errorf("failed to list the invalid objects: %w", err)
		}
		return err
	})
	if !d.dba {
		g.Go(func() error {
			if err := d.db.QueryRowContext(gctx, hiddenBodiesSQL).Scan(&hidden); err != nil {
				return fmt.Errorf("failed to count the packages whose bodies are hidden: %w", err)
			}
			return nil
		})
	}
	if relation {
		g.Go(func() (err error) {
			rel, parts, err = d.parts(gctx, q)
			return err
		})
		g.Go(func() (err error) {
			others, err = d.referencing(gctx, q)
			return err
		})
	} else {
		g.Go(func() (err error) {
			others, err = d.inColumns(gctx, of)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, nil, err
	}

	word := cmp.Or(q.Column, of.routine)
	known := map[entry]bool{}
	entries := make([]entry, len(users))
	for i, u := range users {
		entries[i], known[u.entry] = u.entry, true
	}
	// A view has columns of a type too, and is listed itself.
	others = slices.DeleteFunc(others, func(dep *dbselectv1.Dependency) bool {
		o := dep.GetObject()
		table := entry{owner: o.GetSchema(), name: o.GetTable(), kind: "TABLE"}
		view := entry{owner: o.GetSchema(), name: o.GetTable(), kind: "MATERIALIZED VIEW"}
		return o.GetType() == "column" && (!known[table] || known[view])
	})
	var lost []entry
	for _, row := range invalid {
		if e := (entry{owner: row[0], name: row[1], kind: row[2]}); !known[e] && e.whole() != of.entry {
			lost = append(lost, e)
		}
	}
	on, err := d.tables(ctx, slices.Concat(entries, lost))
	if err != nil {
		return nil, nil, err
	}
	// The whole is by the record, which needs no text but the triggers', shown in the list.
	read := slices.DeleteFunc(slices.Clone(entries), func(e entry) bool {
		return !hasText(e.kind) || word == "" && e.kind != "TRIGGER"
	})
	texts, unread, err := d.texts(ctx, read, word)
	if err != nil {
		return nil, nil, err
	}
	lostTexts, lostUnread, err := d.texts(ctx, lost, of.name)
	if err != nil {
		return nil, nil, err
	}
	sentences := d.unread(append(unread, lostUnread...))
	if hidden > 0 {
		sentences = append(sentences, engine.Unread(d.info.Username, hidden, "package's body", "packages' bodies"))
	}

	definitions, err := d.definitions(ctx, on)
	if err != nil {
		return nil, nil, err
	}

	c := proposed{DependencyChange: q.Change, rel: rel, column: q.Column}
	out := slices.Concat(parts, others)
	for _, dep := range out {
		dep.SetEffect(c.part(dep, q.Object))
	}
	add := func(e entry, evidence dbselectv1.DependencyEvidence, note, text string) {
		dep := dbselectv1.Dependency_builder{Object: objectOf(e, on[e]), Evidence: evidence.Enum()}.Build()
		if q.Column != "" {
			dep.SetColumns([]string{q.Column})
		}
		if e.kind == "TRIGGER" && text != "" {
			dep.SetSource(sourceHead + strings.TrimSpace(text))
		} else if e.kind == "INDEX" {
			dep.SetSource(definitions[e])
		}
		effect, why := c.user(e.kind)
		dep.SetEffect(effect)
		dep.SetNote(strings.Join(slices.DeleteFunc([]string{note, why}, func(s string) bool { return s == "" }), "; "))
		out = append(out, dep)
	}
	for _, u := range users {
		// A trigger on the object itself is among its parts, and a materialized view's table is the view.
		if relation && on[u.entry] == (entry{owner: of.owner, name: of.name}) ||
			u.kind == "TABLE" && (known[entry{owner: u.owner, name: u.name, kind: "MATERIALIZED VIEW"}] || holdsColumnOf(others, u.entry)) {
			continue
		}
		switch text, ok := texts[u.entry]; {
		case word == "":
			add(u.entry, isRecorded, through(u.via), text)
		case !hasText(u.kind):
			if q.Column != "" && u.kind != "SYNONYM" && u.kind != "TABLE" && u.kind != "INDEX" {
				sentences = append(sentences, fmt.Sprintf("The %s %s.%s uses %s too, and which of its columns is not known.", strings.ToLower(u.kind), u.owner, u.name, of.name))
			}
		case ok && d.namesPart(u, of, text, q.Column):
			add(u.entry, isNamed, through(u.via), text)
		}
	}
	for e, text := range lostTexts {
		if on[e] == (entry{owner: of.owner, name: of.name}) && relation {
			continue
		}
		chains := names.Chains(text)
		if names.Mentions(chains, of.owner, of.name, e.owner == of.owner) && (word == "" || d.namesPart(user{entry: e}, of, text, q.Column)) {
			add(e, isNamed, "", text)
		}
	}
	return out, sentences, nil
}

func hasText(kind string) bool {
	return slices.Contains([]string{"VIEW", "MATERIALIZED VIEW", "FUNCTION", "PROCEDURE", "PACKAGE", "PACKAGE BODY", "TRIGGER", "TYPE", "TYPE BODY"}, kind)
}

// holdsColumnOf reports a table one of whose columns is listed for the use the table is recorded with.
func holdsColumnOf(listed []*dbselectv1.Dependency, table entry) bool {
	return slices.ContainsFunc(listed, func(dep *dbselectv1.Dependency) bool {
		return dep.GetObject().GetType() == "column" && dep.GetObject().GetSchema() == table.owner && dep.GetObject().GetTable() == table.name
	})
}

// namesPart reports a text, of an object that uses of, that names a column of it, or the package's routine asked of.
// Oracle writes out a view's SELECT * and keeps a materialized view's, which so names every column of what it names.
func (d dictionary) namesPart(u user, of subject, text, column string) bool {
	chains := names.Chains(text)
	if column == "" {
		return slices.ContainsFunc(chains, func(chain []sqlsplit.Name) bool {
			return slices.ContainsFunc(chain, func(n sqlsplit.Name) bool { return folded(n) == of.routine })
		})
	}
	if len(names.Columns(chains, []string{column})) > 0 {
		return u.kind != "MATERIALIZED VIEW" || u.via != "" || names.Mentions(chains, of.owner, of.name, u.owner == of.owner)
	}
	return u.kind == "MATERIALIZED VIEW" && star(text) && (u.via != "" || names.Mentions(chains, of.owner, of.name, u.owner == of.owner))
}

// star reports a query that selects every column, which COUNT(*) and a product do not.
func star(query string) bool {
	tokens := sqlsplit.Tokens(query, sqlsplit.Oracle)
	is := func(i int, texts ...string) bool {
		return i >= 0 && i < len(tokens) && slices.Contains(texts, strings.ToUpper(tokens[i].Text))
	}
	for i := range tokens {
		if is(i, "*") && is(i-1, "SELECT", "DISTINCT", "UNIQUE", "ALL", ",", ".") && is(i+1, "FROM", ",") {
			return true
		}
	}
	return false
}

// parts are what is on a relation: its keys, checks, indexes, triggers, and generated columns, and its log for
// materialized views.
func (d dictionary) parts(ctx context.Context, q engine.DependencyQuery) (*dbselectv1.RelationDetails, []*dbselectv1.Dependency, error) {
	schema, table := q.Object.GetSchema(), q.Object.GetName()
	rel, err := d.Relation(ctx, schema, table)
	if err != nil {
		return nil, nil, err
	}
	// The dictionary has a check's columns, so its text need not be read for them.
	bare := proto.CloneOf(rel)
	for _, c := range bare.GetConstraints() {
		if len(c.GetColumns()) > 0 {
			c.ClearCheck()
		}
	}
	out := names.Parts(bare, "")
	if slices.ContainsFunc(rel.GetColumns(), func(c *dbselectv1.ColumnDetails) bool { return c.GetGenerated() != "" }) {
		indexed, err := d.rows(ctx, indexColumnsSQL, 2, schema, table)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read the indexes' columns: %w", err)
		}
		columns := engine.ColumnsOf(rel)
		for _, dep := range out {
			for _, row := range indexed {
				if dep.GetObject().GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX && dep.GetObject().GetName() == row[0] &&
					slices.Contains(columns, row[1]) && !slices.Contains(dep.GetColumns(), row[1]) {
					dep.SetColumns(append(dep.GetColumns(), row[1]))
				}
			}
		}
	}
	if q.Column != "" {
		out = slices.DeleteFunc(out, func(dep *dbselectv1.Dependency) bool { return !slices.Contains(dep.GetColumns(), q.Column) })
		for _, dep := range out {
			if dep.GetObject().GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER {
				dep.SetEvidence(isNamed)
			}
		}
		return rel, out, nil
	}
	logs, err := d.rows(ctx, mviewLogsSQL, 1, schema, table)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the materialized view logs: %w", err)
	}
	for _, row := range logs {
		out = append(out, dbselectv1.Dependency_builder{Object: other("materialized view log", schema, table, row[0]), Evidence: isRecorded.Enum()}.Build())
	}
	return rel, out, nil
}

// fkey is one that points at a table, by the table's key.
type fkey struct {
	key string
	*dbselectv1.Dependency
}

func (d dictionary) foreignKeys(ctx context.Context, schema, table string) ([]fkey, error) {
	rows, err := d.rows(ctx, foreignKeysSQL, 7, schema, table)
	if err != nil {
		return nil, fmt.Errorf("failed to read the foreign keys that reference the table: %w", err)
	}
	var out []fkey
	for i := 0; i < len(rows); {
		row := rows[i]
		c := dbselectv1.Constraint_builder{
			Kind:             dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
			ReferencedSchema: proto.String(schema),
			ReferencedTable:  proto.String(table),
		}.Build()
		for ; i < len(rows) && slices.Equal(rows[i][:3], row[:3]); i++ {
			c.SetColumns(append(c.GetColumns(), rows[i][4]))
			c.SetReferencedColumns(append(c.GetReferencedColumns(), rows[i][5]))
		}
		onDelete := row[6]
		if onDelete == "NO ACTION" {
			onDelete = ""
		}
		out = append(out, fkey{row[3], engine.ForeignKeyDependent(row[0], row[1], row[2], c.GetReferencedColumns(), dialect.Constraint(c, onDelete))})
	}
	return out, nil
}

// referencing are the foreign keys that point at the relation, or at its column.
func (d dictionary) referencing(ctx context.Context, q engine.DependencyQuery) ([]*dbselectv1.Dependency, error) {
	keys, err := d.foreignKeys(ctx, q.Object.GetSchema(), q.Object.GetName())
	var out []*dbselectv1.Dependency
	for _, k := range keys {
		if q.Column == "" || slices.Contains(k.GetColumns(), q.Column) {
			out = append(out, k.Dependency)
		}
	}
	return out, err
}

// inColumns are the columns of a type, and the defaults and generated columns that name an object.
func (d dictionary) inColumns(ctx context.Context, of subject) ([]*dbselectv1.Dependency, error) {
	var out []*dbselectv1.Dependency
	if of.kind == "TYPE" {
		columns, err := d.rows(ctx, typedColumnsSQL, 3, of.owner, of.name)
		if err != nil {
			return nil, fmt.Errorf("failed to read the columns of the type: %w", err)
		}
		for _, row := range columns {
			if !recycled(row[1]) {
				out = append(out, dbselectv1.Dependency_builder{Object: other("column", row[0], row[1], row[2]), Evidence: isRecorded.Enum()}.Build())
			}
		}
	}
	if !slices.Contains([]string{"FUNCTION", "PACKAGE", "SEQUENCE", "TYPE"}, of.kind) {
		return out, nil
	}
	defaults, err := d.rows(ctx, defaultsSQL, 5, cmp.Or(of.routine, of.name))
	if err != nil {
		return nil, fmt.Errorf("failed to read the columns' defaults: %w", err)
	}
	for _, row := range defaults {
		owner, table, column, text := row[0], row[1], row[2], row[4]
		if !names.Mentions(names.Chains(text), of.owner, of.name, owner == of.owner) || of.routine != "" && !d.namesPart(user{}, of, text, "") {
			continue
		}
		o := other("default", owner, table, column)
		if row[3] == "YES" {
			o = engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN, owner, table, column)
		}
		out = append(out, dbselectv1.Dependency_builder{Object: o, Evidence: isNamed.Enum(), Source: proto.String(strings.TrimSpace(text))}.Build())
	}
	return out, nil
}

// keyUsers are the foreign keys that reference a key, and for an index the keys it enforces too.
func (d dictionary) keyUsers(ctx context.Context, q engine.DependencyQuery) ([]*dbselectv1.Dependency, error) {
	schema, table, name := q.Object.GetSchema(), q.Object.GetTable(), q.Object.GetName()
	rel, err := d.Relation(ctx, schema, table)
	if err != nil {
		return nil, err
	}
	var out []*dbselectv1.Dependency
	keys := []string{name}
	found := slices.ContainsFunc(rel.GetConstraints(), func(c *dbselectv1.Constraint) bool { return c.GetName() == name })
	if q.Object.GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX {
		found = slices.ContainsFunc(rel.GetIndexes(), func(i *dbselectv1.Index) bool { return i.GetName() == name })
		enforced, err := d.rows(ctx, keysOfIndexSQL, 1, schema, table, name)
		if err != nil {
			return nil, fmt.Errorf("failed to read the keys the index enforces: %w", err)
		}
		keys = nil
		for _, row := range enforced {
			keys = append(keys, row[0])
		}
		for _, dep := range names.Parts(rel, "") {
			if dep.GetObject().GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY && slices.Contains(keys, dep.GetObject().GetName()) {
				out = append(out, dep)
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: %s on %s.%s", engine.ErrRelationNotFound, name, schema, table)
	}
	foreign, err := d.foreignKeys(ctx, schema, table)
	for _, k := range foreign {
		if slices.Contains(keys, k.key) {
			out = append(out, k.Dependency)
		}
	}
	if q.Change.Drop {
		for _, dep := range out {
			dep.SetEffect(stops)
		}
	}
	return out, err
}

// proposed is what is to be done to a relation or its column, and what becomes of each dependent.
type proposed struct {
	engine.DependencyChange
	// rel is nil for an object that is none.
	rel    *dbselectv1.RelationDetails
	column string
}

// part is the effect on what is on a table, or points at one.
func (c proposed) part(dep *dbselectv1.Dependency, of *dbselectv1.DependencyObject) dbselectv1.DependencyEffect {
	o := dep.GetObject()
	own := c.rel != nil && o.GetSchema() == of.GetSchema() && o.GetTable() == of.GetName()
	var constraint *dbselectv1.Constraint
	for _, k := range c.rel.GetConstraints() {
		if own && k.GetName() == o.GetName() {
			constraint = k
		}
	}
	switch {
	case c.Drop && c.rel == nil:
		return breaks
	case c.Drop && c.column == "":
		// ORA-02449 is a foreign key of another table, a disabled one too.
		if !own {
			return stops
		}
		return goes
	case c.Drop:
		switch o.GetKind() {
		case dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN:
			return stops
		case dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER:
			return breaks
		case dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX:
			return goes
		}
		// ORA-12992 is a column a foreign key references, the table's own among them, and ORA-12991 one of several
		// that a constraint is of.
		if !slices.Contains(constraint.GetColumns(), c.column) || len(constraint.GetColumns()) > 1 {
			return stops
		}
		return goes
	case c.DataType != "" && c.rel != nil:
		return c.retyped(o, constraint)
	}
	return left
}

// retyped is the effect of the column's new type on what is on its table, or points at it.
func (c proposed) retyped(o *dbselectv1.DependencyObject, constraint *dbselectv1.Constraint) dbselectv1.DependencyEffect {
	from, to := c.types()
	when := func(refused bool) dbselectv1.DependencyEffect {
		if refused {
			return stops
		}
		return left
	}
	switch o.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN:
		return stops
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER:
		return unknown
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX:
		// One on an expression or in descending order refuses even a longer text, for its plain columns too.
		return when(slices.ContainsFunc(c.rel.GetIndexes(), func(i *dbselectv1.Index) bool {
			return i.GetName() == o.GetName() && strings.HasPrefix(i.GetMethod(), "function-based")
		}))
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY:
		return when(to == "TIMESTAMP WITH TIME ZONE" && from != to)
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY:
		return when(cmp.Or(national[from], from) != cmp.Or(national[to], to))
	}
	// Oracle keeps NOT NULL as a check, which refuses no type.
	notNull := notNullCheck.MatchString(constraint.GetCheck()) && slices.ContainsFunc(c.rel.GetColumns(), func(column *dbselectv1.ColumnDetails) bool {
		return column.GetName() == c.column && !column.GetNullable()
	})
	return when(!notNull && !checkTakes(from, to))
}

// user is the effect on what uses the object from outside it, and what else there is to say.
func (c proposed) user(kind string) (dbselectv1.DependencyEffect, string) {
	from, to := c.types()
	switch {
	case c.Drop && kind == "MATERIALIZED VIEW":
		return breaks, "keeps its rows, and can't be refreshed"
	case c.Drop && (hasText(kind) || kind == "SYNONYM" || kind == "PROPERTY GRAPH" || kind == "INDEX"):
		return breaks, ""
	case c.DataType != "" && kind == "MATERIALIZED VIEW":
		return unknown, "its own column keeps the present type"
	case c.DataType != "" && kind == "VIEW" && from == to, !c.Drop && c.DataType == "":
		return left, ""
	}
	return unknown, ""
}

// types are the column's present type and its new one, without their lengths.
func (c proposed) types() (from, to string) {
	for _, column := range c.rel.GetColumns() {
		if column.GetName() == c.column {
			from = baseType(column.GetDataType())
		}
	}
	return from, baseType(c.DataType)
}

var (
	lengths = regexp.MustCompile(`\([^)]*\)`)

	// spellings are the ANSI names of Oracle's types.
	spellings = map[string]string{
		"INT": "NUMBER", "INTEGER": "NUMBER", "SMALLINT": "NUMBER", "DEC": "NUMBER", "DECIMAL": "NUMBER", "NUMERIC": "NUMBER",
		"FLOAT": "NUMBER", "REAL": "NUMBER", "DOUBLE PRECISION": "NUMBER", "CHARACTER": "CHAR",
		"VARCHAR": "VARCHAR2", "CHARACTER VARYING": "VARCHAR2", "CHAR VARYING": "VARCHAR2",
		"NATIONAL CHARACTER": "NCHAR", "NATIONAL CHAR": "NCHAR",
		"NATIONAL CHARACTER VARYING": "NVARCHAR2", "NATIONAL CHAR VARYING": "NVARCHAR2", "NCHAR VARYING": "NVARCHAR2",
	}

	// national are the types a foreign key holds as the same as another, the key's column and its own compared.
	national = map[string]string{"NVARCHAR2": "VARCHAR2", "NCHAR": "CHAR"}
)

func baseType(dataType string) string {
	t := strings.Join(strings.Fields(lengths.ReplaceAllString(strings.ToUpper(dataType), " ")), " ")
	return cmp.Or(spellings[t], t)
}

// checkTakes reports a new type a check on the column lets it have, where ORA-01463 is the refusal, whatever the check.
func checkTakes(from, to string) bool {
	texts := []string{"CHAR", "NCHAR", "NVARCHAR2", "VARCHAR2"}
	times := []string{"TIMESTAMP", "TIMESTAMP WITH LOCAL TIME ZONE"}
	return from == to || slices.Contains(texts, from) && slices.Contains(texts, to) ||
		from == "DATE" && slices.Contains(times, to) || slices.Contains(times, from) && to == "DATE"
}

// use is an object another uses, by one of its parts, or by the synonym it is found through.
type use struct {
	entry
	by       string
	evidence dbselectv1.DependencyEvidence
}

func (d dictionary) uses(ctx context.Context, q engine.DependencyQuery) ([]*dbselectv1.Dependency, []string, error) {
	of, err := d.subject(ctx, q.Object)
	if err != nil {
		return nil, nil, err
	}
	maintained := map[string]bool{}
	accounts, err := d.rows(ctx, accountsSQL, 2)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the schemas: %w", err)
	}
	for _, row := range accounts {
		maintained[row[0]] = row[1] == "Y"
	}
	if of.kind == "TABLE" {
		out, err := d.tableUses(ctx, q, maintained)
		return out, nil, err
	}

	var (
		uses   []use
		unread []string
		body   bool
	)
	if of.kind == "SYNONYM" {
		uses = append(uses, use{entry: of.entry, evidence: isRecorded})
	}
	err = d.of(ctx, usesSQL, nil, []entry{of.entry}, func(_ string, rows *sql.Rows) error {
		row, err := scanNames(rows, 5)
		if err != nil || !slices.Contains(of.kinds, row[1]) {
			return err
		}
		body = body || row[1] == "PACKAGE BODY"
		// A body uses its package, and a materialized view its table.
		if of.kind != "TRIGGER" && row[2] == of.owner && row[3] == of.name {
			return nil
		}
		uses = append(uses, use{entry: entry{owner: row[2], name: row[3], kind: row[4]}, evidence: isRecorded})
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read what the object uses: %w", err)
	}
	if of.kind == "PACKAGE" && !body && !d.dba && of.owner != d.info.Username {
		unread = append(unread, fmt.Sprintf("Oracle shows %s no body of this package, so what one uses is not known.", d.info.Username))
	}
	if of.invalid && hasText(of.kind) {
		var halves []entry
		for _, kind := range of.kinds {
			if kind == of.kind || strings.HasSuffix(kind, " BODY") {
				halves = append(halves, entry{owner: of.owner, name: of.name, kind: kind})
			}
		}
		texts, hidden, err := d.texts(ctx, halves, "")
		if err != nil {
			return nil, nil, err
		}
		if len(texts) == 0 {
			unread = append(unread, d.unread(hidden)...)
		}
		for _, half := range halves {
			found, err := d.namesUsed(ctx, texts[half], of.owner, maintained, true)
			if err != nil {
				return nil, nil, err
			}
			// The source names the object itself.
			uses = append(uses, slices.DeleteFunc(found, func(u use) bool { return u.owner == of.owner && u.name == of.name })...)
		}
	}
	out, err := d.resolve(ctx, uses, maintained)
	return out, unread, err
}

// tableUses are the tables a table's foreign keys reference, and the routines, sequences, and types that its columns,
// defaults, generated columns, indexes, and triggers use.
func (d dictionary) tableUses(ctx context.Context, q engine.DependencyQuery, maintained map[string]bool) ([]*dbselectv1.Dependency, error) {
	schema, table := q.Object.GetSchema(), q.Object.GetName()
	rel, err := d.Relation(ctx, schema, table)
	if err != nil {
		return nil, err
	}
	var out []*dbselectv1.Dependency
	at := map[entry]int{}
	for _, c := range rel.GetConstraints() {
		if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY || q.Column != "" && !slices.Contains(c.GetColumns(), q.Column) {
			continue
		}
		to := entry{owner: c.GetReferencedSchema(), name: c.GetReferencedTable()}
		if i, ok := at[to]; ok {
			out[i].SetNote(out[i].GetNote() + " and " + c.GetName())
			for _, column := range c.GetReferencedColumns() {
				if !slices.Contains(out[i].GetColumns(), column) {
					out[i].SetColumns(append(out[i].GetColumns(), column))
				}
			}
			continue
		}
		at[to] = len(out)
		out = append(out, dbselectv1.Dependency_builder{
			Object:   engine.RelationObject(to.owner, to.name, dbselectv1.RelationKind_RELATION_KIND_TABLE),
			Columns:  c.GetReferencedColumns(),
			Evidence: isRecorded.Enum(),
			Note:     proto.String("by the foreign key " + c.GetName()),
		}.Build())
	}

	callers := []entry{{owner: schema, name: table, kind: "TABLE"}}
	types := map[string]bool{}
	var uses []use
	for _, c := range rel.GetColumns() {
		if q.Column != "" && c.GetName() != q.Column {
			continue
		}
		types[c.GetDataType()] = true
		by, text := "by the default of "+c.GetName(), c.GetDefaultValue()
		if c.GetGenerated() != "" {
			by, text = "by the generated column "+c.GetName(), c.GetGenerated()
		}
		// Oracle qualifies what a generated column calls, so a bare name there is a column.
		found, err := d.namesUsed(ctx, text, schema, maintained, c.GetGenerated() == "")
		if err != nil {
			return nil, err
		}
		for _, u := range found {
			u.by = by
			uses = append(uses, u)
		}
	}
	if q.Column == "" {
		rows, err := d.rows(ctx, callersOnSQL, 3, schema, table, schema, table)
		if err != nil {
			return nil, fmt.Errorf("failed to read the table's triggers and indexes: %w", err)
		}
		for _, row := range rows {
			callers = append(callers, entry{owner: row[0], name: row[1], kind: row[2]})
		}
	}
	err = d.of(ctx, usesSQL, nil, callers, func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 5)
		caller := entry{owner: owner, name: row[0], kind: row[1]}
		if err != nil || !slices.Contains(callers, caller) || q.Column != "" && !types[row[3]] {
			return err
		}
		u := use{entry: entry{owner: row[2], name: row[3], kind: row[4]}, evidence: isRecorded}
		if caller.kind != "TABLE" {
			u.by = "by the " + strings.ToLower(caller.kind) + " " + caller.name
		}
		uses = append(uses, u)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read what the table uses: %w", err)
	}
	found, err := d.resolve(ctx, uses, maintained)
	// What a trigger reads and writes is the trigger's own use, and not the table's.
	for _, dep := range found {
		if o := dep.GetObject(); !isRelation(o.GetKind()) && o.GetKind() != dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER {
			out = append(out, dep)
		}
	}
	return out, err
}

// namesUsed are the objects a text of owner's names, its unqualified names being owner's where bare is set. schemas
// are the database's.
func (d dictionary) namesUsed(ctx context.Context, text, owner string, schemas map[string]bool, bare bool) ([]use, error) {
	if text == "" {
		return nil, nil
	}
	var candidates []entry
	for _, chain := range names.Chains(text) {
		if bare {
			candidates = append(candidates, entry{owner: owner, name: folded(chain[0])})
		}
		if len(chain) > 1 {
			if _, ok := schemas[folded(chain[0])]; ok {
				candidates = append(candidates, entry{owner: folded(chain[0]), name: folded(chain[1])})
			}
		}
	}
	var out []use
	err := d.of(ctx, objectsSQL, nil, candidates, func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		if err == nil && (slices.Contains([]string{"TABLE", "SEQUENCE", "SYNONYM"}, row[1]) || hasText(row[1]) && row[1] != "TRIGGER") {
			out = append(out, use{entry: entry{owner: owner, name: row[0], kind: row[1]}.whole(), evidence: isNamed})
		}
		return err
	})
	if err != nil {
		err = fmt.Errorf("failed to look up the names in the text: %w", err)
	}
	return out, err
}

// resolve lists what is used, what a synonym stands for beside the synonym, without what is Oracle's own.
func (d dictionary) resolve(ctx context.Context, uses []use, maintained map[string]bool) ([]*dbselectv1.Dependency, error) {
	direct := map[entry]bool{}
	for _, u := range uses {
		direct[entry{owner: u.owner, name: u.name}] = true
	}
	foreign := map[entry]bool{}
	for from := 0; from < len(uses); {
		var synonyms []entry
		by := map[entry]use{}
		for ; from < len(uses); from++ {
			if u := uses[from]; u.kind == "SYNONYM" || u.kind == "" {
				synonyms = append(synonyms, u.entry)
				by[entry{owner: u.owner, name: u.name}] = u
			}
		}
		err := d.of(ctx, synonymTargetsSQL, nil, synonyms, func(owner string, rows *sql.Rows) error {
			row, err := scanNames(rows, 4)
			if err != nil {
				return err
			}
			synonym := entry{owner: owner, name: row[0]}
			to := entry{owner: row[1], name: row[2]}
			switch {
			case maintained[to.owner]:
				foreign[synonym] = true
			case row[3] == "" && !direct[to]:
				direct[to] = true
				uses = append(uses, use{entry: to, by: through(owner + "." + row[0]), evidence: by[synonym].evidence})
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("failed to read the synonyms: %w", err)
		}
	}
	// A synonym's target has no kind yet, and a table may be a materialized view's.
	var unsure []entry
	for _, u := range uses {
		if u.kind == "" || u.kind == "TABLE" {
			unsure = append(unsure, u.entry)
		}
	}
	kinds := map[entry]string{}
	err := d.of(ctx, objectsSQL, nil, unsure, func(owner string, rows *sql.Rows) error {
		row, err := scanNames(rows, 3)
		if e := (entry{owner: owner, name: row[0]}); err == nil && row[1] != "INDEX" && row[1] != "TRIGGER" && (kinds[e] == "" || row[1] == "MATERIALIZED VIEW") {
			kinds[e] = entry{kind: row[1]}.whole().kind
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to look up what the synonyms stand for: %w", err)
	}
	var out []*dbselectv1.Dependency
	for _, u := range uses {
		at := entry{owner: u.owner, name: u.name}
		if u.kind == "" || u.kind == "TABLE" {
			u.kind = cmp.Or(kinds[at], u.kind)
		}
		if u.kind == "" || maintained[u.owner] || foreign[at] || recycled(u.name) {
			continue
		}
		out = append(out, dbselectv1.Dependency_builder{Object: objectOf(u.entry, entry{}), Evidence: u.evidence.Enum(), Note: proto.String(u.by)}.Build())
	}
	return out, nil
}
