package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const relationSQL = `
SELECT c.oid, c.relkind::text,
       COALESCE(pg_catalog.obj_description(c.oid, 'pg_class'), ''),
       pg_catalog.pg_get_userbyid(c.relowner),
       COALESCE(t.spcname, ''),
       pg_catalog.pg_relation_size(c.oid),
       pg_catalog.pg_total_relation_size(c.oid),
       ` + sizedEstimateSQL + `,
       COALESCE(pg_catalog.pg_get_partkeydef(c.oid), ''),
       CASE WHEN am.amname <> 'heap' THEN am.amname ELSE '' END,
       COALESCE(pg_catalog.array_to_string(c.reloptions, ', '), '')
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_tablespace t ON t.oid = c.reltablespace
LEFT JOIN pg_catalog.pg_am am ON am.oid = c.relam
WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'v', 'm', 'f')`

// columnsSQL is a relation's columns, between what equal_schema is read by and that of each.
const columnsSQL = `%s
SELECT a.attname, a.attnum,
       pg_catalog.format_type(a.atttypid, a.atttypmod), t.typcategory::text, t.typname,
       NOT a.attnotnull,
       COALESCE(pg_catalog.pg_get_expr(d.adbin, d.adrelid), ''),
       COALESCE(pg_catalog.col_description(a.attrelid, a.attnum), ''),
       a.attidentity::text, a.attgenerated::text,
       CASE WHEN t.typtype = 'e'
            THEN ARRAY(SELECT e.enumlabel FROM pg_catalog.pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder)
            ELSE '{}'::text[] END,
       CASE WHEN a.attcollation <> t.typcollation THEN COALESCE(
            (SELECT 'COLLATE ' || CASE WHEN n.nspname = 'pg_catalog' THEN '' ELSE pg_catalog.quote_ident(n.nspname) || '.' END || pg_catalog.quote_ident(c.collname)
             FROM pg_catalog.pg_collation c JOIN pg_catalog.pg_namespace n ON n.oid = c.collnamespace WHERE c.oid = a.attcollation), '')
            ELSE '' END,
       %s
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY a.attnum`

var (
	relationColumnsSQL = fmt.Sprintf(columnsSQL, equalWith, equalSQL)
	// CockroachDB has no operators of a login's own.
	cockroachColumnsSQL = fmt.Sprintf(columnsSQL, "", "''")
)

// What an identity column's sequence has that a new one's has not.
const identitiesSQL = `
SELECT a.attname, pg_catalog.concat_ws(' ',
       CASE WHEN s.seqstart <> CASE WHEN s.seqincrement > 0 THEN s.seqmin ELSE s.seqmax END THEN 'START WITH ' || s.seqstart END,
       CASE WHEN s.seqincrement <> 1 THEN 'INCREMENT BY ' || s.seqincrement END,
       CASE WHEN s.seqmin <> CASE WHEN s.seqincrement > 0 THEN 1 ELSE -l.most - 1 END THEN 'MINVALUE ' || s.seqmin END,
       CASE WHEN s.seqmax <> CASE WHEN s.seqincrement > 0 THEN l.most ELSE -1 END THEN 'MAXVALUE ' || s.seqmax END,
       CASE WHEN s.seqcache <> 1 THEN 'CACHE ' || s.seqcache END,
       CASE WHEN s.seqcycle THEN 'CYCLE' END)
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_depend d ON d.classid = 'pg_catalog.pg_class'::regclass AND d.refclassid = 'pg_catalog.pg_class'::regclass
     AND d.refobjid = a.attrelid AND d.refobjsubid = a.attnum AND d.deptype = 'i'
JOIN pg_catalog.pg_sequence s ON s.seqrelid = d.objid
CROSS JOIN LATERAL (SELECT CASE pg_catalog.format_type(s.seqtypid, NULL) WHEN 'smallint' THEN 32767 WHEN 'integer' THEN 2147483647 ELSE 9223372036854775807 END AS most) l
WHERE a.attrelid = $1 AND a.attidentity <> ''`

