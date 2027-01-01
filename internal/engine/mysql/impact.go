package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.ImpactAssessor = (*MySQL)(nil)

const (
	blocksNothing = dbselectv1.Blocking_BLOCKING_NONE
	blocksWrites  = dbselectv1.Blocking_BLOCKING_WRITES

	indexes  = dbselectv1.TableWork_TABLE_WORK_INDEX
	rewrites = dbselectv1.TableWork_TABLE_WORK_REWRITE
)

const impactSQL = `
SELECT t.TABLE_TYPE, COALESCE(t.ENGINE, ''), COALESCE(t.ROW_FORMAT, ''), COALESCE(t.CREATE_OPTIONS, ''), COALESCE(t.TABLE_COLLATION, ''),
       t.TABLE_ROWS, t.DATA_LENGTH, @@sql_mode, @@foreign_key_checks,
       EXISTS (SELECT 1 FROM information_schema.STATISTICS s WHERE s.TABLE_SCHEMA = t.TABLE_SCHEMA AND s.TABLE_NAME = t.TABLE_NAME AND s.INDEX_TYPE = 'FULLTEXT'),
       EXISTS (SELECT 1 FROM information_schema.REFERENTIAL_CONSTRAINTS r WHERE r.CONSTRAINT_SCHEMA = t.TABLE_SCHEMA AND r.TABLE_NAME = t.TABLE_NAME
               AND (r.DELETE_RULE NOT IN ('RESTRICT', 'NO ACTION') OR r.UPDATE_RULE NOT IN ('RESTRICT', 'NO ACTION')))
FROM information_schema.TABLES t
WHERE t.TABLE_SCHEMA = ? AND t.TABLE_NAME = ?`

const impactColumnsSQL = `
SELECT c.COLUMN_NAME, c.COLUMN_TYPE, c.IS_NULLABLE = 'YES', COALESCE(c.COLLATION_NAME, ''),
       COALESCE(c.CHARACTER_MAXIMUM_LENGTH, 0), COALESCE(c.CHARACTER_OCTET_LENGTH, 0), COALESCE(c.GENERATION_EXPRESSION, '') <> '',
       EXISTS (SELECT 1 FROM information_schema.STATISTICS s WHERE s.TABLE_SCHEMA = c.TABLE_SCHEMA AND s.TABLE_NAME = c.TABLE_NAME AND s.COLUMN_NAME = c.COLUMN_NAME),
       EXISTS (SELECT 1 FROM information_schema.STATISTICS s JOIN information_schema.STATISTICS o
                 ON o.TABLE_SCHEMA = s.TABLE_SCHEMA AND o.TABLE_NAME = s.TABLE_NAME AND o.INDEX_NAME = s.INDEX_NAME AND o.SEQ_IN_INDEX <> s.SEQ_IN_INDEX
               WHERE s.TABLE_SCHEMA = c.TABLE_SCHEMA AND s.TABLE_NAME = c.TABLE_NAME AND s.COLUMN_NAME = c.COLUMN_NAME)
FROM information_schema.COLUMNS c
WHERE c.TABLE_SCHEMA = ? AND c.TABLE_NAME = ?`

type impactColumn struct {
	dataType, collation          string
	nullable, generated, indexed bool
	// among is a column of an index that has others.
	among              bool
	characters, octets uint64
}

// assessing is a table as its changes are judged against it.
type assessing struct {
	mariaDB                                      bool
	major, minor, patch                          int
	version                                      string
	kind, storage, rowFormat, options, collation string
	schema, name                                 string
	strict, checksKeys, fulltext, cascades       bool
	columns                                      map[string]impactColumn
	// versions are the times MySQL has added or dropped a column without writing the rows again.
	versions int
}

// maxVersions is how many versions of its rows MySQL 8 keeps for a table.
const maxVersions = 64

// rowVersions is a table's count of them. Reading it takes the PROCESS privilege, and a name of other than plain
// letters is written in another way there: it is 0 where it cannot be read.
func rowVersions(ctx context.Context, db *sql.DB, schema, name string) int {
	var versions int
	if err := db.QueryRowContext(ctx, "SELECT TOTAL_ROW_VERSIONS FROM information_schema.INNODB_TABLES WHERE NAME = CONCAT(?, '/', ?)", schema, name).Scan(&versions); err != nil {
		return 0
	}
	return versions
}

