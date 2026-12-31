package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	mssql "github.com/microsoft/go-mssqldb"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.DependencyReader = (*DB)(nil)

// The words of a DEPENDENCY_KIND_OTHER.
const (
	synonymType     = "synonym"
	defaultType     = "default"
	statisticType   = "statistic"
	partitionType   = "partition scheme"
	policyType      = "security policy"
	databaseTrigger = "database trigger"
)

const (
	schemaBound = "schema-bound: SQL Server keeps what it uses from being dropped or changed"
	readsAll    = "reads every column with *"
	writesAll   = "inserts with no list of columns"
	anotherName = "another name for it: what uses that name is listed there"
	leftOut     = " doesn't hold VIEW DEFINITION on the database, so what it may not see is left out."
)

// clusteredColumnstore is a type in sys.indexes: an index that holds whatever columns the table has.
const clusteredColumnstore = 5

// The queries on one object. sys.dm_sql_referencing_entities and sys.dm_sql_referenced_entities are what an ordinary
// login may ask, where sys.sql_expression_dependencies is an owner's alone, and each looks names up as they are now, so
// an object dropped and made again is found. What the login may not see, they leave out in silence; the older
// sys.sql_dependencies still has a row for it.
const (
	// @p2 is 1 for a type.
	dependencyObjectSQL = `
SELECT o.id, o.type, o.sch, o.name, CAST(CASE WHEN N'a' = N'A' COLLATE DATABASE_DEFAULT THEN 1 ELSE 0 END AS BIT),
       CAST(COALESCE(HAS_PERMS_BY_NAME(QUOTENAME(DB_NAME()), 'DATABASE', 'VIEW DEFINITION'), 0) AS BIT),
       CAST(COALESCE(HAS_PERMS_BY_NAME(@p1, IIF(@p2 = 1, 'TYPE', 'OBJECT'), 'VIEW DEFINITION'), 0) AS BIT),
       (SELECT COUNT(*) FROM sys.assembly_modules)
FROM (SELECT object_id, RTRIM(type), SCHEMA_NAME(schema_id), name FROM sys.all_objects WHERE @p2 = 0 AND object_id = OBJECT_ID(@p1)
      UNION ALL
      SELECT user_type_id, 'TYPE', SCHEMA_NAME(schema_id), name FROM sys.types WHERE @p2 = 1 AND is_user_defined = 1 AND user_type_id = TYPE_ID(@p1)) o (id, type, sch, name)`

	// What uses the object @p1, of id @p2, named @p3.@p4. @p5 is OBJECT or TYPE, @p6 the column asked of, or empty,
	// @p7 the name as a text may be searched for it, and @p8 1 where the login may read the object's own record. A
	// table's generated columns come from sys.sql_dependencies: the newer view gives an index's id where it gives a
	// column's.
	usersSQL = `
SET NOCOUNT ON;
DECLARE @users TABLE (id INT, class TINYINT, minor INT, caller INT, PRIMARY KEY (id, class, minor));
DECLARE @uses TABLE (id INT, minor INT, name SYSNAME COLLATE DATABASE_DEFAULT NULL, named INT, star INT, whole INT, short INT);

INSERT @users
SELECT id, class, minor, MIN(caller) FROM (
  SELECT referencing_id, referencing_class, 0, CAST(is_caller_dependent AS INT) FROM sys.dm_sql_referencing_entities(@p1, @p5)
  UNION ALL
  SELECT object_id, 1, CASE WHEN OBJECTPROPERTY(object_id, 'IsTable') = 1 THEN column_id ELSE 0 END, 0 FROM sys.sql_dependencies
  WHERE @p5 = 'OBJECT' AND class IN (0, 1) AND referenced_major_id = @p2
  UNION ALL
  SELECT object_id, 1, 0, 0 FROM sys.triggers WHERE @p5 = 'OBJECT' AND parent_class = 1 AND parent_id = @p2
  UNION ALL
  SELECT object_id, 1, 0, 0 FROM sys.parameters WHERE @p5 = 'TYPE' AND user_type_id = @p2
) u (id, class, minor, caller) GROUP BY id, class, minor;

IF @p5 = 'OBJECT'
INSERT @uses
SELECT u.id, 0, r.referenced_minor_name,
       CASE WHEN r.is_selected = 1 OR r.is_updated = 1 OR r.is_select_all = 0 THEN 1 ELSE 0 END, r.is_select_all, r.is_insert_all,
       CASE WHEN r.is_incomplete = 1 OR r.is_all_columns_found = 0 THEN 1 ELSE 0 END
FROM (SELECT DISTINCT id, class FROM @users WHERE COALESCE(OBJECTPROPERTY(id, 'IsTable'), 0) = 0) u
LEFT JOIN sys.triggers t ON t.object_id = u.id AND t.parent_class = 0
CROSS APPLY sys.dm_sql_referenced_entities(COALESCE(QUOTENAME(t.name), QUOTENAME(OBJECT_SCHEMA_NAME(u.id)) + N'.' + QUOTENAME(OBJECT_NAME(u.id))),
                                           CASE WHEN u.class = 12 THEN 'DATABASE_DDL_TRIGGER' ELSE 'OBJECT' END) r
WHERE r.referenced_id = @p2 AND r.referenced_class = 1
UNION ALL
SELECT object_id, CASE WHEN OBJECTPROPERTY(object_id, 'IsTable') = 1 THEN column_id ELSE 0 END, COL_NAME(@p2, NULLIF(referenced_minor_id, 0)),
       CASE WHEN is_selected = 1 OR is_updated = 1 OR is_select_all = 0 THEN 1 ELSE 0 END, is_select_all, 0, 0
FROM sys.sql_dependencies WHERE class IN (0, 1) AND referenced_major_id = @p2;

SELECT u.id, u.minor, COALESCE(RTRIM(o.type), CASE WHEN u.class = 12 THEN 'DT' END, ''), COALESCE(LOWER(REPLACE(o.type_desc, '_', ' ')), ''),
       COALESCE(SCHEMA_NAME(o.schema_id), ''), COALESCE(o.name, t.name, ''), COALESCE(o.parent_object_id, 0), COALESCE(OBJECT_NAME(o.parent_object_id), ''),
       COALESCE(COL_NAME(u.id, NULLIF(u.minor, 0)), ''),
       CAST(COALESCE(OBJECTPROPERTY(u.id, 'IsSchemaBound'), 0) AS BIT), CAST(COALESCE(OBJECTPROPERTY(u.id, 'IsEncrypted'), 0) AS BIT),
       CAST(CASE WHEN u.caller = 0 OR SCHEMA_NAME(o.schema_id) = @p3
                   OR @p3 = 'dbo' AND OBJECT_ID(QUOTENAME(SCHEMA_NAME(o.schema_id)) + N'.' + QUOTENAME(@p4)) IS NULL THEN 1 ELSE 0 END AS BIT),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.parameters p WHERE @p5 = 'TYPE' AND p.object_id = u.id AND p.user_type_id = @p2) THEN 1 ELSE 0 END AS BIT),
       COALESCE(cc.definition, CASE WHEN o.type IN ('TR', 'C', 'D') OR u.class = 12
                                      OR @p6 <> '' AND EXISTS (SELECT 1 FROM @uses c WHERE c.id = u.id AND (c.short = 1 OR c.star = 1)) THEN OBJECT_DEFINITION(u.id) END, '')
FROM @users u
LEFT JOIN sys.objects o ON o.object_id = u.id
LEFT JOIN sys.triggers t ON t.object_id = u.id AND t.parent_class = 0
LEFT JOIN sys.computed_columns cc ON cc.object_id = u.id AND cc.column_id = NULLIF(u.minor, 0);

SELECT id, minor, COALESCE(name, ''), CAST(MAX(named) AS BIT), CAST(MAX(star) AS BIT), CAST(MAX(whole) AS BIT), CAST(MAX(short) AS BIT)
FROM @uses GROUP BY id, minor, name;

SELECT RTRIM(o.type), SCHEMA_NAME(o.schema_id), o.name, o.parent_object_id, COALESCE(OBJECT_NAME(o.parent_object_id), ''), m.definition,
       CAST(CASE WHEN SCHEMA_NAME(o.schema_id) = @p3
                   OR @p3 = 'dbo' AND OBJECT_ID(QUOTENAME(SCHEMA_NAME(o.schema_id)) + N'.' + QUOTENAME(@p4)) IS NULL THEN 1 ELSE 0 END AS BIT)
FROM sys.sql_modules m
JOIN sys.objects o ON o.object_id = m.object_id
WHERE m.object_id <> @p2 AND (@p8 = 0 OR o.type IN ('P', 'TR')) AND NOT EXISTS (SELECT 1 FROM @users u WHERE u.id = m.object_id)
  AND CHARINDEX(UPPER(@p7) COLLATE Latin1_General_BIN2, UPPER(m.definition) COLLATE Latin1_General_BIN2) > 0;

SELECT SCHEMA_NAME(s.schema_id), s.name, s.base_object_name
FROM sys.synonyms s
WHERE @p5 = 'OBJECT' AND ` + synonymBase + ` = @p2;`

	// synonymBase is the id of what the synonym s stands for. A name with no schema is looked for in the synonym's own.
	synonymBase = `CASE WHEN PARSENAME(s.base_object_name, 2) IS NULL
  THEN COALESCE(OBJECT_ID(QUOTENAME(SCHEMA_NAME(s.schema_id)) + N'.' + s.base_object_name), OBJECT_ID(N'dbo.' + s.base_object_name))
  ELSE OBJECT_ID(s.base_object_name) END`

	// The modules whose text the login may not read, but the encrypted, which no login reads.
	hiddenSQL = `
SELECT o.object_id, CASE WHEN o.type IN ('V', 'TR') THEN RTRIM(o.type) ELSE 'P' END
FROM sys.sql_modules m
JOIN sys.objects o ON o.object_id = m.object_id
WHERE m.definition IS NULL AND COALESCE(OBJECTPROPERTY(o.object_id, 'IsEncrypted'), 0) = 0`

	// The foreign keys on either side of the table @p1.
	tableKeysSQL = `
SELECT fk.object_id, fk.name, fk.parent_object_id, OBJECT_SCHEMA_NAME(fk.parent_object_id), OBJECT_NAME(fk.parent_object_id), COL_NAME(fkc.parent_object_id, fkc.parent_column_id),
       fk.referenced_object_id, OBJECT_SCHEMA_NAME(fk.referenced_object_id), OBJECT_NAME(fk.referenced_object_id), COL_NAME(fkc.referenced_object_id, fkc.referenced_column_id),
       REPLACE(fk.delete_referential_action_desc, '_', ' '), REPLACE(fk.update_referential_action_desc, '_', ' '), COALESCE(fk.key_index_id, 0)
FROM sys.foreign_keys fk
JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
WHERE fk.parent_object_id = @p1 OR fk.referenced_object_id = @p1
ORDER BY fk.object_id, fkc.constraint_column_id`

	// What is on the table @p1, and what stands in the way of a change to its column @p2.
	partsSQL = `
SET NOCOUNT ON;
DECLARE @history INT = (SELECT history_table_id FROM sys.tables WHERE object_id = @p1);

SELECT i.object_id, SCHEMA_NAME(o.schema_id), o.name, i.name, i.type, LOWER(i.type_desc), i.is_unique, i.is_primary_key, i.is_unique_constraint,
       COALESCE(i.filter_definition, ''), COALESCE(COL_NAME(ic.object_id, ic.column_id), ''), COALESCE(ic.is_included_column, 0), COALESCE(ic.key_ordinal, 0)
FROM sys.indexes i
JOIN sys.objects o ON o.object_id = i.object_id
LEFT JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
WHERE (i.object_id = @p1 OR i.object_id = @history AND @p2 <> '') AND i.type > 0 AND i.is_hypothetical = 0
ORDER BY i.object_id, i.index_id, ic.is_included_column, ic.key_ordinal, ic.index_column_id;

` + tableKeysSQL + `;

SELECT '` + defaultType + `', dc.name, COALESCE(dc.definition, ''), COL_NAME(dc.parent_object_id, dc.parent_column_id)
FROM sys.default_constraints dc WHERE @p2 <> '' AND dc.parent_object_id = @p1
UNION ALL
SELECT '` + statisticType + `', s.name, COALESCE(s.filter_definition, ''), COL_NAME(sc.object_id, sc.column_id)
FROM sys.stats s JOIN sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
WHERE @p2 <> '' AND s.object_id = @p1 AND s.user_created = 1
UNION ALL
SELECT '` + partitionType + `', ps.name, '', COL_NAME(ic.object_id, ic.column_id)
FROM sys.indexes i JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.partition_ordinal > 0
JOIN sys.partition_schemes ps ON ps.data_space_id = i.data_space_id
WHERE @p2 <> '' AND i.object_id = @p1 AND i.index_id IN (0, 1);

SELECT SCHEMA_NAME(t.schema_id), t.name, CAST(CASE WHEN t.object_id = @history THEN 1 ELSE 0 END AS BIT)
FROM sys.tables t WHERE t.object_id = @history OR t.history_table_id = @p1;`

	// @p3 is a batch that is never run: SQL Server says what type it returns.
	retypeSQL = `
SELECT c.system_type_id, c.max_length, c.precision, c.scale,
       CAST(CASE WHEN c.collation_name <> CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS SYSNAME) THEN 1 ELSE 0 END AS BIT),
       COALESCE(n.system_type_id, 0), COALESCE(n.max_length, 0), COALESCE(n.precision, 0), COALESCE(n.scale, 0)
FROM sys.columns c
LEFT JOIN (SELECT TOP (1) system_type_id, max_length, precision, scale FROM sys.dm_exec_describe_first_result_set(@p3, NULL, 0)) n ON 1 = 1
WHERE c.object_id = @p1 AND c.name = @p2`

	typeUsersSQL = `
SELECT CASE WHEN tt.user_type_id IS NULL THEN 'U' ELSE 'TYPE' END, SCHEMA_NAME(COALESCE(tt.schema_id, o.schema_id)), COALESCE(tt.name, o.name), c.name
FROM sys.columns c
JOIN sys.objects o ON o.object_id = c.object_id
LEFT JOIN sys.table_types tt ON tt.type_table_object_id = c.object_id
WHERE c.user_type_id = @p1 AND o.type IN ('U', 'TT')
UNION ALL
SELECT 'SO', SCHEMA_NAME(schema_id), name, '' FROM sys.sequences WHERE user_type_id = @p1`

	// What the object @p1 uses. For a table, @p2 of 1, it is what its checks, defaults, generated columns, and triggers
	// name; @p3 is one column of it, or empty.
	usesSQL = `
SET NOCOUNT ON;
DECLARE @from TABLE (id INT PRIMARY KEY, sch SYSNAME COLLATE DATABASE_DEFAULT, name SYSNAME COLLATE DATABASE_DEFAULT);
DECLARE @uses TABLE (id INT, class TINYINT, name SYSNAME COLLATE DATABASE_DEFAULT NULL);

INSERT @from
SELECT o.object_id, SCHEMA_NAME(o.schema_id), o.name FROM sys.objects o
WHERE o.object_id = @p1
   OR @p2 = 1 AND o.parent_object_id = @p1 AND (@p3 = '' AND o.type IN ('C', 'D', 'TR')
      OR o.object_id IN (SELECT object_id FROM sys.default_constraints WHERE parent_object_id = @p1 AND COL_NAME(@p1, parent_column_id) = @p3));

INSERT @uses
SELECT COALESCE(r.referenced_id, OBJECT_ID(QUOTENAME(f.sch) + N'.' + QUOTENAME(r.referenced_entity_name)), OBJECT_ID(N'dbo.' + QUOTENAME(r.referenced_entity_name))),
       r.referenced_class, r.referenced_minor_name
FROM @from f CROSS APPLY sys.dm_sql_referenced_entities(QUOTENAME(f.sch) + N'.' + QUOTENAME(f.name), 'OBJECT') r
WHERE r.referenced_server_name IS NULL AND COALESCE(r.referenced_database_name, DB_NAME()) = DB_NAME()
  AND (r.referenced_id IS NOT NULL OR r.referenced_schema_name IS NULL)
  AND (@p3 = '' OR f.id <> @p1 OR COL_NAME(@p1, NULLIF(r.referencing_minor_id, 0)) = @p3)
UNION ALL
SELECT d.referenced_major_id, 1, COL_NAME(d.referenced_major_id, NULLIF(d.referenced_minor_id, 0))
FROM sys.sql_dependencies d JOIN @from f ON f.id = d.object_id
WHERE d.class IN (0, 1) AND (@p3 = '' OR f.id <> @p1 OR COL_NAME(@p1, NULLIF(d.column_id, 0)) = @p3)
UNION ALL
SELECT user_type_id, 6, NULL FROM sys.columns WHERE @p2 = 1 AND object_id = @p1 AND (@p3 = '' OR name = @p3);

SELECT RTRIM(o.type), SCHEMA_NAME(o.schema_id), o.name, COALESCE(u.name, '')
FROM (SELECT DISTINCT id, name FROM @uses WHERE class = 1) u JOIN sys.objects o ON o.object_id = u.id AND o.object_id <> @p1
UNION ALL
SELECT 'TYPE', SCHEMA_NAME(t.schema_id), t.name, ''
FROM (SELECT DISTINCT id FROM @uses WHERE class = 6) u JOIN sys.types t ON t.user_type_id = u.id AND t.is_user_defined = 1;

SELECT COALESCE(OBJECT_DEFINITION(@p1), ''), CAST(COALESCE(OBJECTPROPERTY(@p1, 'IsEncrypted'), 0) AS BIT);`

	// The types a type's columns, or a sequence, are of.
	typesUsedSQL = `
SELECT DISTINCT 'TYPE', SCHEMA_NAME(t.schema_id), t.name, ''
FROM sys.types t
WHERE t.is_user_defined = 1 AND (t.user_type_id IN (SELECT user_type_id FROM sys.sequences WHERE object_id = @p1)
   OR t.user_type_id IN (SELECT c.user_type_id FROM sys.table_types tt JOIN sys.columns c ON c.object_id = tt.type_table_object_id WHERE tt.user_type_id = @p1))`

	synonymSQL = `
SELECT RTRIM(o.type), SCHEMA_NAME(o.schema_id), o.name, ''
FROM sys.synonyms s JOIN sys.objects o ON o.object_id = ` + synonymBase + `
WHERE s.object_id = @p1`
)

