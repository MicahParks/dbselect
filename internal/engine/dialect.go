package engine

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// Dialect is how one engine spells the SQL the app writes for browsing and editing.
type Dialect struct {
	// Quote renders the parts of a name as one quoted path.
	Quote func(parts ...string) string
	// DefaultName is the name of a column's default, for an engine that has it as a constraint: empty, or nil, for one
	// the server names.
	DefaultName func(column string) string
	// SaysNull reports a type whose column takes no NULL but where it says NULL. Nil is no type.
	SaysNull func(dataType string) bool
	// PrimaryUnnamed is an engine that names every primary key itself, and may refuse a name given to one.
	PrimaryUnnamed bool
	// TableOptions is what follows a new table's columns for its options, as Comparison.Options makes them: an error for
	// one that is not those. Nil takes none.
	TableOptions func(options string) (string, error)
	// Clauses is Comparison.Clauses. Nil writes none.
	Clauses func(clause, beyond string) (string, bool)
	// Builtin is the schema of the engine's own operators and functions, where one that another login made can match a
	// bare name better: PostgreSQL's pg_catalog. Each is then written with its schema (Op, Func). Empty writes them bare.
	Builtin string
	// BareOperators is an engine with a Builtin where no login can make an operator, so that it has none to tell apart.
	BareOperators bool
	// Param renders a statement's nth parameter, counting from 1.
	Param func(n int) string
	// Text renders an expression as text, to match it against a pattern.
	Text func(expr string) string
	// Like is the pattern operator that ignores case.
	Like string
	// Matches renders text matching a pattern's parameter in any case, escape its escape character. Nil is Like and an
	// ESCAPE clause.
	Matches func(text, param, escape string) string
	// Pattern renders a pattern's parameter, for an engine whose Like ignores case only once both sides are
	// folded: the parameter itself where nil.
	Pattern func(param string) string
	// Value renders a parameter bound for column, compared with it, set into it, or inserted into it by an edit or
	// an import, for an engine that converts no text to the column's type: the parameter itself where nil.
	Value func(column, param string) string
	// Literal renders text in the statement shown to the customer, for an engine whose strings are written otherwise
	// than Literal writes them.
	Literal func(text string) string
	// Day renders a parameter holding a date as that day; NextDay, as the day after it.
	Day     func(param string) string
	NextDay func(param string) string
	// OnDay renders what Day or NextDay made as column is compared with it: as it is where nil.
	OnDay func(column, day string) string
	// EmptyInsert follows the relation's name to insert a row of defaults.
	EmptyInsert string
	// InsertRows is what follows an insert's columns for rows of parameters: VALUES and a tuple each where nil.
	InsertRows func(rows [][]string) string
	// Escape is the pattern's escape character, '!' where zero: OpenSearch's SQL takes a backslash alone.
	Escape byte
	// NoEscapeClause is an engine whose LIKE takes no ESCAPE clause, OpenSearch's, which escapes by Escape alone.
	NoEscapeClause bool
	// bytes are a relation's columns of bytes (WithBytes).
	bytes map[string]Bytes
	// numbers are a relation's columns of numbers (WithNumbers).
	numbers map[string]bool
	// sent are a relation's columns whose text is not sent as it is (WithSent).
	sent map[string]SentText
	// loose are a relation's columns found or written in a way of their own (WithLoose).
	loose map[string]Loose
}

// Statement is one parameterized statement plus the same text with its values inlined, for display.
type Statement struct {
	SQL     string
	Args    []*dbselectv1.Cell
	Display string
	// Change is which of the changes planned together it makes, from 0.
	Change int
	// Also are all of the changes it makes, where it makes several.
	Also []int
	// Save is the change of a routine it is a statement of, which ApplySchema runs whole by ApplyRoutine: what puts
	// the routine back is in the plan and not among the statements.
	Save *RoutinePlan
	// Session is a statement that only sets the session the next ones run in: applied alone, nothing is changed.
	Session bool
	// Alone is a statement the server is to refuse where its text holds another after it.
	Alone bool
	// Checks is a statement that changes nothing, and refuses what would keep a later one from its change.
	Checks bool
	// Uncut is a statement that runs to its end once begun, whatever becomes of its context: cut short, it would leave
	// the table without what it replaces.
	Uncut bool
	// Back takes the statement back where the next one is refused, on an engine that keeps each as it runs.
	Back string
	// Loses are what the statement takes and does not give back, which nothing else says: a sentence each.
	Loses []string
	// Owed are what the schema may lack where the statement is cut short all the same.
	Owed []Owed
	// Follows is a statement that runs once the one before it has, whatever becomes of its context: it gives back what
	// that one took.
	Follows bool
}