const constraintsSQL = `
SELECT con.conname, con.contype::text,
       ARRAY(SELECT a.attname FROM pg_catalog.unnest(con.conkey) WITH ORDINALITY k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.attnum ORDER BY k.ord),
       pg_catalog.pg_get_constraintdef(con.oid, true),
       COALESCE(fn.nspname, ''), COALESCE(fc.relname, ''),
       ARRAY(SELECT a.attname FROM pg_catalog.unnest(con.confkey) WITH ORDINALITY k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.attnum ORDER BY k.ord),
       COALESCE(con.confdeltype::text, ''), COALESCE(con.confupdtype::text, '')
FROM pg_catalog.pg_constraint con
LEFT JOIN pg_catalog.pg_class fc ON fc.oid = con.confrelid
LEFT JOIN pg_catalog.pg_namespace fn ON fn.oid = fc.relnamespace
WHERE con.conrelid = $1 AND con.contype IN ('p', 'u', 'c', 'f', 'x')
ORDER BY CASE con.contype WHEN 'p' THEN 0 WHEN 'u' THEN 1 WHEN 'f' THEN 2 WHEN 'c' THEN 3 ELSE 4 END, con.conname`

const indexesSQL = `
SELECT ci.relname, pg_catalog.pg_get_indexdef(i.indexrelid), i.indisunique, i.indisprimary, am.amname,
       pg_catalog.pg_relation_size(i.indexrelid),
       ARRAY(SELECT pg_catalog.pg_get_indexdef(i.indexrelid, k, true) FROM pg_catalog.generate_series(1, i.indnkeyatts) k),
       ARRAY(SELECT a.attname::text FROM pg_catalog.unnest(i.indkey) WITH ORDINALITY k(num, at)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.num
             WHERE k.at > i.indnkeyatts ORDER BY k.at)
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class ci ON ci.oid = i.indexrelid
JOIN pg_catalog.pg_am am ON am.oid = ci.relam
WHERE i.indrelid = $1
ORDER BY i.indisprimary DESC, ci.relname`

const triggersSQL = `
SELECT tgname, pg_catalog.pg_get_triggerdef(oid, true), tgenabled <> 'D'
FROM pg_catalog.pg_trigger
WHERE tgrelid = $1 AND NOT tgisinternal
ORDER BY tgname`

const parentsSQL = `
SELECT c.relispartition, p.relname::text, n.nspname::text, COALESCE(pg_catalog.pg_get_expr(c.relpartbound, c.oid), '')
FROM pg_catalog.pg_inherits i
JOIN pg_catalog.pg_class c ON c.oid = i.inhrelid
JOIN pg_catalog.pg_class p ON p.oid = i.inhparent
JOIN pg_catalog.pg_namespace n ON n.oid = p.relnamespace
WHERE i.inhrelid = $1
ORDER BY i.inhseqno`

const viewDefSQL = `SELECT pg_catalog.pg_get_viewdef($1::oid, true)`

const foreignServerSQL = `
SELECT s.srvname FROM pg_catalog.pg_foreign_table ft
JOIN pg_catalog.pg_foreign_server s ON s.oid = ft.ftserver
WHERE ft.ftrelid = $1`