// dependencyObject is what a level is of, as the catalog holds it.
type dependencyObject struct {
	id                       int64
	objectType, schema, name string
	// folds is a database whose names are the same in any case. defined is a login that may see every definition of
	// the database, and own one that may see the object's.
	folds, defined, own bool
	// assemblies are the database's routines written in .NET.
	assemblies int
}

func (o dependencyObject) table() bool { return o.objectType == "U" }

func (o dependencyObject) scan() engine.NameScan {
	return engine.NameScan{Syntax: sqlsplit.TSQL, Same: func(n sqlsplit.Name, want string) bool {
		return n.Text == want || o.folds && strings.EqualFold(n.Text, want)
	}}
}

// retyped is how far a column's new type is from the one it has.
type retyped int

const (
	otherType retyped = iota
	// resized is the same type of another length, precision, or scale.
	resized
	// grown is a varchar, an nvarchar, or a varbinary given more room, but not max.
	grown
	sameType
	// never is what a change needs that is refused for a column whatever its new type.
	never
)

// dependencyChange is a DependencyQuery's Change with the new type weighed against the one the column has.
type dependencyChange struct {
	column       string
	drop, retype bool
	to           retyped
}

const (
	unchanged = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNSPECIFIED
	stops     = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS
	goes      = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_GOES
	breaks    = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_BREAKS
	unknown   = dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNKNOWN
)

