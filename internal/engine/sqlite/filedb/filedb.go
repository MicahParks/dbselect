package filedb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"
	zombiezen "zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/progress"
)

// DB is a source open as a read-only connection.
type DB struct {
	source Source
	info   engine.Info
	sql    *sqlite.DB

	mu sync.Mutex
	// wheres are the rows of the conditions asked for last.
	wheres []where
	// exports stop the exports that run, by query ID.
	exports map[string]context.CancelFunc
	runs    runs
}

type where struct {
	schema, table, condition string
	rows                     *RowSet
}

var (
	_ engine.DB               = (*DB)(nil)
	_ engine.ReadOnlyQuerier  = (*DB)(nil)
	_ engine.ReadOnlySessions = (*DB)(nil)
	_ engine.Explainer        = (*DB)(nil)
	_ engine.RowExporter      = (*DB)(nil)
)

// Open serves a source, which it closes with itself.
func Open(ctx context.Context, source Source) (*DB, error) {
	d := &DB{source: source, info: source.Info(), exports: map[string]context.CancelFunc{}}
	d.runs.init()
	d.info.ReadOnly, d.info.ServerVersion = true, zombiezen.Version
	if d.info.DefaultSchema == "" {
		d.info.DefaultSchema = sqlite.Schema
	}
	var err error
	if d.sql, err = sqlite.OpenHosted(ctx, d.host, d.info); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *DB) Info() engine.Info { return d.info }

func (d *DB) Close() {
	d.runs.close()
	d.sql.Close()
	d.source.Close()
}

// Source is what the connection serves.
func (d *DB) Source() Source { return d.source }

// Holder is a connection whose source another reads. It stays open until release.
type Holder interface {
	Hold() (source Source, release func())
}

func (d *DB) Hold() (Source, func()) { return d.source, func() {} }

func (*DB) QueriesReadOnly() {}
func (*DB) OpensReadOnly()   {}
func (*DB) Explains()        {}

// failure is an error of the source's, whose words are for whoever reads the table.
type failure struct{ err error }

func (e *failure) Error() string { return e.err.Error() }
func (e *failure) Unwrap() error { return e.err }

// failed marks a source's error, but one of a context that ended.
func failed(ctx context.Context, err error) error {
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &failure{err: err}
}

// Failure marks an error of the source's that a caller read by itself, for Describe.
func Failure(err error) error { return &failure{err: err} }

func (d *DB) Describe(err error) *dbselectv1.QueryError { return Describe(err) }

// Describe is the driver's of every engine a DB is of.
func Describe(err error) *dbselectv1.QueryError {
	if qe := (sqlite.Driver{}).Describe(err); qe != nil {
		return qe
	}
	var f *failure
	if !errors.As(err, &f) {
		return nil
	}
	return dbselectv1.QueryError_builder{Message: proto.String(f.Error())}.Build()
}

func (d *DB) table(schema, name string) (Table, error) {
	tables := d.source.Tables()
	i := slices.IndexFunc(tables, func(t Table) bool { return t.Name() == name && schemaOf(t) == schema })
	if i < 0 {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return tables[i], nil
}

func schemaOf(t Table) string {
	if p, ok := t.(Placed); ok {
		return p.Schema()
	}
	return sqlite.Schema
}

func (d *DB) Catalog(context.Context, bool) ([]*dbselectv1.Schema, error) {
	schema := dbselectv1.Schema_builder{Name: proto.String(sqlite.Schema)}.Build()
	for _, t := range d.source.Tables() {
		relation := dbselectv1.Relation_builder{
			Name:          proto.String(t.Name()),
			Kind:          dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
			EstimatedRows: proto.Float64(-1),
		}.Build()
		if t.Comment() != "" {
			relation.SetComment(t.Comment())
		}
		for _, c := range t.Columns() {
			relation.SetColumns(append(relation.GetColumns(), c.Name))
		}
		schema.SetRelations(append(schema.GetRelations(), relation))
	}
	return []*dbselectv1.Schema{schema}, nil
}

func (d *DB) Relation(_ context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	t, err := d.table(schema, name)
	if err != nil {
		return nil, err
	}
	r := dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(name),
		Kind:          dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
		EstimatedRows: proto.Float64(-1),
		Definition:    proto.String(definition(t, name) + ";"),
	}.Build()
	if t.Comment() != "" {
		r.SetComment(t.Comment())
	}
	for i, c := range t.Columns() {
		r.SetColumns(append(r.GetColumns(), dbselectv1.ColumnDetails_builder{
			Name:     proto.String(c.Name),
			Ordinal:  proto.Uint32(uint32(i + 1)),
			DataType: proto.String(c.declared()),
			Category: c.category().Enum(),
			Nullable: proto.Bool(true),
		}.Build()))
	}
	return r, nil
}

