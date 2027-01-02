package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// storedColumnsSQL is a table's columns as a change needs them: with how each gets its default, and whether it is in a
// key.
const storedColumnsSQL = `
SELECT name, type, default_kind, is_in_partition_key OR is_in_sorting_key OR is_in_primary_key OR is_in_sampling_key
FROM system.columns
WHERE database = ? AND table = ?`

// lackingSQL tells the parts written before a column was added from the rest: they do not hold it, and its rows there
// have whatever default it has as they are read.
const lackingSQL = `
SELECT (SELECT count() FROM system.parts WHERE database = ? AND table = ? AND active AND rows > 0)
     > (SELECT count() FROM system.parts_columns WHERE database = ? AND table = ? AND active AND rows > 0 AND column = ?)`

// altered is a column as the changes planned before leave it.
type altered struct {
	dataType, defaultKind string
	key                   bool
	// name is the column's in the table as it is, empty for one the plan adds.
	name string
	// whole is a column each part is known to hold.
	whole bool
}

// stored reports a column whose values are on the disk.
func (c *altered) stored() bool { return c.defaultKind != "ALIAS" && c.defaultKind != "EPHEMERAL" }

// altering plans the changes of a table's columns.
type altering struct {
	d                  *DB
	schema, table, rel string
	columns            map[string]*altered
	// parts is a table of the MergeTree family, the one whose rows a change of a type rewrites.
	parts bool
}

// read reads the table as it is, once.
func (a *altering) read(ctx context.Context) error {
	if a.columns != nil {
		return nil
	}
	t, err := a.d.table(ctx, a.schema, a.table)
	if err != nil {
		return err
	}
	a.parts = mergeTree(t.engine)
	a.columns = map[string]*altered{}
	return a.d.each(ctx, storedColumnsSQL, []any{a.schema, a.table}, func(rows *sql.Rows) error {
		var c altered
		if err := rows.Scan(&c.name, &c.dataType, &c.defaultKind, &c.key); err != nil {
			return err
		}
		a.columns[c.name] = &c
		return nil
	})
}

// follow keeps the columns as a change other than AlterColumn leaves them.
func (a *altering) follow(change *dbselectv1.TableChange) {
	if a.columns == nil {
		return
	}
	switch change.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		add := change.GetAddColumn()
		c := &altered{dataType: withNull(add.GetDataType(), add.GetNullable() || nullable(add.GetDataType()))}
		if strings.TrimSpace(add.GetDefaultValue()) != "" {
			c.defaultKind = "DEFAULT"
		}
		a.columns[add.GetName()] = c
	case dbselectv1.TableChange_RenameColumn_case:
		rename := change.GetRenameColumn()
		if c, ok := a.columns[rename.GetName()]; ok {
			delete(a.columns, rename.GetName())
			a.columns[rename.GetNewName()] = c
		}
	}
}

// saysNull ends a type typed as SQL has it, INT NOT NULL.
var saysNull = regexp.MustCompile(`(?i)\s+(NOT\s+)?NULL$`)