// onColumn is the effect on what is on a column: refused by every drop of it, and by a type further from its own
// than allowed.
func (c dependencyChange) onColumn(allowed retyped) dbselectv1.DependencyEffect {
	if c.drop || c.retype && c.to < allowed {
		return stops
	}
	return unchanged
}

func (d *DB) Dependencies(ctx context.Context, q engine.DependencyQuery) (*dbselectv1.DependencyLevel, error) {
	uses := q.Direction == dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES
	name, isType, missing := q.Object.GetName(), 0, engine.ErrRelationNotFound
	switch q.Object.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW, dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE:
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION, dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE:
		name, missing = cmp.Or(q.Object.GetId(), name), engine.ErrRoutineNotFound
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE:
		isType = 1
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY, dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX:
		if uses {
			return nil, noList()
		}
		name = q.Object.GetTable()
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER:
		if !uses {
			return nil, noList()
		}
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER:
		if q.Object.GetType() != synonymType {
			return nil, noList()
		}
	default:
		return nil, noList()
	}
	rel := quote(q.Object.GetSchema(), name)
	var o dependencyObject
	err := d.db.QueryRowContext(ctx, dependencyObjectSQL, rel, isType).Scan(&o.id, &o.objectType, &o.schema, &o.name, &o.folds, &o.defined, &o.own, &o.assemblies)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", missing, q.Object.GetSchema(), name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up the object: %w", err)
	}
	read := func() (*dbselectv1.DependencyLevel, error) {
		level := &dbselectv1.DependencyLevel{}
		switch {
		case uses:
			return level, d.uses(ctx, q, o, level)
		case q.Object.GetTable() != "":
			return level, d.keyUsers(ctx, q, o, level)
		}
		return level, d.usedBy(ctx, q, rel, o, level)
	}
	level, err := read()
	// Each module read is locked as it is, and SQL Server picks a read as the victim of a deadlock with other sessions'
	// changes to the schema, asking that it be run again.
	for tries := 1; deadlocked(err) && tries < 5; tries++ {
		level, err = read()
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the dependencies: %w", err)
	}
	if o.assemblies > 0 && !uses {
		level.SetNotSeen("What a routine written in .NET uses: SQL Server records nothing of it, and this database holds " + counted(o.assemblies, "one", "of them") + ".")
	}
	return level, nil
}

