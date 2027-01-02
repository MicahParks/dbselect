package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.DependencyReader = (*PostgreSQL)(nil)

const notSeen = "On PostgreSQL a PL/pgSQL body is read as text, never recorded, and one written in C is not read. A name in a body without its schema is whatever search_path finds as it runs, so one may be missed here or wrong."

// The catalogs a dependency is told by. An oid is unique only within one, so an address is both.
const (
	classRelation   = "pg_class"
	classRule       = "pg_rewrite"
	classConstraint = "pg_constraint"
	classTrigger    = "pg_trigger"
	classRoutine    = "pg_proc"
	classDefault    = "pg_attrdef"
	classType       = "pg_type"
)

// address is an object as pg_depend names it: sub is a column, or zero for the whole.
type address struct {
	class string
	oid   uint32
	sub   int
}

// edge is a row of pg_depend: from needs to.
type edge struct {
	from, to address
	kind     string
}

// goes reports an edge by which from is dropped along with to, where a normal one refuses the drop.
func (e edge) goes() bool { return e.kind != "n" }

// dependentsSQL is what depends on the addresses in $1, $2, and $3; dependenciesSQL is what they depend on. An
// address with no column stands for every one.
const (
	addressesSQL = `
SELECT DISTINCT d.classid::pg_catalog.regclass::text, d.objid, d.objsubid, d.refclassid::pg_catalog.regclass::text, d.refobjid, d.refobjsubid, d.deptype::text
FROM ROWS FROM (pg_catalog.unnest($1::text::text[]), pg_catalog.unnest($2::text::oid[]), pg_catalog.unnest($3::text::int[])) a(class, oid, sub)
JOIN pg_catalog.pg_depend d ON `
	dependentsSQL   = addressesSQL + `d.refclassid = ('pg_catalog.' || a.class)::pg_catalog.regclass AND d.refobjid = a.oid AND (a.sub = 0 OR d.refobjsubid = a.sub)`
	dependenciesSQL = addressesSQL + `d.classid = ('pg_catalog.' || a.class)::pg_catalog.regclass AND d.objid = a.oid AND (a.sub = 0 OR d.objsubid = a.sub)`
)

// arrays are addresses as text array literals, which a pooled connection types as it does a direct one.
func arrays(addresses []address) []any {
	classes, oids, subs := make([]string, len(addresses)), make([]string, len(addresses)), make([]string, len(addresses))
	for i, a := range addresses {
		classes[i], oids[i], subs[i] = a.class, strconv.FormatUint(uint64(a.oid), 10), strconv.Itoa(a.sub)
	}
	list := func(s []string) string { return "{" + strings.Join(s, ",") + "}" }
	return []any{list(classes), list(oids), list(subs)}
}

func (d *DB) edges(ctx context.Context, sql string, of []address) ([]edge, error) {
	if len(of) == 0 {
		return nil, nil
	}
	rows, err := d.pool.Query(ctx, sql, arrays(of)...)
	if err != nil {
		return nil, fmt.Errorf("failed to read pg_depend: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (edge, error) {
		var e edge
		err := row.Scan(&e.from.class, &e.from.oid, &e.from.sub, &e.to.class, &e.to.oid, &e.to.sub, &e.kind)
		e.from.class, e.to.class = strings.TrimPrefix(e.from.class, "pg_catalog."), strings.TrimPrefix(e.to.class, "pg_catalog.")
		return e, err
	})
}

// described is an address as the customer names it. word is the kind the catalog gives it: a relkind, a contype, or
// what pg_identify_object calls it; on is the table it is on.
type described struct {
	address
	word, schema, table, name, id, source string
	on                                    uint32
	// column is the column of on that a default or a generated column is.
	column int
}

