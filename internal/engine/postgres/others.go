package postgres

import (
	"context"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"

	"github.com/MicahParks/dbselect/internal/engine"
)

// Planning a query runs every function it can work out beforehand, with the rights of whoever plans it: one in the text,
// and one that a view, an operator, a cast, a domain, a policy, an index, a partition key, a default, or an expression's
// statistics holds. So a text that the server lists is planned only where no name in it leads to code of a login that is
// neither the one that plans nor a superuser, nor to a function that runs what a value names, as schema_to_xml reads
// every view of a schema. That holds for a text which the login that plans ran itself: the server does not keep the path
// it ran by, and by this session's a name in it may be another's. It is read as it stands, comments and strings too, and
// every object of a name counts, whatever its schema or its arguments: what is refused for nothing costs a suggestion,
// and what is missed runs.

// othersCodeSQL follows the names in $1 to the first such code. $2 and $3 part its words, and $4 matches the built-in
// functions that run what a value names, which a function with SQL of its own making may too.
//
// reached begins with the text itself, of class 0, and goes on by what the catalog says an object needs, by what is a
// part of it, and by what the catalog does not say: the names in a function's body, and the built-in functions in an
// expression, by their numbers in its tree. One that runs what a value names is of class 1. A trigger's function is run
// by no plan, and a foreign key's other table is not read for it. Until 15 a row of class 0 pins each built-in object.
//
// Nothing is followed where no other login has code, or a relation that runs some as it is read: a view and a policy may
// call a built-in function that no plan calls by itself, and a foreign table reads another server.
const othersCodeSQL = `
WITH RECURSIVE trusted AS MATERIALIZED (
  SELECT r.oid FROM pg_catalog.pg_roles r WHERE r.rolsuper OR r.rolname = session_user
), theirs AS MATERIALIZED (
  SELECT 'pg_catalog.pg_proc'::regclass::oid AS class, p.oid AS id, p.proowner AS owner FROM pg_catalog.pg_proc p
  WHERE p.proowner NOT IN (SELECT oid FROM trusted) AND p.prorettype NOT IN ('trigger'::regtype, 'event_trigger'::regtype)
  UNION ALL
  SELECT 'pg_catalog.pg_operator'::regclass, o.oid, o.oprowner FROM pg_catalog.pg_operator o WHERE o.oprowner NOT IN (SELECT oid FROM trusted)
  UNION ALL
  SELECT 'pg_catalog.pg_type'::regclass, t.oid, t.typowner FROM pg_catalog.pg_type t
  WHERE t.typtype = 'd' AND t.typowner NOT IN (SELECT oid FROM trusted) AND EXISTS (SELECT FROM pg_catalog.pg_constraint c WHERE c.contypid = t.oid AND c.contype = 'c')
), quoted AS MATERIALIZED (
  SELECT n.class, n.id, '"' || pg_catalog.replace(n.name, '"', '""') AS written FROM (
    SELECT 'pg_catalog.pg_proc'::regclass::oid AS class, p.oid AS id, p.proname::text AS name FROM pg_catalog.pg_proc p
    UNION ALL
    SELECT 'pg_catalog.pg_class'::regclass, c.oid, c.relname FROM pg_catalog.pg_class c
    UNION ALL
    SELECT 'pg_catalog.pg_type'::regclass, t.oid, t.typname FROM pg_catalog.pg_type t
  ) n WHERE n.name ~ $2
), signs AS MATERIALIZED (
  SELECT o.oid AS id, o.oprname::text AS sign,
         o.oprname IN ('=', '<>', '<', '<=', '>', '>=', '~', '!~', '~~', '!~~', '~~*', '!~~*') AS implied
  FROM pg_catalog.pg_operator o WHERE o.oid >= 16384
), runners AS MATERIALIZED (
  SELECT p.oid AS id FROM pg_catalog.pg_proc p WHERE p.pronamespace = 'pg_catalog'::regnamespace AND p.proname ~ $4
), reached(class, id) AS (
  SELECT 0::oid, 0::oid WHERE EXISTS (SELECT FROM theirs)
    OR EXISTS (SELECT FROM pg_catalog.pg_class c WHERE (c.relkind IN ('v', 'f') OR c.relrowsecurity) AND c.relowner NOT IN (SELECT oid FROM trusted))
  UNION
  SELECT n.class, n.id
  FROM reached r
  CROSS JOIN LATERAL (
    SELECT CASE r.class WHEN 0 THEN $1::text
             WHEN 'pg_catalog.pg_proc'::regclass THEN (SELECT p.prosrc FROM pg_catalog.pg_proc p WHERE p.oid = r.id AND p.prolang NOT IN (12, 13))
           END AS body,
           CASE r.class
             WHEN 'pg_catalog.pg_rewrite'::regclass THEN (SELECT pg_catalog.concat(x.ev_qual, x.ev_action) FROM pg_catalog.pg_rewrite x WHERE x.oid = r.id)
             WHEN 'pg_catalog.pg_policy'::regclass THEN (SELECT pg_catalog.concat(x.polqual, x.polwithcheck) FROM pg_catalog.pg_policy x WHERE x.oid = r.id)
             WHEN 'pg_catalog.pg_attrdef'::regclass THEN (SELECT x.adbin::text FROM pg_catalog.pg_attrdef x WHERE x.oid = r.id)
             WHEN 'pg_catalog.pg_constraint'::regclass THEN (SELECT x.conbin::text FROM pg_catalog.pg_constraint x WHERE x.oid = r.id)
             WHEN 'pg_catalog.pg_statistic_ext'::regclass THEN (SELECT pg_catalog.to_jsonb(x) ->> 'stxexprs' FROM pg_catalog.pg_statistic_ext x WHERE x.oid = r.id)
             WHEN 'pg_catalog.pg_proc'::regclass THEN (SELECT pg_catalog.concat(x.proargdefaults, pg_catalog.to_jsonb(x) ->> 'prosqlbody') FROM pg_catalog.pg_proc x WHERE x.oid = r.id)
             WHEN 'pg_catalog.pg_class'::regclass THEN pg_catalog.concat((SELECT pg_catalog.concat(x.indexprs, x.indpred) FROM pg_catalog.pg_index x WHERE x.indexrelid = r.id),
                                                                         (SELECT x.partexprs::text FROM pg_catalog.pg_partitioned_table x WHERE x.partrelid = r.id))
           END AS tree
    OFFSET 0
  ) s
  CROSS JOIN LATERAL (
    SELECT ARRAY(
      SELECT DISTINCT f.word::name
      FROM (SELECT pg_catalog.regexp_split_to_table(s.body, $2) UNION ALL SELECT pg_catalog.regexp_split_to_table(s.body, $3)) p(part)
      CROSS JOIN LATERAL (VALUES (p.part), (pg_catalog.regexp_replace(p.part, '^[0-9]+', '')), (pg_catalog.regexp_replace(p.part, '^[0-9]+[eE][0-9]+', ''))) w(word)
      CROSS JOIN LATERAL (VALUES (w.word), (pg_catalog.lower(w.word)), (pg_catalog.lower(w.word COLLATE "C"))) f(word)
      WHERE f.word <> ''
    ) AS words
    OFFSET 0
  ) w
  CROSS JOIN LATERAL (
    SELECT d.refclassid, d.refobjid FROM pg_catalog.pg_depend d
    WHERE d.classid = r.class AND d.objid = r.id AND d.deptype NOT IN ('e', 'p')
      AND d.refclassid NOT IN ('pg_catalog.pg_namespace'::regclass, 'pg_catalog.pg_extension'::regclass,
                               'pg_catalog.pg_publication'::regclass, 'pg_catalog.pg_language'::regclass)
      AND NOT (d.classid = 'pg_catalog.pg_constraint'::regclass AND d.refclassid = 'pg_catalog.pg_class'::regclass
               AND EXISTS (SELECT FROM pg_catalog.pg_constraint c WHERE c.oid = d.objid AND c.contype = 'f'))
    UNION ALL
    SELECT d.classid, d.objid FROM pg_catalog.pg_depend d
    WHERE d.refclassid = r.class AND d.refobjid = r.id AND d.classid <> 'pg_catalog.pg_trigger'::regclass
      AND (d.deptype IN ('a', 'i', 'P', 'S') OR d.classid IN ('pg_catalog.pg_cast'::regclass, 'pg_catalog.pg_opclass'::regclass))
    UNION ALL
    SELECT 'pg_catalog.pg_class'::regclass, i.inhrelid FROM pg_catalog.pg_inherits i WHERE r.class = 'pg_catalog.pg_class'::regclass AND i.inhparent = r.id
    UNION ALL
    SELECT 'pg_catalog.pg_proc'::regclass, p.oid FROM pg_catalog.pg_proc p WHERE p.proname = ANY (w.words)
    UNION ALL
    SELECT 'pg_catalog.pg_class'::regclass, c.oid FROM pg_catalog.pg_class c WHERE c.relname = ANY (w.words)
    UNION ALL
    SELECT 'pg_catalog.pg_type'::regclass, t.oid FROM pg_catalog.pg_type t WHERE t.typname = ANY (w.words)
    UNION ALL
    SELECT q.class, q.id FROM quoted q WHERE pg_catalog.strpos(s.body, q.written) > 0
    UNION ALL
    SELECT 'pg_catalog.pg_operator'::regclass, o.id FROM signs o WHERE o.implied AND s.body IS NOT NULL OR pg_catalog.strpos(s.body, o.sign) > 0
    UNION ALL
    SELECT 'pg_catalog.pg_cast'::regclass, c.oid FROM pg_catalog.pg_cast c WHERE r.class = 0 AND c.oid >= 16384 AND c.castsource < 16384 AND c.casttarget < 16384
    UNION ALL
    SELECT 1, x.id FROM runners x WHERE r.class = 'pg_catalog.pg_proc'::regclass AND x.id = r.id OR pg_catalog.strpos(s.tree, ':funcid ' || x.id || ' ') > 0
    UNION ALL
    SELECT 1, p.oid FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_language l ON l.oid = p.prolang
    WHERE r.class = 'pg_catalog.pg_proc'::regclass AND p.oid = r.id AND p.prolang NOT IN (12, 13)
      AND (l.lanname NOT IN ('sql', 'plpgsql') OR p.prosrc ~* 'u&"' OR l.lanname = 'plpgsql' AND p.prosrc ~* 'execute')
  ) n(class, id)
)
SELECT EXISTS (SELECT FROM reached), COALESCE(f.type, ''), COALESCE(f.identity, ''), COALESCE(f.owner, '')
FROM (VALUES (1)) one
LEFT JOIN LATERAL (
  SELECT o.type, o.identity, (SELECT pg_catalog.pg_get_userbyid(t.owner)::text FROM theirs t WHERE t.class = r.class AND t.id = r.id) AS owner
  FROM (
    SELECT r.class, r.id FROM reached r WHERE r.class = 1 OR (r.class, r.id) IN (SELECT t.class, t.id FROM theirs t) LIMIT 1
  ) r
  CROSS JOIN LATERAL pg_catalog.pg_identify_object(CASE r.class WHEN 1 THEN 'pg_catalog.pg_proc'::regclass ELSE r.class END, r.id, 0) o
) f ON true`