func deadlocked(err error) bool {
	var refused mssql.Error
	return errors.As(err, &refused) && refused.Number == 1205
}

func noList() error {
	return fmt.Errorf("%w a list for this kind of object", engine.ErrUnsupported)
}

func counted(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// batch runs a batch and reads each of its results by a function of its own.
func (d *DB) batch(ctx context.Context, query string, args []any, read ...func(rows *sql.Rows) error) error {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for i, fn := range read {
		if i > 0 && !rows.NextResultSet() {
			return cmp.Or(rows.Err(), errors.New("the server sent fewer results than it was asked for"))
		}
		for rows.Next() {
			if err := fn(rows); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// weigh is the change with the column's new type weighed against its own.
func (d *DB) weigh(ctx context.Context, q engine.DependencyQuery, o dependencyObject) (dependencyChange, error) {
	c := dependencyChange{column: q.Column, drop: q.Change.Drop, retype: !q.Change.Drop && q.Change.DataType != ""}
	if !c.retype {
		return c, nil
	}
	var was, is struct{ id, length, precision, scale int }
	var collated bool
	err := d.db.QueryRowContext(ctx, retypeSQL, o.id, q.Column, "DECLARE @c "+q.Change.DataType+"; SELECT @c AS c").
		Scan(&was.id, &was.length, &was.precision, &was.scale, &collated, &is.id, &is.length, &is.precision, &is.scale)
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("%w: column %s of %s.%s", engine.ErrRelationNotFound, q.Column, o.schema, o.name)
	}
	const varbinary, varchar, nvarchar = 165, 167, 231
	switch {
	// ALTER COLUMN gives a type with no COLLATE the database's collation, whatever the column had. A max is another
	// type to an index and a check.
	case err != nil || collated || was.id != is.id || was.length < 0 != (is.length < 0):
		c.to = otherType
	case was == is:
		c.to = sameType
	case is.length > was.length && slices.Contains([]int{varbinary, varchar, nvarchar}, is.id):
		c.to = grown
	default:
		c.to = resized
	}
	return c, err
}

// dependencyUser is a row of usersSQL's first result: an object, or a generated column of a table, that uses another.
type dependencyUser struct {
	id, minor, parentID              int64
	objectType, word                 string
	schema, name, parent, column     string
	bound, encrypted, reaches, param bool
	text                             string
}

type userKey struct{ id, minor int64 }

// usedColumns is what a user uses of the object's columns.
type usedColumns struct {
	named, starred []string
	// star, whole, and short are a SELECT *, an INSERT with no list of columns, and a use the server could not follow to
	// its columns.
	star, whole, short bool
}

func (d *DB) usedBy(ctx context.Context, q engine.DependencyQuery, rel string, o dependencyObject, level *dbselectv1.DependencyLevel) error {
	change, err := d.weigh(ctx, q, o)
	if err != nil {
		return err
	}
	var out []*dbselectv1.Dependency
	var columns, insertable []string
	if o.table() || o.objectType == "V" {
		err := d.each(ctx, "SELECT name, CAST(CASE WHEN is_computed = 1 OR is_identity = 1 OR is_hidden = 1 THEN 0 ELSE 1 END AS BIT) FROM sys.columns WHERE object_id = @p1 ORDER BY column_id", []any{o.id}, func(rows *sql.Rows) error {
			var name string
			var inserted bool
			err := rows.Scan(&name, &inserted)
			columns = append(columns, name)
			if inserted {
				insertable = append(insertable, name)
			}
			return err
		})
		if err != nil {
			return err
		}
		if q.Column != "" && !slices.Contains(columns, q.Column) {
			return fmt.Errorf("%w: column %s of %s.%s", engine.ErrRelationNotFound, q.Column, o.schema, o.name)
		}
		parts, err := d.parts(ctx, o, change, columns)
		if err != nil {
			return err
		}
		out = append(out, parts...)
	}
	class, recorded := "OBJECT", 0
	if o.objectType == "TYPE" {
		class = "TYPE"
		if err := d.each(ctx, typeUsersSQL, []any{o.id}, objectRows(&out, dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED)); err != nil {
			return err
		}
		if change.drop {
			for _, dep := range out {
				dep.SetEffect(stops)
			}
		}
	}
	if o.own {
		recorded = 1
	}
	// A text may write the name in brackets or in quotes, which double their own mark.
	needle := o.name
	if i := strings.IndexAny(needle, `]"`); i > 0 {
		needle = needle[:i]
	}
	var users []dependencyUser
	used := map[userKey]*usedColumns{}
	scan := o.scan()
	err = d.batch(ctx, usersSQL, []any{rel, o.id, o.schema, o.name, class, q.Column, needle, recorded}, func(rows *sql.Rows) error {
		var u dependencyUser
		err := rows.Scan(&u.id, &u.minor, &u.objectType, &u.word, &u.schema, &u.name, &u.parentID, &u.parent, &u.column, &u.bound, &u.encrypted, &u.reaches, &u.param, &u.text)
		users = append(users, u)
		return err
	}, func(rows *sql.Rows) error {
		var key userKey
		var column string
		var named, star, whole, short bool
		if err := rows.Scan(&key.id, &key.minor, &column, &named, &star, &whole, &short); err != nil {
			return err
		}
		c := used[key]
		if c == nil {
			c = &usedColumns{}
			used[key] = c
		}
		c.star, c.whole, c.short = c.star || star, c.whole || whole, c.short || short
		switch {
		case column == "":
		case named:
			c.named = append(c.named, column)
		default:
			c.starred = append(c.starred, column)
		}
		return nil
	}, func(rows *sql.Rows) error {
		var u dependencyUser
		if err := rows.Scan(&u.objectType, &u.schema, &u.name, &u.parentID, &u.parent, &u.text, &u.reaches); err != nil {
			return err
		}
		if dep := namedUser(scan, o, change, u, columns); dep != nil {
			out = append(out, dep)
		}
		return nil
	}, func(rows *sql.Rows) error {
		var schema, name, base string
		if err := rows.Scan(&schema, &name, &base); err != nil {
			return err
		}
		dep := recordedDependency(otherObject(synonymType, schema, "", name), nil, "CREATE SYNONYM "+quote(schema, name)+" FOR "+base, anotherName)
		if change.drop && change.column == "" {
			dep.SetEffect(breaks)
		}
		out = append(out, dep)
		return nil
	})
	if err != nil {
		return err
	}

	hidden, encrypted := 0, 0
	for _, u := range users {
		if u.objectType == "" {
			hidden++
			continue
		}
		// A table with no column named is one with a filtered index or a generated column, each listed as itself.
		if !u.reaches || u.objectType == "U" && u.minor == 0 || u.objectType != "U" && u.id == o.id {
			continue
		}
		c := used[userKey{u.id, u.minor}]
		if c == nil {
			c = &usedColumns{}
		}
		dep, unsure := recordedUser(scan, o, change, u, *c, insertable)
		if unsure {
			encrypted++
		}
		if dep != nil {
			out = append(out, dep)
		}
	}
	level.SetDependencies(out)
	if encrypted > 0 {
		level.SetUnread(append(level.GetUnread(), "SQL Server holds "+counted(encrypted, "1 object that uses "+o.name, "objects that use "+o.name)+" encrypted, and doesn't say which columns."))
	}
	if o.defined {
		return nil
	}
	return d.unread(ctx, hidden, users, level)
}

// unread says what the login, which may not see every definition of the database, was not shown: the users the
// database records and does not name to it, and the texts it may not read of what is not among the users.
func (d *DB) unread(ctx context.Context, unnamed int, users []dependencyUser, level *dbselectv1.DependencyLevel) error {
	login := d.info.Username
	unread := level.GetUnread()
	if unnamed > 0 {
		unread = append(unread, login+" may not see "+counted(unnamed, "1 object that uses this", "objects that use this")+".")
	}
	listed := map[int64]bool{}
	for _, u := range users {
		listed[u.id] = true
	}
	hidden := map[string]int{}
	err := d.each(ctx, hiddenSQL, nil, func(rows *sql.Rows) error {
		var id int64
		var kind string
		err := rows.Scan(&id, &kind)
		if !listed[id] {
			hidden[kind]++
		}
		return err
	})
	for _, kind := range [][3]string{{"V", "view", "views"}, {"P", "routine", "routines"}, {"TR", "trigger", "triggers"}} {
		if n := hidden[kind[0]]; n > 0 {
			unread = append(unread, engine.Unread(login, n, kind[1], kind[2]))
		}
	}
	level.SetUnread(append(unread, login+leftOut))
	return err
}

func recordedDependency(object *dbselectv1.DependencyObject, columns []string, source, note string) *dbselectv1.Dependency {
	return dbselectv1.Dependency_builder{
		Object:   object,
		Columns:  columns,
		Evidence: dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED.Enum(),
		Source:   proto.String(source),
		Note:     proto.String(note),
	}.Build()
}

func otherObject(objectType, schema, table, name string) *dbselectv1.DependencyObject {
	o := engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER, schema, table, name)
	o.SetType(objectType)
	return o
}

// dependencyOf names an object by its type in sys.objects.
func dependencyOf(objectType, word, schema, parent, name string) *dbselectv1.DependencyObject {
	switch objectType {
	case "U":
		return engine.RelationObject(schema, name, dbselectv1.RelationKind_RELATION_KIND_TABLE)
	case "V":
		return engine.RelationObject(schema, name, dbselectv1.RelationKind_RELATION_KIND_VIEW)
	case "P", "PC":
		return engine.RoutineObject(schema, name, name, dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE)
	case "FN", "IF", "TF", "FS", "FT":
		return engine.RoutineObject(schema, name, name, dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION)
	case "TR":
		return engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER, schema, parent, name)
	case "C":
		return engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK, schema, parent, name)
	case "SO":
		return engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE, schema, "", name)
	case "TYPE":
		return engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE, schema, "", name)
	case "D":
		return otherObject(defaultType, schema, parent, name)
	case "SP":
		return otherObject(policyType, schema, "", name)
	case "SN":
		return otherObject(synonymType, schema, "", name)
	case "DT":
		return otherObject(databaseTrigger, "", "", name)
	}
	return otherObject(cmp.Or(word, "object"), schema, parent, name)
}

