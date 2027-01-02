package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func (*DB) AltersColumns()     {}
func (*DB) AltersKeys()        {}
func (*DB) AltersForeignKeys() {}
func (*DB) AltersChecks()      {}
func (*DB) CreatesIndexes()    {}
func (*DB) RenamesTables()     {}

var _ engine.SchemaComparer = (*MySQL)(nil)

func (*MySQL) DocumentsSchemas() {}

// Comparison is MySQL's and MariaDB's.
func (d *MySQL) Comparison() engine.Comparison {
	return engine.Comparison{Reread: d.reread, Syntax: sqlsplit.MySQL, Filed: indented, IndexMethod: "btree", KeysIndex: true, Generated: func(name string) bool { return name == "PRIMARY" }, Identity: func(identity string) (string, bool) {
		return "AUTO_INCREMENT", identity == "auto_increment"
	}, Routines: comparedRoutines, Options: dividedOptions, ColumnClause: columnClause, Clauses: notEnforced, TheirComments: true}
}

// definitions are a table's columns as the changes planned before leave them: what follows each one's name,
// written by those changes, else read as the server declares the table.
type definitions struct {
	declared func() (string, error)
	written  map[string]string
}

func (c *definitions) of(column string) (string, error) {
	if definition, ok := c.written[column]; ok {
		return definition, nil
	}
	table, err := c.declared()
	if err != nil {
		return "", err
	}
	definition, ok := columnDefinition(table, column)
	if !ok {
		return "", fmt.Errorf("column %s is not in the table's definition", column)
	}
	if err := oneColumn(definition); err != nil {
		return "", fmt.Errorf("the definition of column %s is not one: %w", column, err)
	}
	return definition, nil
}

// PlanAlter plans changes that MySQL and MariaDB run one by one: their DDL commits as it runs. A column declared
// again by one change is declared again by the next as the first left it.
func (d *DB) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	return d.planAlter(ctx, schema, name, changes, false)
}