// ViewColumns are the names a view gives its columns, as they follow its name.
func (d Dialect) ViewColumns(columns []string) string {
	if len(columns) == 0 {
		return ""
	}
	return " (" + d.Columns(columns) + ")"
}

// escape is the pattern's escape character: '!' unless the dialect says otherwise, where a backslash would depend
// on the server's string-literal rules.
func (d Dialect) escape() string {
	if d.Escape == 0 {
		return "!"
	}
	return string(d.Escape)
}

// pattern is a contains filter's pattern and its ESCAPE clause.
func (d Dialect) pattern(contains string) (string, string) {
	e := d.escape()
	escaped := strings.NewReplacer(e, e+e, "%", e+"%", "_", e+"_").Replace(contains)
	if d.NoEscapeClause {
		return "%" + escaped + "%", ""
	}
	return "%" + escaped + "%", " ESCAPE " + Literal(e)
}

// value is a parameter that holds text, bound for column: decoded from its hex for a column of bytes, else through the
// loose column's Value or the dialect's.
func (d Dialect) value(column, param, text string) string {
	if b, ok := d.bytes[column]; ok {
		return b.Decode(param)
	}
	if v := d.loose[column].Value; v != nil {
		return v(param, text)
	}
	if d.Value == nil {
		return param
	}
	return d.Value(column, param)
}

// Predicate renders column filters and a raw condition as a WHERE clause and its text parameters.
func (d Dialect) Predicate(filters []*dbselectv1.ColumnFilter, raw string) (string, []string, error) {
	var conds []string
	var args []string
	next := func(v string) string {
		args = append(args, v)
		return d.Param(len(args))
	}
	for _, f := range filters {
		col, by := d.Quote(f.GetColumn()), d.loose[f.GetColumn()].By.Schema
		var refused error
		value := func(v string) string {
			text, err := d.find(f.GetColumn(), v)
			if err != nil {
				refused = err
			}
			return d.sought(f.GetColumn(), next(text))
		}
		switch {
		case f.HasContains():
			text, contains := d.text(f.GetColumn()), f.GetContains()
			if b, ok := d.bytes[f.GetColumn()]; ok {
				text, contains = b.Hex(col), hexPattern(contains)
			}
			pattern, escape := d.pattern(contains)
			param := next(pattern)
			if d.Pattern != nil {
				param = d.Pattern(param)
			}
			if d.Matches != nil {
				conds = append(conds, d.Matches(text, param, d.escape()))
			} else {
				conds = append(conds, text+" "+d.Like+" "+param+escape)
			}
		case f.HasEquals():
			conds = append(conds, d.equal(f.GetColumn(), col, []string{value(f.GetEquals())}, []string{f.GetEquals()}))
		case f.HasNumberRange():
			r := f.GetNumberRange()
			if r.GetMin() != "" {
				conds = append(conds, col+" "+d.Op(by, ">=")+" "+value(r.GetMin()))
			}
			if r.GetMax() != "" {
				conds = append(conds, col+" "+d.Op(by, "<=")+" "+value(r.GetMax()))
			}
		case f.HasDateRange():
			r := f.GetDateRange()
			if r.GetFrom() != "" {
				conds = append(conds, col+" "+d.Op(by, ">=")+" "+d.onDay(f.GetColumn(), d.Day(next(r.GetFrom()))))
			}
			if r.GetTo() != "" {
				conds = append(conds, col+" "+d.Op(by, "<")+" "+d.onDay(f.GetColumn(), d.NextDay(next(r.GetTo()))))
			}
		case f.HasIn():
			set := f.GetIn()
			var parts []string
			if len(set.GetValues()) > 0 {
				params := make([]string, len(set.GetValues()))
				for i, v := range set.GetValues() {
					params[i] = value(v)
				}
				parts = append(parts, d.equal(f.GetColumn(), col, params, set.GetValues()))
			}
			if set.GetIncludeNull() {
				parts = append(parts, col+" IS NULL")
			}
			if len(parts) > 0 {
				conds = append(conds, "("+strings.Join(parts, " OR ")+")")
			}
		default:
			return "", nil, errors.New("a column filter needs a match")
		}
		if refused != nil {
			return "", nil, refused
		}
	}
	if strings.TrimSpace(raw) != "" {
		conds = append(conds, "("+raw+")")
	}
	if len(conds) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args, nil
}