// describeSQL describes addresses. An index that stands for a constraint, a TOAST table, and an internal trigger are
// left out, and so is a NOT NULL constraint, which PostgreSQL keeps as one from 18 on.
const describeSQL = `
SELECT a.class, a.oid, a.sub, o.word, o.schema, o.tbl, o.name, o.id, o.source, o.onto, o.col
FROM ROWS FROM (pg_catalog.unnest($1::text::text[]), pg_catalog.unnest($2::text::oid[]), pg_catalog.unnest($3::text::int[])) a(class, oid, sub)
CROSS JOIN LATERAL (
  SELECT CASE WHEN a.sub > 0 AND c.relkind NOT IN ('v', 'm') THEN CASE WHEN att.attgenerated <> '' THEN 'generated' ELSE 'column' END ELSE c.relkind::text END,
         n.nspname::text, CASE WHEN c.relkind IN ('i', 'I') THEN ic.relname::text WHEN a.sub > 0 AND c.relkind NOT IN ('v', 'm') THEN c.relname::text ELSE '' END,
         CASE WHEN a.sub > 0 AND c.relkind NOT IN ('v', 'm') THEN att.attname::text ELSE c.relname::text END, '',
         CASE WHEN c.relkind IN ('i', 'I') THEN pg_catalog.pg_get_indexdef(c.oid)
              WHEN a.sub > 0 AND att.attgenerated <> '' THEN COALESCE(pg_catalog.pg_get_expr(ad.adbin, ad.adrelid), '') ELSE '' END,
         COALESCE(i.indrelid, c.oid), a.sub
  FROM pg_catalog.pg_class c
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN pg_catalog.pg_index i ON i.indexrelid = c.oid
  LEFT JOIN pg_catalog.pg_class ic ON ic.oid = i.indrelid
  LEFT JOIN pg_catalog.pg_attribute att ON att.attrelid = c.oid AND att.attnum = a.sub AND a.sub > 0
  LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid = c.oid AND ad.adnum = a.sub AND a.sub > 0
  WHERE a.class = 'pg_class' AND c.oid = a.oid AND 't' NOT IN (c.relkind, COALESCE(ic.relkind, 'r'))
    AND NOT EXISTS (SELECT FROM pg_catalog.pg_constraint con WHERE con.conindid = c.oid AND con.contype IN ('p', 'u', 'x') AND c.relkind IN ('i', 'I'))
  UNION ALL
  SELECT CASE WHEN r.rulename = '_RETURN' THEN c.relkind::text ELSE 'rule' END, n.nspname, CASE WHEN r.rulename = '_RETURN' THEN '' ELSE c.relname END,
         CASE WHEN r.rulename = '_RETURN' THEN c.relname ELSE r.rulename END, '',
         CASE WHEN r.rulename = '_RETURN' THEN '' ELSE pg_catalog.pg_get_ruledef(r.oid) END, c.oid, 0
  FROM pg_catalog.pg_rewrite r JOIN pg_catalog.pg_class c ON c.oid = r.ev_class JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE a.class = 'pg_rewrite' AND r.oid = a.oid
  UNION ALL
  SELECT con.contype::text, n.nspname, c.relname, con.conname, '', pg_catalog.pg_get_constraintdef(con.oid), c.oid, 0
  FROM pg_catalog.pg_constraint con JOIN pg_catalog.pg_class c ON c.oid = con.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE a.class = 'pg_constraint' AND con.oid = a.oid AND con.contype IN ('p', 'u', 'x', 'c', 'f')
  UNION ALL
  SELECT 'trigger', n.nspname, c.relname, t.tgname, '', pg_catalog.pg_get_triggerdef(t.oid), c.oid, 0
  FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE a.class = 'pg_trigger' AND t.oid = a.oid AND NOT t.tgisinternal
  UNION ALL
  SELECT CASE p.prokind WHEN 'p' THEN 'procedure' ELSE 'function' END, n.nspname, '', p.proname, ` + routineIDSQL + `, '', 0, 0
  FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
  WHERE a.class = 'pg_proc' AND p.oid = a.oid
  UNION ALL
  SELECT CASE WHEN att.attgenerated <> '' THEN 'generated' ELSE 'default' END, n.nspname, c.relname, att.attname, '',
         COALESCE(pg_catalog.pg_get_expr(ad.adbin, ad.adrelid), ''), c.oid, ad.adnum
  FROM pg_catalog.pg_attrdef ad JOIN pg_catalog.pg_class c ON c.oid = ad.adrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_catalog.pg_attribute att ON att.attrelid = ad.adrelid AND att.attnum = ad.adnum
  WHERE a.class = 'pg_attrdef' AND ad.oid = a.oid
  UNION ALL
  SELECT 'policy', n.nspname, c.relname, pol.polname, '',
         pg_catalog.concat_ws(E'\n', 'USING (' || pg_catalog.pg_get_expr(pol.polqual, pol.polrelid) || ')', 'WITH CHECK (' || pg_catalog.pg_get_expr(pol.polwithcheck, pol.polrelid) || ')'), c.oid, 0
  FROM pg_catalog.pg_policy pol JOIN pg_catalog.pg_class c ON c.oid = pol.polrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE a.class = 'pg_policy' AND pol.oid = a.oid
  UNION ALL
  SELECT 'type', n.nspname, '', t.typname, '', '', 0, 0
  FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
  WHERE a.class = 'pg_type' AND t.oid = a.oid AND t.typrelid = 0 AND t.typtype <> 'm'
    AND NOT EXISTS (SELECT FROM pg_catalog.pg_type e WHERE e.typarray = t.oid)
  UNION ALL
  SELECT i.type, COALESCE(i.schema, ''), '', COALESCE(i.name, i.identity), '', '', 0, 0
  FROM pg_catalog.pg_identify_object(('pg_catalog.' || a.class)::pg_catalog.regclass, a.oid, a.sub) i
  WHERE a.class NOT IN ('pg_class', 'pg_rewrite', 'pg_constraint', 'pg_trigger', 'pg_proc', 'pg_attrdef', 'pg_policy', 'pg_type')
) o(word, schema, tbl, name, id, source, onto, col)`