// recordedUser is a user the database records, or nil where it does not use the column asked of. unsure is an
// encrypted one whose columns the server could not follow.
func recordedUser(scan engine.NameScan, o dependencyObject, change dependencyChange, u dependencyUser, c usedColumns, insertable []string) (dep *dbselectv1.Dependency, unsure bool) {
	object := dependencyOf(u.objectType, u.word, u.schema, u.parent, u.name)
	source := ""
	bound, own := u.bound, u.parentID == o.id
	switch u.objectType {
	case "U":
		object = engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN, u.schema, u.name, u.column)
		bound, own, source = true, u.id == o.id, u.text
	case "C":
		bound, source = true, strings.TrimSuffix("CHECK "+u.text, "CHECK ")
	case "D":
		bound, source = true, strings.TrimSuffix("DEFAULT "+u.text, "DEFAULT ")
	case "SP":
		bound = true
	case "TR", "DT":
		source = strings.TrimSpace(u.text)
	}
	columns := slices.Concat(c.named, c.starred)
	if c.whole {
		columns = append(columns, insertable...)
	}
	slices.Sort(columns)
	columns = slices.Compact(columns)

	evidence, starred := dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED, false
	note := ""
	if bound && slices.Contains([]string{"V", "FN", "IF", "TF", "P", "TR"}, u.objectType) {
		note = schemaBound
	}
	if change.column != "" {
		written := u.text != "" && slices.Contains(scan.Columns(scan.Chains(u.text), []string{change.column}), change.column)
		switch {
		case slices.Contains(columns, change.column):
			// The server reports a trigger's * of the rows changed as each column by its name, and a column read by its
			// name from a * further in as the *.
			explicit := slices.Contains(c.named, change.column) && (u.objectType != "TR" || written)
			inserted := c.whole && slices.Contains(insertable, change.column)
			starred = !explicit && !inserted && !written
			switch {
			case note != "":
			case inserted && !explicit:
				note = writesAll
			case starred:
				note = readsAll
			}
		case c.short && written:
			evidence = dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED
		case c.short && u.encrypted:
			return nil, true
		default:
			return nil, false
		}
		if u.objectType != "U" && (!own || u.objectType != "C") {
			columns = []string{change.column}
		}
	}
	dep = recordedDependency(object, columns, source, note)
	dep.SetEvidence(evidence)
	dep.SetEffect(userEffect(change, u, bound, own, starred))
	return dep, false
}