// column changes a column with MODIFY COLUMN. Its nullability is its type's, Nullable(T): a new type keeps the
// nullability the column has unless that changes too, and a change of nullability alone declares the type it has with or
// without it.
func (a *altering) column(ctx context.Context, c *dbselectv1.AlterColumn) ([]string, error) {
	if !c.HasDataType() && !c.HasNullable() && !c.HasDefaultValue() {
		return nil, errors.New("a column to change needs what changes")
	}
	was, ok := a.columns[c.GetName()]
	if !ok {
		return nil, fmt.Errorf("%w: column %s", engine.ErrRelationNotFound, c.GetName())
	}
	to := was.dataType
	if c.HasDataType() {
		to = strings.TrimSpace(c.GetDataType())
		said := saysNull.FindStringSubmatch(to)
		if said != nil {
			to = withNull(strings.TrimSuffix(to, said[0]), said[1] == "")
		} else if nullable(was.dataType) {
			to = withNull(to, true)
		}
	}
	if c.HasNullable() {
		to = withNull(to, c.GetNullable())
	}
	retypes := to != was.dataType
	set := strings.TrimSpace(c.GetDefaultValue())
	removes := c.HasDefaultValue() && set == ""

	alter := "ALTER TABLE " + a.rel + " "
	modify := "MODIFY COLUMN " + quote(c.GetName())
	remove := modify + " REMOVE DEFAULT"
	var out []string
	if was.stored() && a.parts && (retypes || c.HasDefaultValue()) {
		if retypes {
			check, err := a.fits(ctx, c.GetName(), was.dataType, to)
			if err != nil {
				return nil, err
			}
			if check != "" {
				out = append(out, check)
			}
		}
		lacks, err := a.lacks(ctx, was)
		if err != nil {
			return nil, err
		}
		if lacks {
			// MATERIALIZE COLUMN would take a column with a default alone, and before 24.2 writes the default over each value.
			out = append(out, alter+"UPDATE "+quote(c.GetName())+" = "+quote(c.GetName())+" WHERE 1"+synced)
		}
	}
	typed := modify + " " + to
	kind := "DEFAULT"
	switch {
	case set != "":
		if was.defaultKind == "EPHEMERAL" {
			kind = "EPHEMERAL"
		}
		if !retypes {
			typed = modify
		}
		out = append(out, alter+typed+" "+kind+" "+set)
	case removes && was.defaultKind == "EPHEMERAL":
		kind = was.defaultKind
		out = append(out, alter+typed+" EPHEMERAL")
	case nullable(was.dataType) && !nullable(to) && (removes || was.defaultKind == ""):
		// ClickHouse takes NULL from a column only if the ALTER leaves it a default.
		kind = ""
		out = append(out, alter+typed+anyValue(to), alter+remove)
	case removes && retypes && was.defaultKind == "DEFAULT":
		// In one ALTER, so that a refusal leaves the default. The other way round, REMOVE DEFAULT is passed over. The new
		// type is held to the default beside it, which the old one may not be a value of.
		kind = ""
		out = append(out, alter+typed+anyValue(to)+", "+remove)
	case removes && (!retypes || was.defaultKind != ""):
		kind = ""
		out = append(out, alter+remove)
		if retypes {
			out = append(out, alter+typed)
		}
	default:
		kind = was.defaultKind
		out = append(out, alter+typed)
	}
	was.dataType, was.defaultKind = to, kind
	return out, nil
}

// lacks reports a column that a part of the table does not hold, or may not. One that is MATERIALIZED cannot be written.
func (a *altering) lacks(ctx context.Context, c *altered) (bool, error) {
	if c.key || c.whole || c.defaultKind == "MATERIALIZED" {
		return false, nil
	}
	c.whole = true
	if c.name == "" {
		return true, nil
	}
	var lacks bool
	err := a.d.db.QueryRowContext(ctx, lackingSQL, a.schema, a.table, a.schema, a.table, c.name).Scan(&lacks)
	var refused *clickhouse.Exception
	if errors.As(err, &refused) && refused.Code == accessDenied {
		return true, nil
	}
	return lacks, err
}

// synced has an ALTER that writes rows end when they are written, on every replica.
const synced = " SETTINGS mutations_sync = 2"

// anyValue is a default of the type's own, as a column without one has it.
func anyValue(dataType string) string {
	return " DEFAULT defaultValueOfTypeName(" + quoteValue(dataType) + ")"
}

// checks starts the statement of fits, and tells it among a plan's.
const checks = "SELECT count() AS changed, countIf(isNull("

// fits is the statement that finds the values of a column a new type does not hold, empty where it holds every one.
// ClickHouse gives the table the new type first and rewrites its rows after: a value it then cannot convert leaves a
// table that cannot be read, and one out of range becomes another without a word.
func (a *altering) fits(ctx context.Context, name, from, to string) (string, error) {
	// The server's own spelling: INT is Int32.
	var spelled string
	err := a.d.db.QueryRowContext(ctx, "SELECT toTypeName(defaultValueOfTypeName("+quoteValue(to)+"))").Scan(&spelled)
	if errors.As(err, new(*clickhouse.Exception)) {
		// A type the server does not know is refused by its ALTER, with nothing changed.
		return "", nil
	}
	if err != nil {
		return "", err
	}
	column := quote(name)
	var lost []string
	if nullable(from) && !nullable(spelled) {
		lost = append(lost, "isNull("+column+")")
	}
	if base(from) != base(spelled) {
		lost = append(lost, changes(column, from, spelled)...)
	}
	if len(lost) == 0 {
		return "", nil
	}
	return checks + column + ")) AS nulls, any(toString(" + column + ")) AS example FROM " + a.rel + " WHERE " + strings.Join(lost, " OR "), nil
}