// Assess judges by rules TestImpact measures: the least each server accepts of ALGORITHM and LOCK for the change,
// which is what it uses where the statement names neither.
func (d *MySQL) Assess(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (*dbselectv1.TableImpact, error) {
	a := assessing{mariaDB: d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB, version: d.info.ServerVersion, schema: schema, name: name, columns: map[string]impactColumn{}}
	_, _ = fmt.Sscanf(a.version, "%d.%d.%d", &a.major, &a.minor, &a.patch)
	var rows, size sql.NullInt64
	var mode string
	err := d.db.QueryRowContext(ctx, impactSQL, schema, name).Scan(&a.kind, &a.storage, &a.rowFormat, &a.options, &a.collation, &rows, &size, &mode, &a.checksKeys, &a.fulltext, &a.cascades)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's size: %w", err)
	}
	a.strict = strings.Contains(mode, "STRICT_")
	if !a.mariaDB && a.at(8, 0, 29) {
		a.versions = rowVersions(ctx, d.db, schema, name)
	}
	err = d.each(ctx, impactColumnsSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var column string
		var c impactColumn
		if err := rows.Scan(&column, &c.dataType, &c.nullable, &c.collation, &c.characters, &c.octets, &c.generated, &c.indexed, &c.among); err != nil {
			return err
		}
		a.columns[column] = c
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	out := dbselectv1.TableImpact_builder{Schema: proto.String(schema), Name: proto.String(name)}.Build()
	if a.kind != "VIEW" {
		if rows.Valid {
			out.SetEstimatedRows(float64(rows.Int64))
		}
		if size.Valid {
			out.SetSizeBytes(uint64(size.Int64))
		}
	}
	for _, c := range changes {
		out.SetChanges(append(out.GetChanges(), a.judge(c)))
	}
	return out, nil
}

// at reports a server of that version or later.
func (a assessing) at(major, minor, patch int) bool {
	return slices.Compare([]int{a.major, a.minor, a.patch}, []int{major, minor, patch}) >= 0
}

func instant() *dbselectv1.ChangeImpact { return engine.Instant(blocksNothing, "") }

// inPlace writes the table again as others read and write it.
func inPlace(reason string) *dbselectv1.ChangeImpact {
	return engine.Known(blocksNothing, rewrites, "LOCK=NONE", reason+" Others read and write meanwhile.")
}

// copied is a change made by copying the table, which blocks writes on MySQL and on MariaDB before 11.
func (a assessing) copied(reason string) *dbselectv1.ChangeImpact {
	switch {
	case !a.mariaDB || !a.at(11, 0, 0):
		return engine.Known(blocksWrites, rewrites, "LOCK=SHARED", reason)
	case !a.at(11, 4, 0):
		return engine.NotKnown("dbSelect has not measured on MariaDB " + a.version + " whether copying a table blocks writes.")
	case a.cascades:
		return engine.Known(blocksWrites, rewrites, "LOCK=SHARED", reason+" A foreign key that cascades keeps the server from copying it as others write.")
	}
	return inPlace(reason)
}

func (a assessing) judge(c *dbselectv1.TableChange) *dbselectv1.ChangeImpact {
	switch {
	case !a.mariaDB && !a.at(8, 0, 29):
		return engine.NotKnown("dbSelect measured what a change locks on MySQL 8.0.29 and later, not on " + a.version + ".")
	case a.mariaDB && !a.at(10, 6, 0):
		return engine.NotKnown("dbSelect measured what a change locks on MariaDB 10.6 and later, not on " + a.version + ".")
	case a.kind == "VIEW":
		if c.HasSetViewQuery() {
			return instant()
		}
		return engine.NotKnown("dbSelect has no rule for this change to a view.")
	case a.storage != "InnoDB":
		return engine.NotKnown("dbSelect measured InnoDB's tables, and this one is " + a.storage + "'s.")
	case strings.Contains(a.options, "partitioned"):
		return engine.NotKnown("dbSelect has not measured what a change to a partitioned table locks here.")
	case strings.EqualFold(a.rowFormat, "Compressed"):
		return engine.NotKnown("dbSelect has not measured what a change to a compressed table locks.")
	case c == nil:
		return instant()
	}
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		return a.counted(a.addColumn(c.GetAddColumn()))
	case dbselectv1.TableChange_DropColumn_case:
		column, ok := a.columns[c.GetDropColumn()]
		switch {
		case !ok || column.generated:
			return engine.NotKnown("dbSelect has no rule for dropping this column.")
		case a.fulltext:
			return engine.NotKnown("The table has a full-text index, and dbSelect has not measured dropping a column beside one.")
		case column.among, column.indexed && !a.mariaDB:
			// MariaDB drops an index of the column alone with it, and writes no row for that.
			return inPlace("The column is in an index, so the table is written again.")
		}
		return a.counted(instant())
	case dbselectv1.TableChange_AlterColumn_case:
		return a.alterColumn(c.GetAlterColumn())
	case dbselectv1.TableChange_AddConstraint_case:
		return a.addConstraint(c.GetAddConstraint())
	case dbselectv1.TableChange_DropConstraint_case:
		if c.GetDropConstraint().GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
			const reason = "The rows are stored in the primary key's order, so the table is written again."
			if a.mariaDB {
				return inPlace(reason)
			}
			return a.copied(reason)
		}
		return instant()
	case dbselectv1.TableChange_AddIndex_case:
		return engine.Known(blocksNothing, indexes, "LOCK=NONE", "It reads every row to build the index. Others read and write meanwhile.")
	case dbselectv1.TableChange_RenameColumn_case, dbselectv1.TableChange_DropIndex_case, dbselectv1.TableChange_RenameIndex_case,
		dbselectv1.TableChange_RenameTable_case, dbselectv1.TableChange_SetComment_case, dbselectv1.TableChange_SetColumnComment_case,
		dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_ReplaceTrigger_case, dbselectv1.TableChange_DropTrigger_case:
		return instant()
	}
	return engine.NotKnown("dbSelect has no rule for this change.")
}

