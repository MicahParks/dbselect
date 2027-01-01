package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	mssql "github.com/microsoft/go-mssqldb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	stageTable = "#dbselect_rows"
	// stageOrder is the column of a row's place, so that an identity numbers the rows in the order they came.
	stageOrder = "n"
	// stagedText is the most UTF-16 units a staged column holds that is not of type max.
	stagedText = 4000
	// stageRows and stageBytes bound what a load stages before it is moved.
	stageRows  = 50_000
	stageBytes = 32 << 20
	// sharedRows is stageRows for a table other sessions may be using: an insert of 5,000 rows may lock all of it.
	sharedRows = 4_000
	// stageFrom is the fewest rows of an import worth the stage's round trips.
	stageFrom = 100
	// stageColumns is how many columns a staged row holds however long each is: 24 bytes of each stay in its page.
	stageColumns = 250
	dropWait     = 5 * time.Second
)

// stage takes rows by the bulk copy into a temporary table of text, and moves them by one INSERT … SELECT. So the
// server makes each value the column's as it makes an insert's parameter, in the column's own code page, and the
// table's checks, triggers, and defaults see an insert. The bulk copy straight into the table takes no Unicode for a
// column of a code page.
type stage struct {
	conn    *sql.Conn
	columns []stagedColumn
	names   []string
	made    string
	move    string
	// judge finds the first row whose text a code page lacks a character of, where only the server knows. It is empty
	// where there is no such column.
	judge string
	bulk  *mssql.Bulk
	rows  int
	bytes int
}

type stagedColumn struct {
	name string
	// limited is a column of no more than stagedText, and chars one of them that holds text.
	limited, chars bool
	// raw is a column whose values come as bytes.
	raw bool
	// kept refuses text the column would keep another of; nil where there is none, or it was asked already.
	kept func(text string) error
}

// stagedAs is the type a column's values are staged as, empty where staging would change what is kept: a sql_variant
// keeps the type of the text it was given.
func stagedAs(t columnType) string {
	per := 1
	switch t.name {
	case "", "sql_variant":
		return ""
	case "nchar", "nvarchar":
		per = 2
	case "char", "varchar", "tinyint", "smallint", "int", "bigint", "decimal", "numeric", "money", "smallmoney", "real", "float", "bit",
		"date", "time", "datetime", "datetime2", "smalldatetime", "datetimeoffset", "uniqueidentifier":
	default:
		return "NVARCHAR(MAX)"
	}
	if t.length < 0 || t.length/per > stagedText {
		return "NVARCHAR(MAX)"
	}
	return "NVARCHAR(4000)"
}

// newStage is a stage for columns of rel, whose types are given by name, or nil where one cannot be staged. raw reports
// a column whose values come as bytes. unasked is rows whose text was not yet held against its columns.
func newStage(conn *sql.Conn, d engine.Dialect, rel string, names []string, types map[string]columnType, raw func(i int) bool, unasked bool) *stage {
	if len(names) > stageColumns {
		return nil
	}
	s := &stage{conn: conn, names: []string{stageOrder}}
	made := []string{stageOrder + " INT NOT NULL"}
	var lacking, which []string
	for i, name := range names {
		t := types[name]
		as := stagedAs(t)
		if as == "" {
			return nil
		}
		c := stagedColumn{name: name, limited: as != "NVARCHAR(MAX)", chars: strings.HasSuffix(t.name, "char")}
		if raw(i) {
			as, c.limited, c.raw = "VARBINARY(MAX)", false, true
		}
		if unasked {
			c.kept = t.kept()
		}
		staged := "c" + strconv.Itoa(i+1)
		made = append(made, staged+" "+as+" NULL")
		if t.unknownPage() {
			lacks := "CONVERT(NVARCHAR(MAX), CONVERT(VARCHAR(MAX), " + staged + " COLLATE " + t.collation + ")) COLLATE Latin1_General_100_BIN2 <> " +
				staged + " COLLATE Latin1_General_100_BIN2"
			lacking, which = append(lacking, lacks), append(which, "WHEN "+lacks+" THEN "+strconv.Itoa(i))
		}
		s.columns, s.names = append(s.columns, c), append(s.names, staged)
	}
	s.made = "CREATE TABLE " + stageTable + " (" + strings.Join(made, ", ") + ")"
	d.Param = func(n int) string { return "c" + strconv.Itoa(n) }
	d.InsertRows = func(rows [][]string) string {
		return "SELECT " + strings.Join(rows[0], ", ") + " FROM " + stageTable + " ORDER BY " + stageOrder
	}
	s.move = d.InsertSQL(rel, names, 1)
	if len(lacking) > 0 {
		s.judge = "SELECT TOP (1) " + stageOrder + ", CASE " + strings.Join(which, " ") + " END FROM " + stageTable +
			" WHERE " + strings.Join(lacking, " OR ") + " ORDER BY " + stageOrder
	}
	return s
}

