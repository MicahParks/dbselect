package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

// A relation is found by its owner and name, :1 and :2, as every query after it is. A materialized view is both
// a table and itself: the view comes first.
const (
	relationSQL = `
SELECT o.object_type, c.comments, NVL(t.num_rows, -1), t.iot_type, t.row_movement, NVL(t.temporary, 'N'),
       CASE WHEN EXISTS (SELECT 1 FROM sys.all_external_tables e WHERE e.owner = o.owner AND e.table_name = o.object_name)
            THEN 1 ELSE 0 END,
       NVL(t.partitioned, 'NO'), NVL(t.duration, ' ')
FROM sys.all_objects o
LEFT JOIN sys.all_tables t ON t.owner = o.owner AND t.table_name = o.object_name
LEFT JOIN sys.all_tab_comments c ON c.owner = o.owner AND c.table_name = o.object_name
WHERE o.owner = :1 AND o.object_name = :2 AND o.subobject_name IS NULL
  AND o.object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW')
ORDER BY CASE o.object_type WHEN 'MATERIALIZED VIEW' THEN 0 ELSE 1 END
FETCH FIRST 1 ROWS ONLY`

	// Columns as SELECT * has them, and then the invisible ones: those Oracle made are in neither.
	columnsSQL = `
SELECT c.column_name, NVL(c.column_id, 0), c.data_type, c.data_length, NVL(c.char_length, 0), c.char_used,
       c.data_precision, c.data_scale, c.nullable, c.virtual_column, NVL(c.identity_column, 'NO'), m.comments,
       c.data_default, NVL(c.default_on_null, 'NO'), NVL(c.collation, ' '),
       CASE WHEN c.identity_column = 'YES' THEN (SELECT i.generation_type || ': ' || i.identity_options FROM sys.all_tab_identity_cols i
        WHERE i.owner = c.owner AND i.table_name = c.table_name AND i.column_name = c.column_name) END, c.hidden_column, {newer}
FROM sys.all_tab_cols c
LEFT JOIN sys.all_col_comments m ON m.owner = c.owner AND m.table_name = c.table_name AND m.column_name = c.column_name
WHERE c.owner = :1 AND c.table_name = :2 AND (c.hidden_column = 'NO' OR c.user_generated = 'YES')
ORDER BY c.column_id NULLS LAST, c.internal_column_id`

	// newerColumns are a vector's dimensions and format, and a column's domain, which Oracle has had since 23ai.
	newerColumns = `c.vector_info, CASE WHEN c.domain_name IS NOT NULL THEN c.domain_owner || '.' || c.domain_name END`

	// A check's columns are its rows without a position. The parent's name comes with its columns: a second reading
	// of all_constraints is of the whole dictionary, seconds long in a pluggable database.
	constraintsSQL = `
SELECT c.constraint_name, c.constraint_type, cc.column_name, rc.owner, rc.table_name, rc.column_name, c.delete_rule,
       c.search_condition_vc, c.generated, c.deferrable, c.deferred, c.status, c.validated
FROM sys.all_constraints c
LEFT JOIN sys.all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name AND cc.table_name = c.table_name
LEFT JOIN sys.all_cons_columns rc ON rc.owner = c.r_owner AND rc.constraint_name = c.r_constraint_name AND rc.position = cc.position
WHERE c.owner = :1 AND c.table_name = :2 AND c.constraint_type IN ('P', 'U', 'R', 'C')
ORDER BY c.constraint_name, cc.position, cc.column_name`

	indexesSQL = `
SELECT i.owner, i.index_name, i.uniqueness, i.index_type, ic.column_name, ic.descend, e.column_expression,
       CASE WHEN EXISTS (SELECT 1 FROM sys.all_constraints k WHERE k.owner = i.table_owner AND k.table_name = i.table_name
                         AND k.constraint_type = 'P' AND k.index_name = i.index_name) THEN 1 ELSE 0 END,
       ` + indexSettings + `
FROM sys.all_indexes i
JOIN sys.all_ind_columns ic ON ic.index_owner = i.owner AND ic.index_name = i.index_name
LEFT JOIN sys.all_ind_expressions e ON e.index_owner = i.owner AND e.index_name = i.index_name AND e.column_position = ic.column_position
WHERE i.table_owner = :1 AND i.table_name = :2 AND i.index_type <> 'LOB'
ORDER BY i.index_name, ic.column_position`

	triggersSQL = `
SELECT trigger_name, owner, table_owner, status, description, when_clause, trigger_body
FROM sys.all_triggers
WHERE table_owner = :1 AND table_name = :2
ORDER BY trigger_name`

	viewSQL  = `SELECT text FROM sys.all_views WHERE owner = :1 AND view_name = :2`
	mviewSQL = `SELECT query FROM sys.all_mviews WHERE owner = :1 AND mview_name = :2`

	// metadataTransforms leave the storage and the terminator out of DBMS_METADATA's DDL, for the session that
	// asks for it.
	metadataTransforms = `
BEGIN
  SYS.DBMS_METADATA.SET_TRANSFORM_PARAM(SYS.DBMS_METADATA.SESSION_TRANSFORM, 'SEGMENT_ATTRIBUTES', FALSE);
  SYS.DBMS_METADATA.SET_TRANSFORM_PARAM(SYS.DBMS_METADATA.SESSION_TRANSFORM, 'SQLTERMINATOR', FALSE);
END;`
	tableDDLSQL = `SELECT SYS.DBMS_METADATA.GET_DDL('TABLE', :1, :2) FROM sys.dual`

	// A table's segments are its own, its indexes', and its LOBs': USER_SEGMENTS, so the login's own tables only.
	sizesSQL = `
SELECT NVL(SUM(CASE WHEN s.segment_name = :1 THEN s.bytes END), 0), NVL(SUM(s.bytes), 0)
FROM sys.user_segments s
WHERE s.segment_name = :2
   OR s.segment_name IN (SELECT index_name FROM sys.user_indexes WHERE table_name = :3)
   OR s.segment_name IN (SELECT segment_name FROM sys.user_lobs WHERE table_name = :4)`

	// The keys a row key may be: enabled primary and unique keys, and unique indexes of columns alone.
	keysSQL = `
SELECT c.constraint_name, c.constraint_type, cc.column_name, cc.position
FROM sys.all_constraints c
JOIN sys.all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name AND cc.table_name = c.table_name
WHERE c.owner = :1 AND c.table_name = :2 AND c.constraint_type IN ('P', 'U') AND c.status = 'ENABLED'
UNION ALL
SELECT i.index_name, 'I', ic.column_name, ic.column_position
FROM sys.all_indexes i
JOIN sys.all_ind_columns ic ON ic.index_owner = i.owner AND ic.index_name = i.index_name
WHERE i.table_owner = :3 AND i.table_name = :4 AND i.uniqueness = 'UNIQUE' AND i.index_type IN ('NORMAL', 'NORMAL/REV')
ORDER BY 1, 2, 4`
)