// planAlter is PlanAlter, with each statement an ALTER TABLE of the table's where clauses is set.
func (d *DB) planAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange, clauses bool) ([]engine.Statement, error) {
	rel := quote(schema, name)
	alter := "ALTER TABLE " + rel + " "
	// The table as the server declares it, read when a column's definition is first needed, or as the statement
	// that makes it declares it where the schema change being planned makes the table.
	var declared string
	columns := &definitions{written: map[string]string{}, declared: func() (string, error) {
		if declared != "" {
			return declared, nil
		}
		if made, _, ok := engine.Planned(ctx, schema, name); ok && len(made) > 0 {
			declared = d.declared(made[0].SQL)
			return declared, nil
		}
		if r := d.plan.Relation(name); r != nil {
			declared = r.GetDefinition()
			return declared, nil
		}
		var table string
		if err := d.db.QueryRowContext(ctx, "SHOW CREATE TABLE "+rel).Scan(&table, &declared); err != nil {
			return "", fmt.Errorf("failed to read the table's definition: %w", err)
		}
		return declared, nil
	}}
	for _, c := range changes {
		if add := c.GetAddColumn(); c.HasAddColumn() {
			if definition, err := dialect.ColumnDefinition(add); err == nil {
				columns.written[add.GetName()] = d.declared(strings.TrimPrefix(definition, quote(add.GetName())+" "))
			}
		}
	}
	a := engine.Alterer{
		Dialect: dialect,
		Syntax:  sqlsplit.MySQL,
		Rel:     rel,
		Table:   name,
		CreateIndex: func(index string, unique bool) string {
			return engine.CreateIndex(unique) + quote(index) + " ON " + rel
		},
		DropIndex: func(index string) string { return "DROP INDEX " + quote(index) + " ON " + rel },
		RenameIndex: func(index, to string) string {
			return alter + "RENAME INDEX " + quote(index) + " TO " + quote(to)
		},
		// RenameColumn records the column's definition under its new name.
		RenameColumn: func(column, to string) string {
			if definition, err := columns.of(column); err == nil {
				columns.written[to] = definition
			}
			return "RENAME COLUMN " + quote(column) + " TO " + quote(to)
		},
		// An unqualified name would move the table to the connection's database.
		RenameTable: func(to string) string { return "RENAME TO " + quote(schema, to) },
		AlterColumn: func(c *dbselectv1.AlterColumn) ([]string, error) {
			column := quote(c.GetName())
			var sql []string
			// A type or a nullability is changed by declaring the whole column again: what is left out is lost.
			if c.HasDataType() || c.HasNullable() {
				current, err := columns.of(c.GetName())
				if err != nil {
					return nil, fmt.Errorf("%s.%s: %w", schema, name, err)
				}
				if c.HasDataType() {
					c = proto.CloneOf(c)
					c.SetDataType(d.declared(c.GetDataType()))
				}
				definition := redefine(current, c)
				if c.HasDefaultValue() {
					// The old default may be no value of the new type.
					definition = redefault(definition, d.declared(strings.TrimSpace(c.GetDefaultValue())))
				}
				columns.written[c.GetName()] = definition
				sql = append(sql, alter+"MODIFY COLUMN "+column+" "+d.shown(columns.written[c.GetName()]))
			}
			if c.HasDefaultValue() && len(sql) == 0 {
				expression := strings.TrimSpace(c.GetDefaultValue())
				current, err := columns.of(c.GetName())
				if err == nil {
					columns.written[c.GetName()] = redefault(current, d.declared(expression))
				}
				switch {
				case err == nil && (d.mariaDB() && updatesItself(current) || currentTime.MatchString(expression) || expression == "" && takesNull(current)):
					// MariaDB's SET DEFAULT and DROP DEFAULT take the ON UPDATE away too, MySQL's SET DEFAULT takes no
					// function but in parentheses, and its DROP DEFAULT leaves a column that no longer defaults to NULL.
					sql = append(sql, alter+"MODIFY COLUMN "+column+" "+d.shown(columns.written[c.GetName()]))
				case expression == "":
					sql = append(sql, alter+"ALTER COLUMN "+column+" DROP DEFAULT")
				default:
					sql = append(sql, alter+"ALTER COLUMN "+column+" SET DEFAULT "+expression)
				}
			}
			return sql, nil
		},
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
				return "DROP PRIMARY KEY", nil
			}
			if c.GetName() == "" {
				return "", errors.New("a constraint to drop needs its name")
			}
			switch c.GetKind() {
			case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
				return "DROP FOREIGN KEY " + quote(c.GetName()), nil
			case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
				return "DROP INDEX " + quote(c.GetName()), nil
			case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
				if d.mariaDB() {
					return "DROP CONSTRAINT " + quote(c.GetName()), nil
				}
				return "DROP CHECK " + quote(c.GetName()), nil
			}
			return "", errors.New("a constraint to drop is a primary key, a unique key, a foreign key, or a check")
		},
	}
	if clauses {
		a.CreateIndex = func(index string, unique bool) string {
			if unique {
				return alter + "ADD UNIQUE INDEX " + quote(index)
			}
			return alter + "ADD INDEX " + quote(index)
		}
		a.DropIndex = func(index string) string { return alter + "DROP INDEX " + quote(index) }
	}
	var warned []string
	d.objects(ctx, &a, schema, name, columns, func(warning string) { warned = append(warned, warning) })
	var swaps []*engine.RoutinePlan
	a.ReplaceTrigger = func(trigger, definition string) ([]string, error) {
		plan, err := d.replaceTrigger(ctx, schema, name, trigger, definition, func(other string) bool {
			return engine.Remains(ctx, name, other) && !slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool { return c.GetDropTrigger() == other })
		})
		if err != nil {
			return nil, err
		}
		swaps = append(swaps, &plan)
		sql := make([]string, len(plan.Statements))
		for i, st := range plan.Statements {
			sql[i] = st.SQL
		}
		return sql, nil
	}
	stmts, err := a.Plan(changes)
	if err != nil {
		return nil, err
	}
	swapOf := map[int]*engine.RoutinePlan{}
	for i, c := range changes {
		if c.HasReplaceTrigger() {
			swapOf[i], swaps = swaps[0], swaps[1:]
		}
	}
	for i, st := range stmts {
		if swap := swapOf[st.Change]; swap != nil && swap.Run != nil {
			stmts[i].Save = swap
		}
		if len(warned) > 0 && changes[st.Change].HasSetViewQuery() {
			stmts[i].Save = &engine.RoutinePlan{Statements: []engine.Statement{st}, Warnings: warned}
		}
	}
	return stmts, nil
}

var _ engine.TogetherAlterer = (*DB)(nil)

