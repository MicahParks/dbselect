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

var _ engine.ImpactAssessor = (*PostgreSQL)(nil)

// The locks a schema change takes on its table, as pg_locks and the documentation name them.
const (
	accessExclusive      = "ACCESS EXCLUSIVE"
	shareRowExclusive    = "SHARE ROW EXCLUSIVE"
	share                = "SHARE"
	shareUpdateExclusive = "SHARE UPDATE EXCLUSIVE"
)

const (
	blocksNothing = dbselectv1.Blocking_BLOCKING_NONE
	blocksWrites  = dbselectv1.Blocking_BLOCKING_WRITES
	blocksAll     = dbselectv1.Blocking_BLOCKING_READS_AND_WRITES

	scans    = dbselectv1.TableWork_TABLE_WORK_SCAN
	indexes  = dbselectv1.TableWork_TABLE_WORK_INDEX
	rewrites = dbselectv1.TableWork_TABLE_WORK_REWRITE
)

// blocking is what a lock mode keeps other sessions from.
func blocking(lock string) dbselectv1.Blocking {
	switch lock {
	case accessExclusive:
		return blocksAll
	case shareRowExclusive, share, "EXCLUSIVE":
		return blocksWrites
	}
	return blocksNothing
}

func instant(lock string) *dbselectv1.ChangeImpact { return engine.Instant(blocking(lock), lock) }

func works(work dbselectv1.TableWork, lock, reason string) *dbselectv1.ChangeImpact {
	return engine.Known(blocking(lock), work, lock, reason)
}

// impactSQL is a table's kind and its size, a partitioned table's the sum of its partitions'.
const impactSQL = `
SELECT c.oid, c.relkind::text, pg_catalog.current_setting('server_version_num')::int, pg_catalog.current_setting('TimeZone'),
       CASE WHEN c.relkind = 'p'
            THEN (SELECT COALESCE(pg_catalog.sum(pg_catalog.pg_relation_size(t.relid)), 0)::bigint FROM pg_catalog.pg_partition_tree(c.oid) t WHERE t.isleaf)
            ELSE pg_catalog.pg_relation_size(c.oid) END,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT COALESCE(pg_catalog.sum(GREATEST(pg_catalog.pg_stat_get_live_tuples(t.relid), 0)), 0)::float8 FROM pg_catalog.pg_partition_tree(c.oid) t WHERE t.isleaf)
            ELSE ` + estimateSQL + ` END
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'v', 'm', 'f')`

// impactColumnsSQL is what a rule asks of each column: its type, whether a valid check of the column alone says it is
// never NULL, whether a check or a foreign key names it, and whether an index uses it, or one PostgreSQL never keeps
// through a new type: of an expression, of some of the rows, or not valid. An index counts on the tables that inherit
// the column too.
const impactColumnsSQL = `
WITH RECURSIVE tree(oid) AS (
  SELECT $1::oid
  UNION SELECT i.inhrelid FROM tree JOIN pg_catalog.pg_inherits i ON i.inhparent = tree.oid),
used AS (
  SELECT h.attname, i.indexprs IS NOT NULL OR i.indpred IS NOT NULL OR NOT i.indisvalid AS computed
  FROM tree
  JOIN pg_catalog.pg_index i ON i.indrelid = tree.oid
  JOIN pg_catalog.pg_attribute h ON h.attrelid = tree.oid AND h.attnum > 0 AND NOT h.attisdropped
  WHERE h.attnum = ANY (i.indkey::int2[])
     OR EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                WHERE d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.objid = i.indexrelid
                  AND d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.refobjid = tree.oid AND d.refobjsubid = h.attnum))
SELECT a.attname, a.atttypid, a.atttypmod, (SELECT t.typtype = 'd' FROM pg_catalog.pg_type t WHERE t.oid = a.atttypid), a.attnotnull, a.attcollation,
       EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.conrelid = a.attrelid AND k.contype = 'c' AND k.convalidated
               AND pg_catalog.pg_get_expr(k.conbin, k.conrelid) = '(' || pg_catalog.quote_ident(a.attname) || ' IS NOT NULL)'),
       EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.conrelid = a.attrelid AND k.contype = 'c' AND a.attnum = ANY (k.conkey)),
       EXISTS (SELECT 1 FROM used u WHERE u.attname = a.attname),
       EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.contype = 'f'
               AND (k.conrelid = a.attrelid AND a.attnum = ANY (k.conkey) OR k.confrelid = a.attrelid AND a.attnum = ANY (k.confkey))),
       EXISTS (SELECT 1 FROM used u WHERE u.attname = a.attname AND u.computed)
FROM pg_catalog.pg_attribute a
WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped`

