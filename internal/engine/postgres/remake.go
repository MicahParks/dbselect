package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.ViewRemaker = (*PostgreSQL)(nil)

// inTheWaySQL is the relations whose rules use the columns in $3 of the table $1.$2 or of a table that inherits them,
// as a partition does, a view's query being a rule, and
// every view that uses one of those in turn, or the type of its rows, each with one it uses. uses is null for what uses the table itself.
const inTheWaySQL = `
WITH RECURSIVE tree(oid) AS (
  SELECT pg_catalog.to_regclass(pg_catalog.format('%I.%I', $1::text, $2::text))::oid
  UNION SELECT i.inhrelid FROM tree JOIN pg_catalog.pg_inherits i ON i.inhparent = tree.oid),
way(oid, uses) AS (
  SELECT r.ev_class, NULL::oid
  FROM tree
  JOIN pg_catalog.pg_attribute a ON a.attrelid = tree.oid
  JOIN pg_catalog.pg_depend d ON d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.refobjid = a.attrelid AND d.refobjsubid = a.attnum AND d.classid = 'pg_catalog.pg_rewrite'::pg_catalog.regclass
  JOIN pg_catalog.pg_rewrite r ON r.oid = d.objid
  WHERE a.attnum > 0 AND NOT a.attisdropped
    AND a.attname IN (SELECT pg_catalog.json_array_elements_text($3::text::json))
  UNION
  SELECT r.ev_class, w.oid
  FROM way w
  JOIN pg_catalog.pg_class v ON v.oid = w.oid AND v.relkind IN ('v', 'm')
  JOIN pg_catalog.pg_type t ON t.oid = v.reltype
  JOIN pg_catalog.pg_depend d ON d.classid = 'pg_catalog.pg_rewrite'::pg_catalog.regclass
    AND (d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.refobjid = v.oid OR d.refclassid = 'pg_catalog.pg_type'::pg_catalog.regclass AND d.refobjid IN (t.oid, t.typarray))
  JOIN pg_catalog.pg_rewrite r ON r.oid = d.objid AND r.ev_class <> w.oid)
SELECT w.oid, COALESCE(w.uses, 0), n.nspname, c.relname
FROM way w JOIN pg_catalog.pg_class c ON c.oid = w.oid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('v', 'm')
ORDER BY n.nspname, c.relname`