func definition(t Table, name string) string {
	columns := t.Columns()
	lines := make([]string, len(columns))
	for i, c := range columns {
		lines[i] = "    " + quote(c.Name) + " " + types[c.Type].declared
		if c.Type == Decimal {
			lines[i] = "    " + quote(c.Name) + " TEXT COLLATE " + byNumber
		} else if c.AnyCase {
			lines[i] += " COLLATE " + anyCase
		}
	}
	return "CREATE TABLE " + quote(name) + " (\n" + strings.Join(lines, ",\n") + "\n)"
}

// hosted is a table of a schema other than main, as SQL has it.
func (d *DB) hosted(t Table) sqlite.HostedTable {
	out := sqlite.HostedTable{Name: d.qualified(t)}
	for _, c := range t.Columns() {
		declared := types[c.Type].declared
		if c.Type == Decimal {
			// Text, which its collation compares by its value.
			declared = types[Text].declared
		}
		out.Columns = append(out.Columns, sqlite.HostedColumn{Name: c.Name, Declared: declared})
	}
	return out
}

// quote is a name in SQL, whose text ends at a zero byte.
func quote(name string) string {
	return `"` + strings.NewReplacer(`"`, `""`, "\x00", "\uFFFD").Replace(name) + `"`
}

// ResultColumns are columns as a result has them.
func ResultColumns(columns []Column) []*dbselectv1.ResultColumn {
	var out []*dbselectv1.ResultColumn
	for _, c := range columns {
		out = append(out, dbselectv1.ResultColumn_builder{
			Name:     proto.String(c.Name),
			DataType: proto.String(strings.ToLower(c.declared())),
			Category: c.category().Enum(),
		}.Build())
	}
	return out
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	t, err := d.table(p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	r, ok := t.(Reader)
	if !ok {
		rows, count, err := d.scanned(ctx, t, p, pageBytes)
		if err != nil {
			return nil, nil, err
		}
		size := &PageSize{}
		for _, row := range rows.GetRows() {
			if err := size.Add(row); err != nil {
				return nil, nil, &failure{err: err}
			}
		}
		return rows, count, nil
	}
	page := func(ctx context.Context) (answer, error) {
		q := Query{Filters: p.Filters, Sort: p.Sort}
		ctx, err := d.whereFirst(ctx, t, p.Where, &q)
		if err != nil {
			return answer{}, err
		}
		rows, count, err := r.Page(ctx, q, p.Offset, p.Limit)
		return answer{rows: rows, count: count}, failed(ctx, err)
	}
	var found answer
	if len(p.Filters) == 0 && len(p.Sort) == 0 && strings.TrimSpace(p.Where) == "" {
		found, err = page(ctx)
	} else {
		found, err = d.runs.do(ctx, t, keyOf("rows", p.Where, p.Filters, p.Sort, p.Offset, p.Limit), page)
	}
	if err != nil {
		return nil, nil, err
	}
	// The columns after the rows: reading those may be what found the last of them.
	return dbselectv1.ResultSet_builder{Columns: ResultColumns(t.Columns()), Rows: found.rows}.Build(), found.count, nil
}

// scanned reads a page of a table that only scans by SQL, and no more rows once their values take so many bytes.
func (d *DB) scanned(ctx context.Context, t Table, p engine.RowsParams, bytes int) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	ctx = sqldb.Within(ctx, bytes)
	p.Filters, p.Where = searched(t, p.Filters, p.Where)
	if schemaOf(t) == sqlite.Schema {
		return d.sql.Rows(ctx, p)
	}
	rows, count, err := d.sql.RowsOf(ctx, d.hosted(t), p)
	if err == nil {
		rows.SetColumns(ResultColumns(t.Columns()))
	}
	return rows, count, err
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, condition string) (uint64, error) {
	t, err := d.table(schema, name)
	if err != nil {
		return 0, err
	}
	r, ok := t.(Reader)
	if !ok {
		filters, condition = searched(t, filters, condition)
		if schemaOf(t) != sqlite.Schema {
			return d.sql.CountOf(ctx, d.hosted(t), filters, condition)
		}
		return d.sql.Count(ctx, schema, name, filters, condition)
	}
	found, err := d.runs.do(ctx, t, keyOf("count", condition, filters, nil, 0, 0), func(ctx context.Context) (answer, error) {
		q := Query{Filters: filters}
		ctx, err := d.whereFirst(ctx, t, condition, &q)
		if err != nil {
			return answer{}, err
		}
		n, err := r.CountRows(ctx, q)
		return answer{n: n}, failed(ctx, err)
	})
	return found.n, err
}