func describeObjects(ctx context.Context, q queryer, of []address) (map[address]described, error) {
	out := map[address]described{}
	if len(of) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, describeSQL, arrays(of)...)
	if err != nil {
		return nil, fmt.Errorf("failed to name what depends: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var o described
		if err := rows.Scan(&o.class, &o.oid, &o.sub, &o.word, &o.schema, &o.table, &o.name, &o.id, &o.source, &o.on, &o.column); err != nil {
			return nil, fmt.Errorf("failed to name what depends: %w", err)
		}
		out[o.address] = o
	}
	return out, rows.Err()
}

// dependencyWords are the kinds describeSQL's words are.
var dependencyWords = map[string]dbselectv1.DependencyKind{
	"r": dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, "p table": dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, "f table": dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE,
	"v": dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW, "m": dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW,
	"i": dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX, "I": dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX,
	"S": dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE, "c table": dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE, "type": dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE,
	"p": dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY, "u": dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY,
	"c": dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK, "f": dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY,
	"trigger": dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER, "generated": dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN,
	"function": dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION, "procedure": dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE,
}

// object is o as a dependency names it.
func (o described) object() *dbselectv1.DependencyObject {
	word := o.word
	if o.class == classRelation && slices.Contains([]string{"p", "f", "c"}, word) {
		word += " table"
	}
	if o.class == classConstraint && word == "x" {
		word = "exclusion constraint"
	}
	kind, ok := dependencyWords[word]
	if !ok {
		kind = dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER
	} else {
		word = ""
	}
	return dbselectv1.DependencyObject_builder{
		Kind: kind.Enum(), Schema: proto.String(o.schema), Table: proto.String(o.table), Name: proto.String(o.name), Id: proto.String(o.id), Type: proto.String(word),
	}.Build()
}

// find is where an object is, the oid of the table a column is of among it: ErrRelationNotFound where there is none.
func (d *DB) find(ctx context.Context, q engine.DependencyQuery) (address, error) {
	o := q.Object
	at := address{class: classRelation}
	sql := `SELECT c.oid, COALESCE((SELECT a.attnum FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid AND a.attname = $3 AND a.attnum > 0 AND NOT a.attisdropped), 0)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2`
	args := []any{o.GetSchema(), o.GetName(), q.Column}
	on := func(class, table, name string) {
		at.class = class
		sql = `SELECT x.oid, 0 FROM pg_catalog.` + class + ` x JOIN pg_catalog.pg_class c ON c.oid = x.` + table + ` JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2 AND x.` + name + ` = $3`
		args = []any{o.GetSchema(), o.GetTable(), o.GetName()}
	}
	missing := engine.ErrRelationNotFound
	switch o.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW, dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW,
		dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX, dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE:
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY, dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY, dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK:
		on(classConstraint, "conrelid", "conname")
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER:
		on(classTrigger, "tgrelid", "tgname")
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION, dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE:
		at.class, missing = classRoutine, engine.ErrRoutineNotFound
		sql = `SELECT p.oid, 0 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1 AND ` + routineIDSQL + ` = $2`
		args = []any{o.GetSchema(), o.GetId()}
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE:
		at.class = classType
		sql = `SELECT t.oid, 0 FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace WHERE n.nspname = $1 AND t.typname = $2`
		args = []any{o.GetSchema(), o.GetName()}
	default:
		return at, fmt.Errorf("%w a list for this kind of object", engine.ErrUnsupported)
	}
	err := d.pool.QueryRow(ctx, sql, args...).Scan(&at.oid, &at.sub)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && q.Column != "" && at.sub == 0 {
		return at, fmt.Errorf("%w: %s.%s", missing, o.GetSchema(), strings.Trim(o.GetName()+"."+q.Column, "."))
	}
	return at, err
}

