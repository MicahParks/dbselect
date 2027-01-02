package postgres

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// catalogQuery answers a command of psql's from the catalog, or a part of it. An optional one is left out where it
// holds no rows.
type catalogQuery struct {
	sql      string
	args     []string
	optional bool
}

// answer runs what answers a command of psql's, on the tab's own connection: what its transaction made is there.
func (d *DB) answer(ctx context.Context, pc *pgconn.PgConn, index uint32, cmd *sqlsplit.Command, p engine.ExecParams, send engine.Send) error {
	queries := describeQueries(cmd, d.cockroach)
	j := engine.Join(index, engine.Described(send))
	j.Tag = cmd.Name
	for i, q := range queries {
		bound := &engine.Bound{SQL: q.sql}
		for _, arg := range q.args {
			bound.Args = append(bound.Args, typedText{oid: pgtype.TextOID, text: []byte(arg)})
		}
		shown := engine.ExecParams{MaxRows: p.MaxRows, CountAll: p.CountAll}
		part := j.Part(i == len(queries)-1, q.optional)
		if d.cockroach {
			if err := d.runStatement(ctx, pc, index, bound, shown, part); err != nil {
				return err
			}
			continue
		}
		args, limit, stop := argsOf(bound), shown.StopAt(q.sql), uint32(0)
		if limit > 0 {
			stop = uint32(limit) + 1
		}
		start := time.Now()
		sendAsked(pc.Frontend(), q.sql, args.types, args.values, stop)
		if err := d.readSent(ctx, pc, index, limit, int(p.MaxRows), start, failer(ctx, index, part), part); err != nil {
			return err
		}
	}
	return nil
}