// scalars are the types whose values accurateCastOrNull converts as CAST does, with NULL for one the new type does not
// hold.
var scalars = []string{"String", "FixedString", "Bool", "UUID", "IPv4", "IPv6", "Date", "Date32", "DateTime", "DateTime64", "Time", "Time64"}

func isScalar(f string) bool {
	return slices.Contains(scalars, f) || isNumber(f) || strings.HasPrefix(f, "Enum")
}

func isFloat(f string) bool { return strings.HasPrefix(f, "Float") || f == "BFloat16" }

func isNumber(f string) bool {
	return isFloat(f) || strings.HasPrefix(f, "Int") || strings.HasPrefix(f, "UInt") || strings.HasPrefix(f, "Decimal")
}

// changes are the conditions of a value that a new type does not hold. Digits it cuts are no change, as in an import.
func changes(column, from, to string) []string {
	is, will := family(from), family(to)
	switch {
	case strings.HasPrefix(is, "Enum") && strings.HasPrefix(will, "Enum"):
		// A label follows its number.
		numbers := args(to)
		for i, n := range numbers {
			numbers[i] = strings.TrimSpace(n[strings.LastIndexByte(n, '=')+1:])
		}
		return []string{"toInt16(" + column + ") NOT IN (" + strings.Join(numbers, ", ") + ")"}
	case isNumber(is) && isFloat(will), is == "AggregateFunction", will == "AggregateFunction":
		return nil
	case !isScalar(is) || !isScalar(will) || isNumber(is) && will == "IPv4" || is == "Bool" && will == "IPv4":
		cast := "CAST(" + column + " AS " + to + ")"
		// False for every value, and not known to be until each is read.
		unreadable := "length(toString(" + cast + ")) = -1"
		if strings.Contains(to, "Float") || slices.ContainsFunc([]string{"JSON", "Dynamic", "Variant", "Object"}, func(f string) bool { return strings.Contains(from+to, f) }) {
			// Nothing tells a changed value from one written another way, and one that cannot be converted ends the statement.
			return []string{unreadable}
		}
		return []string{unreadable, "toString(CAST(" + cast + " AS " + from + ")) != toString(" + column + ")"}
	}
	accurate := func(t string) string { return "accurateCastOrNull(" + column + ", " + quoteValue(t) + ")" }
	to = base(to)
	lost := []string{"isNotNull(" + column + ") AND " + accurate(to) + " IS NULL"}
	if isNumber(is) || is == "Bool" {
		return lost
	}
	// A day or a moment past the ends of these is wrapped or cut to them.
	switch will {
	case "Date":
		lost = append(lost, accurate("Date32")+" != "+accurate(to))
	case "DateTime":
		wide := "DateTime64(0)"
		if zone := args(to); len(zone) > 0 {
			wide = "DateTime64(0, " + zone[0] + ")"
		}
		lost = append(lost, accurate(wide)+" != "+accurate(to))
	}
	return lost
}

// changeError is a change that ClickHouse was not sent, or took and did not end.
type changeError struct{ message string }

func (e *changeError) Error() string { return e.message }

// fit runs the statement of fits, and refuses the change where a row has a value that the new type does not hold.
func (d *DB) fit(ctx context.Context, st engine.Statement) error {
	var changed, nulls uint64
	var example sql.NullString
	if err := d.db.QueryRowContext(ctx, st.SQL).Scan(&changed, &nulls, &example); err != nil {
		return err
	}
	rows := func(n uint64) string {
		if n == 1 {
			return "1 row has"
		}
		return fmt.Sprintf("%d rows have", n)
	}
	const sent = " The change was not sent. Change those rows first, in the SQL editor."
	switch {
	case changed == 0:
		return nil
	case nulls == changed:
		return &changeError{rows(nulls) + " no value in this column, and ClickHouse would put its default in place of each NULL." + sent}
	}
	const longest = 60
	if r := []rune(example.String); len(r) > longest {
		example.String = string(r[:longest]) + "…"
	}
	return &changeError{rows(changed-nulls) + " a value that the new type doesn't hold, such as " + quoteValue(example.String) +
		". ClickHouse would change it to another, or could no longer read the table." + sent}
}