type impactColumn struct {
	oid, collation                             uint32
	mod                                        int32
	domain                                     bool
	notNull, proved, checked, indexed, foreign bool
	// computed is a column of an index that is built again with it.
	computed bool
}

// assessing is a table as its changes are judged against it.
type assessing struct {
	d            *DB
	schema, name string
	kind         string
	version      int
	timeZone     string
	columns      map[string]impactColumn
}

// oldest is the oldest server the rules are measured on.
const oldest = 14

// Assess judges by rules TestImpact measures: the lock each change held, and whether it read or wrote the table's
// rows, on every version the suite runs against.
func (d *PostgreSQL) Assess(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (*dbselectv1.TableImpact, error) {
	a := assessing{d: d.DB, schema: schema, name: name, columns: map[string]impactColumn{}}
	var oid uint32
	var size int64
	var rows float64
	var version int
	err := d.pool.QueryRow(ctx, impactSQL, schema, name).Scan(&oid, &a.kind, &version, &a.timeZone, &size, &rows)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's size: %w", err)
	}
	a.version = version / 10000
	err = d.each(ctx, impactColumnsSQL, oid, func(row pgx.CollectableRow) error {
		var column string
		var c impactColumn
		if err := row.Scan(&column, &c.oid, &c.mod, &c.domain, &c.notNull, &c.collation, &c.proved, &c.checked, &c.indexed, &c.foreign, &c.computed); err != nil {
			return err
		}
		a.columns[column] = c
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	out := dbselectv1.TableImpact_builder{Schema: proto.String(schema), Name: proto.String(name)}.Build()
	if a.kind == "r" || a.kind == "p" || a.kind == "m" {
		out.SetSizeBytes(uint64(max(size, 0)))
		if rows >= 0 {
			out.SetEstimatedRows(rows)
		}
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

func (a assessing) judge(ctx context.Context, c *dbselectv1.TableChange) (*dbselectv1.ChangeImpact, error) {
	if a.version < oldest {
		return engine.NotKnown(fmt.Sprintf("dbSelect measured what a change locks on PostgreSQL %d and later, not on %d.", oldest, a.version)), nil
	}
	switch a.kind {
	case "f":
		return engine.NotKnown("dbSelect has not measured what a change to a foreign table locks."), nil
	case "p":
		impact, err := a.rule(ctx, c)
		if err != nil || !impact.HasGentler() {
			return impact, err
		}
		impact.ClearGentler()
		impact.SetReason(impact.GetReason() + " It does so in every partition.")
		if c.HasAddIndex() {
			engine.Gentler(impact, "CONCURRENTLY can't be used on a partitioned table. Create the index with it on each partition, then on the table itself, which takes those in place of building its own.")
		}
		return impact, nil
	}
	return a.rule(ctx, c)
}

func (a assessing) rule(ctx context.Context, c *dbselectv1.TableChange) (*dbselectv1.ChangeImpact, error) {
	if c == nil {
		return instant(accessExclusive), nil
	}
	rel := ident(a.schema, a.name)
	alter := "ALTER TABLE " + rel + " "
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		return a.addColumn(ctx, c.GetAddColumn())
	case dbselectv1.TableChange_AlterColumn_case:
		return a.alterColumn(ctx, c.GetAlterColumn())
	case dbselectv1.TableChange_AddConstraint_case:
		return a.addConstraint(alter, c.GetAddConstraint())
	case dbselectv1.TableChange_AddIndex_case:
		index := c.GetAddIndex()
		return engine.Gentler(works(indexes, share, "It reads every row to build the index."),
			"CREATE INDEX CONCURRENTLY lets writes go on. It can't run inside a transaction, so run it by itself. If it fails, drop the invalid index it leaves and run it again.",
			strings.Replace(engine.CreateIndex(index.GetUnique()), "INDEX ", "INDEX CONCURRENTLY ", 1)+ident(engine.AddedIndexName(a.name, index))+" ON "+rel+engine.IndexColumns(dialect, index)+";"), nil
	case dbselectv1.TableChange_RenameIndex_case, dbselectv1.TableChange_SetComment_case, dbselectv1.TableChange_SetColumnComment_case:
		return instant(shareUpdateExclusive), nil
	case dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_SetTriggerEnabled_case:
		return instant(shareRowExclusive), nil
	case dbselectv1.TableChange_DropColumn_case, dbselectv1.TableChange_RenameColumn_case, dbselectv1.TableChange_DropConstraint_case,
		dbselectv1.TableChange_DropIndex_case, dbselectv1.TableChange_RenameConstraint_case, dbselectv1.TableChange_RenameTable_case,
		dbselectv1.TableChange_SetViewQuery_case, dbselectv1.TableChange_ReplaceTrigger_case, dbselectv1.TableChange_DropTrigger_case:
		return instant(accessExclusive), nil
	}
	return engine.NotKnown("dbSelect has no rule for this change."), nil
}

// serials are the types that are an integer and a sequence of its own, whose next value is each row's.
var serials = []string{"smallserial", "serial2", "serial", "serial4", "bigserial", "serial8"}

func (a assessing) addColumn(ctx context.Context, c *dbselectv1.ColumnSpec) (*dbselectv1.ChangeImpact, error) {
	dataType, expression := strings.TrimSpace(c.GetDataType()), strings.TrimSpace(c.GetDefaultValue())
	alter := "ALTER TABLE " + ident(a.schema, a.name) + " "
	numbered := slices.Contains(serials, strings.ToLower(dataType))
	for _, identity := range []string{"always", "by default"} {
		clause, _ := identityClause(identity)
		numbered = numbered || strings.HasSuffix(dataType, " "+clause)
	}
	if numbered {
		return works(rewrites, accessExclusive, "Every row gets a number of its own, so the table and its indexes are written again."), nil
	}
	t, err := a.typeOf(ctx, dataType, 0)
	if err != nil {
		return nil, err
	}
	switch {
	case t == nil || t.kind == "d" && t.layered:
		return engine.NotKnown("dbSelect does not know this type, so it has no rule for the column."), nil
	case t.constrained:
		return works(rewrites, accessExclusive, "The type is a domain with a rule of its own, so the table and its indexes are written again to check it."), nil
	case expression == "" || engine.Constant(expression):
		return instant(accessExclusive), nil
	}
	volatile, known, err := a.volatile(ctx, expression)
	switch {
	case err != nil:
		return nil, err
	case !known:
		return engine.NotKnown("PostgreSQL could not say whether the default is the same for every row."), nil
	case !volatile:
		return instant(accessExclusive), nil
	}
	column := ident(c.GetName())
	return engine.Gentler(works(rewrites, accessExclusive, "The default is worked out for each row, so the table and its indexes are written again. A default that is the same for every row would not."),
		"Add the column without its default, then set the default, which only new rows take. Fill the old rows a few thousand at a time.",
		alter+"ADD COLUMN "+column+" "+dataType+";",
		alter+"ALTER COLUMN "+column+" SET DEFAULT "+expression+";"), nil
}

func (a assessing) alterColumn(ctx context.Context, c *dbselectv1.AlterColumn) (*dbselectv1.ChangeImpact, error) {
	column, ok := a.columns[c.GetName()]
	if !ok {
		return engine.NotKnown("The column is not in the table yet."), nil
	}
	var steps []*dbselectv1.ChangeImpact
	if c.HasDefaultValue() {
		steps = append(steps, instant(accessExclusive))
	}
	if c.HasDataType() {
		retype, err := a.retype(ctx, column, strings.TrimSpace(c.GetDataType()))
		if err != nil {
			return nil, err
		}
		steps = append(steps, retype)
	}
	if c.HasNullable() {
		steps = append(steps, a.setNullable(c, column))
	}
	if len(steps) == 0 {
		return engine.NotKnown("The change is empty."), nil
	}
	return engine.Worst(steps...), nil
}

func (a assessing) setNullable(c *dbselectv1.AlterColumn, column impactColumn) *dbselectv1.ChangeImpact {
	if c.GetNullable() || column.notNull || column.proved {
		return instant(accessExclusive)
	}
	alter, name := "ALTER TABLE "+ident(a.schema, a.name)+" ", ident(c.GetName())
	check := ident(a.name + "_" + c.GetName() + "_not_null")
	impact := works(scans, accessExclusive, "It reads every row to see that none is NULL.")
	if a.version >= 18 {
		return engine.Gentler(impact, "Add the rule unchecked, then check the old rows while others read and write.",
			alter+"ADD CONSTRAINT "+check+" NOT NULL "+name+" NOT VALID;",
			alter+"VALIDATE CONSTRAINT "+check+";")
	}
	return engine.Gentler(impact, "Add a check of the same rule, then check the old rows while others read and write. PostgreSQL then sets NOT NULL without reading them again.",
		alter+"ADD CONSTRAINT "+check+" CHECK ("+name+" IS NOT NULL) NOT VALID;",
		alter+"VALIDATE CONSTRAINT "+check+";",
		alter+"ALTER COLUMN "+name+" SET NOT NULL;",
		alter+"DROP CONSTRAINT "+check+";")
}

// The types whose text a rule names, by their fixed OIDs.
const (
	textOID        = 25
	varcharOID     = 1043
	varbitOID      = 1562
	numericOID     = 1700
	timeOID        = 1083
	timestampOID   = 1114
	timestamptzOID = 1184
	timetzOID      = 1266
)

func (a assessing) retype(ctx context.Context, from impactColumn, dataType string) (*dbselectv1.ChangeImpact, error) {
	to, err := a.typeOf(ctx, dataType, from.oid)
	if err != nil {
		return nil, err
	}
	switch {
	case to == nil || to.kind == "d" && to.layered || from.kind() == "":
		return engine.NotKnown("dbSelect does not know this type, so it has no rule for the change."), nil
	}
	rewrite := engine.Gentler(works(rewrites, accessExclusive, "The new type stores the column otherwise, or has to check it, so the table and its indexes are written again."),
		"Add a column of the new type, fill it a few thousand rows at a time, then drop the old one and give the new one its name.")
	same := false
	switch {
	case to.constrained:
		return rewrite, nil
	case to.kind == "d":
		same = to.base == from.oid && to.baseMod == -1
	case to.oid == from.oid:
		widened, known := widens(to.oid, from.mod, to.mod)
		if !known {
			return engine.NotKnown("dbSelect has not measured this type's change of length or precision."), nil
		}
		same = widened
	case to.array || to.fromArray || to.composite:
		return engine.NotKnown("dbSelect has not measured a change between these types."), nil
	case (from.oid == timestampOID && to.oid == timestamptzOID || from.oid == timestamptzOID && to.oid == timestampOID) && a.version >= 12:
		widened, _ := widens(to.oid, from.mod, to.mod)
		same = widened && (a.timeZone == "UTC" || a.timeZone == "Etc/UTC")
	case to.binary:
		same = to.mod == -1
	}
	if !same {
		return rewrite, nil
	}
	texts := (to.oid == textOID || to.oid == varcharOID) && (from.oid == textOID || from.oid == varcharOID)
	switch {
	case to.kind != "d" && to.collation != from.collation && (to.collation == 0 || from.collation == 0):
		return engine.NotKnown("The column's collation changes with its type, and dbSelect has not measured that."), nil
	case (from.indexed || from.foreign) && to.oid != from.oid && !texts:
		return engine.NotKnown("The column is in an index or a foreign key, and dbSelect has not measured whether it is built again."), nil
	case from.computed:
		return engine.Gentler(works(indexes, accessExclusive, "The new type stores the column as it is, but an index of an expression or of some of the rows uses the column, so PostgreSQL builds that index again."),
			"Drop that index first, change the type, then make the index again with CREATE INDEX CONCURRENTLY. Queries go without it meanwhile."), nil
	case from.checked:
		return works(scans, accessExclusive, "The new type stores the column as it is, but a check names the column, so every row is read to check it again."), nil
	}
	return engine.Known(blocksAll, dbselectv1.TableWork_TABLE_WORK_NONE, accessExclusive, "The new type stores the column as it is, so no row is written again."), nil
}

// widens reports a type modifier that holds every value of the one before, so no row changes, and whether a rule
// covers the type's modifier at all.
func widens(oid uint32, from, to int32) (widened, known bool) {
	switch {
	case from == to:
		return true, true
	case oid == numericOID:
		if to == -1 || from == -1 {
			return to == -1, true
		}
		// A modifier is the precision and the scale, 11 bits of it signed since PostgreSQL 15, after a header of 4.
		precision := func(mod int32) int32 { return (mod - 4) >> 16 & 0xffff }
		scale := func(mod int32) int32 { return (mod - 4) & 0x7ff }
		return precision(to) >= precision(from) && scale(to) == scale(from), true
	case slices.Contains([]uint32{timeOID, timetzOID, timestampOID, timestamptzOID}, oid):
		full := func(mod int32) int32 {
			if mod == -1 {
				return 6
			}
			return mod
		}
		return full(to) >= full(from), true
	case oid == varcharOID || oid == varbitOID:
		return to == -1 || from != -1 && to > from, true
	case oid == 1042:
		// char(n) is stored padded to its length.
		return false, true
	}
	return false, false
}

func (a assessing) addConstraint(alter string, c *dbselectv1.ConstraintSpec) (*dbselectv1.ChangeImpact, error) {
	name := c.GetName()
	if name == "" {
		suffix := map[dbselectv1.ConstraintKind]string{
			dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY: "pkey",
			dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:      "key",
			dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY: "fkey",
			dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:       "check",
		}[c.GetKind()]
		parts := []string{a.name}
		if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
			parts = append(parts, c.GetColumns()...)
		}
		name = strings.Join(append(parts, suffix), "_")
	}
	quoted := ident(name)
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		kind, first := "UNIQUE", "Build the index while others read and write, then make the key of it."
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
			kind = "PRIMARY KEY"
			for _, column := range c.GetColumns() {
				if known, ok := a.columns[column]; !ok || !known.notNull {
					first += " Set its columns NOT NULL first, or the last step reads every row."
					break
				}
			}
		}
		return engine.Gentler(works(indexes, accessExclusive, "It reads every row to build the key's index."),
			first+" CONCURRENTLY can't run inside a transaction, so run it by itself.",
			"CREATE UNIQUE INDEX CONCURRENTLY "+quoted+" ON "+ident(a.schema, a.name)+" ("+dialect.Columns(c.GetColumns())+");",
			alter+"ADD CONSTRAINT "+quoted+" "+kind+" USING INDEX "+quoted+";"), nil
	}
	named := proto.CloneOf(c)
	named.SetName(name)
	clause, err := dialect.ConstraintClause(named)
	if err != nil {
		return engine.NotKnown("The constraint is not whole yet."), nil
	}
	impact := works(scans, accessExclusive, "It reads every row to check it.")
	if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
		impact = works(scans, shareRowExclusive, "It reads every row to find the one it references, and blocks writes to "+c.GetReferencedSchema()+"."+c.GetReferencedTable()+" meanwhile as well.")
	}
	return engine.Gentler(impact, "Add it unchecked, so it holds for new rows at once, then check the old rows while others read and write. Run the two apart, not in one transaction.",
		alter+"ADD "+clause+" NOT VALID;",
		alter+"VALIDATE CONSTRAINT "+quoted+";"), nil
}

