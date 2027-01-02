package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	_ engine.ImpactAssessor = (*DB)(nil)
	_ engine.LockKeeper     = (*DB)(nil)
)

const (
	schemaModification = "Sch-M"
	shared             = "S"

	blocksWrites = dbselectv1.Blocking_BLOCKING_WRITES
	blocksAll    = dbselectv1.Blocking_BLOCKING_READS_AND_WRITES

	scans    = dbselectv1.TableWork_TABLE_WORK_SCAN
	indexes  = dbselectv1.TableWork_TABLE_WORK_INDEX
	rewrites = dbselectv1.TableWork_TABLE_WORK_REWRITE

	// enterprise is the EngineEdition of Enterprise, Developer, and Evaluation, which change a table online.
	enterprise = 3
	// maxRow is the most bytes a row's columns of a set length may take: a column that may pass it is added otherwise.
	maxRow = 8060
)

// KeepsLock is what an index's build ends with too, on its statistics, though it blocks writes alone as it runs: a
// statement compiled until the transaction ends waits for them.
func (*DB) KeepsLock() string { return schemaModification }

const impactSQL = `
SELECT o.object_id, RTRIM(o.type), CAST(SERVERPROPERTY('EngineEdition') AS INT), CAST(SERVERPROPERTY('Edition') AS NVARCHAR(128)),
       CAST(SERVERPROPERTY('ProductMajorVersion') AS INT), CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS NVARCHAR(128)),
       COALESCE(OBJECTPROPERTY(o.object_id, 'TableIsMemoryOptimized'), 0), COALESCE(OBJECTPROPERTY(o.object_id, 'TableTemporalType'), 0)
FROM sys.objects o
WHERE o.object_id = OBJECT_ID(@p1) AND o.type IN ('U', 'V')`

const impactPagesSQL = `
SELECT COALESCE(SUM(a.used_pages), 0) * 8192
FROM sys.partitions p
JOIN sys.allocation_units a ON a.container_id = p.partition_id
WHERE p.object_id = @p1 AND p.index_id IN (0, 1)`

const impactRowsSQL = `
SELECT COALESCE(SUM(CASE WHEN p.index_id IN (0, 1) THEN p.rows END), 0), COALESCE(MAX(p.partition_number), 0), COALESCE(MAX(p.data_compression), 0)
FROM sys.partitions p
WHERE p.object_id = @p1`

const impactColumnsSQL = `
SELECT c.name, TYPE_NAME(c.user_type_id), c.max_length, c.precision, c.scale, c.is_nullable,
       CAST(CASE WHEN c.is_computed = 1 OR c.is_identity = 1 OR c.is_sparse = 1 OR c.user_type_id <> c.system_type_id THEN 1 ELSE 0 END AS BIT)
FROM sys.columns c WHERE c.object_id = @p1`

const impactIndexesSQL = `SELECT i.name, i.type FROM sys.indexes i WHERE i.object_id = @p1 AND i.name IS NOT NULL`

// bigValue is the bytes that a value kept outside its row has in it.
const bigValue = 24

type impactColumn struct {
	dataType                    string
	maxLength, precision, scale int
	nullable, special           bool
}

// assessing is a table as its changes are judged against it.
type assessing struct {
	d                         *DB
	schema, name, rel         string
	kind, edition, collation  string
	engineEdition, major, row int
	// unmeasured is a sort of table the suite does not measure, empty for one it does.
	unmeasured string
	clustered  bool
	columns    map[string]impactColumn
	// indexes are the kinds sys.indexes gives them by their names, a key's among them.
	indexes map[string]int
}

