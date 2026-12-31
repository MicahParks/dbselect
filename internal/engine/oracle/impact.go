package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.ImpactAssessor = (*DB)(nil)

const (
	blocksNothing = dbselectv1.Blocking_BLOCKING_NONE
	blocksWrites  = dbselectv1.Blocking_BLOCKING_WRITES
	blocksAll     = dbselectv1.Blocking_BLOCKING_READS_AND_WRITES

	scans    = dbselectv1.TableWork_TABLE_WORK_SCAN
	indexes  = dbselectv1.TableWork_TABLE_WORK_INDEX
	rewrites = dbselectv1.TableWork_TABLE_WORK_REWRITE
)

// impactSQL is a table's rows and blocks as they were when its statistics were last gathered.
const impactSQL = `
SELECT o.object_type, t.num_rows, t.last_analyzed,
       CASE WHEN t.temporary = 'Y' THEN 'temporary' WHEN t.iot_type IS NOT NULL THEN 'index-organized' WHEN t.partitioned = 'YES' THEN 'partitioned'
            WHEN t.cluster_name IS NOT NULL THEN 'clustered' WHEN t.compression = 'ENABLED' THEN 'compressed' ELSE 'heap' END
FROM all_objects o
LEFT JOIN all_tables t ON t.owner = o.owner AND t.table_name = o.object_name
WHERE o.owner = :1 AND o.object_name = :2 AND o.object_type IN ('TABLE', 'VIEW')`

const impactColumnsSQL = `
SELECT c.column_name, c.data_type, c.char_length, c.data_length, NVL(c.data_precision, -1), NVL(c.data_scale, -1), NVL(c.char_used, 'B'), c.nullable,
       CASE WHEN c.virtual_column = 'YES' OR c.identity_column = 'YES' OR c.user_generated = 'NO' THEN 1 ELSE 0 END
FROM all_tab_cols c WHERE c.owner = :1 AND c.table_name = :2`

type impactColumn struct {
	dataType, unit                       string
	characters, length, precision, scale int
	nullable, special                    bool
}

// assessing is a table as its changes are judged against it.
type assessing struct {
	schema, name, rel, kind, sort string
	major                         int
	columns                       map[string]impactColumn
	// leads are the columns an index of the table starts with.
	leads map[string]bool
}

