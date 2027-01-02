package across

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// relation is a table or a view of a source, as its columns were when the statement began.
type relation struct {
	source *source
	schema string
	name   string
	// label is what a message calls it: shop.orders, or shop.sales.orders.
	label string
	// table is its name on the statement's own connection to SQLite.
	table   string
	columns []column
	// rows is how many there are about, negative where no one knows.
	rows    float64
	indexes []index
	// key is the columns that name one row, none where the table has none, and loose one that may be NULL.
	key   []int
	loose bool
	// moves is why a read of it may miss a row that is written meanwhile, empty where none does.
	moves string

	fields  []engine.DataColumn
	dialect engine.DataDialect
	// file is a file's table, in place of a server's.
	file filedb.Table
}

type index struct {
	columns []int
	unique  bool
}

// local is a table read from this machine's own disk.
func (r *relation) local() bool {
	return r.file != nil || r.source.Engine == dbselectv1.Engine_ENGINE_SQLITE && r.source.DB.Info().SSHHost == ""
}

// serverRelation reads what a server's table is now.
func serverRelation(ctx context.Context, s *source, db engine.DataComparer, schema, name, label string) (*relation, error) {
	t, err := db.DataTable(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	for i, f := range t.Columns {
		if s.Engine == dbselectv1.Engine_ENGINE_POSTGRESQL && baseType(f) == moneyType {
			// Its text has a sign and commas, in the server's own language.
			t.Columns[i].Type, t.Columns[i].Read = engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale}, amount
		}
	}
	r := &relation{
		source: s, schema: schema, name: name, label: label, rows: t.Rows, fields: t.Columns, dialect: db.DataDialect(),
		columns: columnsOf(label, s.Engine, t.Columns),
	}
	if len(r.fields) == 0 {
		return nil, errors.New("it has no columns to read")
	}
	places := func(names []string) []int {
		out := make([]int, len(names))
		for i, name := range names {
			out[i] = slices.IndexFunc(r.fields, func(f engine.DataColumn) bool { return f.Name == name })
		}
		return out
	}
	if r.moves = t.Moves; !t.Only {
		// The tables that inherit from one are read with it, and each may have a row of the same key.
		r.key = places(t.Key)
	}
	for _, c := range r.key {
		// SQLite alone keeps NULL in a primary key, and in as many rows as there are.
		r.loose = r.loose || s.Engine == dbselectv1.Engine_ENGINE_SQLITE && r.fields[c].Nullable && !r.fields[c].Numbered
		if r.columns[c].why != "" {
			r.key = nil
			break
		}
	}
	for _, i := range t.Indexes {
		r.indexes = append(r.indexes, index{columns: places(i.Columns), unique: i.Unique})
	}
	if r.local() && r.rows < 0 {
		r.rows = r.counted(ctx)
	}
	return r, nil
}

const moneyType = "money"

// amount is PostgreSQL's money as a number.
func amount(expr string) string { return expr + "::numeric" }

// side is a column as its server compares it.
func (r *relation) side(f engine.DataColumn) string {
	name := r.dialect.Quote(f.Name)
	if r.source.Engine == dbselectv1.Engine_ENGINE_POSTGRESQL && baseType(f) == moneyType {
		return amount(name)
	}
	return name
}

// compared is what side is compared by.
func compared(f engine.DataColumn) engine.Compared {
	if baseType(f) == moneyType {
		return engine.Compared{}
	}
	return f.By
}

// unkeyed reports a table with a row whose key is NULL, or which may have one.
func (r *relation) unkeyed(ctx context.Context) bool {
	reader, done, err := r.source.reader(ctx)
	if err != nil {
		return true
	}
	missing := make([]string, len(r.key))
	for i, c := range r.key {
		missing[i] = r.dialect.Quote(r.columns[c].name) + " IS NULL"
	}
	found := false
	sql := "SELECT 1 FROM " + r.dialect.Quote(r.schema, r.name) + " WHERE " + strings.Join(missing, " OR ") + " LIMIT 1"
	err = reader.ReadData(ctx, engine.DataStatement{SQL: sql}, []engine.DataColumn{{Name: "1", Type: engine.DataType{Kind: engine.KindNumber}}}, func([][]byte) error {
		found = true
		return nil
	})
	done(err == nil)
	return found || err != nil
}