// Assess judges by rules TestImpact measures: the lock each change held, the pages it read, and the log it wrote. It
// measures them on Developer edition, which does what Enterprise does, and holds on Standard and Express.
func (d *DB) Assess(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (*dbselectv1.TableImpact, error) {
	return again(func() (*dbselectv1.TableImpact, error) { return d.assess(ctx, schema, name, changes) })
}

func (d *DB) assess(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (*dbselectv1.TableImpact, error) {
	a := assessing{d: d, schema: schema, name: name, rel: quote(schema, name), columns: map[string]impactColumn{}, indexes: map[string]int{}}
	var id int
	var size, rows int64
	var inMemory, temporal, parts, compressed int
	err := d.row(ctx, impactSQL, a.rel).Scan(&id, &a.kind, &a.engineEdition, &a.edition, &a.major, &a.collation, &inMemory, &temporal)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the table: %w", err)
	}
	if err := d.row(ctx, impactPagesSQL, id).Scan(&size); err != nil {
		return nil, fmt.Errorf("failed to read the table's size: %w", err)
	}
	if err := d.row(ctx, impactRowsSQL, id).Scan(&rows, &parts, &compressed); err != nil {
		return nil, fmt.Errorf("failed to read the table's rows: %w", err)
	}
	err = d.each(ctx, impactColumnsSQL, []any{id}, func(rows *sql.Rows) error {
		var column string
		var c impactColumn
		if err := rows.Scan(&column, &c.dataType, &c.maxLength, &c.precision, &c.scale, &c.nullable, &c.special); err != nil {
			return err
		}
		a.columns[column] = c
		if c.maxLength < 0 {
			a.row += bigValue
		} else {
			a.row += c.maxLength
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	err = d.each(ctx, impactIndexesSQL, []any{id}, func(rows *sql.Rows) error {
		var index string
		var kind int
		if err := rows.Scan(&index, &kind); err != nil {
			return err
		}
		a.indexes[index] = kind
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's indexes: %w", err)
	}
	kinds := slices.Collect(maps.Values(a.indexes))
	a.clustered = slices.Contains(kinds, clustered)
	switch {
	case inMemory == 1:
		a.unmeasured = "memory-optimized"
	case temporal != 0:
		a.unmeasured = "temporal"
	case slices.Contains(kinds, clusteredColumnstore) || slices.Contains(kinds, nonclusteredColumnstore):
		a.unmeasured = "columnstore"
	case parts > 1:
		a.unmeasured = "partitioned"
	case compressed != 0:
		a.unmeasured = "compressed"
	}
	out := dbselectv1.TableImpact_builder{Schema: proto.String(schema), Name: proto.String(name)}.Build()
	if a.kind == "U" {
		out.SetEstimatedRows(float64(rows))
		out.SetSizeBytes(uint64(size))
	}
	for _, c := range changes {
		impact, err := a.judge(ctx, c)
		if err != nil {
			return nil, err
		}
		out.SetChanges(append(out.GetChanges(), impact))
	}
	return out, nil
}

func instant() *dbselectv1.ChangeImpact { return engine.Instant(blocksAll, schemaModification) }

func works(work dbselectv1.TableWork, reason string) *dbselectv1.ChangeImpact {
	return engine.Known(blocksAll, work, schemaModification, reason)
}

// online offers the statements an edition that makes the change online takes, and says on another what it would need.
func (a assessing) online(impact *dbselectv1.ChangeImpact, statements ...string) *dbselectv1.ChangeImpact {
	if a.engineEdition != enterprise {
		return engine.Gentler(impact, "With ONLINE = ON others would read and write meanwhile. It needs Enterprise edition, and this server is "+a.edition+".")
	}
	return engine.Gentler(impact, "With ONLINE = ON others read and write meanwhile, but for a moment at its start and its end. It takes longer. Run it in no transaction, which would hold its lock.", statements...)
}

func (a assessing) judge(ctx context.Context, c *dbselectv1.TableChange) (*dbselectv1.ChangeImpact, error) {
	switch {
	case a.engineEdition > 4:
		return engine.NotKnown("dbSelect has not measured what a change locks on " + a.edition + "."), nil
	case a.major < 15:
		return engine.NotKnown("dbSelect measured what a change locks on SQL Server 2019 and later, not on this one."), nil
	case a.kind == "V":
		if c.HasSetViewQuery() || c.HasSetComment() || c.HasSetColumnComment() {
			return instant(), nil
		}
		return engine.NotKnown("dbSelect has no rule for this change to a view."), nil
	case a.unmeasured != "":
		return engine.NotKnown("dbSelect has not measured what a change to a " + a.unmeasured + " table locks."), nil
	case c == nil:
		return instant(), nil
	}
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		return a.addColumn(c.GetAddColumn()), nil
	case dbselectv1.TableChange_AlterColumn_case:
		return a.alterColumn(ctx, c)
	case dbselectv1.TableChange_AddConstraint_case:
		return a.addConstraint(c.GetAddConstraint()), nil
	case dbselectv1.TableChange_DropConstraint_case:
		return a.dropIndex(c.GetDropConstraint().GetName()), nil
	case dbselectv1.TableChange_DropIndex_case:
		return a.dropIndex(c.GetDropIndex()), nil
	case dbselectv1.TableChange_AddIndex_case:
		i := c.GetAddIndex()
		impact := engine.Known(blocksWrites, indexes, shared, "It reads every row to build the index.")
		return a.online(impact, engine.CreateIndex(i.GetUnique())+quote(engine.AddedIndexName(a.name, i))+" ON "+a.rel+engine.IndexColumns(dialect, i)+" WITH (ONLINE = ON);"), nil
	case dbselectv1.TableChange_DropColumn_case, dbselectv1.TableChange_RenameColumn_case, dbselectv1.TableChange_RenameIndex_case,
		dbselectv1.TableChange_RenameConstraint_case, dbselectv1.TableChange_RenameTable_case, dbselectv1.TableChange_SetComment_case,
		dbselectv1.TableChange_SetColumnComment_case, dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_ReplaceTrigger_case,
		dbselectv1.TableChange_DropTrigger_case, dbselectv1.TableChange_SetTriggerEnabled_case:
		return instant(), nil
	}
	return engine.NotKnown("dbSelect has no rule for this change."), nil
}

// plainType is a type of one of these names with at most a length, and no attribute after it: a collation, an identity,
// or SPARSE each changes how a column is made.
var plainType = regexp.MustCompile(`^(?:(bit|tinyint|smallint|int|bigint|real|float|money|smallmoney|date|datetime|smalldatetime|uniqueidentifier)` +
	`|(decimal|numeric)(?:\((\d+)(?:,(\d+))?\))?|(datetime2|time|datetimeoffset)(?:\((\d)\))?|(char|varchar|nchar|nvarchar|binary|varbinary)\((\d+|max)\))$`)

// normal is a plain type as typeName writes a column's; false where it is none.
func normal(text string) (string, bool) {
	text = strings.ToLower(strings.Join(strings.Fields(text), ""))
	m := plainType.FindStringSubmatch(text)
	switch {
	case m == nil:
		return "", false
	case m[2] != "":
		precision, scale := m[3], m[4]
		if precision == "" {
			precision = "18"
		}
		if scale == "" {
			scale = "0"
		}
		return m[2] + "(" + precision + "," + scale + ")", true
	case m[5] != "" && m[6] == "":
		return m[5] + "(7)", true
	}
	return text, true
}

// rowBytes is the most a plain type's value takes in the row, more where it is not sure.
func rowBytes(plain string) int {
	kind, length, _ := strings.Cut(strings.TrimSuffix(plain, ")"), "(")
	n, err := strconv.Atoi(length)
	switch {
	case err != nil || !strings.HasSuffix(kind, "char") && !strings.HasSuffix(kind, "binary"):
		return 24
	case strings.HasPrefix(kind, "n"):
		return 2 * n
	}
	return n
}

// now is a default that is one value for every row, worked out once as the statement runs.
var now = regexp.MustCompile(`(?i)^(?:getdate|sysdatetime|getutcdate|sysutcdatetime)\s*\(\s*\)$`)

var random = regexp.MustCompile(`(?i)^newid\s*\(\s*\)$`)

func (a assessing) addColumn(c *dbselectv1.ColumnSpec) *dbselectv1.ChangeImpact {
	expression := strings.TrimSpace(c.GetDefaultValue())
	dataType, plain := normal(c.GetDataType())
	switch {
	case !plain:
		return engine.NotKnown("dbSelect has no rule for a column of this type or with these attributes.")
	case a.row+rowBytes(dataType) > maxRow:
		return engine.NotKnown("The table's columns may take more than a page holds, and dbSelect has not measured adding one to them.")
	case c.GetNullable():
		return instant()
	case expression == "":
		return engine.NotKnown("SQL Server refuses a NOT NULL column with no default, unless the table is empty.")
	}
	column, table := quote(c.GetName()), "ALTER TABLE "+a.rel+" "
	const advice = "Add the column as one that takes NULL, then its default, which only new rows take. Fill the old rows a few thousand at a time, then set NOT NULL."
	gentler := []string{
		table + "ADD " + column + " " + strings.TrimSpace(c.GetDataType()) + " NULL;",
		table + "ADD CONSTRAINT " + quote("DF_"+a.name+"_"+c.GetName()) + " DEFAULT " + expression + " FOR " + column + ";",
	}
	large := strings.HasSuffix(dataType, "(max)")
	switch {
	case random.MatchString(expression):
		return engine.Gentler(works(rewrites, "The default is a new value for each row, so every row is written again."), advice, gentler...)
	case !engine.Constant(expression) && !now.MatchString(expression):
		return engine.NotKnown("dbSelect cannot tell whether this default is one value for every row.")
	case large:
		return engine.Gentler(works(rewrites, "A column of a (max) type with a default is written into every row."), advice, gentler...)
	case a.engineEdition != enterprise:
		return engine.Gentler(works(rewrites, "Only Enterprise edition adds a NOT NULL column without writing every row again, and this server is "+a.edition+"."), advice, gentler...)
	}
	return instant()
}

// alterColumn judges a column as ALTER COLUMN declares it again: its type and whether it takes NULL together.
func (a assessing) alterColumn(ctx context.Context, change *dbselectv1.TableChange) (*dbselectv1.ChangeImpact, error) {
	c := change.GetAlterColumn()
	column, ok := a.columns[c.GetName()]
	if !ok {
		return engine.NotKnown("The column is not in the table yet."), nil
	}
	if !c.HasDataType() && !c.HasNullable() {
		return instant(), nil
	}
	was, wasPlain := normal(typeName(column.dataType, column.maxLength, column.precision, column.scale))
	is, isPlain := was, wasPlain
	if c.HasDataType() {
		is, isPlain = normal(c.GetDataType())
	}
	switch {
	case column.special || !wasPlain || !isPlain:
		return engine.NotKnown("dbSelect has no rule for a change to a column of this type or with these attributes."), nil
	}
	reason := ""
	switch {
	case c.HasNullable() && !c.GetNullable() && column.nullable:
		reason = "To set NOT NULL, SQL Server checks every row and writes it again."
	case was != is && !widens(was, is):
		reason = "The new type stores the column otherwise, so every row is written again."
	default:
		return instant(), nil
	}
	if strings.HasSuffix(was, "(max)") {
		return engine.NotKnown("dbSelect has not measured a change to a column of a (max) type."), nil
	}
	stmts, err := a.d.PlanAlter(ctx, a.schema, a.name, []*dbselectv1.TableChange{change})
	if err != nil {
		return nil, err
	}
	online := engine.Displays(stmts)
	for i, s := range online {
		if strings.HasPrefix(s, "ALTER TABLE "+a.rel+" ALTER COLUMN ") {
			s = strings.TrimSuffix(s, ";") + " WITH (ONLINE = ON)"
		}
		online[i] = strings.TrimSuffix(s, ";") + ";"
	}
	return a.online(works(rewrites, reason), online...), nil
}

// widens reports a longer length of the same type of any length, which every row stored already fits.
func widens(was, is string) bool {
	kind, from, _ := strings.Cut(strings.TrimSuffix(was, ")"), "(")
	same, to, _ := strings.Cut(strings.TrimSuffix(is, ")"), "(")
	shorter, err := strconv.Atoi(from)
	longer, errTo := strconv.Atoi(to)
	return kind == same && slices.Contains([]string{"varchar", "nvarchar", "varbinary"}, kind) && err == nil && errTo == nil && longer >= shorter
}

func (a assessing) dropIndex(name string) *dbselectv1.ChangeImpact {
	kind, ok := a.indexes[name]
	switch {
	case ok && kind > nonclustered:
		return engine.NotKnown("dbSelect has not measured dropping an index of this kind.")
	case kind == clustered && len(a.indexes) > 1:
		return works(indexes, "The rows are stored in this index, so the table's other indexes are built again without it.")
	case kind == clustered:
		return works(scans, "The rows are stored in this index, so SQL Server reads them all to leave them without it.")
	}
	return instant()
}

func (a assessing) addConstraint(c *dbselectv1.ConstraintSpec) *dbselectv1.ChangeImpact {
	clause, err := dialect.ConstraintClause(c)
	if err != nil {
		return engine.NotKnown("dbSelect has no rule for this change.")
	}
	table := "ALTER TABLE " + a.rel + " "
	const unchecked = "WITH NOCHECK adds it without reading a row, for new rows alone. SQL Server then never trusts it in a plan, and the rows already there stay unchecked."
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
		if a.clustered {
			return a.online(works(indexes, "It reads every row to build the key's index."), table+"ADD "+clause+" WITH (ONLINE = ON);")
		}
		return a.online(works(rewrites, "The rows are stored in the primary key's order, so the table is written again."), table+"ADD "+clause+" WITH (ONLINE = ON);")
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		return a.online(works(indexes, "It reads every row to build the key's index."), table+"ADD "+clause+" WITH (ONLINE = ON);")
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		return engine.Gentler(works(scans, "It reads every row to check it."), unchecked, table+"WITH NOCHECK ADD "+clause+";")
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		return engine.Gentler(works(scans, "It reads every row to check that the one it references is there, and locks the referenced table as well."), unchecked, table+"WITH NOCHECK ADD "+clause+";")
	}
	return engine.NotKnown("dbSelect has no rule for this change.")
}