// impactType is a type as the server reads its text.
type impactType struct {
	oid, base, collation uint32
	mod, baseMod         int32
	kind                 string
	// constrained is a domain with a check or NOT NULL, and layered one over another domain or with its own default.
	constrained, layered bool
	// binary is a type the one before is stored alike.
	binary                      bool
	array, fromArray, composite bool
}

// kind is empty where the column's type is one no rule covers: a domain.
func (c impactColumn) kind() string {
	if c.domain {
		return ""
	}
	return "b"
}

const impactTypeSQL = `
SELECT t.typtype::text, t.typcollation, t.typbasetype, t.typtypmod,
       t.typtype = 'd' AND (t.typnotnull OR EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.contypid = t.oid)),
       t.typtype = 'd' AND (t.typdefault IS NOT NULL OR EXISTS (SELECT 1 FROM pg_catalog.pg_type b WHERE b.oid = t.typbasetype AND b.typtype = 'd')),
       EXISTS (SELECT 1 FROM pg_catalog.pg_cast c WHERE c.castsource = $2 AND c.casttarget = t.oid AND c.castmethod = 'b'),
       t.typcategory = 'A', EXISTS (SELECT 1 FROM pg_catalog.pg_type f WHERE f.oid = $2 AND f.typcategory = 'A'),
       t.typtype NOT IN ('b', 'e', 'd')
FROM pg_catalog.pg_type t WHERE t.oid = $1`