// counted is how many rows a table of a SQLite file has, or about that for a large one, and negative for a view: the
// file itself keeps no estimate, by which the smaller of two tables is known.
func (r *relation) counted(ctx context.Context) float64 {
	from, rows := r.dialect.Quote(r.schema, r.name), -1.0
	reader, done, err := r.source.reader(ctx)
	if err != nil {
		return rows
	}
	defer func() { done(err == nil) }()
	number := []engine.DataColumn{{Name: "n", Type: engine.DataType{Kind: engine.KindNumber}}}
	ask := func(sql string) {
		if err == nil {
			err = reader.ReadData(ctx, engine.DataStatement{SQL: sql}, number, func(values [][]byte) error {
				if n, err := strconv.ParseFloat(string(values[0]), 64); err == nil {
					rows = max(rows, n)
				}
				return nil
			})
		}
	}
	ask(fmt.Sprintf("SELECT CASE WHEN EXISTS (SELECT 1 FROM %s.sqlite_master WHERE name = %s AND type = 'table') THEN (SELECT count(*) FROM (SELECT 1 FROM %s LIMIT %d)) END",
		r.dialect.Quote(r.schema), engine.Literal(r.name), from, unknownRows))
	if rows >= unknownRows {
		ask("SELECT max(_rowid_) FROM " + from)
	}
	return rows
}

func fileRelation(ctx context.Context, s *source, t filedb.Table, schema, label string) (*relation, error) {
	if err := t.Ready(ctx); err != nil {
		return nil, err
	}
	return &relation{source: s, schema: schema, name: t.Name(), label: label, rows: float64(t.Count()), file: t, columns: fileColumns(label, t.Columns())}, nil
}

// place is the column of a file's row number, past the last of its own.
func (r *relation) place() int { return len(r.columns) }

// condition is one a server is asked to read by.
type condition func(s spelling) string

// spelling is how a condition is written: bind names the parameter of a value.
type spelling struct {
	engine.Dialect
	bind func(v any) string
}

// op is a comparison of f as side has it.
func (s spelling) op(f engine.DataColumn, sign string) string { return s.Op(compared(f).Schema, sign) }

// query is one read of a relation.
type query struct {
	// columns are those read, by their places, and place for a file's row number.
	columns []int
	// where are conditions that every row the statement keeps meets. Others may come too.
	where []condition
	// keys are the values of the columns on that the rows are looked up by, a list for each.
	on   []int
	keys [][]string
}

// statement is the SELECT a server is sent, and the columns it reads, each once. places are where each of the query's
// columns is among them. One that is shown has its values written in, and names a SQLite file's columns without what
// tells their values' types, several times as long.
func (r *relation) statement(q query, shown bool) (st engine.DataStatement, fields []engine.DataColumn, places []int) {
	var selected []string
	at := map[int]int{}
	for _, c := range q.columns {
		if r.columns[c].why != "" {
			places = append(places, -1)
			continue
		}
		of := r.columns[c].of
		if _, ok := at[of]; !ok {
			at[of] = len(fields)
			f := r.field(of)
			expr := r.dialect.Quote(f.Name)
			if f.Read != nil && (!shown || r.source.Engine != dbselectv1.Engine_ENGINE_SQLITE) {
				expr = f.Read(expr)
			}
			selected, fields = append(selected, expr), append(fields, f)
		}
		places = append(places, at[of])
	}
	if len(fields) == 0 {
		selected, fields = []string{"1"}, []engine.DataColumn{{Name: "1", Type: engine.DataType{Kind: engine.KindNumber}}}
	}
	bind := func(v any) string {
		st.Args = append(st.Args, v)
		return r.dialect.Param(len(st.Args))
	}
	s := spelling{r.dialect.Dialect, bind}
	if shown {
		s = spelling{r.dialect.Bare(), r.shownArgument}
	}
	var where []string
	for _, c := range q.where {
		where = append(where, c(s))
	}
	for i, c := range q.on {
		if shown {
			where = append(where, r.dialect.Quote(r.columns[c].name)+" IN (…)")
			continue
		}
		where = append(where, r.in(c, q.keys[i])(s))
	}
	st.SQL = "SELECT " + strings.Join(selected, ", ") + " FROM " + r.dialect.Quote(r.schema, r.name)
	if len(where) > 0 {
		st.SQL += " WHERE " + strings.Join(where, " AND ")
	}
	return st, fields, places
}