func (d *PostgreSQL) BlockingViews(ctx context.Context, schema, table string, columns []string) ([]*dbselectv1.BlockingView, error) {
	rows, err := d.pool.Query(ctx, inTheWaySQL, schema, table, jsonText(columns))
	if err != nil {
		return nil, fmt.Errorf("failed to read the views in the way: %w", err)
	}
	defer rows.Close()
	type view struct {
		schema, name string
		uses         []uint32
	}
	views := map[uint32]*view{}
	var oids []uint32
	for rows.Next() {
		var oid, uses uint32
		var v view
		if err := rows.Scan(&oid, &uses, &v.schema, &v.name); err != nil {
			return nil, err
		}
		if views[oid] == nil {
			views[oid] = &v
			oids = append(oids, oid)
		}
		if uses != 0 {
			views[oid].uses = append(views[oid].uses, uses)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// One no other left uses is dropped next.
	var order []uint32
	circular := map[uint32]bool{}
	for left := oids; len(left) > 0; {
		i := slices.IndexFunc(left, func(oid uint32) bool {
			return !slices.ContainsFunc(left, func(other uint32) bool { return slices.Contains(views[other].uses, oid) })
		})
		if i < 0 {
			i = 0
			for _, oid := range left {
				circular[oid] = true
			}
		}
		order = append(order, left[i])
		left = slices.Delete(slices.Clone(left), i, i+1)
	}
	out := make([]*dbselectv1.BlockingView, len(order))
	for i, oid := range order {
		out[i] = dbselectv1.BlockingView_builder{Schema: proto.String(views[oid].schema), Name: proto.String(views[oid].name)}.Build()
	}
	states, err := d.viewStates(ctx, out)
	if err != nil {
		return nil, err
	}
	for i, oid := range order {
		reason := states[i].byHand
		if reason == "" && circular[oid] {
			reason = "and another view use each other"
		}
		out[i].SetByHand(reason)
	}
	return out, nil
}

func jsonText(v any) string {
	text, _ := json.Marshal(v)
	return string(text)
}

// viewState is all a view has beside its rows' types: what a remake puts back, and compares once it has.
type viewState struct {
	oid            uint32
	schema, name   string
	owner          string
	options        []string
	query          string
	comment        string
	grants         []viewGrant
	columns        []viewColumn
	rules          []viewPart
	triggers       []viewPart
	byHand         string
	ownerHas       []string
	defaultsGiveTo []string
}

// viewGrant is one privilege, on the view or on the column named.
type viewGrant struct {
	Column, Grantee, Privilege string
	Grantable                  bool
}

type viewColumn struct{ name, fallback, comment string }

// viewPart is a rule or a trigger.
type viewPart struct{ name, definition, comment string }

const viewStateSQL = `
SELECT c.oid, pg_catalog.pg_get_userbyid(c.relowner)::text, COALESCE(pg_catalog.to_json(c.reloptions), '[]')::text,
       CASE WHEN c.relkind = 'v' THEN pg_catalog.pg_get_viewdef(c.oid) ELSE '' END, COALESCE(pg_catalog.obj_description(c.oid, 'pg_class'), ''),
       pg_catalog.array_to_json(ARRAY(SELECT x.privilege_type FROM pg_catalog.aclexplode(pg_catalog.acldefault('r', c.relowner)) x ORDER BY 1))::text,
       CASE WHEN c.relkind = 'm' THEN 'is a materialized view: remaking it reads all its rows again'
            WHEN c.relpersistence = 't' THEN 'is a temporary view, which another session may hold'
            WHEN EXISTS (SELECT FROM pg_catalog.pg_depend d WHERE d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.objid = c.oid AND d.deptype IN ('e', 'x'))
              THEN 'belongs to the extension ' || (SELECT e.extname FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_extension e ON e.oid = d.refobjid
                WHERE d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.objid = c.oid AND d.deptype IN ('e', 'x') LIMIT 1)
            WHEN EXISTS (SELECT FROM pg_catalog.pg_seclabel s WHERE s.objoid IN (c.oid, c.reltype)
                         UNION ALL SELECT FROM pg_catalog.pg_seclabel s JOIN pg_catalog.pg_rewrite r ON r.oid = s.objoid WHERE r.ev_class = c.oid) THEN 'has a security label'
            WHEN t.typacl IS NOT NULL OR pg_catalog.obj_description(t.oid, 'pg_type') IS NOT NULL THEN 'has a comment or a grant on the type of its rows'
            WHEN EXISTS (SELECT FROM pg_catalog.unnest(c.reloptions) o WHERE pg_catalog.split_part(o, '=', 1) NOT IN ('security_barrier', 'security_invoker', 'check_option')) THEN 'has an option dbSelect does not know'
            WHEN EXISTS (SELECT FROM pg_catalog.pg_rewrite r WHERE r.ev_class = c.oid AND r.ev_enabled <> 'O') THEN 'has a rule that is turned off'
            WHEN EXISTS (SELECT FROM pg_catalog.pg_trigger t WHERE t.tgrelid = c.oid AND NOT t.tgisinternal AND t.tgenabled <> 'O') THEN 'has a trigger that is turned off'
            WHEN EXISTS (SELECT FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_depend d ON d.classid = 'pg_catalog.pg_trigger'::pg_catalog.regclass AND d.objid = t.oid AND d.deptype IN ('e', 'x') WHERE t.tgrelid = c.oid)
              THEN 'has a trigger that belongs to an extension'
            ELSE COALESCE((SELECT 'has a grant made by ' || pg_catalog.pg_get_userbyid(g.grantor) || ', who is not its owner'
              FROM (SELECT c.relacl AS acl UNION ALL SELECT a.attacl FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid) l, pg_catalog.aclexplode(l.acl) g
              WHERE g.grantor <> c.relowner ORDER BY 1 LIMIT 1), '') END
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_type t ON t.oid = c.reltype
WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('v', 'm')`

const viewGrantsSQL = `
SELECT ''::text, COALESCE(r.rolname::text, ''), g.privilege_type, g.is_grantable
FROM pg_catalog.pg_class c, pg_catalog.aclexplode(COALESCE(c.relacl, pg_catalog.acldefault('r', c.relowner))) g LEFT JOIN pg_catalog.pg_roles r ON r.oid = g.grantee
WHERE c.oid = $1
UNION ALL
SELECT a.attname, COALESCE(r.rolname::text, ''), g.privilege_type, g.is_grantable
FROM pg_catalog.pg_attribute a, pg_catalog.aclexplode(a.attacl) g LEFT JOIN pg_catalog.pg_roles r ON r.oid = g.grantee
WHERE a.attrelid = $1
ORDER BY 1, 2, 4, 3`

const viewColumnsSQL = `
SELECT a.attname, COALESCE(pg_catalog.pg_get_expr(d.adbin, d.adrelid), ''), COALESCE(pg_catalog.col_description(a.attrelid, a.attnum), '')
FROM pg_catalog.pg_attribute a LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`

const viewRulesSQL = `
SELECT r.rulename, pg_catalog.pg_get_ruledef(r.oid), COALESCE(pg_catalog.obj_description(r.oid, 'pg_rewrite'), '')
FROM pg_catalog.pg_rewrite r WHERE r.ev_class = $1 AND r.rulename <> '_RETURN' ORDER BY 1`

const viewTriggersSQL = `
SELECT t.tgname, pg_catalog.pg_get_triggerdef(t.oid), COALESCE(pg_catalog.obj_description(t.oid, 'pg_trigger'), '')
FROM pg_catalog.pg_trigger t WHERE t.tgrelid = $1 AND NOT t.tgisinternal ORDER BY 1`

// defaultGranteesSQL is who a new table or view of this login's in the view's schema is granted something by default.
const defaultGranteesSQL = `
SELECT DISTINCT COALESCE(r.rolname::text, '')
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_default_acl a ON a.defaclrole = (SELECT u.oid FROM pg_catalog.pg_roles u WHERE u.rolname = CURRENT_USER) AND a.defaclobjtype = 'r' AND a.defaclnamespace IN (0, c.relnamespace)
CROSS JOIN LATERAL (SELECT e.grantee FROM pg_catalog.aclexplode(a.defaclacl) e UNION ALL SELECT 0::oid UNION ALL SELECT c.relowner) g
LEFT JOIN pg_catalog.pg_roles r ON r.oid = g.grantee
WHERE c.oid = $1 ORDER BY 1`

// heldBySQL is what else depends on a view, on the type of its rows, or on an array of them, beside its own parts and
// other views: a drop of the view would be refused for it.
const heldBySQL = `
SELECT d.classid::pg_catalog.regclass::text, d.objid, d.objsubid
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_type t ON t.oid = c.reltype
JOIN pg_catalog.pg_depend d ON d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.refobjid = c.oid OR d.refclassid = 'pg_catalog.pg_type'::pg_catalog.regclass AND d.refobjid IN (t.oid, t.typarray)
WHERE c.oid = $1 AND d.deptype = 'n'
  AND NOT (d.classid = 'pg_catalog.pg_rewrite'::pg_catalog.regclass AND EXISTS (SELECT FROM pg_catalog.pg_rewrite r JOIN pg_catalog.pg_class v ON v.oid = r.ev_class WHERE r.oid = d.objid AND (v.oid = c.oid OR v.relkind IN ('v', 'm'))))
  AND NOT (d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND EXISTS (SELECT FROM pg_catalog.pg_class v WHERE v.oid = d.objid AND v.relkind IN ('v', 'm')))
  AND NOT (d.classid = 'pg_catalog.pg_trigger'::pg_catalog.regclass AND EXISTS (SELECT FROM pg_catalog.pg_trigger g WHERE g.oid = d.objid AND g.tgrelid = c.oid))
  AND NOT (d.classid = 'pg_catalog.pg_attrdef'::pg_catalog.regclass AND EXISTS (SELECT FROM pg_catalog.pg_attrdef f WHERE f.oid = d.objid AND f.adrelid = c.oid))
ORDER BY 1, 2, 3 LIMIT 1`

// readSettings make PostgreSQL write what it is asked for in full: every name with its schema, and a date so that any
// session reads it alike.
const readSettings = "SELECT pg_catalog.set_config('search_path', '', true), pg_catalog.set_config('DateStyle', 'ISO', true), pg_catalog.set_config('IntervalStyle', 'postgres', true)"

// viewStates reads the views in a transaction of its own.
func (d *PostgreSQL) viewStates(ctx context.Context, views []*dbselectv1.BlockingView) ([]viewState, error) {
	if len(views) == 0 {
		return nil, nil
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire connection: %w", err)
	}
	defer conn.Release()
	tx, err := d.begin(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	states, held, err := readViews(ctx, tx, views)
	if err != nil {
		return nil, err
	}
	described, err := describeObjects(ctx, tx, slices.DeleteFunc(slices.Clone(held), func(a address) bool { return a.oid == 0 }))
	if err != nil {
		return nil, err
	}
	for i, h := range held {
		if h.oid == 0 || states[i].byHand != "" {
			continue
		}
		o := described[h]
		word, name := o.word, dotted(o.schema, o.table, cmp.Or(o.id, o.name))
		if word == "" {
			word, name = "object", fmt.Sprintf("%d", h.oid)
		}
		states[i].byHand = "is used by the " + word + " " + name + ", which would have to be dropped too"
	}
	return states, nil
}

// readViews reads the views within tx, and what else holds each. Its settings go with a savepoint of its own.
func readViews(ctx context.Context, tx pgx.Tx, views []*dbselectv1.BlockingView) ([]viewState, []address, error) {
	sub, err := tx.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer sub.Rollback(ctx)
	if _, err := sub.Exec(ctx, readSettings); err != nil {
		return nil, nil, err
	}
	states, held := make([]viewState, len(views)), make([]address, len(views))
	for i, v := range views {
		if err := readView(ctx, sub, v.GetSchema(), v.GetName(), &states[i], &held[i]); err != nil {
			return nil, nil, fmt.Errorf("failed to read the view %s.%s: %w", v.GetSchema(), v.GetName(), err)
		}
	}
	return states, held, nil
}

func readView(ctx context.Context, tx pgx.Tx, schema, name string, s *viewState, held *address) error {
	s.schema, s.name = schema, name
	var options, ownerHas string
	err := tx.QueryRow(ctx, viewStateSQL, schema, name).Scan(&s.oid, &s.owner, &options, &s.query, &s.comment, &ownerHas, &s.byHand)
	if errors.Is(err, pgx.ErrNoRows) {
		return engine.ErrRelationNotFound
	}
	if err != nil {
		return err
	}
	if err := errors.Join(json.Unmarshal([]byte(options), &s.options), json.Unmarshal([]byte(ownerHas), &s.ownerHas)); err != nil {
		return err
	}
	err = each(ctx, tx, viewGrantsSQL, s.oid, func(row pgx.CollectableRow) error {
		var g viewGrant
		err := row.Scan(&g.Column, &g.Grantee, &g.Privilege, &g.Grantable)
		s.grants = append(s.grants, g)
		return err
	})
	if err != nil {
		return err
	}
	err = each(ctx, tx, viewColumnsSQL, s.oid, func(row pgx.CollectableRow) error {
		var c viewColumn
		err := row.Scan(&c.name, &c.fallback, &c.comment)
		s.columns = append(s.columns, c)
		return err
	})
	if err != nil {
		return err
	}
	for sql, parts := range map[string]*[]viewPart{viewRulesSQL: &s.rules, viewTriggersSQL: &s.triggers} {
		err := each(ctx, tx, sql, s.oid, func(row pgx.CollectableRow) error {
			var p viewPart
			err := row.Scan(&p.name, &p.definition, &p.comment)
			*parts = append(*parts, p)
			return err
		})
		if err != nil {
			return err
		}
	}
	err = each(ctx, tx, defaultGranteesSQL, s.oid, func(row pgx.CollectableRow) error {
		var to string
		err := row.Scan(&to)
		s.defaultsGiveTo = append(s.defaultsGiveTo, to)
		return err
	})
	if err != nil {
		return err
	}
	return each(ctx, tx, heldBySQL, s.oid, func(row pgx.CollectableRow) error {
		err := row.Scan(&held.class, &held.oid, &held.sub)
		held.class = strings.TrimPrefix(held.class, "pg_catalog.")
		return err
	})
}

func each(ctx context.Context, tx pgx.Tx, sql string, oid uint32, read func(row pgx.CollectableRow) error) error {
	rows, err := tx.Query(ctx, sql, oid)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := read(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (d *PostgreSQL) PlanRemake(ctx context.Context, views []*dbselectv1.BlockingView) (*engine.Remake, error) {
	states, err := d.viewStates(ctx, views)
	if err != nil {
		return nil, err
	}
	var login, path string
	if err := d.pool.Pool.QueryRow(ctx, "SELECT CURRENT_USER::pg_catalog.text, pg_catalog.current_setting('search_path')").Scan(&login, &path); err != nil {
		return nil, err
	}
	remake := &engine.Remake{Applier: remaking{db: d, views: views, before: states}}
	for i, s := range states {
		if reason := cmp.Or(s.byHand, views[i].GetByHand()); reason != "" {
			return nil, engine.CannotRemake(s.schema, s.name, reason)
		}
		remake.Drop = append(remake.Drop, engine.DDL("DROP VIEW "+ident(s.schema, s.name)))
		remake.Make = append(remake.Make, states[len(states)-1-i].make(login)...)
	}
	// A name of PostgreSQL's own stands with no schema, which a path that names pg_catalog itself may put another
	// schema's before.
	if strings.Contains(path, "pg_catalog") {
		remake.Make = slices.Concat([]engine.Statement{engine.DDL("SET LOCAL search_path = ''")}, remake.Make, []engine.Statement{engine.DDL("SET LOCAL search_path = " + path)})
	}
	return remake, nil
}

// make is the statements that make the view again as login. Its owner comes before its grants, which a change of owner
// rewrites.
func (s viewState) make(login string) []engine.Statement {
	rel := ident(s.schema, s.name)
	var out []engine.Statement
	add := func(sql string) { out = append(out, engine.DDL(sql)) }
	create := "CREATE VIEW " + rel
	if len(s.options) > 0 {
		create += " WITH (" + strings.Join(s.options, ", ") + ")"
	}
	add(create + " AS\n" + strings.TrimRight(strings.TrimSpace(s.query), ";"))
	if s.owner != login {
		add("ALTER VIEW " + rel + " OWNER TO " + ident(s.owner))
	}
	for _, c := range s.columns {
		if c.fallback != "" {
			add("ALTER VIEW " + rel + " ALTER COLUMN " + ident(c.name) + " SET DEFAULT " + c.fallback)
		}
	}
	comment := func(on, text string) {
		if text != "" {
			add("COMMENT ON " + on + " IS " + literal(text))
		}
	}
	for _, r := range s.rules {
		add(strings.TrimRight(r.definition, ";"))
		comment("RULE "+ident(r.name)+" ON "+rel, r.comment)
	}
	for _, t := range s.triggers {
		add(t.definition)
		comment("TRIGGER "+ident(t.name)+" ON "+rel, t.comment)
	}
	comment("VIEW "+rel, s.comment)
	for _, c := range s.columns {
		comment("COLUMN "+rel+"."+ident(c.name), c.comment)
	}
	for _, sql := range s.regrant() {
		add(sql)
	}
	return out
}

// regrant is the statements that give a view just made the grants s has. A new one has all its owner may have, and
// what the login that makes it gives by default, which is taken first.
func (s viewState) regrant() []string {
	rel := ident(s.schema, s.name)
	role := func(name string) string {
		if name == "" {
			return "PUBLIC"
		}
		return ident(name)
	}
	type to struct {
		column, grantee string
		grantable       bool
	}
	var order []to
	privileges := map[to][]string{}
	for _, g := range s.grants {
		at := to{g.Column, g.Grantee, g.Grantable}
		if privileges[at] == nil {
			order = append(order, at)
		}
		privileges[at] = append(privileges[at], g.Privilege)
	}
	own := to{grantee: s.owner}
	var out []string
	switch whole := slices.Equal(slices.Sorted(slices.Values(privileges[own])), s.ownerHas); {
	case len(s.defaultsGiveTo) > 0:
		roles := make([]string, len(s.defaultsGiveTo))
		for i, name := range s.defaultsGiveTo {
			roles[i] = role(name)
		}
		out = append(out, "REVOKE ALL ON "+rel+" FROM "+strings.Join(roles, ", "))
	case whole:
		order = slices.DeleteFunc(order, func(at to) bool { return at == own })
	default:
		out = append(out, "REVOKE ALL ON "+rel+" FROM "+role(s.owner))
	}
	for _, at := range order {
		list := privileges[at]
		if at.column != "" {
			for i, p := range list {
				list[i] = p + " (" + ident(at.column) + ")"
			}
		}
		what := strings.Join(list, ", ")
		if at.column == "" && slices.Equal(slices.Sorted(slices.Values(list)), s.ownerHas) {
			what = "ALL"
		}
		sql := "GRANT " + what + " ON " + rel + " TO " + role(at.grantee)
		if at.grantable {
			sql += " WITH GRANT OPTION"
		}
		out = append(out, sql)
	}
	return out
}

// differs is what of the view is not as it was, or empty. A new type may change how the query, a default, and a rule
// are written, so only that they are there is compared.
func (s viewState) differs(was viewState) string {
	names := func(parts []viewPart, whole bool) []viewPart {
		out := slices.Clone(parts)
		for i := range out {
			if !whole {
				out[i].definition = ""
			}
		}
		return out
	}
	columns := func(of []viewColumn) []viewColumn {
		out := slices.Clone(of)
		for i := range out {
			if out[i].fallback != "" {
				out[i].fallback = "set"
			}
		}
		return out
	}
	switch {
	case s.byHand != was.byHand:
		return "its " + cmp.Or(s.byHand, "parts")
	case s.owner != was.owner:
		return "its owner"
	case !slices.Equal(slices.Sorted(slices.Values(s.options)), slices.Sorted(slices.Values(was.options))):
		return "its options"
	case !slices.Equal(s.grants, was.grants):
		return "its grants"
	case s.comment != was.comment:
		return "its comment"
	case !slices.Equal(columns(s.columns), columns(was.columns)):
		return "its columns"
	case !slices.Equal(names(s.rules, false), names(was.rules, false)):
		return "its rules"
	case !slices.Equal(names(s.triggers, true), names(was.triggers, true)):
		return "its triggers"
	}
	return ""
}

// aclsSQL is every privilege on the views in $1, on their columns, and on their rows' types, as the catalog has it. It
// takes no lock on a view.
const aclsSQL = `
SELECT COALESCE(pg_catalog.json_agg(pg_catalog.json_build_array(c.oid, c.relacl::text, t.typacl::text,
         ARRAY(SELECT a.attacl::text FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid ORDER BY a.attnum)) ORDER BY c.oid), '[]')::text
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_type t ON t.oid = c.reltype
WHERE c.oid = ANY($1::oid[])`

// remaking applies a change with views dropped before it and made again after it.
type remaking struct {
	db     *PostgreSQL
	views  []*dbselectv1.BlockingView
	before []viewState
}

func (r remaking) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	conn, err := r.db.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to acquire connection: %w", err)
	}
	defer conn.Release()
	tx, err := r.db.begin(ctx, conn)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	// Before PostgreSQL 18 a GRANT waits for no lock on the view, so one that lands before the DROP can only be seen
	// from outside, once the DROP keeps any other out.
	outside, err := pgx.ConnectConfig(ctx, r.db.console)
	if err != nil {
		return 0, fmt.Errorf("failed to open the connection that watches the views' grants: %w", err)
	}
	defer outside.Close(context.WithoutCancel(ctx))
	for _, v := range r.views {
		// It moves nothing, and holds the view against every other change until the commit. LOCK TABLE would hold each
		// table the view reads as well.
		_, err := tx.Exec(ctx, "ALTER VIEW "+ident(v.GetSchema(), v.GetName())+" SET SCHEMA "+ident(v.GetSchema()))
		var refused *pgconn.PgError
		if errors.As(err, &refused) && (refused.Code == "42P01" || refused.Code == "42809") {
			return 0, fmt.Errorf("%w: %s", engine.ErrViewsChanged, refused.Message)
		}
		if err != nil {
			return 0, err
		}
	}
	oids := make([]uint32, len(r.before))
	for i, s := range r.before {
		oids[i] = s.oid
	}
	var acls, dropped string
	if err := tx.QueryRow(ctx, aclsSQL, oids).Scan(&acls); err != nil {
		return 0, fmt.Errorf("failed to read the views' grants: %w", err)
	}
	now, _, err := readViews(ctx, tx, r.views)
	if errors.Is(err, engine.ErrRelationNotFound) {
		return 0, fmt.Errorf("%w: %v", engine.ErrViewsChanged, err)
	}
	if err != nil {
		return 0, err
	}
	for i, s := range now {
		if s.oid != r.before[i].oid || s.query != r.before[i].query || s.differs(r.before[i]) != "" || !slices.Equal(s.columns, r.before[i].columns) || !slices.Equal(s.rules, r.before[i].rules) {
			return 0, fmt.Errorf("%w: %s.%s was altered since", engine.ErrViewsChanged, s.schema, s.name)
		}
	}
	for _, st := range stmts {
		if _, err := conn.Conn().PgConn().Exec(ctx, st.SQL).ReadAll(); err != nil {
			return 0, err
		}
	}
	if err := r.db.askOn(ctx, outside, aclsSQL, oids).Scan(&dropped); err != nil {
		return 0, fmt.Errorf("failed to read the views' grants: %w", err)
	}
	if dropped != acls {
		return 0, fmt.Errorf("%w: another session changed a grant on one", engine.ErrViewsChanged)
	}
	after, _, err := readViews(ctx, tx, r.views)
	if err != nil {
		return 0, err
	}
	for i, s := range after {
		if what := s.differs(r.before[i]); what != "" {
			return 0, fmt.Errorf("%w: %s.%s: %s", engine.ErrViewNotWhole, s.schema, s.name, what)
		}
	}
	if err := commitTx(ctx, tx); err != nil {
		return 0, err
	}
	return len(stmts), nil
}