// typeOf reads a type's text by having the server describe a cast to it, which runs nothing. It is nil where the
// server takes the text for no type alone: one with a collation, an identity, or a generated value after it. A domain
// is described as the type it is over, so an array of the type is asked for beside it.
func (a assessing) typeOf(ctx context.Context, text string, from uint32) (*impactType, error) {
	conn, err := a.d.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	described, err := conn.Conn().PgConn().Prepare(ctx, "", "SELECT CAST(NULL AS "+text+"), ARRAY[CAST(NULL AS "+text+")]", nil)
	if err != nil {
		return nil, a.unless(err)
	}
	if len(described.Fields) != 2 || len(described.ParamOIDs) != 0 {
		return nil, nil
	}
	t := impactType{oid: described.Fields[0].DataTypeOID, mod: described.Fields[0].TypeModifier}
	if list := described.Fields[1].DataTypeOID; list != t.oid {
		var element uint32
		if err := a.d.askOn(ctx, conn.Conn(), "SELECT oid FROM pg_catalog.pg_type WHERE typarray = $1", list).Scan(&element); err != nil {
			return nil, fmt.Errorf("failed to read the type: %w", err)
		}
		if element != t.oid {
			t.oid, t.mod = element, -1
		}
	}
	err = a.d.askOn(ctx, conn.Conn(), impactTypeSQL, t.oid, from).Scan(&t.kind, &t.collation, &t.base, &t.baseMod, &t.constrained, &t.layered, &t.binary, &t.array, &t.fromArray, &t.composite)
	if err != nil {
		return nil, fmt.Errorf("failed to read the type: %w", err)
	}
	return &t, nil
}

// volatile reports a default worked out for each row. The planner tells: it folds a subquery into the query around
// it unless the subquery's columns are volatile. The plan is read and never run.
func (a assessing) volatile(ctx context.Context, expression string) (volatile, known bool, err error) {
	conn, err := a.d.pool.Acquire(ctx)
	if err != nil {
		return false, false, err
	}
	defer conn.Release()
	plan := conn.Conn().PgConn().ExecParams(ctx, "EXPLAIN (COSTS OFF) SELECT s.x FROM (SELECT ("+expression+") AS x FROM pg_catalog.pg_class) s WHERE s.x IS NULL", nil, nil, nil, nil).Read()
	if plan.Err != nil {
		return false, false, a.unless(plan.Err)
	}
	for _, row := range plan.Rows {
		if strings.Contains(string(row[0]), "Subquery Scan") {
			return true, true, nil
		}
	}
	return false, true, nil
}

// unless is nil for the server's refusal of the customer's text, which Apply will say in its own words.
func (a assessing) unless(err error) error {
	if describe(err) != nil {
		return nil
	}
	return err
}