// field is a column as a read selects it.
func (r *relation) field(of int) engine.DataColumn {
	f := r.fields[of]
	if r.source.Engine == dbselectv1.Engine_ENGINE_SQLITE && f.Exact != nil {
		return *f.Exact
	}
	if f.Type.Kind == engine.KindNone {
		// SQL Server's rowversion, which its driver hands over as its bytes.
		f.Type.Kind = engine.KindBytes
	}
	return f
}

func (r *relation) shownArgument(v any) string {
	sqlserver := r.source.Engine == dbselectv1.Engine_ENGINE_SQLSERVER
	switch v := v.(type) {
	case string:
		if sqlserver {
			// Without the N its characters are those of the database's own code page.
			return "N" + engine.Literal(v)
		}
		return engine.Literal(v)
	case []byte:
		switch {
		case sqlserver:
			return "0x" + hex.EncodeToString(v)
		case r.source.Engine == dbselectv1.Engine_ENGINE_POSTGRESQL:
			return `'\x` + hex.EncodeToString(v) + "'"
		}
		return "x'" + hex.EncodeToString(v) + "'"
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	return fmt.Sprint(v)
}

// textColumns are the types whose text a server compares with a parameter's as equal wherever SQLite does: a case, an
// accent, or a space that it passes over only finds more.
var textColumns = map[dbselectv1.Engine][]string{
	dbselectv1.Engine_ENGINE_POSTGRESQL: {"text", "character varying", "character", "citext"},
	dbselectv1.Engine_ENGINE_MYSQL:      {"char", "varchar", "tinytext", "text", "mediumtext", "longtext"},
	dbselectv1.Engine_ENGINE_MARIADB:    {"char", "varchar", "tinytext", "text", "mediumtext", "longtext"},
	dbselectv1.Engine_ENGINE_SQLSERVER:  {"char", "varchar", "nchar", "nvarchar", "sysname"},
	dbselectv1.Engine_ENGINE_ORACLE:     {"CHAR", "NCHAR", "VARCHAR2", "NVARCHAR2"},
}

// bytesColumns are the same for bytes.
var bytesColumns = map[dbselectv1.Engine][]string{
	dbselectv1.Engine_ENGINE_POSTGRESQL: {"bytea"},
	dbselectv1.Engine_ENGINE_MYSQL:      {"binary", "varbinary"},
	dbselectv1.Engine_ENGINE_MARIADB:    {"binary", "varbinary"},
	dbselectv1.Engine_ENGINE_SQLSERVER:  {"binary", "varbinary"},
}

// longestText is the longest text a server is asked for, in bytes: each takes a parameter of it.
const longestText = 1000

// baseType is a type's name without its length: character varying(20).
func baseType(f engine.DataColumn) string {
	declared := f.Declared
	if f.Base != "" {
		declared = f.Base
	}
	name, _, _ := strings.Cut(declared, "(")
	return strings.TrimSpace(name)
}

// matched is a parameter as the column is compared with it.
func matched(f engine.DataColumn, param string) string {
	switch {
	case f.Seek != nil:
		return f.Seek(param)
	case f.Match != nil:
		return f.Match(param)
	case f.Write != nil:
		return f.Write(param)
	}
	return param
}

// keyText is a value as a column's server is asked for it, the same for two values that are equal there and nowhere
// else. none is a value no row of the column has, and not ok one that the server cannot be asked for exactly.
func (r *relation) keyText(column int, v value) (key string, none, ok bool) {
	c := &r.columns[column]
	if r.file != nil || c.hidden || c.why != "" {
		return "", false, false
	}
	f := r.fields[c.of]
	switch c.class {
	case classNumber:
		if v.kind == text {
			if v, ok = readNumber(v.text); !ok {
				return "", true, true
			}
		}
		if v.kind == blob {
			return "", true, true
		}
		key, ok = numberLiteral(v)
		return key, false, ok
	case classText:
		switch {
		case v.kind == blob:
			return "", true, true
		case v.kind != text || !slices.Contains(textColumns[r.source.Engine], baseType(f)):
			return "", false, false
		case len(v.text) == 0 && f.Type.EmptyNull:
			return "", true, true
		}
		return string(v.text), false, len(v.text) <= longestText && utf8.Valid(v.text) && !slices.Contains(v.text, 0)
	case classBytes:
		if v.kind != blob {
			return "", true, true
		}
		return string(v.text), false, len(v.text) > 0 && len(v.text) <= longestText && slices.Contains(bytesColumns[r.source.Engine], baseType(f))
	case classUUID:
		id, parsed := parseUUID(v.text)
		if v.kind != text || !parsed {
			// A server that keeps a UUID as text may keep one that is none.
			return "", false, false
		}
		return string(appendUUID(nil, id)), false, true
	case classDate:
		m, parsed := parseMoment(v.text)
		switch {
		case v.kind != text || !parsed || !m.real() || !asked(m):
			return "", false, false
		case m.nanos != 0:
			return "", true, true
		}
		return string(m.appendDate(nil)), false, true
	case classStored:
		switch v.kind {
		case integer:
			return "i" + strconv.FormatInt(v.n, 10), false, c.declared == "NUMERIC" && c.collation == ""
		case float:
			f := v.float()
			return "i" + strconv.FormatInt(int64(f), 10), false, c.declared == "NUMERIC" && c.collation == "" && f == math.Trunc(f) && math.Abs(f) < 1<<63
		case text:
			return "t" + string(v.text), false, c.declared == "TEXT" && c.collation == "" && !slices.Contains(v.text, 0)
		}
	}
	return "", false, false
}

// asked reports a day of a year every type of every server has.
func asked(m moment) bool {
	year, _, _ := m.date()
	return year >= 1901 && year <= 2078
}

// in is a condition that one of a column's keys is its value, each written as keyText has it.
func (r *relation) in(column int, keys []string) condition {
	c := &r.columns[column]
	return func(s spelling) string {
		out := make([]string, len(keys))
		for i, key := range keys {
			out[i] = r.keyExpression(c, key, s.bind)
		}
		f := r.fields[c.of]
		name, by := r.side(f), compared(f)
		if len(out) == 1 {
			return name + " " + s.Op(by.Schema, "=") + " " + out[0]
		}
		if c.class == classNumber {
			by.Type = wholeType(keys)
		}
		return s.OneOf(name, by, out, nil)
	}
}

// wholeType is a type of PostgreSQL's that holds every one of numbers, which the column's own may not.
func wholeType(numbers []string) string {
	for _, n := range numbers {
		if _, err := strconv.ParseInt(n, 10, 64); err != nil {
			return "pg_catalog.numeric"
		}
	}
	return "pg_catalog.int8"
}

func (r *relation) keyExpression(c *column, key string, bind func(any) string) string {
	f := r.fields[c.of]
	switch c.class {
	case classNumber:
		// Written out, since a parameter would be of the column's type, which may not hold it.
		return key
	case classBytes:
		return matched(f, bind([]byte(key)))
	case classStored:
		if key[0] == 'i' {
			n, _ := strconv.ParseInt(key[1:], 10, 64)
			return bind(n)
		}
		return bind(key[1:])
	}
	return matched(f, bind(key))
}

// comparison is a constraint's operator.
type comparison int

const (
	equal comparison = iota
	less
	lessOrEqual
	greater
	greaterOrEqual
	isNull
	notNull
)

// slack is how much wider a range of moments is asked for than it is: a type may round a parameter to its minute.
const slack = 2 * time.Minute

// filter is a condition for a server that every row SQLite keeps by a constraint meets, nil where there is none.
// SQLite checks each row against the constraint itself all the same. wider is by how much it asks for more than the
// constraint does, empty where it asks for the same.
func (r *relation) filter(column int, op comparison, v value) (sent condition, wider string) {
	c := &r.columns[column]
	if r.file != nil || c.why != "" || c.hidden && op != notNull {
		return nil, ""
	}
	f := r.fields[c.of]
	name := r.side(f)
	switch op {
	case notNull:
		return func(spelling) string { return name + " IS NOT NULL" }, ""
	case isNull:
		if f.Alone || f.Type.EmptyNull && f.Type.Kind == engine.KindBytes {
			// A driver may hand over an empty one as NULL.
			return nil, ""
		}
		mysql := r.source.Engine == dbselectv1.Engine_ENGINE_MYSQL || r.source.Engine == dbselectv1.Engine_ENGINE_MARIADB
		if mysql && c.category == dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME {
			// MySQL has a meaning of its own for IS NULL on a date: its zero date.
			return nil, ""
		}
		return func(spelling) string { return name + " IS NULL" }, ""
	case equal:
		if key, none, ok := r.keyText(column, v); ok && !none {
			return r.in(column, []string{key}), ""
		}
	}
	switch c.class {
	case classNumber:
		if v.kind == text {
			var ok bool
			if v, ok = readNumber(v.text); !ok {
				return nil, ""
			}
		}
		if baseType(f) == "year" && (v.kind != integer || v.n < 1901 || v.n > 2155) {
			// MySQL takes a number of two digits beside a YEAR for a year of this century or the last.
			return nil, ""
		}
		digits, ok := numberLiteral(v)
		sign, known := signs[op]
		if !ok || !known {
			return nil, ""
		}
		return func(s spelling) string { return name + " " + s.op(f, sign) + " " + digits }, ""
	case classFloat:
		if v.kind == text {
			var ok bool
			if v, ok = readNumber(v.text); !ok {
				return nil, ""
			}
		}
		if sent = r.floatFilter(op, v, f); sent != nil {
			wider = "a little"
		}
		return sent, wider
	case classDate, classMoment:
		m, ok := parseMoment(v.text)
		if v.kind != text || !ok || !m.real() || !asked(m) {
			return nil, ""
		}
		if wider = strconv.Itoa(int(slack/time.Minute)) + " minutes"; f.Type.Kind == engine.KindDate {
			wider = "a day"
		}
		return r.momentFilter(op, m, f), wider
	}
	return nil, ""
}

// ranged reports a column that filter asks for a range of.
func (r *relation) ranged(column int) bool {
	c := &r.columns[column]
	return r.file == nil && c.why == "" && !c.hidden && (c.class == classNumber || c.class == classFloat || c.class == classDate || c.class == classMoment)
}

var signs = map[comparison]string{less: "<", lessOrEqual: "<=", greater: ">", greaterOrEqual: ">="}

// floatFilter asks for a little more than the range: a server reads the digits of a bound as its own float.
func (r *relation) floatFilter(op comparison, v value, column engine.DataColumn) condition {
	f := v.float()
	if v.kind == integer {
		f = float64(v.n)
	}
	if size := math.Abs(f); f != 0 && (size < 1e-9 || size > 1e15) {
		return nil
	}
	wider := math.Abs(f)*1e-9 + 1e-20
	if column.Type.Bits == 32 {
		wider = math.Abs(f)*1e-5 + 1e-20
	}
	places := 25
	if math.Abs(f) >= 1 {
		places = 10
	}
	bound := func(f float64) string { return strconv.FormatFloat(f, 'f', places, 64) }
	name := r.side(column)
	if op > greaterOrEqual {
		return nil
	}
	return func(s spelling) string {
		return between(op, name+" "+s.op(column, ">=")+" "+bound(f-wider), name+" "+s.op(column, "<=")+" "+bound(f+wider))
	}
}

func between(op comparison, least, most string) string {
	switch op {
	case less, lessOrEqual:
		return most
	case greater, greaterOrEqual:
		return least
	}
	return least + " AND " + most
}

func (r *relation) momentFilter(op comparison, m moment, f engine.DataColumn) condition {
	bound := func(by time.Duration) string {
		if f.Type.Kind == engine.KindDate {
			return string(m.add(by * time.Duration(24*time.Hour/slack)).appendDate(nil))
		}
		at := m.add(by)
		at.nanos -= at.nanos % int64(time.Second)
		out := string(at.appendTime(nil))
		if f.Type.Kind == engine.KindInstant && f.Type.Zoned {
			out += "+00:00"
		}
		return out
	}
	least, most := bound(-slack), bound(slack)
	name := r.side(f)
	return func(s spelling) string {
		var sql []string
		if op == equal || op == greater || op == greaterOrEqual {
			sql = append(sql, name+" "+s.op(f, ">=")+" "+matched(f, s.bind(least)))
		}
		if op == equal || op == less || op == lessOrEqual {
			sql = append(sql, name+" "+s.op(f, "<=")+" "+matched(f, s.bind(most)))
		}
		return strings.Join(sql, " AND ")
	}
}