// A name holds letters, digits, _, $, and every character past ASCII, as the server's own lexer has it. A $ also begins
// and ends a string, so words are read both with it and without.
const (
	betweenWords  = `[\u0001-\u0023\u0025-\u002f\u003a-\u0040\u005b-\u005e\u0060\u007b-\u007f]+`
	betweenPieces = `[\u0001-\u002f\u003a-\u0040\u005b-\u005e\u0060\u007b-\u007f]+`
)

// runsValues are the built-in functions that run what a value names: a schema's views, a domain's constraint by its
// number, a partition key's expression.
const runsValues = `^((table|schema|database|query|cursor)_to_xml.*|(domain|array|record|range|multirange)_(in|recv)|pg_input_.*|satisfies_hash_partition|pg_get_partition_constraintdef|.*_validator|ts_stat|ts_rewrite)$`

// escapedName begins a name whose characters may be written by their numbers.
var escapedName = regexp.MustCompile(`(?i)u&["']`)

// othersCode is why a query is not planned: what its text leads to is another login's. Nil is one that is, as one that
// the customer typed always is.
func othersCode(ctx context.Context, tx pgx.Tx, q engine.PlannedQuery) error {
	if q.Typed {
		return nil
	}
	var any bool
	var kind, name, owner string
	if err := tx.QueryRow(ctx, othersCodeSQL, q.GetQuery(), betweenWords, betweenPieces, runsValues).Scan(&any, &kind, &name, &owner); err != nil {
		return err
	}
	switch {
	case name != "" && owner == "":
		return &engine.PassedOver{Runs: true, Reason: fmt.Sprintf("Planning it could run another login's code with your rights, by the %s %s, which runs what a value names, so it was not planned.", kind, name)}
	case name != "":
		return &engine.PassedOver{Runs: true, Reason: fmt.Sprintf("Planning it could run code of the login %s with your rights, by the %s %s, so it was not planned.", owner, kind, name)}
	case any && escapedName.MatchString(q.GetQuery()):
		return &engine.PassedOver{Runs: true, Reason: "It writes a name in Unicode escapes, which may be that of another login's function, so it was not planned."}
	}
	return nil
}