// rowID is Oracle's row id as a row key: a pseudocolumn, which no column may be named.
const rowID = "ROWID"

var constraintKinds = map[string]dbselectv1.ConstraintKind{
	"P": dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY,
	"U": dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE,
	"R": dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY,
	"C": dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK,
}

// notNullCheck is the check Oracle makes for a column declared NOT NULL, which the column says already.
var notNullCheck = regexp.MustCompile(`^"[^"]+" IS NOT NULL$`)

// relationInfo is what a relation's lookup tells about it.
type relationInfo struct {
	kind     string
	comment  string
	estimate int64
	// keyless is a table whose ROWID may stand in for a key: a heap table, not temporary or external, whose rows
	// do not move.
	keyless bool
	// options are what the table is beside a heap of its columns.
	options string
}

type columnInfo struct {
	name     string
	declared string
	nullable bool
	// collation is the column's own, where it is not the session's.
	collation string
}

func (d *DB) lookup(ctx context.Context, schema, name string) (relationInfo, error) {
	var r relationInfo
	if d.plan != nil {
		planned := d.plan.Relation(name)
		if planned == nil {
			return r, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
		}
		for kind, is := range relationKinds {
			if is == planned.GetKind() {
				r.kind = kind
			}
		}
		return r, nil
	}
	var comment, iot, movement sql.NullString
	var temporary, partitioned, duration string
	var external int
	err := d.one(ctx, relationSQL, schema, name).Scan(&r.kind, &comment, &r.estimate, &iot, &movement, &temporary, &external, &partitioned, &duration)
	if errors.Is(err, sql.ErrNoRows) {
		return r, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return r, fmt.Errorf("failed to look up the relation: %w", err)
	}
	r.comment = comment.String
	r.options = optionsOf(iot.String, temporary == "Y", strings.TrimSpace(duration), partitioned == "YES", external == 1)
	r.keyless = r.kind == "TABLE" && !iot.Valid && movement.String == "DISABLED" && temporary == "N" && external == 0
	return r, nil
}

