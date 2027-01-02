package clickhouse

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// declared is a column spec as ClickHouse declares it: a column takes NULL only by saying so.
func declared(c *dbselectv1.ColumnSpec) *dbselectv1.ColumnSpec {
	out := proto.CloneOf(c)
	switch {
	case !c.GetNullable() || nullable(c.GetDataType()):
	case wraps(strings.TrimSpace(c.GetDataType()), "LowCardinality"):
		// It takes NULL within it, and is refused with NULL after it.
		out.SetDataType(withNull(c.GetDataType(), true))
	default:
		out.SetDataType(strings.TrimSpace(c.GetDataType()) + " NULL")
	}
	return out
}

// New table's create options: the table engine, typed as ClickHouse takes it, and a
// MergeTree table's sorting key and partitions. TTL and codecs are the SQL editor's.
const (
	engineOption      = "engine"
	orderByOption     = "order_by"
	partitionByOption = "partition_by"
)

const defaultEngine = "MergeTree"

var createOptions = []*dbselectv1.CreateOption{
	dbselectv1.CreateOption_builder{
		Id:          proto.String(engineOption),
		Label:       proto.String("Engine"),
		Description: proto.String("The table engine as ClickHouse takes it, with its parameters: ReplacingMergeTree(updated_at), or a Replicated engine."),
		Text: dbselectv1.TextOption_builder{
			Placeholder: proto.String(defaultEngine),
			Suggestions: []string{defaultEngine, "ReplacingMergeTree", "SummingMergeTree", "AggregatingMergeTree", "Log", "Memory"},
		}.Build(),
	}.Build(),
	dbselectv1.CreateOption_builder{
		Id:          proto.String(orderByOption),
		Label:       proto.String("Order by"),
		Description: proto.String("A MergeTree table's sorting key, as ClickHouse takes it: (customer_id, created_at). Left empty, it is the primary key; a primary key marked beside it must start it."),
		Text:        dbselectv1.TextOption_builder{Placeholder: proto.String("The primary key")}.Build(),
	}.Build(),
	dbselectv1.CreateOption_builder{
		Id:          proto.String(partitionByOption),
		Label:       proto.String("Partition by"),
		Description: proto.String("A MergeTree table's partition key, as ClickHouse takes it: toYYYYMM(created_at)."),
		Text:        dbselectv1.TextOption_builder{Placeholder: proto.String("No partitions")}.Build(),
	}.Build(),
}

// option is the text a table gives a create option, trimmed: empty where it gives none.
func option(t *dbselectv1.TableSpec, id string) string {
	return strings.TrimSpace(engine.OptionValue(createOptions, t, id).GetText())
}

// mergeTree is an engine of the MergeTree family: its name, before any parameters, ends in MergeTree.
func mergeTree(using string) bool {
	name, _, _ := strings.Cut(using, "(")
	return strings.HasSuffix(strings.TrimSpace(name), "MergeTree")
}

// PlanCreate makes a table of the engine typed, a MergeTree where none is. A MergeTree table is sorted by the Order
// by typed, else by its primary key, else by nothing; its primary key is a clause of its own only beside an Order by
// typed, which ClickHouse holds it to start. Another engine takes no sorting key, partitions, or primary key.
func (d *DB) PlanCreate(schema, name string, t *dbselectv1.TableSpec) ([]engine.Statement, error) {
	using := cmp.Or(option(t, engineOption), defaultEngine)
	order, partition, key := option(t, orderByOption), option(t, partitionByOption), t.GetPrimaryKey()
	if !mergeTree(using) {
		refused := make([]string, 0, 3)
		if order != "" {
			refused = append(refused, "Order by")
		}
		if partition != "" {
			refused = append(refused, "Partition by")
		}
		if len(key) > 0 {
			refused = append(refused, "primary key")
		}
		if len(refused) > 0 {
			return nil, fmt.Errorf("the %s engine takes no %s, which only the MergeTree family's engines take", using, strings.Join(refused, " or "))
		}
	}
	spec := proto.CloneOf(t)
	spec.SetPrimaryKey(nil)
	spec.SetOptions(nil)
	columns := make([]*dbselectv1.ColumnSpec, len(t.GetColumns()))
	for i, c := range t.GetColumns() {
		columns[i] = declared(c)
	}
	spec.SetColumns(columns)
	st, err := dialect.CreateTable(quote(schema, name), spec)
	if err != nil {
		return nil, err
	}
	create := st.SQL + "\nENGINE = " + using
	if !mergeTree(using) {
		return []engine.Statement{engine.DDL(create)}, nil
	}
	if partition != "" {
		create += "\nPARTITION BY " + partition
	}
	switch {
	case order != "" && len(key) > 0:
		create += "\nPRIMARY KEY " + columnTuple(key)
	case order == "" && len(key) > 0:
		order = columnTuple(key)
	case order == "":
		order = "tuple()"
	}
	return []engine.Statement{engine.DDL(create + "\nORDER BY " + order)}, nil
}

// columnTuple is columns as a key names them: one alone, more in parentheses.
func columnTuple(columns []string) string {
	if len(columns) == 1 {
		return quote(columns[0])
	}
	return "(" + dialect.Columns(columns) + ")"
}