func (d Dialect) onDay(column, day string) string {
	if d.OnDay == nil {
		return day
	}
	return d.OnDay(column, day)
}

func (d Dialect) OrderBy(sort []*dbselectv1.SortKey) string {
	if len(sort) == 0 {
		return ""
	}
	return " ORDER BY " + strings.Join(d.ordered(sort, func(_, expr string) string { return expr }), ", ")
}

// ordered are sort's columns as ORDER BY takes them, each as by renders it.
func (d Dialect) ordered(sort []*dbselectv1.SortKey, by func(column, expr string) string) []string {
	parts := make([]string, len(sort))
	for i, s := range sort {
		dir := " ASC"
		if s.GetDescending() {
			dir = " DESC"
		}
		parts[i] = by(s.GetColumn(), d.Quote(s.GetColumn())) + dir
	}
	return parts
}

// Changes is one table's pending changes.
type Changes struct {
	Deletes []*dbselectv1.RowKey
	Updates []*dbselectv1.RowUpdate
	Inserts []*dbselectv1.NewRow
}

// CheckKey refuses a row's key that was read from other columns than pk, the table's now: a value of one column may
// find another row in another. A key that names no columns is unchecked.
func CheckKey(pk []string, key *dbselectv1.RowKey) error {
	if read := key.GetColumns(); len(read) > 0 && !slices.Equal(read, pk) {
		return fmt.Errorf("%w: it was %s and is now %s", ErrKeyMoved, strings.Join(read, ", "), cmp.Or(strings.Join(pk, ", "), "none"))
	}
	return nil
}

// ErrAbsent is a change that removes a field, on an engine whose rows are not documents.
var ErrAbsent = errors.New("a row of this database has every column: set NULL to clear one")

// FieldRemover is an Editor whose rows are documents, from which a change may remove a field: Cell.absent.
type FieldRemover interface{ RemovesFields() }

// Removes reports whether db's Editor takes c: a change that removes a field needs a FieldRemover.
func Removes(db DB, c Changes) error {
	if _, ok := db.(FieldRemover); c.Unsets() && !ok {
		return ErrAbsent
	}
	return nil
}

// Unsets reports a change that removes a field from its document: Cell.absent.
func (c Changes) Unsets() bool {
	for _, u := range c.Updates {
		for _, change := range u.GetChanges() {
			if change.GetValue().GetAbsent() {
				return true
			}
		}
	}
	for _, row := range c.Inserts {
		for _, change := range row.GetValues() {
			if change.GetValue().GetAbsent() {
				return true
			}
		}
	}
	return false
}

// NeedsKey reports whether a change finds its row by its key.
func (c Changes) NeedsKey() bool {
	return len(c.Deletes) > 0 || len(c.Updates) > 0
}

// Changes renders them in the order they run: the deletes, the updates, then the inserts, so a value a delete
// frees can be used again in the same transaction.
func (d Dialect) Changes(rel string, pk []string, c Changes) ([]Statement, error) {
	stmts, err := d.deletes(rel, pk, c.Deletes)
	if err != nil {
		return nil, err
	}
	updates, err := d.updates(rel, pk, c.Updates)
	if err != nil {
		return nil, err
	}
	inserts, err := d.inserts(rel, c.Inserts)
	if err != nil {
		return nil, err
	}
	return append(append(stmts, updates...), inserts...), nil
}

func (d Dialect) updates(rel string, pk []string, updates []*dbselectv1.RowUpdate) ([]Statement, error) {
	stmts := make([]Statement, 0, len(updates))
	for _, u := range updates {
		if len(u.GetChanges()) == 0 {
			return nil, errors.New("an update needs at least one change")
		}
		var st Statement
		sets := make([]string, len(u.GetChanges()))
		shown := make([]string, len(u.GetChanges()))
		for i, c := range u.GetChanges() {
			param, value, err := d.bind(&st, c.GetColumn(), c.GetValue())
			if err != nil {
				return nil, err
			}
			sets[i] = d.Quote(c.GetColumn()) + " = " + param
			shown[i] = d.Quote(c.GetColumn()) + " = " + value
		}
		where, shownWhere, err := d.keyMatch(&st, pk, u.GetKey())
		if err != nil {
			return nil, err
		}
		st.SQL = "UPDATE " + rel + " SET " + strings.Join(sets, ", ") + " WHERE " + where
		st.Display = "UPDATE " + rel + " SET " + strings.Join(shown, ", ") + " WHERE " + shownWhere + ";"
		stmts = append(stmts, st)
	}
	return stmts, nil
}