// userEffect is what a change does to a module, a check, a default, or a generated column that uses the object. own is
// one on the table itself.
func userEffect(change dependencyChange, u dependencyUser, bound, own, starred bool) dbselectv1.DependencyEffect {
	switch {
	case !change.drop && !change.retype:
		return unchanged
	case change.drop && change.column == "" && own:
		return goes
	case change.retype && own && u.objectType == "C":
		return change.onColumn(resized)
	case bound, u.param && change.drop:
		return stops
	// A view and an inline function keep the columns their * stood for when they were made.
	case change.drop && (!starred || u.objectType == "V" || u.objectType == "IF"):
		return breaks
	}
	return unknown
}

// namedUser is a module that uses the object by its text alone, or nil. Where the login may read the object's record,
// that has every query: only a statement on the table itself (ALTER TABLE, CREATE INDEX) is missing from it.
func namedUser(scan engine.NameScan, o dependencyObject, change dependencyChange, u dependencyUser, columns []string) *dbselectv1.Dependency {
	chains := scan.Chains(u.text)
	named := false
	if o.own {
		for _, i := range defined(chains) {
			chain := chains[i]
			last := len(chain) - 1
			named = named || scan.Same(chain[last], o.name) && (last > 0 && scan.Same(chain[last-1], o.schema) || last == 0 && u.reaches)
		}
	} else {
		named = scan.Mentions(chains, o.schema, o.name, u.reaches)
	}
	if !named {
		return nil
	}
	used := scan.Columns(chains, columns)
	if change.column != "" {
		if !slices.Contains(used, change.column) {
			return nil
		}
		used = []string{change.column}
	}
	dep := recordedDependency(dependencyOf(u.objectType, u.word, u.schema, u.parent, u.name), used, "", "")
	dep.SetEvidence(dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED)
	dep.SetEffect(userEffect(change, u, false, u.parentID == o.id, false))
	if u.objectType == "TR" {
		dep.SetSource(strings.TrimSpace(u.text))
	}
	return dep
}

// defined are the chains that name what a statement of a module's defines or keeps up, which SQL Server records
// nothing of: after TABLE, STATISTICS, IDENTITY_INSERT, REFERENCES, and IF EXISTS, after the ON of an index, a trigger,
// or a statistic, and after a partition's TO.
func defined(chains [][]sqlsplit.Name) []int {
	word := func(i int, words ...string) bool {
		if i < 0 {
			return false
		}
		n := chains[i][len(chains[i])-1]
		return !n.Quoted && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(n.Text, w) })
	}
	var out []int
	for i := range chains {
		if !word(i, "IF") && word(i-1, "TABLE", "STATISTICS", "IDENTITY_INSERT", "REFERENCES", "EXISTS") ||
			word(i-1, "ON") && word(i-3, "INDEX", "TRIGGER", "STATISTICS") ||
			word(i-1, "TO") && word(i-2, "SWITCH", "PARTITION") {
			out = append(out, i)
		}
	}
	return out
}