// create makes the stage's table. Made in a transaction, it holds up who lists the tables of tempdb until that ends.
func (s *stage) create(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx, s.made)
	return err
}

// add stages rows, whose values are nil, a string, or, for a column of bytes, a []byte. No other statement runs on the
// connection until flush, or an error, ends the bulk copy. A *engine.RowError counts from the first row staged since
// the last flush.
func (s *stage) add(ctx context.Context, rows int, value func(row, column int) any) error {
	return s.conn.Raw(func(raw any) error {
		if s.bulk == nil {
			conn, ok := raw.(*mssql.Conn)
			if !ok {
				return fmt.Errorf("the driver handed over a %T", raw)
			}
			s.bulk = conn.CreateBulkContext(ctx, stageTable, s.names)
			s.bulk.Options = mssql.BulkOptions{KeepNulls: true, Tablock: true}
		}
		values := make([]any, len(s.names))
		for row := range rows {
			s.rows++
			values[0] = int64(s.rows)
			for i, c := range s.columns {
				v, err := c.fit(value(row, i))
				if err != nil {
					// The bulk copy is ended, so that the connection can take the next statement.
					_ = s.done()
					return &engine.RowError{Row: uint64(s.rows), Err: fmt.Errorf("%s: %w", c.name, err)}
				}
				values[i+1] = v
				switch v := v.(type) {
				case string:
					s.bytes += len(v)
				case []byte:
					s.bytes += len(v)
				}
			}
			if err := s.bulk.AddRow(values); err != nil {
				return err
			}
		}
		return nil
	})
}

// fit is v as it is staged. Blanks at the ends of text too long to stage are left out: a column whose values are that
// short fills a text with them, or reads none of them, and one that would cut them refuses the text in kept.
func (c *stagedColumn) fit(v any) (any, error) {
	text, ok := v.(string)
	if !ok {
		return v, nil
	}
	if c.kept != nil {
		if err := c.kept(text); err != nil {
			return nil, err
		}
	}
	if !c.limited || len(text) <= stagedText || utf16Length(text) <= stagedText {
		return v, nil
	}
	short := strings.TrimRight(text, " ")
	if !c.chars {
		short = strings.TrimLeft(short, " ")
	}
	if utf16Length(short) > stagedText {
		return nil, fmt.Errorf("its %d characters are more than the column holds", utf8.RuneCountInString(text))
	}
	return short, nil
}

func (s *stage) done() error {
	if s.bulk == nil {
		return nil
	}
	_, err := s.bulk.Done()
	s.bulk = nil
	return err
}

// flush moves the rows staged into their table.
func (s *stage) flush(ctx context.Context) error {
	if s.bulk == nil {
		return nil
	}
	if err := s.conn.Raw(func(any) error { return s.done() }); err != nil {
		return err
	}
	if s.judge != "" {
		var row uint64
		var column int
		switch err := s.conn.QueryRowContext(ctx, s.judge).Scan(&row, &column); err {
		case sql.ErrNoRows:
		case nil:
			return &engine.RowError{Row: row, Err: fmt.Errorf("%s: its code page lacks a character of the text", s.columns[column].name)}
		default:
			return err
		}
	}
	// A TRUNCATE would hold up who reads tempdb's partitions or names until the transaction ends.
	for _, statement := range []string{s.move, "DELETE FROM " + stageTable + " WITH (TABLOCK)"} {
		if _, err := s.conn.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	s.rows, s.bytes = 0, 0
	return nil
}

func (s *stage) drop(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx, "DROP TABLE "+stageTable)
	return err
}