// Relation runs its dictionary queries at once on the pool, so a cold server's wait is its slowest parse rather
// than their sum, and leaves a table's DBMS_METADATA DDL, the slowest, to Definition.
func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	target := []any{schema, name}
	var (
		found       relationInfo
		details     []*dbselectv1.ColumnDetails
		constraints []*dbselectv1.Constraint
		indexes     []*dbselectv1.Index
		triggers    []*dbselectv1.Trigger
		candidates  keyCandidates
		sizes       [2]int64
		sized       bool
	)
	g, gctx := crash.WithContext(ctx)
	g.Go(func() (err error) {
		found, err = d.lookup(gctx, schema, name)
		return err
	})
	g.Go(func() (err error) {
		details, err = d.describeColumns(gctx, schema, name)
		return err
	})
	g.Go(func() (err error) {
		constraints, err = d.constraints(gctx, target)
		return err
	})
	g.Go(func() (err error) {
		indexes, err = d.indexes(gctx, schema, name, target)
		return err
	})
	g.Go(func() (err error) {
		triggers, err = d.triggers(gctx, target)
		return err
	})
	g.Go(func() (err error) {
		candidates, err = d.keyCandidates(gctx, schema, name)
		return err
	})
	if schema == d.info.Username {
		g.Go(func() error {
			sized = d.one(gctx, sizesSQL, name, name, name, name).Scan(&sizes[0], &sizes[1]) == nil
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	r := dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(name),
		Kind:          relationKinds[found.kind].Enum(),
		Comment:       proto.String(found.comment),
		EstimatedRows: proto.Float64(float64(found.estimate)),
		Columns:       details,
		Constraints:   constraints,
		Indexes:       indexes,
		Triggers:      triggers,
		Options:       proto.String(found.options),
	}.Build()
	columns := make([]columnInfo, len(details))
	for i, c := range details {
		columns[i] = columnInfo{name: c.GetName(), declared: c.GetDataType(), nullable: c.GetNullable(), collation: c.GetCollation()}
	}
	for _, c := range constraints {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
			r.SetPrimaryKey(c.GetColumns())
		}
	}
	for _, c := range details {
		c.SetPrimaryKey(slices.Contains(r.GetPrimaryKey(), c.GetName()))
	}
	if found.kind == "TABLE" {
		r.SetDefinitionDeferred(true)
		if sized {
			r.SetSizeBytes(uint64(sizes[0]))
			r.SetTotalSizeBytes(uint64(sizes[1]))
		}
	} else {
		r.SetDefinition(d.definition(ctx, schema, name, found.kind))
	}
	if hidden := invisibleOf(details); hidden != "" && found.kind != "TABLE" {
		r.SetOptions(strings.TrimSpace(found.options + " " + hidden))
	}
	if found.kind == "VIEW" {
		var text sql.NullString
		if err := d.one(ctx, viewSQL, schema, name).Scan(&text); err == nil {
			r.SetViewQuery(strings.TrimSpace(text.String))
			names, err := d.queryOrder(ctx, schema, name, details)
			if err != nil {
				return nil, err
			}
			r.SetViewColumns(namedApart(r.GetViewQuery(), names, r.GetOptions() != ""))
			if r.GetDefinition() != "" {
				r.SetDefinition("CREATE VIEW " + quote(schema, name) + viewColumns(r.GetViewColumns(), r.GetOptions()) + " AS\n" + r.GetViewQuery())
			}
		}
	}
	r.SetRowKey(candidates.key(columns, found))
	return r, nil
}