var constraintKinds = map[string]dbselectv1.ConstraintKind{
	"p": dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY,
	"u": dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE,
	"c": dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK,
	"f": dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY,
	"x": dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION,
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	var oid uint32
	var relkind, comment, owner, tablespace string
	var clauses tableClauses
	var size, totalSize int64
	var tuples float64
	err := d.pool.QueryRow(ctx, d.relationSQL(), schema, name).
		Scan(&oid, &relkind, &comment, &owner, &tablespace, &size, &totalSize, &tuples, &clauses.partitionKey, &clauses.accessMethod, &clauses.options)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to describe relation: %w", err)
	}
	r := &dbselectv1.RelationDetails{}
	r.SetSchema(schema)
	r.SetName(name)
	r.SetKind(relkinds[relkind])
	r.SetComment(comment)
	r.SetOwner(owner)
	r.SetTablespace(tablespace)
	r.SetOptions(clauses.options)
	r.SetAccessMethod(clauses.accessMethod)
	r.SetSizeBytes(uint64(max(size, 0)))
	r.SetTotalSizeBytes(uint64(max(totalSize, 0)))
	if d.cockroach && relkind == "r" {
		if tuples, err = d.cockroachEstimateOf(ctx, schema, name); err != nil {
			return nil, fmt.Errorf("failed to read the statistics: %w", err)
		}
	}
	r.SetEstimatedRows(tuples)

	if err := d.parents(ctx, r, oid, clauses); err != nil {
		return nil, fmt.Errorf("failed to read the tables it inherits: %w", err)
	}
	hidden, err := d.hiddenOf(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	columns := relationColumnsSQL
	if d.cockroach {
		columns = cockroachColumnsSQL
	}
	err = each(ctx, d.pool, columns, []any{oid}, func(row pgx.CollectableRow) error {
		var c dbselectv1.ColumnDetails
		var colName, dataType, typcategory, typname, defaultValue, colComment, identity, generated, collation, equal string
		var attnum int16
		var nullable bool
		var labels []string
		err := row.Scan(&colName, &attnum, &dataType, &typcategory, &typname, &nullable,
			&defaultValue, &colComment, &identity, &generated, &labels, &collation, &equal)
		if err != nil {
			return err
		}
		if slices.Contains(hidden, colName) {
			return nil
		}
		c.SetName(colName)
		c.SetOrdinal(uint32(attnum))
		c.SetDataType(dataType)
		c.SetCategory(category(typcategory, typname))
		c.SetNullable(nullable)
		c.SetComment(colComment)
		c.SetEnumLabels(labels)
		c.SetCollation(collation)
		if equal != "" {
			c.SetEqualSchema(equal)
		}
		switch identity {
		case "a":
			c.SetIdentity("always")
		case "d":
			c.SetIdentity("by default")
		}
		if generated != "" {
			c.SetGenerated(defaultValue)
			if generated == "v" {
				c.SetBeyond("VIRTUAL")
			}
		} else {
			c.SetDefaultValue(defaultValue)
		}
		r.SetColumns(append(r.GetColumns(), &c))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe columns: %w", err)
	}
	if !d.cockroach && slices.ContainsFunc(r.GetColumns(), func(c *dbselectv1.ColumnDetails) bool { return c.GetIdentity() != "" }) {
		err = each(ctx, d.pool, identitiesSQL, []any{oid}, func(row pgx.CollectableRow) error {
			var column, settings string
			if err := row.Scan(&column, &settings); err != nil {
				return err
			}
			if c := engine.ColumnOf(r, column); c != nil && settings != "" {
				c.SetBeyond("(" + settings + ")")
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("failed to describe identity columns: %w", err)
		}
	}

	err = each(ctx, d.pool, constraintsSQL, []any{oid}, func(row pgx.CollectableRow) error {
		var conName, contype, definition, refSchema, refTable, deleteType, updateType string
		var columns, refColumns []string
		if err := row.Scan(&conName, &contype, &columns, &definition, &refSchema, &refTable, &refColumns, &deleteType, &updateType); err != nil {
			return err
		}
		con := dbselectv1.Constraint_builder{
			Name:              proto.String(conName),
			Kind:              constraintKinds[contype].Enum(),
			Columns:           columns,
			Definition:        proto.String(definition),
			ReferencedSchema:  proto.String(refSchema),
			ReferencedTable:   proto.String(refTable),
			ReferencedColumns: refColumns,
		}.Build()
		switch contype {
		case "f":
			con.SetOnDelete(strings.ToUpper(deleteActions[deleteType]))
			con.SetOnUpdate(strings.ToUpper(deleteActions[updateType]))
		case "c":
			con.SetCheck(checkCondition(definition))
		}
		if !d.cockroach {
			con.SetBeyond(clausesOf(definition))
		}
		r.SetConstraints(append(r.GetConstraints(), con))
		if contype == "p" {
			r.SetPrimaryKey(columns)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe constraints: %w", err)
	}
	pk := make(map[string]bool, len(r.GetPrimaryKey()))
	for _, c := range r.GetPrimaryKey() {
		pk[c] = true
	}
	for _, c := range r.GetColumns() {
		c.SetPrimaryKey(pk[c.GetName()])
	}
	key, err := d.rowKey(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r.SetRowKey(key)

	err = each(ctx, d.pool, indexesSQL, []any{oid}, func(row pgx.CollectableRow) error {
		var idxName, definition, method string
		var unique, primary bool
		var idxSize int64
		var columns, include []string
		if err := row.Scan(&idxName, &definition, &unique, &primary, &method, &idxSize, &columns, &include); err != nil {
			return err
		}
		r.SetIndexes(append(r.GetIndexes(), dbselectv1.Index_builder{
			Name:       proto.String(idxName),
			Definition: proto.String(definition),
			Unique:     proto.Bool(unique),
			Primary:    proto.Bool(primary),
			Method:     proto.String(method),
			Columns:    columns,
			SizeBytes:  proto.Uint64(uint64(max(idxSize, 0))),
			Include:    include,
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe indexes: %w", err)
	}

	err = each(ctx, d.pool, triggersSQL, []any{oid}, func(row pgx.CollectableRow) error {
		var trgName, definition string
		var enabled bool
		if err := row.Scan(&trgName, &definition, &enabled); err != nil {
			return err
		}
		r.SetTriggers(append(r.GetTriggers(), dbselectv1.Trigger_builder{
			Name:       proto.String(trgName),
			Definition: proto.String(definition),
			Enabled:    proto.Bool(enabled),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe triggers: %w", err)
	}

	if d.cockroach {
		// pg_get_viewdef finds a view by its name alone, so a view of that name in another schema answers.
		var create string
		if err := d.pool.QueryRow(ctx, "SELECT create_statement FROM [SHOW CREATE "+ident(schema, name)+"]").Scan(&create); err != nil {
			return nil, fmt.Errorf("failed to read the definition: %w", err)
		}
		r.SetDefinition(create)
		return r, nil
	}
	var body string
	switch relkind {
	case "v", "m":
		if err := d.pool.QueryRow(ctx, viewDefSQL, oid).Scan(&body); err != nil {
			return nil, fmt.Errorf("failed to read view definition: %w", err)
		}
		if relkind == "v" {
			r.SetViewQuery(strings.TrimSpace(body))
		}
	case "f":
		if err := d.pool.QueryRow(ctx, foreignServerSQL, oid).Scan(&body); err != nil {
			return nil, fmt.Errorf("failed to read foreign server: %w", err)
		}
	}
	r.SetDefinition(definition(r, body, clauses))
	return r, nil
}

// parents sets the tables a table has its columns from, and says them, and how it is divided, in its options.
func (d *DB) parents(ctx context.Context, r *dbselectv1.RelationDetails, oid uint32, clauses tableClauses) error {
	if d.cockroach || r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_VIEW {
		return nil
	}
	var says []string
	err := each(ctx, d.pool, parentsSQL, []any{oid}, func(row pgx.CollectableRow) error {
		var partition bool
		var name, schema, bounds string
		if err := row.Scan(&partition, &name, &schema, &bounds); err != nil {
			return err
		}
		written := ident(name)
		if schema != r.GetSchema() {
			name, written = schema+"."+name, ident(schema, name)
		}
		if partition {
			r.SetPartitionOf(name)
			says = append(says, "PARTITION OF "+written+" "+bounds)
			return nil
		}
		r.SetInherits(append(r.GetInherits(), name))
		says = append(says, "INHERITS ("+written+")")
		return nil
	})
	if clauses.partitionKey != "" {
		says = append(says, "PARTITION BY "+clauses.partitionKey)
	}
	if len(says) > 0 {
		if clauses.options != "" {
			says = append(says, "WITH ("+clauses.options+")")
		}
		r.SetOptions(strings.Join(says, " "))
	}
	return err
}

// checkCondition is a check's condition, from its definition: CHECK (condition), and NOT VALID or NO INHERIT after.
func checkCondition(definition string) string {
	condition, _ := divideCheck(definition)
	return condition
}

// divideCheck is a check's condition, and what follows it.
func divideCheck(definition string) (condition, rest string) {
	_, condition, ok := strings.Cut(definition, "(")
	if !ok {
		return "", ""
	}
	depth := 1
	for i := 0; i < len(condition); i++ {
		switch condition[i] {
		case '\'', '"':
			if end := strings.IndexByte(condition[i+1:], condition[i]); end >= 0 {
				i += end + 1
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return strings.TrimSpace(condition[:i]), strings.TrimSpace(condition[i+1:])
			}
		}
	}
	return strings.TrimSpace(condition), ""
}