// importStage is an import's stage.
type importStage struct{ *stage }

func (s importStage) Takes(rows int, refused bool) bool {
	return s.judge != "" || !refused && rows >= stageFrom
}

func (s importStage) Insert(ctx context.Context, rows []*dbselectv1.Row) error {
	err := s.add(ctx, len(rows), func(row, column int) any { return engine.Arg(rows[row].GetCells()[column]) })
	if err == nil {
		err = s.flush(ctx)
	}
	if err != nil {
		// The savepoint takes back what was staged.
		s.rows, s.bytes = 0, 0
	}
	return err
}

func (s importStage) Drop() {
	ctx, cancel := context.WithTimeout(context.Background(), dropWait)
	defer cancel()
	// The pool's reset of the connection drops what this could not.
	_ = s.drop(ctx)
}

// stagedLoad is a load of a table the bulk copy does not take.
type stagedLoad struct {
	conn  *sqldb.DataConn
	stage *stage
	// most is how many rows are staged before they are moved, and moved how many were.
	most  int
	moved uint64
}

var (
	_ engine.BulkLoad = (*stagedLoad)(nil)
	_ engine.RowLoad  = (*stagedLoad)(nil)
)

// newStagedLoad is nil where the table cannot be staged.
func newStagedLoad(ctx context.Context, conn *sqldb.DataConn, rel string, columns []engine.DataColumn, most int) (*stagedLoad, error) {
	types, err := readColumnTypes(ctx, conn.Conn(), rel)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.Name
	}
	raw := func(i int) bool { return columns[i].Type.Kind == engine.KindBytes }
	s := newStage(conn.Conn(), sqldb.Writes(dataDialect.Dialect, columns), rel, names, types, raw, true)
	if s == nil {
		return nil, nil
	}
	if err := s.create(ctx); err != nil {
		return nil, err
	}
	return &stagedLoad{conn: conn, stage: s, most: most}, nil
}

func (l *stagedLoad) Load(ctx context.Context, rows [][][]byte) error {
	columns := l.stage.columns
	for len(rows) > 0 {
		batch := rows[:min(len(rows), l.most-l.stage.rows)]
		rows = rows[len(batch):]
		err := l.stage.add(ctx, len(batch), func(row, column int) any {
			v := batch[row][column]
			switch {
			case v == nil:
				return nil
			case columns[column].raw:
				return v
			}
			return string(v)
		})
		if err != nil {
			return l.at(err)
		}
		if l.stage.rows >= l.most || l.stage.bytes >= stageBytes {
			if err := l.flush(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *stagedLoad) flush(ctx context.Context) error {
	rows := uint64(l.stage.rows)
	if err := l.stage.flush(ctx); err != nil {
		return l.at(err)
	}
	l.moved += rows
	return nil
}

// at counts a refused row from the load's first.
func (l *stagedLoad) at(err error) error {
	if refused, ok := err.(*engine.RowError); ok {
		return &engine.RowError{Row: l.moved + refused.Row, Err: refused.Err}
	}
	return err
}

func (l *stagedLoad) End(ctx context.Context) error {
	if err := l.flush(ctx); err != nil {
		return err
	}
	return l.stage.drop(ctx)
}

func (*stagedLoad) Stop() {}

func (l *stagedLoad) Commit(ctx context.Context) error {
	if l.conn == nil {
		return errLoadEnded
	}
	if err := l.End(ctx); err != nil {
		return err
	}
	conn := l.conn
	l.conn = nil
	return conn.Commit(ctx)
}

func (l *stagedLoad) Rollback() {
	if l.conn != nil {
		l.conn.Rollback()
		l.conn = nil
	}
}