// counted is a column added or dropped at once, unless the table has as many versions of its rows as the server keeps.
func (a assessing) counted(impact *dbselectv1.ChangeImpact) *dbselectv1.ChangeImpact {
	switch {
	case impact.GetWork() != dbselectv1.TableWork_TABLE_WORK_NONE || a.versions < maxVersions:
		return impact
	case a.at(9, 0, 0):
		return engine.NotKnown("Columns were added or dropped here " + strconv.Itoa(a.versions) + " times since the table was last written whole, and dbSelect has not measured how many MySQL " + a.version + " allows.")
	}
	return inPlace("MySQL adds or drops a column at once 64 times, and then writes the table again.")
}

// plainType is a type of one of these names with at most a length, and no attribute after it: a collation, a
// generated value, or AUTO_INCREMENT each changes how a column is made.
var plainType = regexp.MustCompile(`^(?:(tinyint|smallint|mediumint|int|integer|bigint)(?:\((\d+)\))?( unsigned)?` +
	`|(decimal|numeric)(?:\((\d+)(?:,(\d+))?\))?( unsigned)?|(float|double)( unsigned)?` +
	`|(char|varchar|binary|varbinary)\((\d+)\)|(datetime|timestamp|time)(?:\((\d)\))?` +
	`|(date|year|json|tinytext|text|mediumtext|longtext|tinyblob|blob|mediumblob|longblob))$`)

// now is a default of the statement's own time, which is one value for every row.
var now = regexp.MustCompile(`(?i)^(?:current_timestamp|now)(?:\(\d?\))?$`)

// normal is a plain type as both servers may write it, without an integer's display width; false where it is none.
func normal(text string) (string, bool) {
	text = strings.ToLower(strings.Join(strings.Fields(text), " "))
	text = strings.NewReplacer(" (", "(", "( ", "(", " )", ")", ", ", ",", " ,", ",").Replace(text)
	m := plainType.FindStringSubmatch(text)
	switch {
	case m == nil:
		return "", false
	case m[1] != "":
		if m[1] == "integer" {
			m[1] = "int"
		}
		return m[1] + m[3], true
	case m[4] != "":
		precision, scale := m[5], m[6]
		if precision == "" {
			precision = "10"
		}
		if scale == "" {
			scale = "0"
		}
		return "decimal(" + precision + "," + scale + ")" + m[7], true
	case m[12] != "" && m[13] == "0":
		return m[12], true
	}
	return text, true
}

func (a assessing) addColumn(c *dbselectv1.ColumnSpec) *dbselectv1.ChangeImpact {
	expression := strings.TrimSpace(c.GetDefaultValue())
	_, plain := normal(c.GetDataType())
	labels := !plain && enumType.MatchString(strings.TrimSpace(c.GetDataType()))
	switch {
	case !plain && !labels:
		return engine.NotKnown("dbSelect has no rule for a column of this type or with these attributes.")
	case a.fulltext:
		return engine.Known(blocksWrites, rewrites, "LOCK=SHARED", "The table has a full-text index, so it is written again to add a column.")
	case expression == "" || engine.Constant(expression) || now.MatchString(expression):
		return instant()
	case !a.mariaDB && strings.HasPrefix(expression, "("):
		return engine.Gentler(a.copied("The default is an expression, worked out for each row, so the table is copied."),
			"Add the column without its default, then set the default, which only new rows take. Fill the old rows a few thousand at a time.",
			"ALTER TABLE "+quote(a.schema, a.name)+" ADD COLUMN "+quote(c.GetName())+" "+strings.TrimSpace(c.GetDataType())+", ALGORITHM=INSTANT;",
			"ALTER TABLE "+quote(a.schema, a.name)+" ALTER COLUMN "+quote(c.GetName())+" SET DEFAULT "+expression+";")
	}
	return engine.NotKnown("The default is an expression, and dbSelect has not measured whether the server copies the table for it.")
}