func (d *PostgreSQL) Dependencies(ctx context.Context, q engine.DependencyQuery) (*dbselectv1.DependencyLevel, error) {
	at, err := d.find(ctx, q)
	if err != nil {
		return nil, err
	}
	level := dbselectv1.DependencyLevel_builder{NotSeen: proto.String(notSeen)}.Build()
	if q.Direction == dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES {
		uses, err := d.uses(ctx, q.Object, at)
		level.SetDependencies(uses)
		return level, err
	}
	used, err := d.usedBy(ctx, q, at)
	if err != nil {
		return nil, err
	}
	named, err := d.namedIn(ctx, q, at)
	level.SetDependencies(append(used, named...))
	return level, err
}

// usedBy is what pg_depend records of at. A drop is followed on through what goes with it, since what needs one of
// those stops the drop too.
func (d *DB) usedBy(ctx context.Context, q engine.DependencyQuery, at address) ([]*dbselectv1.Dependency, error) {
	going := map[address]bool{at: true}
	columns := map[address]map[int]bool{}
	// through is what an object further on than at's own dependents needs.
	through := map[address]address{}
	var found []address
	seen := map[address]bool{}
	next := []address{at}
	if at.class == classRelation && at.sub > 0 && q.Change != (engine.DependencyChange{}) {
		heirs, err := d.heirs(ctx, at.oid, q.Column)
		if err != nil {
			return nil, err
		}
		for _, h := range heirs {
			going[h] = true
			next = append(next, h)
		}
	}
	for len(next) > 0 {
		edges, err := d.edges(ctx, dependentsSQL, next)
		if err != nil {
			return nil, err
		}
		next = nil
		for _, e := range edges {
			// A partition key's column needs its table, so that it is not dropped alone.
			if e.from == at || e.from.class == at.class && e.from.oid == at.oid && at.sub == 0 && (e.from.sub == 0 || e.to.sub == 0) {
				continue
			}
			if !seen[e.from] {
				seen[e.from], columns[e.from] = true, map[int]bool{}
				found = append(found, e.from)
			}
			if e.to.class == at.class && e.to.oid == at.oid {
				if e.to.sub > 0 {
					columns[e.from][e.to.sub] = true
				}
				delete(through, e.from)
			} else if _, ok := through[e.from]; !ok && len(columns[e.from]) == 0 {
				through[e.from] = e.to
			}
			// Without a drop, only what is one with the object is followed: a table's row type, a key's index.
			if e.goes() && (q.Change.Drop || e.kind == "i") && !going[e.from] {
				going[e.from] = true
				next = append(next, e.from)
			}
		}
	}
	if whole := (address{class: at.class, oid: at.oid}); at.class == classRelation && at.sub > 0 && !seen[whole] {
		keyed, err := d.partitionedBy(ctx, at)
		if err != nil {
			return nil, err
		}
		if keyed {
			found, columns[whole] = append(found, whole), map[int]bool{at.sub: true}
		}
	}
	described, err := describeObjects(ctx, d.pool, found)
	if err != nil {
		return nil, err
	}
	names, err := d.columnNames(ctx, at.oid)
	if err != nil {
		return nil, err
	}
	var out []*dbselectv1.Dependency
	for _, a := range found {
		o, ok := described[a]
		own := o.on == at.oid && at.class == classRelation
		// A view's own query, a table's own default, and a generated column's hold on itself are not users.
		itself := a.class == classDefault && (o.word == "default" || len(columns[a]) == 1 && columns[a][o.column])
		if !ok || own && (itself || a.class == classRule && o.word != "rule") {
			continue
		}
		whole := at.class == classRelation && a == address{class: at.class, oid: at.oid}
		dep := dbselectv1.Dependency_builder{Object: o.object(), Evidence: dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED.Enum(), Source: proto.String(o.source)}.Build()
		for _, sub := range slices.Sorted(keysOf(columns[a])) {
			if names[sub] == "" || own && o.word == "generated" && sub == o.column {
				continue
			}
			dep.SetColumns(append(dep.GetColumns(), names[sub]))
		}
		if whole {
			// A partitioned table is one with the columns of its key.
			dep.SetObject(dbselectv1.DependencyObject_builder{Kind: dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER.Enum(), Type: proto.String("partition key"), Schema: proto.String(o.schema), Table: proto.String(o.name), Name: proto.String(o.name)}.Build())
		}
		switch {
		case q.Change.Drop && going[a] && !whole:
			dep.SetEffect(dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_GOES)
		case q.Change.Drop:
			dep.SetEffect(dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS)
		case q.Change.DataType != "" && refusesType(a, o):
			dep.SetEffect(dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS)
		}
		if via, ok := through[a]; ok && via.class != classType && via.class != classRule {
			if of, ok := described[via]; ok {
				dep.SetNote("through " + dotted(of.schema, of.table, of.name))
			}
		}
		out = append(out, dep)
	}
	if q.Change.DataType != "" {
		return out, d.keysRetyped(ctx, at, q.Change.DataType, out)
	}
	return out, nil
}