// copyIn runs a COPY … FROM STDIN with the rows the script holds under it.
func (d *DB) copyIn(ctx context.Context, pc *pgconn.PgConn, index uint32, sql, rows string, send engine.Send) error {
	start := time.Now()
	tag, err := pc.CopyFrom(ctx, strings.NewReader(rows), sql)
	if err != nil {
		return failer(ctx, index, send)(err)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{
		Done: dbselectv1.StatementDone_builder{
			Index:          proto.Uint32(index),
			CommandTag:     proto.String(tag.String()),
			RowsAffected:   proto.Uint64(uint64(tag.RowsAffected())),
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}

// namePattern is psql's pattern of a name as two regular expressions, of the schema and of the name, each empty where the
// pattern has none: * and ? are wild, quotes keep case and take the wild ones as they are.
func namePattern(text string) (schema, name string) {
	parts := []string{""}
	quoted := false
	r := []rune(text)
	for i := 0; i < len(r); i++ {
		at := len(parts) - 1
		switch c := r[i]; {
		case c == '"' && quoted && i+1 < len(r) && r[i+1] == '"':
			parts[at] += `"`
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
			parts[at] += regexp.QuoteMeta(string(c))
		case c == '*':
			parts[at] += ".*"
		case c == '?':
			parts[at] += "."
		case c == '.':
			parts = append(parts, "")
		case c == '$':
			parts[at] += `\$`
		default:
			parts[at] += string(unicode.ToLower(c))
		}
	}
	whole := func(part string) string {
		if part == "" || part == ".*" {
			return ""
		}
		return "^(" + part + ")$"
	}
	if name = whole(parts[len(parts)-1]); len(parts) > 1 {
		if schema = whole(parts[len(parts)-2]); schema == "" {
			schema = "."
		}
	}
	return schema, name
}

// conditions builds those a command's pattern sets, its parameters numbered as they are added.
type conditions struct {
	where []string
	args  []string
}

func (f *conditions) and(condition string) {
	f.where = append(f.where, condition)
}

func (f *conditions) matches(expression, re string) {
	f.args = append(f.args, re)
	f.and(expression + "::text ~ $" + string(rune('0'+len(f.args))))
}

func (f *conditions) sql() string {
	if len(f.where) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(f.where, "\n  AND ")
}

// named filters objects by the command's pattern as psql does: one without a schema finds those a bare name reaches,
// and none at all leaves out the system's.
func (f *conditions) named(cmd *sqlsplit.Command, schema, name, visible string) {
	text := ""
	if len(cmd.Args) > 0 {
		text = cmd.Args[0]
	}
	of, re := namePattern(text)
	if text == "" && !cmd.System {
		f.and(schema + " <> 'information_schema' AND " + schema + "::text !~ '^(pg_|crdb_internal$)'")
	}
	if re != "" {
		f.matches(name, re)
	}
	if of != "" {
		f.matches(schema, of)
	} else {
		f.and(visible)
	}
}

const relationKind = `CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'partitioned table' WHEN 'v' THEN 'view'
         WHEN 'm' THEN 'materialized view' WHEN 'i' THEN 'index' WHEN 'I' THEN 'partitioned index' WHEN 'S' THEN 'sequence'
         WHEN 'f' THEN 'foreign table' WHEN 'c' THEN 'type' WHEN 't' THEN 'TOAST table' ELSE c.relkind::text END`

// relationKinds are pg_class's for each letter of \d.
var relationKinds = map[rune]string{'t': "'r','p'", 'v': "'v'", 'm': "'m'", 'i': "'i','I'", 's': "'S'", 'E': "'f'"}

// functionKinds are pg_proc's for each letter of \df but a trigger's, which is no kind.
var functionKinds = map[rune]string{'a': "'a'", 'n': "'f'", 'p': "'p'", 'w': "'w'"}

// describeQueries are what answers cmd, in words and columns close to psql's.
func describeQueries(cmd *sqlsplit.Command, cockroach bool) []catalogQuery {
	var f conditions
	more := func(columns string) string {
		if cmd.More {
			return ",\n       " + columns
		}
		return ""
	}
	one := func(sql string) []catalogQuery { return []catalogQuery{{sql: sql, args: f.args}} }
	switch name := strings.TrimPrefix(cmd.Name, `\`); name {
	case "d":
		if len(cmd.Args) == 0 {
			return relationsQuery(cmd, "tvmsE", cockroach)
		}
		return relationQueries(cmd, cockroach)
	case "dn":
		if _, re := namePattern(strings.Join(cmd.Args, "")); re != "" {
			f.matches("n.nspname", re)
		} else if !cmd.System && len(cmd.Args) == 0 {
			f.and("n.nspname::text !~ '^(pg_|crdb_internal$)' AND n.nspname <> 'information_schema'")
		}
		return one(`SELECT n.nspname AS "Name", pg_catalog.pg_get_userbyid(n.nspowner) AS "Owner"` +
			more(`pg_catalog.array_to_string(n.nspacl, E'\n') AS "Access privileges", pg_catalog.obj_description(n.oid, 'pg_namespace') AS "Description"`) + `
FROM pg_catalog.pg_namespace n` + f.sql() + `
ORDER BY 1`)
	case "du", "dg":
		if _, re := namePattern(strings.Join(cmd.Args, "")); re != "" {
			f.matches("r.rolname", re)
		} else if !cmd.System && len(cmd.Args) == 0 {
			f.and("r.rolname::text !~ '^pg_'")
		}
		return one(`SELECT r.rolname AS "Role",
       pg_catalog.concat_ws(', ',
         CASE WHEN r.rolsuper THEN 'Superuser' END,
         CASE WHEN NOT r.rolinherit THEN 'No inheritance' END,
         CASE WHEN r.rolcreaterole THEN 'Create role' END,
         CASE WHEN r.rolcreatedb THEN 'Create DB' END,
         CASE WHEN NOT r.rolcanlogin THEN 'Cannot login' END,
         CASE WHEN r.rolreplication THEN 'Replication' END,
         CASE WHEN r.rolbypassrls THEN 'Bypass RLS' END,
         CASE WHEN r.rolconnlimit >= 0 THEN r.rolconnlimit::text || ' connections' END,
         'Password valid until ' || r.rolvaliduntil::text) AS "Attributes",
       ARRAY(SELECT b.rolname::text FROM pg_catalog.pg_auth_members m JOIN pg_catalog.pg_roles b ON m.roleid = b.oid
             WHERE m.member = r.oid ORDER BY 1) AS "Member of"` + more(`pg_catalog.shobj_description(r.oid, 'pg_authid') AS "Description"`) + `
FROM pg_catalog.pg_roles r` + f.sql() + `
ORDER BY 1`)
	case "l", "list":
		if _, re := namePattern(strings.Join(cmd.Args, "")); re != "" {
			f.matches("d.datname", re)
		}
		return one(`SELECT d.datname AS "Name", pg_catalog.pg_get_userbyid(d.datdba) AS "Owner",
       pg_catalog.pg_encoding_to_char(d.encoding) AS "Encoding", d.datcollate AS "Collate", d.datctype AS "Ctype",
       pg_catalog.array_to_string(d.datacl, E'\n') AS "Access privileges"` +
			more(`CASE WHEN pg_catalog.has_database_privilege(d.datname, 'CONNECT')
            THEN pg_catalog.pg_size_pretty(pg_catalog.pg_database_size(d.datname)) ELSE 'No access' END AS "Size",
       (SELECT t.spcname FROM pg_catalog.pg_tablespace t WHERE t.oid = d.dattablespace) AS "Tablespace",
       pg_catalog.shobj_description(d.oid, 'pg_database') AS "Description"`) + `
FROM pg_catalog.pg_database d` + f.sql() + `
ORDER BY 1`)
	case "dx":
		if _, re := namePattern(strings.Join(cmd.Args, "")); re != "" {
			f.matches("e.extname", re)
		}
		return one(`SELECT e.extname AS "Name", e.extversion AS "Version", n.nspname AS "Schema",
       pg_catalog.obj_description(e.oid, 'pg_extension') AS "Description"
FROM pg_catalog.pg_extension e LEFT JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace` + f.sql() + `
ORDER BY 1`)
	case "dT":
		f.and(`(t.typrelid = 0 OR (SELECT c.relkind = 'c' FROM pg_catalog.pg_class c WHERE c.oid = t.typrelid))`)
		f.and(`NOT EXISTS (SELECT 1 FROM pg_catalog.pg_type el WHERE el.oid = t.typelem AND el.typarray = t.oid)`)
		f.named(cmd, "n.nspname", "t.typname", "pg_catalog.pg_type_is_visible(t.oid)")
		return one(`SELECT n.nspname AS "Schema", pg_catalog.format_type(t.oid, NULL) AS "Name"` +
			more(`CASE WHEN t.typlen < 0 THEN 'var' ELSE t.typlen::text END AS "Size",
       ARRAY(SELECT e.enumlabel::text FROM pg_catalog.pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder) AS "Elements",
       pg_catalog.pg_get_userbyid(t.typowner) AS "Owner"`) + `,
       pg_catalog.obj_description(t.oid, 'pg_type') AS "Description"
FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace` + f.sql() + `
ORDER BY 1, 2`)
	case "dD":
		f.and("t.typtype = 'd'")
		f.named(cmd, "n.nspname", "t.typname", "pg_catalog.pg_type_is_visible(t.oid)")
		return one(`SELECT n.nspname AS "Schema", t.typname AS "Name", pg_catalog.format_type(t.typbasetype, t.typtypmod) AS "Type",
       CASE WHEN t.typnotnull THEN 'not null' ELSE '' END AS "Nullable", t.typdefault AS "Default",
       pg_catalog.array_to_string(ARRAY(SELECT pg_catalog.pg_get_constraintdef(r.oid, true) FROM pg_catalog.pg_constraint r
             WHERE t.oid = r.contypid AND r.contype = 'c' ORDER BY r.conname), ' ') AS "Check"` +
			more(`pg_catalog.obj_description(t.oid, 'pg_type') AS "Description"`) + `
FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace` + f.sql() + `
ORDER BY 1, 2`)
	case "dp", "z":
		f.and("c.relkind IN ('r','v','m','S','f','p')")
		f.named(cmd, "n.nspname", "c.relname", "pg_catalog.pg_table_is_visible(c.oid)")
		return one(`SELECT n.nspname AS "Schema", c.relname AS "Name", ` + relationKind + ` AS "Type",
       pg_catalog.array_to_string(c.relacl, E'\n') AS "Access privileges",
       pg_catalog.array_to_string(ARRAY(SELECT a.attname || ': ' || pg_catalog.array_to_string(a.attacl, ', ')
             FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid AND NOT a.attisdropped AND a.attacl IS NOT NULL ORDER BY a.attnum), E'\n') AS "Column privileges",
       pg_catalog.array_to_string(ARRAY(SELECT p.polname::text FROM pg_catalog.pg_policy p WHERE p.polrelid = c.oid ORDER BY 1), E'\n') AS "Policies"
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace` + f.sql() + `
ORDER BY 1, 2`)
	case "sf":
		return []catalogQuery{functionSource(strings.Join(cmd.Args, " "))}
	case "sv":
		f.and("c.relkind IN ('v','m')")
		f.named(cmd, "n.nspname", "c.relname", "pg_catalog.pg_table_is_visible(c.oid)")
		return one(`SELECT 'CREATE ' || CASE c.relkind WHEN 'm' THEN 'MATERIALIZED VIEW ' ELSE 'OR REPLACE VIEW ' END
       || pg_catalog.quote_ident(n.nspname) || '.' || pg_catalog.quote_ident(c.relname) || E' AS\n' || pg_catalog.pg_get_viewdef(c.oid, true) AS "Definition"
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace` + f.sql() + `
ORDER BY n.nspname, c.relname`)
	case "conninfo":
		return one(`SELECT pg_catalog.current_database() AS "Database", current_user AS "User", session_user AS "Signed in as",
       pg_catalog.host(pg_catalog.inet_server_addr()) AS "Server address", pg_catalog.inet_server_port() AS "Server port",
       pg_catalog.pg_backend_pid() AS "Backend PID", pg_catalog.current_setting('server_version') AS "Server version"`)
	default:
		if letters, ok := strings.CutPrefix(name, "df"); ok {
			return functionsQuery(cmd, letters)
		}
		return relationsQuery(cmd, name[1:], cockroach)
	}
}

func relationsQuery(cmd *sqlsplit.Command, letters string, cockroach bool) []catalogQuery {
	var f conditions
	var kinds []string
	for _, letter := range letters {
		kinds = append(kinds, relationKinds[letter])
	}
	f.and("c.relkind IN (" + strings.Join(kinds, ",") + ")")
	f.named(cmd, "n.nspname", "c.relname", "pg_catalog.pg_table_is_visible(c.oid)")
	columns, joins := "", ""
	if strings.Contains(letters, "i") {
		columns += `, t.relname AS "Table"`
		joins = `
     LEFT JOIN pg_catalog.pg_index i ON i.indexrelid = c.oid LEFT JOIN pg_catalog.pg_class t ON t.oid = i.indrelid`
	}
	if cmd.More {
		if !cockroach {
			columns += `, pg_catalog.pg_size_pretty(pg_catalog.pg_table_size(c.oid)) AS "Size"`
		}
		columns += `, pg_catalog.obj_description(c.oid, 'pg_class') AS "Description"`
	}
	return []catalogQuery{{args: f.args, sql: `SELECT n.nspname AS "Schema", c.relname AS "Name", ` + relationKind + ` AS "Type",
       pg_catalog.pg_get_userbyid(c.relowner) AS "Owner"` + columns + `
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace` + joins + f.sql() + `
ORDER BY 1, 2`}}
}

func functionsQuery(cmd *sqlsplit.Command, letters string) []catalogQuery {
	var f conditions
	var kinds []string
	for _, letter := range letters {
		if kind, ok := functionKinds[letter]; ok {
			kinds = append(kinds, kind)
		}
	}
	const trigger = "p.prorettype = 'pg_catalog.trigger'::pg_catalog.regtype"
	switch {
	case len(kinds) > 0 && strings.Contains(letters, "t"):
		f.and("(p.prokind IN (" + strings.Join(kinds, ",") + ") OR " + trigger + ")")
	case len(kinds) > 0:
		f.and("p.prokind IN (" + strings.Join(kinds, ",") + ")")
	case letters != "":
		f.and(trigger)
	}
	f.named(cmd, "n.nspname", "p.proname", "pg_catalog.pg_function_is_visible(p.oid)")
	columns := ""
	if cmd.More {
		columns = `,
       CASE p.provolatile WHEN 'i' THEN 'immutable' WHEN 's' THEN 'stable' ELSE 'volatile' END AS "Volatility",
       CASE WHEN p.prosecdef THEN 'definer' ELSE 'invoker' END AS "Security",
       pg_catalog.pg_get_userbyid(p.proowner) AS "Owner", (SELECT l.lanname FROM pg_catalog.pg_language l WHERE l.oid = p.prolang) AS "Language",
       pg_catalog.obj_description(p.oid, 'pg_proc') AS "Description"`
	}
	return []catalogQuery{{args: f.args, sql: `SELECT n.nspname AS "Schema", p.proname AS "Name", pg_catalog.pg_get_function_result(p.oid) AS "Result data type",
       pg_catalog.pg_get_function_arguments(p.oid) AS "Argument data types",
       CASE p.prokind WHEN 'a' THEN 'aggregate' WHEN 'w' THEN 'window' WHEN 'p' THEN 'procedure' ELSE CASE WHEN ` + trigger + ` THEN 'trigger' ELSE 'function' END END AS "Type"` + columns + `
FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace` + f.sql() + `
ORDER BY 1, 2, 4`}}
}

// functionSource is the source of every function of a name, or of the one whose argument types stand after it.
func functionSource(text string) catalogQuery {
	const from = `SELECT pg_catalog.pg_get_functiondef(p.oid) AS "Definition"
FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace`
	if strings.Contains(text, "(") {
		return catalogQuery{sql: from + "\nWHERE p.oid = pg_catalog.to_regprocedure($1)", args: []string{text}}
	}
	f := conditions{where: []string{"p.prokind <> 'a'"}}
	f.named(&sqlsplit.Command{Args: []string{text}}, "n.nspname", "p.proname", "pg_catalog.pg_function_is_visible(p.oid)")
	return catalogQuery{sql: from + f.sql() + "\nORDER BY n.nspname, p.proname, p.oid", args: f.args}
}

// relationQueries are \d with a name: the columns of each relation it matches, then what else each has.
func relationQueries(cmd *sqlsplit.Command, cockroach bool) []catalogQuery {
	var f conditions
	f.and("c.relkind IN ('r','p','v','m','i','I','S','f','c')")
	f.named(cmd, "n.nspname", "c.relname", "pg_catalog.pg_table_is_visible(c.oid)")
	storage, comments := "", ""
	if cmd.More {
		if !cockroach {
			storage = `,
       CASE a.attstorage WHEN 'p' THEN 'plain' WHEN 'e' THEN 'external' WHEN 'm' THEN 'main' WHEN 'x' THEN 'extended' END AS "Storage"`
		}
		comments = `,
       pg_catalog.col_description(a.attrelid, a.attnum) AS "Description"`
	}
	columns := catalogQuery{args: f.args, sql: `SELECT n.nspname || '.' || c.relname AS "Relation", a.attname AS "Column", pg_catalog.format_type(a.atttypid, a.atttypmod) AS "Type",
       (SELECT co.collname FROM pg_catalog.pg_collation co, pg_catalog.pg_type t
        WHERE co.oid = a.attcollation AND t.oid = a.atttypid AND a.attcollation <> t.typcollation) AS "Collation",
       CASE WHEN a.attnotnull THEN 'not null' ELSE '' END AS "Nullable",
       CASE WHEN a.attidentity = 'a' THEN 'generated always as identity'
            WHEN a.attidentity = 'd' THEN 'generated by default as identity'
            WHEN a.attgenerated = 's' THEN 'generated always as (' || pg_catalog.pg_get_expr(d.adbin, d.adrelid) || ') stored'
            WHEN a.attgenerated = 'v' THEN 'generated always as (' || pg_catalog.pg_get_expr(d.adbin, d.adrelid) || ')'
            ELSE pg_catalog.pg_get_expr(d.adbin, d.adrelid) END AS "Default"` + storage + comments + `
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
     JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
     LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum` + f.sql() + `
ORDER BY n.nspname, c.relname, a.attnum`}

	parts := []string{
		`SELECT m.relation, 1, 'index', i.relname::text, pg_catalog.pg_get_indexdef(x.indexrelid)
FROM matched m JOIN pg_catalog.pg_index x ON x.indrelid = m.oid JOIN pg_catalog.pg_class i ON i.oid = x.indexrelid`,
		`SELECT m.relation, 1, 'index', m.relation, pg_catalog.pg_get_indexdef(m.oid) FROM matched m WHERE m.relkind IN ('i','I')`,
		`SELECT m.relation, 2, CASE r.contype WHEN 'p' THEN 'primary key' WHEN 'u' THEN 'unique' WHEN 'c' THEN 'check'
         WHEN 'x' THEN 'exclusion' ELSE 'foreign key' END, r.conname::text, pg_catalog.pg_get_constraintdef(r.oid, true)
FROM matched m JOIN pg_catalog.pg_constraint r ON r.conrelid = m.oid AND r.contype IN ('p','u','c','x','f')`,
		`SELECT m.relation, 3, 'referenced by', r.conrelid::pg_catalog.regclass::text || '.' || r.conname, pg_catalog.pg_get_constraintdef(r.oid, true)
FROM matched m JOIN pg_catalog.pg_constraint r ON r.confrelid = m.oid AND r.contype = 'f'`,
		`SELECT m.relation, 4, 'trigger', t.tgname::text, pg_catalog.pg_get_triggerdef(t.oid, true)
FROM matched m JOIN pg_catalog.pg_trigger t ON t.tgrelid = m.oid AND NOT t.tgisinternal`,
	}
	if !cockroach {
		parts = append(parts,
			`SELECT m.relation, 5, 'policy', p.polname::text, pg_catalog.concat_ws(' ', 'USING (' || pg_catalog.pg_get_expr(p.polqual, p.polrelid) || ')',
         'WITH CHECK (' || pg_catalog.pg_get_expr(p.polwithcheck, p.polrelid) || ')')
FROM matched m JOIN pg_catalog.pg_policy p ON p.polrelid = m.oid`,
			`SELECT m.relation, 6, 'partition key', '', pg_catalog.pg_get_partkeydef(m.oid) FROM matched m WHERE m.relkind = 'p'`,
			`SELECT m.relation, 6, CASE WHEN c.relispartition THEN 'partition of' ELSE 'inherits' END, i.inhparent::pg_catalog.regclass::text,
       COALESCE(pg_catalog.pg_get_expr(c.relpartbound, c.oid), '')
FROM matched m JOIN pg_catalog.pg_class c ON c.oid = m.oid JOIN pg_catalog.pg_inherits i ON i.inhrelid = m.oid AND m.relkind NOT IN ('i','I')`,
			`SELECT m.relation, 6, 'partition', i.inhrelid::pg_catalog.regclass::text, COALESCE(pg_catalog.pg_get_expr(c.relpartbound, c.oid), '')
FROM matched m JOIN pg_catalog.pg_inherits i ON i.inhparent = m.oid AND m.relkind = 'p' JOIN pg_catalog.pg_class c ON c.oid = i.inhrelid`,
			`SELECT m.relation, 7, 'sequence', '', pg_catalog.format('%s from %s, %s to %s, by %s', pg_catalog.format_type(s.seqtypid, NULL), s.seqstart, s.seqmin, s.seqmax, s.seqincrement)
FROM matched m JOIN pg_catalog.pg_sequence s ON s.seqrelid = m.oid`)
	}
	if cmd.More {
		parts = append(parts,
			`SELECT m.relation, 8, 'definition', '', pg_catalog.pg_get_viewdef(m.oid, true) FROM matched m WHERE m.relkind IN ('v','m')`,
			`SELECT m.relation, 9, 'comment', '', pg_catalog.obj_description(m.oid, 'pg_class') FROM matched m WHERE pg_catalog.obj_description(m.oid, 'pg_class') IS NOT NULL`)
	}
	return []catalogQuery{columns, {args: f.args, optional: true, sql: `WITH matched AS (
SELECT c.oid, c.relkind, n.nspname || '.' || c.relname AS relation
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace` + f.sql() + `
)
SELECT relation AS "Relation", kind AS "Kind", name AS "Name", definition AS "Definition"
FROM (` + strings.Join(parts, "\nUNION ALL\n") + `) AS parts (relation, place, kind, name, definition)
ORDER BY relation, place, name`}}
}