// searched turns a filter of no column, which searches them all, into a condition in SQL.
func searched(t Table, filters []*dbselectv1.ColumnFilter, condition string) ([]*dbselectv1.ColumnFilter, string) {
	var rest []*dbselectv1.ColumnFilter
	var all []string
	if strings.TrimSpace(condition) != "" {
		all = append(all, condition)
	}
	for _, f := range filters {
		if f.GetColumn() != "" || f.GetContains() == "" {
			rest = append(rest, f)
			continue
		}
		var any []string
		for _, c := range t.Columns() {
			any = append(any, "instr(lower("+quote(c.Name)+"), lower('"+strings.ReplaceAll(f.GetContains(), "'", "''")+"')) > 0")
		}
		all = append(all, strings.Join(any, " OR "))
	}
	if len(all) == 0 {
		return rest, ""
	}
	return rest, "(" + strings.Join(all, "\n) AND (") + "\n)"
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	t, err := d.table(schema, name)
	if err != nil {
		return nil, false, err
	}
	r, ok := t.(Reader)
	if !ok {
		if schemaOf(t) != sqlite.Schema {
			return d.sql.DistinctValuesOf(ctx, d.hosted(t), column, limit)
		}
		return d.sql.DistinctValues(ctx, schema, name, column, limit)
	}
	values, more, err := r.Distinct(ctx, column, limit)
	return values, more, failed(ctx, err)
}

func (d *DB) Console(ctx context.Context) (engine.Console, error) { return d.sql.Console(ctx) }

func (d *DB) Cancel(queryID string) bool {
	d.mu.Lock()
	stop, ok := d.exports[queryID]
	d.mu.Unlock()
	if ok {
		stop()
		return true
	}
	return d.sql.Cancel(queryID)
}

// Exporting has Cancel stop an export by its query's ID, until done.
func (d *DB) Exporting(ctx context.Context, queryID string) (exporting context.Context, done func()) {
	ctx, stop := context.WithCancel(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.exports[queryID] = stop
	return ctx, func() {
		stop()
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.exports, queryID)
	}
}

// exportPage is how many rows an export reads at a time of a table that only scans. SQL reads past the rows before
// each page, so few pages are quicker.
const exportPage = 50_000