// Definition is the statement that made the relation, which Relation leaves out of a table's.
func (d *DB) Definition(ctx context.Context, schema, name string) (string, error) {
	found, err := d.lookup(ctx, schema, name)
	if err != nil {
		return "", err
	}
	return d.definition(ctx, schema, name, found.kind), nil
}

func (d *DB) triggers(ctx context.Context, target []any) ([]*dbselectv1.Trigger, error) {
	var out []*dbselectv1.Trigger
	err := d.each(ctx, triggersSQL, target, func(rows *sql.Rows) error {
		var triggerName, owner, tableOwner, status, description string
		var when, body sql.NullString
		if err := rows.Scan(&triggerName, &owner, &tableOwner, &status, &description, &when, &body); err != nil {
			return err
		}
		definition := triggerDefinition(description, when.String, body.String)
		if owner != tableOwner {
			definition = ownedTrigger(definition, owner, tableOwner)
		}
		out = append(out, dbselectv1.Trigger_builder{
			Name:       proto.String(triggerName),
			Definition: proto.String(definition),
			Enabled:    proto.Bool(status == "ENABLED"),
		}.Build())
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe triggers: %w", err)
	}
	return out, nil
}

func (d *DB) constraints(ctx context.Context, target []any) ([]*dbselectv1.Constraint, error) {
	var out []*dbselectv1.Constraint
	var constraint *dbselectv1.Constraint
	onDelete := ""
	finish := func() {
		if constraint != nil {
			if constraint.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
				constraint.SetDefinition(dialect.Constraint(constraint, onDelete))
			}
			out = append(out, constraint)
		}
	}
	err := d.each(ctx, constraintsSQL, target, func(rows *sql.Rows) error {
		var constraintName, constraintType, generated, deferrable, deferred, status, validated string
		var columnName, refSchema, refTable, refColumn, deleteRule, check sql.NullString
		if err := rows.Scan(&constraintName, &constraintType, &columnName, &refSchema, &refTable, &refColumn, &deleteRule, &check, &generated, &deferrable, &deferred, &status, &validated); err != nil {
			return err
		}
		if constraintType == "C" && generated == "GENERATED NAME" && notNullCheck.MatchString(strings.TrimSpace(check.String)) {
			return nil
		}
		if constraint == nil || constraint.GetName() != constraintName {
			finish()
			constraint = dbselectv1.Constraint_builder{
				Name:             proto.String(constraintName),
				Kind:             constraintKinds[constraintType].Enum(),
				ReferencedSchema: proto.String(refSchema.String),
				ReferencedTable:  proto.String(refTable.String),
				Beyond:           proto.String(stateOf(deferrable, deferred, status, validated)),
			}.Build()
			switch constraintType {
			case "C":
				constraint.SetDefinition("CHECK (" + strings.TrimSpace(check.String) + ")")
				constraint.SetCheck(strings.TrimSpace(check.String))
			case "R":
				constraint.SetOnDelete(deleteRule.String)
			}
			onDelete = deleteRule.String
			if onDelete == "NO ACTION" {
				onDelete = ""
			}
		}
		if columnName.Valid && !slices.Contains(constraint.GetColumns(), columnName.String) {
			constraint.SetColumns(append(constraint.GetColumns(), columnName.String))
		}
		if refColumn.Valid {
			constraint.SetReferencedColumns(append(constraint.GetReferencedColumns(), refColumn.String))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe constraints: %w", err)
	}
	finish()
	return out, nil
}

// stateOf is what a constraint says of when it holds, where it is not always and for every row.
func stateOf(deferrable, deferred, status, validated string) string {
	var out []string
	if deferrable == "DEFERRABLE" {
		if out = append(out, deferrable); deferred == "DEFERRED" {
			out = append(out, "INITIALLY DEFERRED")
		}
	}
	switch {
	case status == "DISABLED" && validated == "VALIDATED":
		out = append(out, "DISABLE VALIDATE")
	case status == "DISABLED":
		out = append(out, "DISABLE")
	case validated != "VALIDATED":
		out = append(out, "ENABLE NOVALIDATE")
	}
	return strings.Join(out, " ")
}

// invisibleOf names a view's invisible columns, as its options.
func invisibleOf(columns []*dbselectv1.ColumnDetails) string {
	var names []string
	for _, c := range columns {
		if c.GetInvisible() {
			names = append(names, c.GetName())
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "INVISIBLE (" + dialect.Columns(names) + ")"
}

// viewColumns are the names a view gives its columns, as they follow its name, those its options name invisible.
func viewColumns(columns []string, options string) string {
	parts := make([]string, len(columns))
	for i, c := range columns {
		parts[i] = quote(c)
		if strings.Contains(options, "("+parts[i]) || strings.Contains(options, ", "+parts[i]) {
			parts[i] += " INVISIBLE"
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// optionsOf are what a table is beside a heap of its columns, as its definition has them where it has a word for each.
func optionsOf(iot string, temporary bool, duration string, partitioned, external bool) string {
	var out []string
	if temporary {
		out = append(out, "GLOBAL TEMPORARY")
		if duration == "SYS$SESSION" {
			out = append(out, "ON COMMIT PRESERVE ROWS")
		}
	}
	if iot != "" {
		out = append(out, "ORGANIZATION INDEX")
	}
	if external {
		out = append(out, "ORGANIZATION EXTERNAL")
	}
	if partitioned {
		out = append(out, "PARTITIONED")
	}
	return strings.Join(out, " ")
}

func (d *DB) indexes(ctx context.Context, schema, name string, target []any) ([]*dbselectv1.Index, error) {
	rel := quote(schema, name)
	var out []*dbselectv1.Index
	var index *dbselectv1.Index
	var owner string
	var descending []bool
	finish := func() {
		if index != nil {
			index.SetDefinition(indexDefinition(owner, rel, index, descending))
			// A column in descending order is an expression to Oracle, of the column alone.
			if index.GetMethod() == "function-based normal" && !slices.ContainsFunc(index.GetColumns(), func(c string) bool { return !columnAlone.MatchString(c) }) {
				index.SetMethod("normal")
			}
		}
	}
	err := d.each(ctx, indexesSQL, target, func(rows *sql.Rows) error {
		var indexOwner, indexName, uniqueness, indexType, columnName, descend string
		var expression sql.NullString
		var settings sql.NullString
		var primary int
		if err := rows.Scan(&indexOwner, &indexName, &uniqueness, &indexType, &columnName, &descend, &expression, &primary, &settings); err != nil {
			return err
		}
		if index == nil || index.GetName() != indexName {
			finish()
			owner, descending = indexOwner, nil
			index = dbselectv1.Index_builder{
				Name:     proto.String(indexName),
				Unique:   proto.Bool(uniqueness == "UNIQUE"),
				Primary:  proto.Bool(primary == 1),
				Method:   proto.String(strings.ToLower(indexType)),
				Settings: strings.FieldsFunc(settings.String, func(r rune) bool { return r == '\n' }),
			}.Build()
			out = append(out, index)
		}
		part := columnName
		if expression.Valid {
			part = strings.TrimSpace(expression.String)
		}
		descending = append(descending, descend == "DESC")
		index.SetColumns(append(index.GetColumns(), part))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe indexes: %w", err)
	}
	finish()
	return out, nil
}

// columnAlone is a column's name, as an index has it or as its expression quotes it.
var columnAlone = regexp.MustCompile(`^("[^"]+"|[^"( ]+)$`)

// indexDefinition is the CREATE INDEX that makes the index, or the key it enforces. A part that is an expression is
// written as it is.
func indexDefinition(owner, rel string, i *dbselectv1.Index, descending []bool) string {
	parts := make([]string, len(i.GetColumns()))
	for n, c := range i.GetColumns() {
		if strings.ContainsAny(c, `"( `) {
			parts[n] = c
		} else {
			parts[n] = quote(c)
		}
		if descending[n] {
			parts[n] += " DESC"
		}
	}
	columns := " (" + strings.Join(parts, ", ") + ")"
	if i.GetPrimary() {
		return "PRIMARY KEY" + columns
	}
	definition := "CREATE "
	switch {
	case i.GetUnique():
		definition += "UNIQUE "
	case i.GetMethod() == "bitmap":
		definition += "BITMAP "
	}
	return definition + "INDEX " + quote(owner, i.GetName()) + " ON " + rel + columns
}

// definition is the statement that made the relation: a view's or a materialized view's query as Oracle keeps
// it, and a table's DDL from DBMS_METADATA, which a login may read for its own tables and, with
// SELECT_CATALOG_ROLE, any. A definition Oracle will not give is empty.
func (d *DB) definition(ctx context.Context, schema, name, kind string) string {
	switch kind {
	case "VIEW", "MATERIALIZED VIEW":
		query, head := viewSQL, "CREATE VIEW "
		if kind == "MATERIALIZED VIEW" {
			query, head = mviewSQL, "CREATE MATERIALIZED VIEW "
		}
		var text sql.NullString
		if err := d.one(ctx, query, schema, name).Scan(&text); err != nil || !text.Valid {
			return ""
		}
		return head + quote(schema, name) + " AS\n" + strings.TrimSpace(text.String)
	}
	ddl, err := d.metadata(ctx, tableDDLSQL, name, schema)
	if err != nil {
		return ""
	}
	return ddl
}

// alwaysIdentity is an identity GENERATED ALWAYS, which takes no number but its own.
const alwaysIdentity = "always"

// identitySettings are an identity column's first number and its step, as the catalog has them.
var identitySettings = regexp.MustCompile(`START WITH: (-?\d+), INCREMENT BY: (-?\d+)`)

// describeColumns are a relation's columns as SELECT * has them, and then its invisible ones, with their declared types.
func (d *DB) describeColumns(ctx context.Context, schema, name string) ([]*dbselectv1.ColumnDetails, error) {
	var out []*dbselectv1.ColumnDetails
	newer := "NULL, NULL"
	if d.major >= booleans {
		newer = newerColumns
	}
	err := d.each(ctx, strings.Replace(columnsSQL, "{newer}", newer, 1), []any{schema, name}, func(rows *sql.Rows) error {
		var columnName, dataType, nullable, virtual, identity, onNull, collation, hidden string
		var charUsed, comment, defaultValue, settings, vector, domain sql.NullString
		var ordinal uint32
		var length, charLength int
		var precision, scale sql.NullInt64
		err := rows.Scan(&columnName, &ordinal, &dataType, &length, &charLength, &charUsed, &precision, &scale,
			&nullable, &virtual, &identity, &comment, &defaultValue, &onNull, &collation, &settings, &hidden, &vector, &domain)
		if err != nil {
			return err
		}
		declared := typeName(dataType, length, charLength, charUsed.String, precision, scale)
		if vector.Valid {
			declared = vectorType(vector.String)
		}
		c := dbselectv1.ColumnDetails_builder{
			Name:     proto.String(columnName),
			Ordinal:  proto.Uint32(ordinal),
			DataType: proto.String(declared),
			Category: categoryOf(declared).Enum(),
			Nullable: proto.Bool(nullable == "Y"),
			Comment:  proto.String(comment.String),
		}.Build()
		if hidden == "YES" {
			c.SetInvisible(true)
		}
		expression := strings.TrimSpace(defaultValue.String)
		switch {
		case identity == "YES":
			c.SetIdentity("identity")
			if strings.HasPrefix(settings.String, "ALWAYS: ") {
				c.SetIdentity(alwaysIdentity)
			}
			if has := identitySettings.FindStringSubmatch(settings.String); has != nil && (has[1] != "1" || has[2] != "1") {
				c.SetBeyond("(START WITH " + has[1] + " INCREMENT BY " + has[2] + ")")
			}
		case virtual == "YES":
			c.SetGenerated(expression)
		// Oracle takes no default away: it is made NULL, as it is where there is none.
		case expression != "" && !strings.EqualFold(expression, "NULL"):
			c.SetDefaultValue(expression)
		}
		if onNull == "YES" && identity != "YES" {
			c.SetBeyond("DEFAULT ON NULL")
		}
		if domain.Valid {
			c.SetBeyond(strings.TrimSpace(c.GetBeyond() + " DOMAIN " + domain.String))
		}
		if collation = strings.TrimSpace(collation); collation != "" && collation != "USING_NLS_COMP" {
			c.SetCollation("COLLATE " + collation)
		}
		out = append(out, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe columns: %w", err)
	}
	return out, nil
}

// columns are describeColumns by name and type.
func (d *DB) columns(ctx context.Context, schema, name string) ([]columnInfo, error) {
	details, err := d.describeColumns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	out := make([]columnInfo, len(details))
	for i, c := range details {
		out[i] = columnInfo{name: c.GetName(), declared: c.GetDataType(), nullable: c.GetNullable(), collation: c.GetCollation()}
	}
	return out, nil
}

// rowKey is the columns an edit finds a row by, or none.
func (d *DB) rowKey(ctx context.Context, schema, name string) ([]string, error) {
	k, err := d.keyed(ctx, schema, name)
	return k.key, err
}

// keyedRelation is a relation, its columns, and its row key.
type keyedRelation struct {
	relationInfo
	columns []columnInfo
	key     []string
}

func (d *DB) keyed(ctx context.Context, schema, name string) (keyedRelation, error) {
	var k keyedRelation
	var err error
	if k.relationInfo, err = d.lookup(ctx, schema, name); err != nil {
		return k, err
	}
	if k.columns, err = d.columns(ctx, schema, name); err != nil {
		return k, err
	}
	candidates, err := d.keyCandidates(ctx, schema, name)
	k.key = candidates.key(k.columns, k.relationInfo)
	return k, err
}

// keyCandidates are the keys a row key may be: the primary key, and the unique keys and indexes by name, each of
// which shares its name with the index that enforces it and is a candidate apart.
type keyCandidates struct {
	names   []string
	parts   map[string][]string
	primary string
}

func (d *DB) keyCandidates(ctx context.Context, schema, name string) (keyCandidates, error) {
	k := keyCandidates{parts: map[string][]string{}}
	err := d.each(ctx, keysSQL, []any{schema, name, schema, name}, func(rows *sql.Rows) error {
		var name, kind, column string
		var position int
		if err := rows.Scan(&name, &kind, &column, &position); err != nil {
			return err
		}
		key := kind + " " + name
		if _, seen := k.parts[key]; !seen {
			k.names = append(k.names, key)
		}
		k.parts[key] = append(k.parts[key], column)
		if kind == "P" {
			k.primary = key
		}
		return nil
	})
	if err != nil {
		return k, fmt.Errorf("failed to look up the row key: %w", err)
	}
	return k, nil
}

// key is the primary key, else the unique key or index of fewest columns, then by name, none of which takes NULL,
// else the ROWID of a table whose rows stay where they are.
func (k keyCandidates) key(columns []columnInfo, found relationInfo) []string {
	if k.primary != "" {
		return k.parts[k.primary]
	}
	notNull := make(map[string]bool, len(columns))
	for _, c := range columns {
		notNull[c.name] = !c.nullable
	}
	var best []string
	for _, name := range k.names {
		usable := !slices.ContainsFunc(k.parts[name], func(c string) bool { return !notNull[c] })
		if usable && (best == nil || len(k.parts[name]) < len(best)) {
			best = k.parts[name]
		}
	}
	if best == nil && found.keyless {
		return []string{rowID}
	}
	return best
}