// parts are what is on a table or a view: its keys and indexes, the foreign keys on either side, its history, and what
// else stands in the way of a change to a column. Its checks, generated columns, and triggers are among its users.
func (d *DB) parts(ctx context.Context, o dependencyObject, change dependencyChange, columns []string) ([]*dbselectv1.Dependency, error) {
	var out []*dbselectv1.Dependency
	scan := o.scan()
	uses := func(of []string) bool { return change.column == "" || slices.Contains(of, change.column) }
	whole := func(effect dbselectv1.DependencyEffect, allowed retyped) dbselectv1.DependencyEffect {
		switch {
		case change.column != "":
			return change.onColumn(allowed)
		case change.drop:
			return effect
		}
		return unchanged
	}

	var index *tableIndex
	finishIndex := func() {
		if index == nil {
			return
		}
		filtered := scan.Columns(scan.Chains(index.filter), columns)
		all := slices.Concat(index.keys, index.included, index.others)
		for _, c := range filtered {
			if !slices.Contains(all, c) {
				all = append(all, c)
			}
		}
		if !uses(all) {
			return
		}
		dep := recordedDependency(engine.PartObject(index.kind(), index.schema, index.table, index.name), all, index.definition(), "")
		allowed := grown
		if slices.Contains(filtered, change.column) {
			allowed = never
		}
		if index.indexType != clusteredColumnstore || change.column == "" {
			dep.SetEffect(whole(goes, allowed))
		}
		if index.id != o.id {
			if dep.GetEffect() != stops {
				return
			}
			dep.SetNote("on the table's history, which changes with it")
		}
		out = append(out, dep)
	}

	var keys []*fkey
	type blocker struct{ kind, name string }
	var order []blocker
	texts, blocked := map[blocker]string{}, map[blocker][]string{}
	err := d.batch(ctx, partsSQL, []any{o.id, change.column}, func(rows *sql.Rows) error {
		next := &tableIndex{}
		var column string
		var included bool
		var ordinal int
		if err := rows.Scan(&next.id, &next.schema, &next.table, &next.name, &next.indexType, &next.method, &next.unique, &next.primary, &next.constraint, &next.filter, &column, &included, &ordinal); err != nil {
			return err
		}
		if index == nil || index.id != next.id || index.name != next.name {
			finishIndex()
			index = next
		}
		switch {
		case column == "":
		case ordinal > 0:
			index.keys = append(index.keys, column)
		case included:
			index.included = append(index.included, column)
		default:
			index.others = append(index.others, column)
		}
		return nil
	}, func(rows *sql.Rows) (err error) {
		keys, err = appendForeignKey(keys, rows)
		return err
	}, func(rows *sql.Rows) error {
		var b blocker
		var text, column string
		if err := rows.Scan(&b.kind, &b.name, &text, &column); err != nil {
			return err
		}
		if _, ok := texts[b]; !ok {
			order = append(order, b)
		}
		texts[b] = text
		blocked[b] = append(blocked[b], column)
		return nil
	}, func(rows *sql.Rows) error {
		var schema, name string
		var history bool
		if err := rows.Scan(&schema, &name, &history); err != nil {
			return err
		}
		note := "keeps its history in this table"
		switch {
		case history && change.column != "":
			note = "holds this table's history, and changes with it"
		case history:
			note = "holds this table's history"
		}
		dep := recordedDependency(engine.RelationObject(schema, name, dbselectv1.RelationKind_RELATION_KIND_TABLE), nil, "", note)
		if (change.drop || change.retype) && (change.column == "" || !history) {
			dep.SetEffect(stops)
		}
		out = append(out, dep)
		return nil
	})
	if err != nil {
		return nil, err
	}
	finishIndex()
	for _, k := range keys {
		dep := k.dependency(o.id)
		if !uses(dep.GetColumns()) {
			continue
		}
		effect := stops
		if k.parentID == o.id {
			effect = goes
		}
		dep.SetEffect(whole(effect, sameType))
		out = append(out, dep)
	}

	// A default, a statistic made by hand, and a partitioned table's scheme use nothing, and are named only where they
	// stand in the way. A default steps aside for a new type.
	for _, b := range order {
		allowed := grown
		on := blocked[b]
		if b.kind == statisticType {
			if filtered := scan.Columns(scan.Chains(texts[b]), columns); slices.Contains(filtered, change.column) {
				on, allowed = append(on, change.column), never
			}
		}
		slices.Sort(on)
		on = slices.Compact(on)
		if !uses(on) || change.onColumn(allowed) != stops || b.kind == defaultType && change.retype {
			continue
		}
		dep := recordedDependency(otherObject(b.kind, o.schema, o.name, b.name), on, "", "")
		if b.kind == defaultType {
			dep.SetSource("DEFAULT " + texts[b])
		}
		dep.SetEffect(stops)
		out = append(out, dep)
	}
	return out, nil
}

// tableIndex is an index of a table or a view, or the key it stands for. others are columns it is partitioned by.
type tableIndex struct {
	id                          int64
	schema, table, name         string
	indexType                   int
	method, filter              string
	unique, primary, constraint bool
	keys, included, others      []string
}

func (i *tableIndex) kind() dbselectv1.DependencyKind {
	if i.primary || i.constraint {
		return dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY
	}
	return dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX
}

func (i *tableIndex) definition() string {
	switch {
	case i.primary:
		return "PRIMARY KEY (" + dialect.Columns(i.keys) + ")"
	case i.constraint:
		return "UNIQUE (" + dialect.Columns(i.keys) + ")"
	}
	definition := "CREATE "
	if i.unique {
		definition += "UNIQUE "
	}
	definition += strings.ToUpper(i.method) + " INDEX " + quote(i.name) + " ON " + quote(i.schema, i.table)
	switch {
	case len(i.keys) > 0:
		definition += " (" + dialect.Columns(i.keys) + ")"
		if len(i.included) > 0 {
			definition += " INCLUDE (" + dialect.Columns(i.included) + ")"
		}
	case i.indexType != clusteredColumnstore && len(i.included) > 0:
		definition += " (" + dialect.Columns(i.included) + ")"
	}
	if i.filter != "" {
		definition += " WHERE " + i.filter
	}
	return definition
}

type fkey struct {
	id, parentID, referencedID       int64
	name, schema, table              string
	referencedSchema, referencedName string
	onDelete, onUpdate               string
	columns, referenced              []string
	// index is the referenced table's index the key needs.
	index int64
}

// appendForeignKey reads a row of tableKeysSQL, a column of a key's, into the last of keys or one more.
func appendForeignKey(keys []*fkey, rows *sql.Rows) ([]*fkey, error) {
	var k fkey
	var column, referenced string
	if err := rows.Scan(&k.id, &k.name, &k.parentID, &k.schema, &k.table, &column, &k.referencedID, &k.referencedSchema, &k.referencedName, &referenced, &k.onDelete, &k.onUpdate, &k.index); err != nil {
		return keys, err
	}
	if len(keys) == 0 || keys[len(keys)-1].id != k.id {
		keys = append(keys, &k)
	}
	last := keys[len(keys)-1]
	last.columns, last.referenced = append(last.columns, column), append(last.referenced, referenced)
	return keys, nil
}

// dependency is the key as a user of the table of id, with that table's columns it is on: both sides of one that
// references its own table.
func (k *fkey) dependency(id int64) *dbselectv1.Dependency {
	var columns []string
	if k.parentID == id {
		columns = append(columns, k.columns...)
	}
	if k.referencedID == id {
		columns = append(columns, k.referenced...)
	}
	slices.Sort(columns)
	onDelete := k.onDelete
	if onDelete == "NO ACTION" {
		onDelete = ""
	}
	definition := dialect.Constraint(dbselectv1.Constraint_builder{
		Kind:              dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
		Columns:           k.columns,
		ReferencedSchema:  proto.String(k.referencedSchema),
		ReferencedTable:   proto.String(k.referencedName),
		ReferencedColumns: k.referenced,
	}.Build(), onDelete) + engine.OnUpdate(k.onUpdate)
	return engine.ForeignKeyDependent(k.schema, k.table, k.name, slices.Compact(columns), definition)
}