// ExportRows reads the table to its end first, by Ready or a count: a page may be of one that can't be read so far.
func (d *DB) ExportRows(ctx context.Context, queryID string, p engine.RowsParams, send func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error) (err error) {
	ctx, done := d.Exporting(ctx, queryID)
	defer done()
	defer func() {
		// SQLite has an error of its own for it.
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		}
	}()
	t, err := d.table(p.Schema, p.Name)
	if err != nil {
		return err
	}
	if s, ok := t.(Streamer); ok {
		q := Query{Filters: p.Filters, Sort: p.Sort}
		if err := d.where(ctx, t, p.Where, &q); err != nil {
			return err
		}
		if err := t.Ready(ctx); err != nil {
			return failed(ctx, err)
		}
		columns := ResultColumns(t.Columns())
		var unsent error
		err := s.Each(ctx, q, func(rows []*dbselectv1.Row) error {
			unsent = send(columns, rows)
			return unsent
		})
		if unsent != nil {
			return unsent
		}
		return failed(ctx, err)
	}
	total, err := d.Count(ctx, p.Schema, p.Name, p.Filters, p.Where)
	if err != nil {
		return err
	}
	p.Limit, p.Offset = exportPage, 0
	for {
		page, _, err := d.scanned(ctx, t, p, exportBytes)
		if err != nil {
			return err
		}
		if len(page.GetRows()) == 0 && p.Offset < total {
			return fmt.Errorf("only %d of the %d rows were read", p.Offset, total)
		}
		if err := send(page.GetColumns(), page.GetRows()); err != nil {
			return err
		}
		if p.Offset += uint64(len(page.GetRows())); p.Offset >= total {
			return nil
		}
	}
}

// keptWheres is how many conditions' rows are kept, a bit for each row of the table.
const keptWheres = 4

// where finds the rows a condition in SQL holds for. The rest of a query is the table's own to answer.
func (d *DB) where(ctx context.Context, t Table, condition string, q *Query) error {
	if strings.TrimSpace(condition) == "" {
		return nil
	}
	q.Condition = condition
	d.mu.Lock()
	i := slices.IndexFunc(d.wheres, func(w where) bool { return w.table == t.Name() && w.schema == schemaOf(t) && w.condition == condition })
	if i >= 0 {
		q.Where = d.wheres[i].rows
	}
	d.mu.Unlock()
	if q.Where != nil {
		return nil
	}
	rows, err := d.matching(ctx, t, condition)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.wheres = append(d.wheres, where{schema: schemaOf(t), table: t.Name(), condition: condition, rows: rows})
	if len(d.wheres) > keptWheres {
		d.wheres = d.wheres[1:]
	}
	q.Where = rows
	return nil
}

// whereFirst is where with the share of the work it is, and the context of the rest.
func (d *DB) whereFirst(ctx context.Context, t Table, condition string, q *Query) (context.Context, error) {
	all := progress.Of(ctx)
	if all == nil || strings.TrimSpace(condition) == "" {
		return ctx, d.where(ctx, t, condition, q)
	}
	// SQL reads the rows one after another, and what follows on every core.
	err := d.where(progress.With(ctx, all.Part(0, 0.9)), t, condition, q)
	return progress.With(ctx, all.Part(0.9, 1)), err
}

// Matching is the rows of a table a condition in SQL holds for.
func (d *DB) Matching(ctx context.Context, schema, name, condition string) (*RowSet, error) {
	t, err := d.table(schema, name)
	if err != nil {
		return nil, err
	}
	return d.matching(ctx, t, condition)
}

// errNumbered is a table whose columns leave SQL no name for a row's number.
var errNumbered = errors.New("its columns are named rowid, _rowid_, and oid, the names SQL has for a row's number, so no condition in SQL can tell its rows apart: use the columns' own filters, or a query")

func (d *DB) matching(ctx context.Context, t Table, condition string) (*RowSet, error) {
	if err := t.Ready(ctx); err != nil {
		return nil, failed(ctx, err)
	}
	set := &RowSet{bits: make([]uint64, t.Count()/64+1)}
	// A column may have one of the names SQLite has for a row's own number, and then hides it.
	names := []string{"rowid", "_rowid_", "oid"}
	free := slices.IndexFunc(names, func(name string) bool {
		return !slices.ContainsFunc(t.Columns(), func(c Column) bool { return strings.EqualFold(c.Name, name) })
	})
	if free < 0 {
		return nil, &failure{err: errNumbered}
	}
	// On a line of its own, so a comment that ends the condition does not take what follows.
	err := d.sql.EachInteger(ctx, "SELECT "+names[free]+" FROM "+d.qualified(t)+" WHERE ("+condition+"\n)", func(id int64) { set.add(id - 1) })
	return set, err
}