// enumType is an ENUM of plain strings and nothing after it.
var enumType = regexp.MustCompile(`(?i)^enum\s*\(\s*'(?:[^'\\]|'')*'(?:\s*,\s*'(?:[^'\\]|'')*')*\s*\)$`)

func (a assessing) alterColumn(c *dbselectv1.AlterColumn) *dbselectv1.ChangeImpact {
	column, ok := a.columns[c.GetName()]
	if !ok {
		return engine.NotKnown("The column is not in the table yet.")
	}
	if column.generated {
		return engine.NotKnown("dbSelect has not measured a change to a generated column.")
	}
	var steps []*dbselectv1.ChangeImpact
	if c.HasDefaultValue() {
		steps = append(steps, instant())
	}
	if c.HasDataType() {
		steps = append(steps, a.retype(column, strings.TrimSpace(c.GetDataType())))
	}
	if c.HasNullable() && c.GetNullable() != column.nullable {
		switch {
		case !c.GetNullable() && !a.strict:
			steps = append(steps, engine.NotKnown("sql_mode is not strict, and dbSelect has not measured setting NOT NULL without it."))
		case a.fulltext:
			steps = append(steps, engine.NotKnown("The table has a full-text index, and dbSelect has not measured this change beside one."))
		default:
			steps = append(steps, inPlace("Whether a column takes NULL is stored in each row, so the table is written again."))
		}
	}
	if len(steps) == 0 {
		return instant()
	}
	return engine.Worst(steps...)
}

func (a assessing) retype(from impactColumn, dataType string) *dbselectv1.ChangeImpact {
	copied := func() *dbselectv1.ChangeImpact {
		i := a.copied("The new type stores the column otherwise, so the table is copied.")
		if i.GetBlocking() == blocksWrites {
			engine.Gentler(i, "Add a column of the new type, fill it a few thousand rows at a time, then drop the old one and give the new one its name. gh-ost and pt-online-schema-change do the same for a whole table.")
		}
		return i
	}
	if enumType.MatchString(dataType) && enumType.MatchString(from.dataType) {
		labels, more := enumLabels(from.dataType), enumLabels(dataType)
		switch {
		case len(more) > 255 || len(labels) > 255:
			return engine.NotKnown("dbSelect has not measured this change of an ENUM.")
		case len(more) >= len(labels) && slices.Equal(more[:len(labels)], labels):
			return instant()
		}
		return copied()
	}
	was, wasPlain := normal(from.dataType)
	is, isPlain := normal(dataType)
	switch {
	case !wasPlain || !isPlain:
		return engine.NotKnown("dbSelect has no rule for a change between these types.")
	case was == is:
		return instant()
	}
	kind, length, _ := strings.Cut(strings.TrimSuffix(is, ")"), "(")
	if (kind != "varchar" && kind != "varbinary") || !strings.HasPrefix(was, kind+"(") || from.characters == 0 {
		return copied()
	}
	// A length of up to 255 bytes is stored in one byte, and a longer one in two. MariaDB reads either in a column that
	// held fewer than 128.
	characters, _ := strconv.ParseUint(length, 10, 32)
	octets := characters * (from.octets / from.characters)
	switch {
	case characters < from.characters:
		return copied()
	case from.octets <= 255 && octets > 255:
		if a.mariaDB && from.octets < 128 {
			return instant()
		}
		return copied()
	}
	return instant()
}

func (a assessing) addConstraint(c *dbselectv1.ConstraintSpec) *dbselectv1.ChangeImpact {
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
		const reason = "The rows are stored in the primary key's order, so the table is written again."
		for _, name := range c.GetColumns() {
			if column, ok := a.columns[name]; !ok || column.nullable {
				return engine.NotKnown("A column of the key may be NULL, and dbSelect has not measured that. Set it NOT NULL first.")
			}
		}
		return inPlace(reason)
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		return engine.Known(blocksNothing, indexes, "LOCK=NONE", "It reads every row to build the key's index. Others read and write meanwhile.")
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		if !a.checksKeys {
			return engine.NotKnown("foreign_key_checks is off on this connection, and dbSelect measured it on.")
		}
		impact := a.copied("The table is copied to check that every row has the one it references.")
		if clause, err := dialect.ConstraintClause(c); err == nil && impact.GetBlocking() == blocksWrites {
			engine.Gentler(impact, "With foreign_key_checks off the key is added without copying the table, and the rows already there are never checked. Look for rows that reference none first, and run the three on one connection.",
				"SET SESSION foreign_key_checks = 0;",
				"ALTER TABLE "+quote(a.schema, a.name)+" ADD "+clause+", ALGORITHM=INPLACE, LOCK=NONE;",
				"SET SESSION foreign_key_checks = 1;")
		}
		return impact
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		return a.copied("The table is copied to check every row.")
	}
	return engine.NotKnown("dbSelect has no rule for this change.")
}