// keyUsers are the foreign keys that need a key or a unique index: SQL Server ties each to the one it found.
func (d *DB) keyUsers(ctx context.Context, q engine.DependencyQuery, o dependencyObject, level *dbselectv1.DependencyLevel) error {
	var index int64
	err := d.db.QueryRowContext(ctx, "SELECT index_id FROM sys.indexes WHERE object_id = @p1 AND name = @p2", o.id, q.Object.GetName()).Scan(&index)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s on %s.%s", engine.ErrRelationNotFound, q.Object.GetName(), o.schema, o.name)
	}
	if err != nil {
		return err
	}
	keys, err := d.foreignKeys(ctx, o)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if k.referencedID != o.id || k.index != index {
			continue
		}
		k.parentID = 0
		dep := k.dependency(o.id)
		if q.Change.Drop {
			dep.SetEffect(stops)
		}
		level.SetDependencies(append(level.GetDependencies(), dep))
	}
	if o.defined {
		return nil
	}
	level.SetUnread([]string{d.info.Username + leftOut})
	return nil
}

// foreignKeys are those on either side of a table.
func (d *DB) foreignKeys(ctx context.Context, o dependencyObject) ([]*fkey, error) {
	var keys []*fkey
	err := d.each(ctx, tableKeysSQL, []any{o.id}, func(rows *sql.Rows) (err error) {
		keys, err = appendForeignKey(keys, rows)
		return err
	})
	return keys, err
}

// objectRows reads rows of a type as sys.objects has it, a schema, a name, and one of its columns or nothing.
func objectRows(out *[]*dbselectv1.Dependency, evidence dbselectv1.DependencyEvidence) func(rows *sql.Rows) error {
	at := map[string]*dbselectv1.Dependency{}
	return func(rows *sql.Rows) error {
		var objectType, schema, name, column string
		if err := rows.Scan(&objectType, &schema, &name, &column); err != nil {
			return err
		}
		object := dependencyOf(objectType, "", schema, "", name)
		dep := at[engine.DependencyKey(object)]
		if dep == nil {
			dep = recordedDependency(object, nil, "", "")
			dep.SetEvidence(evidence)
			at[engine.DependencyKey(object)] = dep
			*out = append(*out, dep)
		}
		if column != "" {
			dep.SetColumns(append(dep.GetColumns(), column))
		}
		return nil
	}
}

func (d *DB) uses(ctx context.Context, q engine.DependencyQuery, o dependencyObject, level *dbselectv1.DependencyLevel) error {
	var out []*dbselectv1.Dependency
	recorded := objectRows(&out, dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED)
	switch o.objectType {
	case "SN":
		err := d.each(ctx, synonymSQL, []any{o.id}, recorded)
		level.SetDependencies(out)
		return err
	case "TYPE", "SO":
		err := d.each(ctx, typesUsedSQL, []any{o.id}, recorded)
		level.SetDependencies(out)
		return err
	case "PC", "FS", "FT":
		level.SetNotSeen("What a routine written in .NET uses: SQL Server records nothing of it.")
		return nil
	}

	table, column := 0, ""
	if o.table() {
		table, column = 1, q.Column
	}
	var text string
	var encrypted bool
	err := d.batch(ctx, usesSQL, []any{o.id, table, column}, recorded, func(rows *sql.Rows) error {
		return rows.Scan(&text, &encrypted)
	})
	if err != nil {
		return err
	}
	if o.table() {
		// What a trigger reads and writes is the trigger's own list.
		out = slices.DeleteFunc(out, func(dep *dbselectv1.Dependency) bool {
			kind := dep.GetObject().GetKind()
			return kind == dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE || kind == dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW || dep.GetObject().GetType() == synonymType
		})
		keys, err := d.foreignKeys(ctx, o)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if k.parentID != o.id || k.referencedID == o.id || column != "" && !slices.Contains(k.columns, column) {
				continue
			}
			out = append(out, recordedDependency(engine.RelationObject(k.referencedSchema, k.referencedName, dbselectv1.RelationKind_RELATION_KIND_TABLE), k.referenced, "", "by the foreign key "+k.name))
		}
	}
	named, err := d.definedBy(ctx, o, text)
	level.SetDependencies(append(out, named...))
	switch {
	case o.own:
	case o.table():
		level.SetUnread([]string{d.info.Username + leftOut})
	case text == "" && !encrypted:
		word := "routine"
		switch o.objectType {
		case "V":
			word = "view"
		case "TR":
			word = "trigger"
		}
		level.SetUnread([]string{engine.Unread(d.info.Username, 1, word, "")})
	}
	return err
}

// definedBy are the tables a module's text names in statements SQL Server records nothing of (defined).
func (d *DB) definedBy(ctx context.Context, o dependencyObject, text string) ([]*dbselectv1.Dependency, error) {
	scan := o.scan()
	chains := scan.Chains(text)
	var values []string
	var args []any
	for _, i := range defined(chains) {
		chain := chains[i]
		if len(chain) == 3 && scan.Same(chain[0], d.info.Database) {
			chain = chain[1:]
		}
		// A name with no schema is of the module's own, and then of dbo.
		first, second := quote(o.schema, chain[0].Text), quote("dbo", chain[0].Text)
		if len(chain) == 2 {
			first = quote(chain[0].Text, chain[1].Text)
			second = first
		}
		if len(chain) > 2 || slices.Contains(args, any(first)) || len(args)+2 > maxParams {
			continue
		}
		values = append(values, fmt.Sprintf("(@p%d, @p%d)", len(args)+1, len(args)+2))
		args = append(args, first, second)
	}
	if len(values) == 0 {
		return nil, nil
	}
	var out []*dbselectv1.Dependency
	err := d.each(ctx, "SELECT DISTINCT RTRIM(o.type), SCHEMA_NAME(o.schema_id), o.name, '' FROM (VALUES "+strings.Join(values, ", ")+") v (own, dbo) JOIN sys.objects o ON o.object_id = COALESCE(OBJECT_ID(v.own), OBJECT_ID(v.dbo)) WHERE o.type IN ('U', 'V', 'SN')",
		args, objectRows(&out, dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED))
	return out, err
}