// PlanTogether joins changes' clauses into one ALTER TABLE. Neither server takes a foreign key in the statement that drops
// the one of its name: the new one is added there under another, and a second statement gives it its own.
func (d *DB) PlanTogether(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	foreign := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
	same := func(one, other *dbselectv1.TableChange) bool {
		drop, add := one.GetDropConstraint(), other.GetAddConstraint()
		return drop.GetKind() == foreign && add.GetKind() == foreign && strings.EqualFold(drop.GetName(), add.GetName())
	}
	var first, last, second []*dbselectv1.TableChange
	var taken map[string]bool
	for _, c := range changes {
		drop := slices.IndexFunc(changes, func(other *dbselectv1.TableChange) bool { return same(other, c) })
		if drop < 0 {
			first = append(first, c)
			continue
		}
		if taken == nil {
			var err error
			if taken, err = d.foreignKeyNames(ctx, schema); err != nil {
				return nil, err
			}
		}
		between := proto.CloneOf(c)
		free := freeName(c.GetAddConstraint().GetName(), taken)
		taken[strings.ToLower(free)] = true
		between.GetAddConstraint().SetName(free)
		away := proto.CloneOf(changes[drop])
		away.GetDropConstraint().SetName(free)
		last, second = append(last, between), append(second, away, c)
	}
	one, err := d.joined(ctx, schema, name, append(first, last...))
	if err != nil || len(second) == 0 {
		return []engine.Statement{one}, err
	}
	two, err := d.joined(ctx, schema, name, second)
	return []engine.Statement{one, two}, err
}

// foreignKeyNames are the names, in lower case, of the foreign keys a schema has or is given by the change being planned:
// two of its tables can have none alike.
func (d *DB) foreignKeyNames(ctx context.Context, schema string) (map[string]bool, error) {
	out := engine.PlannedForeignKeys(ctx)
	if d.plan != nil {
		for _, r := range d.plan.Now.Relations {
			for _, c := range r.GetConstraints() {
				if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
					out[strings.ToLower(c.GetName())] = true
				}
			}
		}
		return out, nil
	}
	err := d.each(ctx, "SELECT CONSTRAINT_NAME FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ?", []any{schema}, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		out[strings.ToLower(name)] = true
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the names of the foreign keys: %w", err)
	}
	return out, nil
}

// freeName is a name for a foreign key until it takes the one given, which is none of taken.
func freeName(name string, taken map[string]bool) string {
	const longest = 64
	r, suffix := []rune(name), "_new"
	for n := 2; ; n++ {
		free := string(r[:min(len(r), longest-len(suffix))]) + suffix
		if !taken[strings.ToLower(free)] {
			return free
		}
		suffix = fmt.Sprintf("_new%d", n)
	}
}

// joined is changes' clauses as one ALTER TABLE.
func (d *DB) joined(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (engine.Statement, error) {
	stmts, err := d.planAlter(ctx, schema, name, changes, true)
	if err != nil {
		return engine.Statement{}, err
	}
	alter := "ALTER TABLE " + quote(schema, name)
	parts := make([]string, len(stmts))
	for i, st := range stmts {
		clause, ok := strings.CutPrefix(st.SQL, alter+" ")
		if !ok {
			return engine.Statement{}, fmt.Errorf("a change of %s.%s is no clause of ALTER TABLE", schema, name)
		}
		parts[i] = "  " + clause
	}
	return engine.DDL(alter + "\n" + strings.Join(parts, ",\n")), nil
}

const keysToSQL = `
SELECT kcu.TABLE_SCHEMA, kcu.TABLE_NAME, kcu.CONSTRAINT_NAME, kcu.COLUMN_NAME, kcu.REFERENCED_COLUMN_NAME, rc.DELETE_RULE, rc.UPDATE_RULE
FROM information_schema.KEY_COLUMN_USAGE kcu
JOIN information_schema.REFERENTIAL_CONSTRAINTS rc
  ON rc.CONSTRAINT_SCHEMA = kcu.CONSTRAINT_SCHEMA AND rc.CONSTRAINT_NAME = kcu.CONSTRAINT_NAME AND rc.TABLE_NAME = kcu.TABLE_NAME
WHERE kcu.REFERENCED_TABLE_SCHEMA = ? AND kcu.REFERENCED_TABLE_NAME = ?
ORDER BY kcu.TABLE_SCHEMA, kcu.TABLE_NAME, kcu.CONSTRAINT_NAME, kcu.ORDINAL_POSITION`

func (d *DB) ForeignKeysTo(ctx context.Context, schema, name string) ([]engine.TableKey, error) {
	var out []engine.TableKey
	if d.plan != nil {
		for _, r := range d.plan.Now.Relations {
			for _, c := range r.GetConstraints() {
				if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY && c.GetReferencedSchema() == schema && c.GetReferencedTable() == name {
					out = append(out, engine.TableKey{Schema: schema, Table: r.GetName(), Key: c})
				}
			}
		}
		return out, nil
	}
	err := d.each(ctx, keysToSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var k engine.TableKey
		var key, column, referenced, onDelete, onUpdate string
		if err := rows.Scan(&k.Schema, &k.Table, &key, &column, &referenced, &onDelete, &onUpdate); err != nil {
			return err
		}
		if last := len(out) - 1; last < 0 || out[last].Schema != k.Schema || out[last].Table != k.Table || out[last].Key.GetName() != key {
			k.Key = dbselectv1.Constraint_builder{
				Name: &key, Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), OnDelete: &onDelete, OnUpdate: &onUpdate,
				ReferencedSchema: &schema, ReferencedTable: &name,
			}.Build()
			out = append(out, k)
		}
		c := out[len(out)-1].Key
		c.SetColumns(append(c.GetColumns(), column))
		c.SetReferencedColumns(append(c.GetReferencedColumns(), referenced))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the foreign keys to %s.%s: %w", schema, name, err)
	}
	return out, nil
}