func (d Dialect) deletes(rel string, pk []string, keys []*dbselectv1.RowKey) ([]Statement, error) {
	stmts := make([]Statement, 0, len(keys))
	for _, key := range keys {
		var st Statement
		where, shownWhere, err := d.keyMatch(&st, pk, key)
		if err != nil {
			return nil, err
		}
		st.SQL = "DELETE FROM " + rel + " WHERE " + where
		st.Display = "DELETE FROM " + rel + " WHERE " + shownWhere + ";"
		stmts = append(stmts, st)
	}
	return stmts, nil
}

func (d Dialect) inserts(rel string, rows []*dbselectv1.NewRow) ([]Statement, error) {
	stmts := make([]Statement, 0, len(rows))
	for _, r := range rows {
		var st Statement
		if len(r.GetValues()) == 0 {
			st.SQL = "INSERT INTO " + rel + " " + d.EmptyInsert
			st.Display = st.SQL + ";"
			stmts = append(stmts, st)
			continue
		}
		cols := make([]string, len(r.GetValues()))
		vals := make([]string, len(r.GetValues()))
		shown := make([]string, len(r.GetValues()))
		for i, c := range r.GetValues() {
			var err error
			cols[i] = d.Quote(c.GetColumn())
			if vals[i], shown[i], err = d.bind(&st, c.GetColumn(), c.GetValue()); err != nil {
				return nil, err
			}
		}
		into := "INSERT INTO " + rel + " (" + strings.Join(cols, ", ") + ") VALUES ("
		st.SQL = into + strings.Join(vals, ", ") + ")"
		st.Display = into + strings.Join(shown, ", ") + ");"
		stmts = append(stmts, st)
	}
	return stmts, nil
}

// Columns renders column names as a quoted list.
func (d Dialect) Columns(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = d.Quote(name)
	}
	return strings.Join(quoted, ", ")
}

// Constraint renders a constraint as the clause that declares it. A check's definition is its condition, and
// onDelete is a foreign key's action when it is not the engine's default.
func (d Dialect) Constraint(c *dbselectv1.Constraint, onDelete string) string {
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
		return "PRIMARY KEY (" + d.Columns(c.GetColumns()) + ")"
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		return "UNIQUE (" + d.Columns(c.GetColumns()) + ")"
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		definition := "FOREIGN KEY (" + d.Columns(c.GetColumns()) + ") REFERENCES " +
			d.Quote(c.GetReferencedSchema(), c.GetReferencedTable()) + " (" + d.Columns(c.GetReferencedColumns()) + ")"
		if onDelete != "" {
			definition += " ON DELETE " + onDelete
		}
		return definition
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		return "CHECK (" + c.GetDefinition() + ")"
	}
	return c.GetDefinition()
}

// CheckColumns gives each of r's checks that its catalog lists no column for the columns its definition names, in
// the order it first names them: a name in quotes as it is written; a bare one as written, else in any case where
// one column alone is. A function's name is no column's.
func CheckColumns(r *dbselectv1.RelationDetails, syntax sqlsplit.Syntax) {
	columns := make([]string, len(r.GetColumns()))
	for i, c := range r.GetColumns() {
		columns[i] = c.GetName()
	}
	for _, c := range r.GetConstraints() {
		if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK || len(c.GetColumns()) > 0 {
			continue
		}
		var named []string
		for _, name := range sqlsplit.Names(c.GetDefinition(), syntax) {
			if column, ok := columnNamed(name, columns); ok && !name.Called && !slices.Contains(named, column) {
				named = append(named, column)
			}
		}
		c.SetColumns(named)
	}
}