// Assess judges by rules TestImpact measures: the blocks each change read, the redo it wrote, and whether others read
// and wrote the table as it ran.
func (d *DB) Assess(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (*dbselectv1.TableImpact, error) {
	a := assessing{schema: schema, name: name, rel: quote(schema, name), columns: map[string]impactColumn{}, leads: map[string]bool{}, major: majorOf(d.info.ServerVersion)}
	var rows sql.NullFloat64
	var analyzed sql.NullTime
	var sort sql.NullString
	err := d.db.QueryRowContext(ctx, impactSQL, schema, name).Scan(&a.kind, &rows, &analyzed, &sort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's size: %w", err)
	}
	a.sort = sort.String
	err = d.each(ctx, impactColumnsSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var column, nullable string
		var special int
		var c impactColumn
		if err := rows.Scan(&column, &c.dataType, &c.characters, &c.length, &c.precision, &c.scale, &c.unit, &nullable, &special); err != nil {
			return err
		}
		c.nullable, c.special = nullable == "Y", special == 1
		a.columns[column] = c
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	err = d.each(ctx, "SELECT column_name FROM all_ind_columns WHERE table_owner = :1 AND table_name = :2 AND column_position = 1", []any{schema, name}, func(rows *sql.Rows) error {
		var column string
		if err := rows.Scan(&column); err != nil {
			return err
		}
		a.leads[column] = true
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's indexes: %w", err)
	}
	out := dbselectv1.TableImpact_builder{Schema: proto.String(schema), Name: proto.String(name)}.Build()
	if a.kind == "TABLE" {
		if rows.Valid {
			out.SetEstimatedRows(rows.Float64)
			// A DATE has no time zone of its own: the server's clock wrote it.
			if analyzed.Valid && time.Since(analyzed.Time) > 0 {
				out.SetEstimateTime(timestamppb.New(analyzed.Time))
			}
		}
		if schema == d.info.Username {
			var size, total int64
			if err := d.db.QueryRowContext(ctx, sizesSQL, name, name, name, name).Scan(&size, &total); err != nil {
				return nil, fmt.Errorf("failed to read the table's size: %w", err)
			}
			// A segment holds its first blocks before it holds a row, and none where nothing was ever written.
			out.SetSizeBytes(uint64(size))
		}
	}
	for _, c := range changes {
		out.SetChanges(append(out.GetChanges(), a.judge(c)))
	}
	return out, nil
}

func instant() *dbselectv1.ChangeImpact { return engine.Instant(blocksNothing, "") }

// works is a change beside which others go on reading: an index's build and a column's drop.
func works(work dbselectv1.TableWork, reason string) *dbselectv1.ChangeImpact {
	return engine.Known(blocksWrites, work, "", reason+" Reads go on.")
}

// shuts is a change that keeps reads waiting too: a query's text is parsed against the table's definition, which the
// change holds until it is done.
func shuts(work dbselectv1.TableWork, reason string) *dbselectv1.ChangeImpact {
	return engine.Known(blocksAll, work, "", reason)
}

func (a assessing) judge(c *dbselectv1.TableChange) *dbselectv1.ChangeImpact {
	switch {
	case a.major < 18:
		return engine.NotKnown("dbSelect measured what a change locks on Oracle 18c and later, not on this one.")
	case a.kind == "VIEW":
		if c.HasSetViewQuery() || c.HasSetComment() || c.HasSetColumnComment() {
			return instant()
		}
		return engine.NotKnown("dbSelect has no rule for this change to a view.")
	case a.sort != "heap":
		return engine.NotKnown("dbSelect has not measured what a change to a table of this kind (" + a.sort + ") locks.")
	case c == nil:
		return instant()
	}
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		return a.addColumn(c.GetAddColumn())
	case dbselectv1.TableChange_AlterColumn_case:
		return a.alterColumn(c.GetAlterColumn())
	case dbselectv1.TableChange_AddConstraint_case:
		return a.addConstraint(c.GetAddConstraint())
	case dbselectv1.TableChange_DropColumn_case:
		return engine.Gentler(works(rewrites, "It takes the column out of every row."),
			"SET UNUSED hides the column at once, for good, and leaves its space in the rows. DROP UNUSED COLUMNS gives the space back later, and blocks writes as this does.",
			"ALTER TABLE "+a.rel+" SET UNUSED ("+quote(c.GetDropColumn())+") ONLINE;")
	case dbselectv1.TableChange_AddIndex_case:
		i := c.GetAddIndex()
		return engine.Gentler(works(indexes, "It reads every row to build the index."),
			"With ONLINE others write meanwhile. It takes longer, and waits for the transactions open on the table at its start and its end. Standard edition does not have it.",
			engine.CreateIndex(i.GetUnique())+quote(a.schema, engine.AddedIndexName(a.name, i))+" ON "+a.rel+" ("+dialect.Columns(i.GetColumns())+") ONLINE;")
	case dbselectv1.TableChange_DropConstraint_case, dbselectv1.TableChange_DropIndex_case, dbselectv1.TableChange_RenameColumn_case,
		dbselectv1.TableChange_RenameIndex_case, dbselectv1.TableChange_RenameConstraint_case, dbselectv1.TableChange_RenameTable_case,
		dbselectv1.TableChange_SetComment_case, dbselectv1.TableChange_SetColumnComment_case, dbselectv1.TableChange_AddTrigger_case,
		dbselectv1.TableChange_ReplaceTrigger_case, dbselectv1.TableChange_DropTrigger_case, dbselectv1.TableChange_SetTriggerEnabled_case:
		return instant()
	}
	return engine.NotKnown("dbSelect has no rule for this change.")
}

// plainType is a type of one of these names with at most a length, and no attribute after it.
var plainType = regexp.MustCompile(`^(?:(NUMBER)(?:\((\d+)(?:,(-?\d+))?\))?|(VARCHAR2|NVARCHAR2|CHAR|NCHAR|RAW)\((\d+)( CHAR| BYTE)?\)` +
	`|(DATE|BINARY_FLOAT|BINARY_DOUBLE|INTEGER|INT|SMALLINT)|(TIMESTAMP)(?:\((\d)\))?|(CLOB|NCLOB|BLOB))$`)

type plain struct {
	name             string
	length           int
	unit             string
	precision, scale int
}

// parsed is a plain type's parts; false where it is none.
func parsed(text string) (plain, bool) {
	text = strings.ToUpper(strings.Join(strings.Fields(text), " "))
	text = strings.NewReplacer(" (", "(", "( ", "(", " )", ")", ", ", ",", " ,", ",").Replace(text)
	if strings.HasPrefix(text, "VARCHAR(") {
		text = "VARCHAR2" + strings.TrimPrefix(text, "VARCHAR")
	}
	m := plainType.FindStringSubmatch(text)
	number := func(s string, otherwise int) int {
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
		return otherwise
	}
	switch {
	case m == nil:
		return plain{}, false
	case m[1] != "" && m[2] == "":
		return plain{name: "NUMBER", precision: -1, scale: -1}, true
	case m[1] != "":
		return plain{name: "NUMBER", precision: number(m[2], 0), scale: number(m[3], 0)}, true
	case m[4] != "":
		return plain{name: m[4], length: number(m[5], 0), unit: strings.TrimSpace(m[6])}, true
	case m[7] == "INTEGER" || m[7] == "INT" || m[7] == "SMALLINT":
		return plain{name: "NUMBER", precision: 38}, true
	case m[8] != "":
		return plain{name: "TIMESTAMP", scale: number(m[9], 6)}, true
	}
	return plain{name: m[7] + m[10]}, true
}

// now is a default that is one value for every row, worked out once as the statement runs.
var now = regexp.MustCompile(`(?i)^(?:sysdate|systimestamp|current_date|current_timestamp)$`)

var guid = regexp.MustCompile(`(?i)^sys_guid\s*\(\s*\)$`)

func (a assessing) addColumn(c *dbselectv1.ColumnSpec) *dbselectv1.ChangeImpact {
	expression := strings.TrimSpace(c.GetDefaultValue())
	dataType, ok := parsed(c.GetDataType())
	if !ok {
		return engine.NotKnown("dbSelect has no rule for a column of this type or with these attributes.")
	}
	column := quote(c.GetName())
	const advice = "Add the column without its default, then set the default, which only new rows take. Fill the old rows a few thousand at a time."
	gentler := []string{
		"ALTER TABLE " + a.rel + " ADD (" + column + " " + strings.TrimSpace(c.GetDataType()) + ");",
		"ALTER TABLE " + a.rel + " MODIFY (" + column + " DEFAULT " + expression + ");",
	}
	switch {
	case expression == "" && c.GetNullable():
		return instant()
	case expression == "":
		return engine.NotKnown("Oracle refuses a NOT NULL column with no default, unless the table is empty.")
	case guid.MatchString(expression):
		return engine.Gentler(shuts(rewrites, "The default is a new value for each row, so every row is written again."), advice, gentler...)
	case !engine.Constant(expression) && !now.MatchString(expression):
		return engine.NotKnown("dbSelect cannot tell whether this default is one value for every row.")
	case strings.HasSuffix(dataType.name, "LOB"):
		return engine.Gentler(shuts(rewrites, "A LOB's default is written into every row."), advice, gentler...)
	}
	return instant()
}

func (a assessing) alterColumn(c *dbselectv1.AlterColumn) *dbselectv1.ChangeImpact {
	column, ok := a.columns[c.GetName()]
	switch {
	case !ok:
		return engine.NotKnown("The column is not in the table yet.")
	case column.special:
		return engine.NotKnown("dbSelect has not measured a change to an identity or a virtual column.")
	}
	var steps []*dbselectv1.ChangeImpact
	if c.HasDefaultValue() {
		steps = append(steps, instant())
	}
	if c.HasDataType() {
		steps = append(steps, a.retype(column, c.GetDataType()))
	}
	if c.HasNullable() && !c.GetNullable() && column.nullable {
		steps = append(steps, engine.Gentler(shuts(scans, "It reads every row to check that none is NULL."),
			"With ENABLE NOVALIDATE the rule holds for new rows at once. Checking the old rows is a statement of its own, and others read and write meanwhile.",
			"ALTER TABLE "+a.rel+" MODIFY ("+quote(c.GetName())+" CONSTRAINT "+quote(a.name+"_"+c.GetName()+"_nn")+" NOT NULL ENABLE NOVALIDATE);",
			"ALTER TABLE "+a.rel+" MODIFY CONSTRAINT "+quote(a.name+"_"+c.GetName()+"_nn")+" VALIDATE;"))
	}
	if len(steps) == 0 {
		return instant()
	}
	return engine.Worst(steps...)
}

func (a assessing) retype(from impactColumn, dataType string) *dbselectv1.ChangeImpact {
	to, ok := parsed(dataType)
	was := from.dataType
	if strings.HasPrefix(was, "TIMESTAMP(") && !strings.Contains(was, "ZONE") {
		was = "TIMESTAMP"
	}
	switch {
	case !ok:
		return engine.NotKnown("dbSelect has no rule for a change to this type.")
	case was == to.name:
	default:
		return engine.NotKnown("dbSelect has no rule for a change between these types. Oracle refuses most, unless the column is empty.")
	}
	switch was {
	case "VARCHAR2", "NVARCHAR2", "RAW":
		length := from.length
		if was == "NVARCHAR2" || from.unit == "C" {
			length = from.characters
		}
		switch {
		case was == "VARCHAR2" && (to.unit == "CHAR") != (from.unit == "C"):
			return engine.NotKnown("dbSelect has no rule for a length counted otherwise, in bytes or in characters.")
		case to.length >= length:
			return instant()
		}
		return shuts(scans, "It reads every row to check that each value fits.")
	case "CHAR":
		if to.length > from.characters && to.unit == "" && from.unit == "B" {
			return engine.Gentler(shuts(rewrites, "A CHAR is stored padded to its length, so every row is written again."),
				"VARCHAR2 of the new length takes the values as they are, without padding them again.")
		}
	case "NUMBER":
		switch {
		case from.precision == to.precision && max(from.scale, 0) == max(to.scale, 0), to.precision < 0:
			return instant()
		case from.precision > 0 && to.scale >= from.scale && to.precision-to.scale >= from.precision-from.scale:
			return instant()
		}
	case "TIMESTAMP":
		if to.scale >= from.scale {
			return instant()
		}
	case "DATE", "BINARY_FLOAT", "BINARY_DOUBLE", "CLOB", "NCLOB", "BLOB":
		return instant()
	}
	return engine.NotKnown("dbSelect has no rule for this change of a type. Oracle refuses most that may not hold every value.")
}

func (a assessing) addConstraint(c *dbselectv1.ConstraintSpec) *dbselectv1.ChangeImpact {
	alter := "ALTER TABLE " + a.rel + " "
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		if slices.ContainsFunc(c.GetColumns(), func(name string) bool { return a.leads[name] }) {
			return engine.NotKnown("An index already starts with a column of the key. Oracle may use it rather than build one, and dbSelect has not measured that.")
		}
		return engine.Gentler(shuts(indexes, "It reads every row to build the key's index."),
			"Build the index first with CREATE UNIQUE INDEX … ONLINE, as others write, then add the key, which takes the index that is there. Standard edition does not have ONLINE.")
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK, dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		reason := "It reads every row to check it."
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			reason = "It reads every row to check that the one it references is there."
		}
		named := proto.CloneOf(c)
		if named.GetName() == "" {
			named.SetName(a.name + "_" + strings.Join(append(c.GetColumns(), "check"), "_"))
		}
		clause, err := dialect.ConstraintClause(named)
		if err != nil {
			return engine.NotKnown("dbSelect has no rule for this change.")
		}
		return engine.Gentler(shuts(scans, reason),
			"With ENABLE NOVALIDATE the rule holds for new rows at once. Checking the old rows is a statement of its own, and others read and write meanwhile.",
			alter+"ADD "+clause+" ENABLE NOVALIDATE;",
			alter+"MODIFY CONSTRAINT "+quote(named.GetName())+" VALIDATE;")
	}
	return engine.NotKnown("dbSelect has no rule for this change.")
}