func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DropTable(quote(schema, name))}, nil
}

func unsupported(what string) error {
	return fmt.Errorf("%w %s", engine.ErrUnsupported, what)
}

func (d *DB) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	rel := quote(schema, name)
	columns := &altering{d: d, schema: schema, table: name, rel: rel}
	if slices.ContainsFunc(changes, (*dbselectv1.TableChange).HasAlterColumn) {
		if err := columns.read(ctx); err != nil {
			return nil, err
		}
	}
	planned := make([]*dbselectv1.TableChange, len(changes))
	for i, change := range changes {
		planned[i] = change
		switch change.WhichChange() {
		case dbselectv1.TableChange_AddColumn_case:
			planned[i] = dbselectv1.TableChange_builder{AddColumn: declared(change.GetAddColumn())}.Build()
		case dbselectv1.TableChange_AddConstraint_case:
			add := change.GetAddConstraint()
			if add.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
				return nil, unsupported("a primary, unique, or foreign key on a table that exists: ClickHouse has checks alone")
			}
			if add.GetName() == "" {
				named := proto.CloneOf(add)
				named.SetName(name + "_check_" + strings.ReplaceAll(newID(), "-", "")[:8])
				planned[i] = dbselectv1.TableChange_builder{AddConstraint: named}.Build()
			}
		}
	}
	a := engine.Alterer{
		Dialect: dialect,
		Rel:     rel,
		Table:   name,
		Rename: func(column, to string) string {
			if column == "" {
				return "RENAME TABLE " + rel + " TO " + quote(schema, to)
			}
			return "ALTER TABLE " + rel + " RENAME COLUMN " + quote(column) + " TO " + quote(to)
		},
		DropIndex: func(index string) string {
			return "ALTER TABLE " + rel + " DROP INDEX " + quote(index)
		},
		AlterColumn: func(c *dbselectv1.AlterColumn) ([]string, error) {
			return columns.column(ctx, c)
		},
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
				return "", unsupported("dropping a key: ClickHouse has checks alone")
			}
			return "DROP CONSTRAINT " + quote(c.GetName()), nil
		},
	}
	if len(planned) == 0 {
		return a.Plan(planned)
	}
	var stmts []engine.Statement
	for i := range planned {
		one, err := a.Plan(planned[i : i+1])
		if err != nil {
			return nil, err
		}
		for _, st := range one {
			st.Change, st.Checks = i, strings.HasPrefix(st.SQL, checks)
			stmts = append(stmts, st)
		}
		columns.follow(changes[i])
	}
	return checksTogether(stmts, planned, "ALTER TABLE "+rel+" "), nil
}

// checksTogether makes one ALTER of what lies from the first check dropped to the last one added, so that a refusal leaves
// the checks as they were. What reads or writes rows for a change runs before it.
func checksTogether(stmts []engine.Statement, changes []*dbselectv1.TableChange, alter string) []engine.Statement {
	drops := func(st engine.Statement) bool { return changes[st.Change].HasDropConstraint() }
	adds := func(st engine.Statement) bool { return changes[st.Change].HasAddConstraint() }
	from := slices.IndexFunc(stmts, drops)
	to := len(stmts)
	for to > 0 && !adds(stmts[to-1]) {
		to--
	}
	if from < 0 || to <= from {
		return stmts
	}
	var before []engine.Statement
	var clauses []string
	var also []int
	// touched are the columns changed: ClickHouse changes one only once in an ALTER, and not beside its rename.
	touched := map[string]bool{}
	for _, st := range stmts[from:to] {
		c := changes[st.Change]
		if c.HasRenameColumn() && touched[c.GetRenameColumn().GetName()] || !strings.HasPrefix(st.SQL, alter) && !st.Checks {
			return stmts
		}
		if st.Checks || strings.HasSuffix(st.SQL, synced) {
			before = append(before, st)
			continue
		}
		if name := c.GetAlterColumn().GetName(); name != "" {
			if touched[name] {
				return stmts
			}
			touched[name] = true
		}
		if c.HasRenameColumn() {
			touched[c.GetRenameColumn().GetNewName()] = true
		}
		clauses = append(clauses, strings.TrimPrefix(st.SQL, alter))
		also = append(also, st.Change)
	}
	one := engine.DDL(alter + strings.Join(clauses, ", "))
	one.Change, one.Also = also[0], also
	return slices.Concat(stmts[:from], before, []engine.Statement{one}, stmts[to:])
}

// withNull is a type that takes NULL or does not: Nullable(T) inside any LowCardinality.
func withNull(dataType string, null bool) string {
	t := strings.TrimSpace(dataType)
	if wraps(t, "LowCardinality") {
		return "LowCardinality(" + withNull(t[len("LowCardinality("):len(t)-1], null) + ")"
	}
	switch {
	case null && !wraps(t, "Nullable"):
		return "Nullable(" + t + ")"
	case !null && wraps(t, "Nullable"):
		return strings.TrimSpace(t[len("Nullable(") : len(t)-1])
	}
	return t
}