func columnNamed(name sqlsplit.Name, columns []string) (string, bool) {
	if slices.Contains(columns, name.Text) {
		return name.Text, true
	}
	if name.Quoted {
		return "", false
	}
	var found []string
	for _, c := range columns {
		if strings.EqualFold(c, name.Text) {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return "", false
	}
	return found[0], true
}

func (d Dialect) param(st *Statement, c *dbselectv1.Cell) string {
	st.Args = append(st.Args, c)
	return d.Param(len(st.Args))
}

// bind adds c to st's parameters, bound for column, and returns the parameter and the value as it is shown.
func (d Dialect) bind(st *Statement, column string, c *dbselectv1.Cell) (string, string, error) {
	if err := d.checkBytes(column, c); err != nil {
		return "", "", err
	}
	c, err := d.send(column, c)
	if err != nil {
		return "", "", err
	}
	if d.empty(column, c) {
		return d.loose[column].Empty, d.loose[column].Empty, nil
	}
	param := d.value(column, d.param(st, c), c.GetText())
	if literal := d.loose[column].Literal; literal != nil && c != nil && !c.GetIsNull() {
		if shown := literal(c.GetText()); shown != "" {
			return param, shown, nil
		}
	}
	return param, d.value(column, d.shown(column, c), c.GetText()), nil
}

// bindKey is bind for a value the column is compared with. An Equal finds what a column of bytes holds that is none.
func (d Dialect) bindKey(st *Statement, column string, c *dbselectv1.Cell) (string, string, error) {
	if d.loose[column].Equal == nil {
		if err := d.checkBytes(column, c); err != nil {
			return "", "", err
		}
	}
	c, err := d.send(column, c)
	if err != nil {
		return "", "", err
	}
	c = d.looked(column, c)
	return d.sought(column, d.param(st, c)), d.sought(column, d.shown(column, c)), nil
}

func (d Dialect) keyMatch(st *Statement, pk []string, key *dbselectv1.RowKey) (string, string, error) {
	if err := CheckKey(pk, key); err != nil {
		return "", "", err
	}
	if len(key.GetCells()) != len(pk) {
		return "", "", fmt.Errorf("the row key has %d values but %d columns", len(key.GetCells()), len(pk))
	}
	conds := make([]string, len(pk))
	shown := make([]string, len(pk))
	for i, col := range pk {
		param, value, err := d.bindKey(st, col, key.GetCells()[i])
		if err != nil {
			return "", "", err
		}
		text := []string{key.GetCells()[i].GetText()}
		conds[i] = d.equal(col, d.Quote(col), []string{param}, text)
		shown[i] = d.Bare().equal(col, d.Quote(col), []string{value}, text)
	}
	return strings.Join(conds, " AND "), strings.Join(shown, " AND "), nil
}

// Displays lists each statement as it is shown, its values inlined.
func Displays(stmts []Statement) []string {
	lines := make([]string, len(stmts))
	for i, st := range stmts {
		lines[i] = st.Display
	}
	return lines
}

// Literal renders text as a standard SQL string literal.
func Literal(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// Marks are characters the text does not hold, one to stand in it for each thing a literal cannot: the signs given, or
// others where it holds them.
func Marks(text string, signs ...string) []string {
	next := '\uE000'
	for i := range signs {
		for strings.Contains(text, signs[i]) {
			signs[i] = string(next)
			next++
		}
	}
	return signs
}

// WithNumbers is d for a relation whose columns of numbers are those named: a value bound for one is shown as the
// number it is, where its text is a number, and bound as text all the same.
func (d Dialect) WithNumbers(columns []string) Dialect {
	d.numbers = make(map[string]bool, len(columns))
	for _, c := range columns {
		d.numbers[c] = true
	}
	return d
}

// numeral is a number as SQL writes one bare: no sign but a minus, no NaN or infinity.
var numeral = regexp.MustCompile(`^-?(\d+\.?\d*|\.\d+)([eE][-+]?\d+)?$`)

// Numeral is text a statement shown to the customer may write bare for a column of numbers.
func Numeral(text string) bool {
	return numeral.MatchString(text)
}

// shown is c as the statement shown to the customer writes it, bound for column.
func (d Dialect) shown(column string, c *dbselectv1.Cell) string {
	switch {
	case c == nil || c.GetIsNull():
		return "NULL"
	case d.numbers[column] && Numeral(c.GetText()):
		return c.GetText()
	case d.Literal != nil:
		return d.Literal(c.GetText())
	}
	return Literal(c.GetText())
}

func CellOf(v []byte) *dbselectv1.Cell {
	if v == nil {
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	}
	return dbselectv1.Cell_builder{Text: proto.String(string(v))}.Build()
}

func RowOf(values [][]byte) *dbselectv1.Row {
	cells := make([]*dbselectv1.Cell, len(values))
	for i, v := range values {
		cells[i] = CellOf(v)
	}
	return dbselectv1.Row_builder{Cells: cells}.Build()
}