// sized is the length of a type that a foreign key does not look at: a text's, and an integer's width of display.
var sized = regexp.MustCompile(`^(varchar|char|varbinary|binary|tinyint|smallint|mediumint|int|integer|bigint)\s*\(\d+\)`)

// Referable is by the type alone: a text's character set and collation must be one too, which the server checks.
func (*DB) Referable(one, other string) bool {
	plain := func(dataType string) string {
		dataType = strings.Join(strings.Fields(strings.ToLower(dataType)), " ")
		dataType, _, _ = strings.Cut(sized.ReplaceAllString(dataType, "$1"), " character set ")
		dataType, _, _ = strings.Cut(dataType, " collate ")
		if rest, ok := strings.CutPrefix(dataType, "integer"); ok {
			dataType = "int" + rest
		}
		return strings.TrimPrefix(dataType, "var")
	}
	return plain(one) == plain(other)
}

func (d *DB) PlanCreate(schema, name string, table *dbselectv1.TableSpec) ([]engine.Statement, error) {
	st, err := dialect.CreateTable(quote(schema, name), table)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DropTable(quote(schema, name))}, nil
}

// columnDefinition finds what follows a column's name in SHOW CREATE TABLE's text: its type and every
// attribute, as the server would take them back.
func columnDefinition(declared, column string) (string, bool) {
	prefix := "  " + quote(column) + " "
	for line := range strings.SplitSeq(declared, "\n") {
		if definition, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSuffix(definition, ","), true
		}
	}
	return "", false
}

// redefine is a column's definition with its type or its nullability changed, and the rest kept: an
// AUTO_INCREMENT, a comment, a default. A character set and a collation follow the old type, and go with it only where
// the new one is not text or names its own.
func redefine(definition string, c *dbselectv1.AlterColumn) string {
	words := attributes(definition)
	is := func(i int, word string) bool { return i >= 0 && i < len(words) && strings.EqualFold(words[i], word) }

	end := 1
	for is(end, "unsigned") || is(end, "zerofill") {
		end++
	}
	dataType := words[:end]
	text := end
	for {
		if is(text, "CHARACTER") && is(text+1, "SET") {
			text += 3
		} else if is(text, "COLLATE") {
			text += 2
		} else if text < len(words) && strings.HasPrefix(words[text], "/*") && strings.Contains(words[text], "COMPRESSED") {
			text++
		} else {
			break
		}
	}
	text = min(text, len(words))
	charset, rest := words[end:text:text], words[text:]
	if c.HasDataType() {
		dataType = []string{strings.TrimSpace(c.GetDataType())}
		if !takesCharset(dataType[0]) {
			charset = nil
		}
	}
	nullable, said := c.GetNullable(), c.HasNullable()
	if !said && c.HasDataType() && saysNull(c.GetDataType()) && takesNull(definition) {
		nullable, said = true, true
	}
	if !said {
		return strings.Join(slices.Concat(dataType, charset, rest), " ")
	}

	nullability := "NULL"
	if !nullable {
		nullability = "NOT NULL"
	}
	// A generated column says whether it takes NULL after its expression.
	generated := 0
	if len(rest) > 0 && strings.EqualFold(rest[0], "GENERATED") {
		generated = 1 + slices.IndexFunc(rest, func(w string) bool { return strings.EqualFold(w, "VIRTUAL") || strings.EqualFold(w, "STORED") })
	}
	expression, rest := rest[:generated:generated], rest[generated:]
	kept := make([]string, 0, len(rest))
	for i := 0; i < len(rest); i++ {
		word := func(n int, word string) bool { return n < len(rest) && strings.EqualFold(rest[n], word) }
		switch {
		case word(i, "NOT") && word(i+1, "NULL"):
			i++
		case word(i, "NULL"):
		case word(i, "DEFAULT") && word(i+1, "NULL") && !nullable:
			// A column that takes no NULL cannot default to one.
			i++
		case word(i, "DEFAULT"):
			kept = append(kept, rest[i], rest[min(i+1, len(rest)-1)])
			i++
		default:
			kept = append(kept, rest[i])
		}
	}
	return strings.Join(slices.Concat(dataType, charset, expression, []string{nullability}, kept), " ")
}