// partitionedBy reports a column its table is partitioned by, which pg_depend records the other way round.
func (d *DB) partitionedBy(ctx context.Context, at address) (bool, error) {
	var keyed bool
	err := d.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_catalog.pg_partitioned_table p WHERE p.partrelid = $1 AND $2::int = ANY (p.partattrs::pg_catalog.int2[]))", at.oid, at.sub).Scan(&keyed)
	if err != nil {
		return false, fmt.Errorf("failed to read the partition key: %w", err)
	}
	return keyed, nil
}

// heirs are the column in the tables that inherit it, a partition's among them: what is done to it is done to theirs.
func (d *DB) heirs(ctx context.Context, oid uint32, column string) ([]address, error) {
	rows, err := d.pool.Query(ctx, `
WITH RECURSIVE tree(oid) AS (
  SELECT i.inhrelid FROM pg_catalog.pg_inherits i WHERE i.inhparent = $1
  UNION SELECT i.inhrelid FROM tree JOIN pg_catalog.pg_inherits i ON i.inhparent = tree.oid)
SELECT a.attrelid, a.attnum FROM tree JOIN pg_catalog.pg_attribute a ON a.attrelid = tree.oid WHERE a.attname = $2 AND NOT a.attisdropped`, oid, column)
	if err != nil {
		return nil, fmt.Errorf("failed to read the tables that inherit the column: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (address, error) {
		a := address{class: classRelation}
		return a, row.Scan(&a.oid, &a.sub)
	})
}

func dotted(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), ".")
}