// takenWithin is how long ApplyDDL asks what became of a statement whose answer it did not get.
const takenWithin = 10 * time.Second

// ApplyDDL runs the statements one by one. ClickHouse takes an ALTER before it rewrites the rows, and goes on rewriting
// them whatever becomes of the wait, so a statement whose wait fails is looked for in the table.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	if len(stmts) == 0 {
		return d.runner.ApplyDDL(ctx, stmts)
	}
	for i, st := range stmts {
		if st.Checks {
			if err := d.fit(ctx, st); err != nil {
				return i, err
			}
			continue
		}
		schema, table, alters := altersTable(st.SQL)
		var was string
		if alters {
			// A table that cannot be looked up is the statement's to refuse.
			was, _ = d.made(ctx, schema, table)
		}
		_, err := d.runner.ApplyDDL(ctx, stmts[i:i+1])
		if err == nil {
			continue
		}
		if was == "" {
			return i, err
		}
		taken, err := d.taken(ctx, st, schema, table, was, err)
		if err != nil {
			if taken {
				i++
			}
			if i == len(stmts) && ctx.Err() != nil {
				return i, nil
			}
			return i, err
		}
	}
	return len(stmts), nil
}

// altersTable is the table an ALTER TABLE of a plan names.
func altersTable(statement string) (schema, table string, ok bool) {
	rest, ok := strings.CutPrefix(statement, "ALTER TABLE ")
	if !ok {
		return "", "", false
	}
	schema, rest = identifier(rest)
	rest, ok = strings.CutPrefix(rest, ".")
	table, _ = identifier(rest)
	return schema, table, ok
}

// made is a table's CREATE TABLE, a line for each column.
func (d *DB) made(ctx context.Context, schema, table string) (string, error) {
	var text string
	err := d.db.QueryRowContext(ctx, "SHOW CREATE TABLE "+quote(schema, table)).Scan(&text)
	return text, err
}

// taken is what became of a statement that failed with err: whether the table has its change, and the error that stays.
// None stays where only the wait for the rows ended and the change is there.
func (d *DB) taken(ctx context.Context, st engine.Statement, schema, table, was string, err error) (bool, error) {
	var refused *clickhouse.Exception
	answered := ctx.Err() == nil && errors.As(err, &refused)
	late, cancel := context.WithTimeout(context.WithoutCancel(ctx), takenWithin)
	defer cancel()
	now, unread := d.made(late, schema, table)
	switch {
	case unread != nil && answered:
		return false, err
	case unread != nil:
		return false, &changeError{"The wait for ClickHouse's answer ended (" + err.Error() + "), and it is not known whether the table was changed: look at it before you apply this again."}
	case now == was && !answered && strings.HasSuffix(st.SQL, synced):
		return false, &changeError{"The wait ended while ClickHouse was writing the column's values into its older rows, which it goes on with. The column has not changed yet: apply this again."}
	case now == was:
		return false, err
	case !answered:
		return true, ctx.Err()
	}
	message := "ClickHouse changed the table, then failed to rewrite its rows, and may not be able to read them now."
	if back := putsBack(schema, table, was, now); back != "" {
		message += " This puts the column back: " + back
	}
	return true, &changeError{message + "\n" + refused.Message}
}

// putsBack is the statement that declares again the one column whose line differs.
func putsBack(schema, table, was, now string) string {
	before, after := strings.Split(was, "\n"), strings.Split(now, "\n")
	if len(before) != len(after) {
		return ""
	}
	back := ""
	for i, line := range before {
		if line == after[i] {
			continue
		}
		line = strings.TrimSuffix(strings.TrimSpace(line), ",")
		if back != "" || !strings.HasPrefix(line, "`") {
			return ""
		}
		back = "ALTER TABLE " + quote(schema, table) + " MODIFY COLUMN " + line + ";"
	}
	return back
}