// charsetTypes are the types that hold text in a character set of the column's choosing, by their first word. NCHAR,
// NVARCHAR, and NATIONAL have one of their own.
var charsetTypes = []string{"char", "character", "varchar", "varcharacter", "tinytext", "text", "mediumtext", "longtext", "long", "enum", "set"}

// takesCharset reports a type of text that says nothing of a character set or a collation itself.
func takesCharset(dataType string) bool {
	words := sqlsplit.Words(dataType, sqlsplit.MySQL, math.MaxInt)
	if len(words) == 0 || !slices.Contains(charsetTypes, strings.ToLower(words[0])) {
		return false
	}
	return !slices.ContainsFunc(words[1:], func(w string) bool {
		return slices.Contains([]string{"CHARACTER", "CHARSET", "COLLATE", "BINARY", "VARBINARY", "ASCII", "UNICODE", "BYTE"}, strings.ToUpper(w))
	})
}

// takesNull reports a column's definition that lets it hold NULL.
func takesNull(definition string) bool {
	words := attributes(definition)
	for i := 1; i < len(words); i++ {
		if strings.EqualFold(words[i], "NULL") && strings.EqualFold(words[i-1], "NOT") {
			return false
		}
	}
	return true
}

// updatesItself reports a column's definition with an ON UPDATE.
func updatesItself(definition string) bool {
	words := attributes(definition)
	return slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, "UPDATE") })
}

// redefault is a column's definition with its default replaced, or taken out where expression is empty.
func redefault(definition, expression string) string {
	return reattribute(definition, "DEFAULT", expression)
}

// recomment is a column's definition with its comment replaced, or taken out where comment is empty.
func recomment(definition, comment string) string {
	if comment != "" {
		comment = literal(comment)
	}
	return reattribute(definition, "COMMENT", comment)
}

// reattribute is a column's definition with what follows word replaced, or taken out with it where value is empty.
func reattribute(definition, word, value string) string {
	words := attributes(definition)
	kept := make([]string, 0, len(words)+2)
	for i := 0; i < len(words); i++ {
		if strings.EqualFold(words[i], word) && i+1 < len(words) {
			i++
			continue
		}
		kept = append(kept, words[i])
	}
	if value != "" {
		kept = append(kept, word, value)
	}
	return strings.Join(kept, " ")
}

// attributes splits a column's definition where its attributes part: at the spaces outside quotes,
// parentheses, and comments.
func attributes(definition string) []string {
	var words []string
	start := -1
	flush := func(end int) {
		if start >= 0 {
			words = append(words, definition[start:end])
			start = -1
		}
	}
	for i := 0; i < len(definition); i++ {
		c := definition[i]
		if c == ' ' {
			flush(i)
			continue
		}
		if start < 0 {
			start = i
		}
		switch {
		case c == '\'' || c == '`' || c == '"':
			i = closing(definition, i)
		case c == '(':
			i = closingParen(definition, i)
		case c == '/' && strings.HasPrefix(definition[i:], "/*"):
			if end := strings.Index(definition[i:], "*/"); end >= 0 {
				i += end + 1
			} else {
				i = len(definition) - 1
			}
		}
	}
	flush(len(definition))
	return words
}

// closing is where the quoted text that opens at i ends. A doubled quote and a backslash keep it open.
func closing(text string, i int) int {
	quote := text[i]
	for j := i + 1; j < len(text); j++ {
		switch {
		case text[j] == '\\' && quote != '`':
			j++
		case text[j] == quote && j+1 < len(text) && text[j+1] == quote:
			j++
		case text[j] == quote:
			return j
		}
	}
	return len(text) - 1
}

// closingParen is where the parenthesis that opens at i closes.
func closingParen(text string, i int) int {
	depth := 0
	for j := i; j < len(text); j++ {
		switch text[j] {
		case '\'', '`', '"':
			j = closing(text, j)
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return len(text) - 1
}