func keysOf[K comparable, V any](m map[K]V) func(yield func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// refusesType reports what ALTER COLUMN TYPE refuses a column for. It makes an index, a key, a check, and a statistics
// object again itself.
func refusesType(a address, o described) bool {
	switch a.class {
	case classRule, classTrigger, classRoutine, "pg_policy", "pg_publication_rel":
		return true
	case classDefault:
		return o.word == "generated"
	case classRelation:
		return o.word == "generated" || a.sub == 0 && o.word == "p"
	}
	return false
}

// keysRetypedSQL is the foreign keys on either side of the column whose two columns PostgreSQL could not compare with
// the one's type $3: no equality of the two types, and no implicit cast to the other's.
const keysRetypedSQL = `
WITH t AS (SELECT pg_catalog.to_regtype($3)::oid AS oid)
SELECT con.conname
FROM pg_catalog.pg_constraint con CROSS JOIN t
CROSS JOIN LATERAL ROWS FROM (pg_catalog.unnest(con.conkey), pg_catalog.unnest(con.confkey)) k(mine, theirs)
JOIN pg_catalog.pg_attribute f ON f.attrelid = con.conrelid AND f.attnum = k.mine
JOIN pg_catalog.pg_attribute p ON p.attrelid = con.confrelid AND p.attnum = k.theirs
CROSS JOIN LATERAL (SELECT CASE WHEN con.conrelid = $1 AND k.mine = $2 THEN t.oid ELSE f.atttypid END AS fk,
                           CASE WHEN con.confrelid = $1 AND k.theirs = $2 THEN t.oid ELSE p.atttypid END AS pk) n
WHERE con.contype = 'f' AND (con.conrelid = $1 AND k.mine = $2 OR con.confrelid = $1 AND k.theirs = $2)
  AND t.oid IS NOT NULL AND n.fk <> n.pk
  AND NOT EXISTS (SELECT FROM pg_catalog.pg_operator o WHERE o.oprname = '=' AND o.oprleft = n.pk AND o.oprright = n.fk)
  AND NOT EXISTS (SELECT FROM pg_catalog.pg_cast c WHERE c.castsource = n.fk AND c.casttarget = n.pk AND c.castcontext = 'i')`

// keysRetyped marks the foreign keys a new type breaks.
func (d *DB) keysRetyped(ctx context.Context, at address, dataType string, among []*dbselectv1.Dependency) error {
	rows, err := d.pool.Query(ctx, keysRetypedSQL, at.oid, at.sub, dataType)
	if err != nil {
		return fmt.Errorf("failed to read the keys' types: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		// A type PostgreSQL cannot read is refused when the change is applied, with its own message.
		if d.Describe(err) != nil {
			return nil
		}
		return err
	}
	for _, dep := range among {
		if dep.GetObject().GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY && slices.Contains(names, dep.GetObject().GetName()) {
			dep.SetEffect(dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS)
			dep.SetNote("its two columns could not be compared")
		}
	}
	return nil
}

// columnNames are a relation's columns by number.
func (d *DB) columnNames(ctx context.Context, oid uint32) (map[int]string, error) {
	rows, err := d.pool.Query(ctx, "SELECT attnum, attname FROM pg_catalog.pg_attribute WHERE attrelid = $1 AND attnum > 0 AND NOT attisdropped", oid)
	if err != nil {
		return nil, fmt.Errorf("failed to read the columns: %w", err)
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var number int
		var name string
		if err := rows.Scan(&number, &name); err != nil {
			return nil, err
		}
		out[number] = name
	}
	return out, rows.Err()
}

// scan finds names in text: a bare one is folded to lower case.
var scan = engine.NameScan{Syntax: sqlsplit.PostgreSQL, Same: func(n sqlsplit.Name, want string) bool {
	return n.Text == want && n.Quoted || !n.Quoted && strings.ToLower(n.Text) == want
}}

// routinePathSQL is the search_path the routine p sets for itself, NULL where the caller's stands.
const routinePathSQL = `(SELECT pg_catalog.substr(s.s, pg_catalog.length('search_path=') + 1) FROM pg_catalog.unnest(p.proconfig) s(s) WHERE s.s LIKE 'search\_path=%')`

// bodiesSQL is the routines whose body is text that holds $1, or that a trigger on $2 runs: a BEGIN ATOMIC body's
// names are recorded. $3 is a text the body must hold too.
const bodiesSQL = `
SELECT n.nspname, p.proname, ` + routineIDSQL + `, p.prokind::text, p.prosrc, ` + routinePathSQL + `,
       EXISTS (SELECT FROM pg_catalog.pg_trigger t WHERE t.tgfoid = p.oid AND t.tgrelid = $2)
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
JOIN pg_catalog.pg_language l ON l.oid = p.prolang
WHERE l.lanname NOT IN ('c', 'internal') AND p.prosqlbody IS NULL AND n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND (pg_catalog.strpos(pg_catalog.lower(p.prosrc), pg_catalog.lower($1)) > 0 OR $3 <> '' AND EXISTS (SELECT FROM pg_catalog.pg_trigger t WHERE t.tgfoid = p.oid AND t.tgrelid = $2))
  AND pg_catalog.strpos(pg_catalog.lower(p.prosrc), pg_catalog.lower($3)) > 0
  AND NOT EXISTS (SELECT FROM pg_catalog.pg_depend e WHERE e.classid = 'pg_catalog.pg_proc'::pg_catalog.regclass AND e.objid = p.oid AND e.deptype = 'e')`

// namedIn is the routines whose text names the object, which PostgreSQL records nothing of. A trigger's function
// reads the table's columns through NEW and OLD, so its body needs only the column's name.
func (d *DB) namedIn(ctx context.Context, q engine.DependencyQuery, at address) ([]*dbselectv1.Dependency, error) {
	switch at.class {
	case classRelation, classRoutine:
	default:
		return nil, nil
	}
	if q.Object.GetTable() != "" {
		return nil, nil
	}
	names, err := d.columnNames(ctx, at.oid)
	if at.class != classRelation {
		names = nil
	}
	if err != nil {
		return nil, err
	}
	holders, err := d.holders(ctx, at.class, q.Object.GetName())
	if err != nil {
		return nil, err
	}
	rows, err := d.pool.Query(ctx, bodiesSQL, q.Object.GetName(), at.oid, q.Column)
	if err != nil {
		return nil, fmt.Errorf("failed to read the routines' bodies: %w", err)
	}
	defer rows.Close()
	// loose are the texts whose unqualified names the caller's search_path decides, where no schema nearer has the name.
	var texts, loose []engine.Text
	for rows.Next() {
		var schema, name, id, prokind, body string
		var path *string
		var triggers bool
		if err := rows.Scan(&schema, &name, &id, &prokind, &body, &path, &triggers); err != nil {
			return nil, err
		}
		reaches := d.reaches(schema, path)
		t := engine.Text{Object: engine.RoutineObject(schema, name, id, prokinds[prokind]), Text: body, Bare: reaches}
		if triggers && q.Column != "" {
			t.On.Schema, t.On.Name = q.Object.GetSchema(), q.Object.GetName()
		}
		texts = append(texts, t)
		if path == nil && !slices.Contains(holders, "pg_catalog") && !reaches(q.Object.GetSchema()) && !slices.ContainsFunc(holders, reaches) {
			t.Bare = func(string) bool { return true }
			loose = append(loose, t)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var columns []string
	for _, number := range slices.Sorted(keysOf(names)) {
		columns = append(columns, names[number])
	}
	out := scan.NamedIn(texts, q.Object, columns, q.Column)
	for _, dep := range out {
		switch {
		case q.Change.Drop:
			dep.SetEffect(dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_BREAKS)
		case q.Change.DataType != "":
			dep.SetEffect(dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNKNOWN)
		}
	}
	sure := map[string]bool{}
	for _, dep := range out {
		sure[engine.DependencyKey(dep.GetObject())] = true
	}
	for _, dep := range scan.NamedIn(loose, q.Object, columns, q.Column) {
		if sure[engine.DependencyKey(dep.GetObject())] {
			continue
		}
		dep.SetNote("names it without its schema, so search_path decides what it means")
		if q.Change != (engine.DependencyChange{}) {
			dep.SetEffect(dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNKNOWN)
		}
		out = append(out, dep)
	}
	return out, nil
}

// holders are the schemas that have a relation, or a routine, of that name. PostgreSQL looks in pg_catalog before any
// search_path names.
func (d *DB) holders(ctx context.Context, class, name string) ([]string, error) {
	sql := "SELECT DISTINCT n.nspname::text FROM pg_catalog.pg_class x JOIN pg_catalog.pg_namespace n ON n.oid = x.relnamespace WHERE x.relname = $1"
	if class == classRoutine {
		sql = "SELECT DISTINCT n.nspname::text FROM pg_catalog.pg_proc x JOIN pg_catalog.pg_namespace n ON n.oid = x.pronamespace WHERE x.proname = $1"
	}
	rows, err := d.pool.Query(ctx, sql, name)
	if err != nil {
		return nil, fmt.Errorf("failed to read the schemas that have the name: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// reaches is the schemas a routine's unqualified names may be of: those of the search_path it sets, or else its own and
// the default one.
func (d *DB) reaches(own string, path *string) func(string) bool {
	schemas := []string{own, cmp.Or(d.info.DefaultSchema, "public")}
	if path != nil {
		schemas = nil
		for _, chain := range scan.Chains(*path) {
			name := chain[0].Text
			if !chain[0].Quoted {
				name = strings.ToLower(name)
			}
			schemas = append(schemas, name)
		}
	}
	return func(schema string) bool { return slices.Contains(schemas, schema) }
}

// partsSQL is what a table is made of that may use something: its constraints, defaults, indexes, triggers, policies,
// and rules.
const partsSQL = `
SELECT 'pg_constraint', oid FROM pg_catalog.pg_constraint WHERE conrelid = $1
UNION ALL SELECT 'pg_attrdef', oid FROM pg_catalog.pg_attrdef WHERE adrelid = $1
UNION ALL SELECT 'pg_class', indexrelid FROM pg_catalog.pg_index WHERE indrelid = $1
UNION ALL SELECT 'pg_trigger', oid FROM pg_catalog.pg_trigger WHERE tgrelid = $1 AND NOT tgisinternal
UNION ALL SELECT 'pg_policy', oid FROM pg_catalog.pg_policy WHERE polrelid = $1
UNION ALL SELECT 'pg_rewrite', oid FROM pg_catalog.pg_rewrite WHERE ev_class = $1`

// uses is what an object uses: pg_depend's rows of it and of its parts, and for a routine whose body is text, the
// names in it.
func (d *DB) uses(ctx context.Context, object *dbselectv1.DependencyObject, at address) ([]*dbselectv1.Dependency, error) {
	of := []address{at}
	if at.class == classRelation {
		rows, err := d.pool.Query(ctx, partsSQL, at.oid)
		if err != nil {
			return nil, fmt.Errorf("failed to read the table's parts: %w", err)
		}
		parts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (address, error) {
			var a address
			return a, row.Scan(&a.class, &a.oid)
		})
		if err != nil {
			return nil, err
		}
		of = append(of, parts...)
	}
	edges, err := d.edges(ctx, dependenciesSQL, of)
	if err != nil {
		return nil, err
	}
	own := map[address]bool{}
	for _, a := range of {
		own[a] = true
	}
	// by is the part of the object that uses each thing.
	by := map[address][]address{}
	columns := map[address][]int{}
	var used []address
	for _, e := range edges {
		to := address{class: e.to.class, oid: e.to.oid}
		if own[to] || e.kind == "e" || slices.Contains([]string{"pg_namespace", "pg_language", "pg_extension", "pg_opclass", "pg_operator", "pg_collation", "pg_opfamily", "pg_am"}, to.class) {
			continue
		}
		if _, ok := by[to]; !ok {
			used = append(used, to)
		}
		by[to] = append(by[to], e.from)
		if e.to.sub > 0 && !slices.Contains(columns[to], e.to.sub) {
			columns[to] = append(columns[to], e.to.sub)
		}
	}
	described, err := describeObjects(ctx, d.pool, append(slices.Clone(used), of...))
	if err != nil {
		return nil, err
	}
	var out []*dbselectv1.Dependency
	for _, a := range used {
		o, ok := described[a]
		if !ok || o.word == "i" || o.word == "I" || a.class == classConstraint {
			continue
		}
		dep := dbselectv1.Dependency_builder{Object: o.object(), Evidence: dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED.Enum()}.Build()
		if len(columns[a]) > 0 {
			names, err := d.columnNames(ctx, a.oid)
			if err != nil {
				return nil, err
			}
			for _, sub := range slices.Sorted(slices.Values(columns[a])) {
				if names[sub] != "" {
					dep.SetColumns(append(dep.GetColumns(), names[sub]))
				}
			}
		}
		dep.SetNote(byPart(by[a], described, object))
		out = append(out, dep)
	}
	if at.class != classRoutine {
		return out, nil
	}
	named, err := d.namesOf(ctx, object, at)
	return append(out, named...), err
}

// byPart says which part of a table uses a thing: "by the foreign key orders_customer_fk".
func byPart(parts []address, described map[address]described, of *dbselectv1.DependencyObject) string {
	if of.GetKind() != dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE {
		return ""
	}
	words := map[string]string{"f": "the foreign key", "c": "the check", "x": "the exclusion constraint", "trigger": "the trigger", "default": "the default of", "generated": "the generated column", "policy": "the policy", "rule": "the rule", "i": "the index"}
	var out []string
	for _, a := range parts {
		o, ok := described[a]
		if !ok || a.class == classRelation && o.word != "i" {
			continue
		}
		if word, ok := words[o.word]; ok {
			if said := "by " + word + " " + o.name; !slices.Contains(out, said) {
				out = append(out, said)
			}
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// namesOf is what a routine's body names, where the body is text.
func (d *DB) namesOf(ctx context.Context, object *dbselectv1.DependencyObject, at address) ([]*dbselectv1.Dependency, error) {
	var body string
	var path *string
	err := d.pool.QueryRow(ctx, `SELECT CASE WHEN p.prosqlbody IS NULL AND l.lanname NOT IN ('c', 'internal') THEN p.prosrc ELSE '' END, `+routinePathSQL+`
FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_language l ON l.oid = p.prolang WHERE p.oid = $1`, at.oid).Scan(&body, &path)
	if err != nil || body == "" {
		return nil, err
	}
	schemas, err := d.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	return scan.Uses(engine.Text{Object: object, Text: body, Bare: d.reaches(object.GetSchema(), path)}, schemas), nil
}
