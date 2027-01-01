package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"slices"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// oneRow is a connection whose every query gives one row, of bytes in memory that it writes over once the rows close.
type oneRow struct {
	driver.Conn
	row  []driver.Value
	read bool
}

func (o *oneRow) Connect(context.Context) (driver.Conn, error) { return &oneRow{row: o.row}, nil }
func (o *oneRow) Driver() driver.Driver                        { return nil }

func (o *oneRow) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return o, nil
}

func (o *oneRow) Columns() []string { return make([]string, len(o.row)) }

func (o *oneRow) Next(dest []driver.Value) error {
	if o.read {
		return io.EOF
	}
	o.read = true
	copy(dest, o.row)
	return nil
}

func (o *oneRow) Close() error {
	for _, v := range o.row {
		if b, ok := v.([]byte); ok {
			copy(b, "XXXXXXXX")
		}
	}
	return nil
}

func rowOf(t *testing.T, ctx context.Context, format func(any, *sql.ColumnType) string, values ...driver.Value) []*dbselectv1.Cell {
	t.Helper()
	db := sql.OpenDB(&oneRow{row: values})
	defer func() { _ = db.Close() }()
	r := &Runner{kit: Kit{Format: format, Column: func(*sql.ColumnType) *dbselectv1.ResultColumn { return &dbselectv1.ResultColumn{} }}}
	rows, err := db.QueryContext(ctx, "SELECT")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	reader, err := r.reader(rows)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	row, err := reader.row(rows)
	if err != nil {
		t.Fatal(err)
	}
	return row.GetCells()
}

// TestReaderOfCanceled stops a query while its row is read: the row is read as it was sent.
func TestReaderOfCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	format := func(v any, _ *sql.ColumnType) string {
		if b, ok := v.([]byte); ok {
			return string(b)
		}
		cancel()
		// The rows close meanwhile where nothing holds them.
		time.Sleep(50 * time.Millisecond)
		return "1"
	}
	if got := rowOf(t, ctx, format, int64(1), []byte("as sent")); got[1].GetText() != "as sent" {
		t.Errorf("%q", got[1].GetText())
	}
}

// TestReaderOfKinds reads values that share the memory they are written in, the first of them empty.
func TestReaderOfKinds(t *testing.T) {
	var got []string
	for _, c := range rowOf(t, t.Context(), nil, "", "some text", int64(-12), 1.5, []byte("bytes"), "x") {
		if c.GetIsNull() {
			t.Error("a value is NULL")
		}
		got = append(got, c.GetText())
	}
	if want := []string{"", "some text", "-12", "1.5", "bytes", "x"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestReaderOfNull(t *testing.T) {
	for name, format := range map[string]func(any, *sql.ColumnType) string{
		"a driver of text": nil,
		"another driver":   func(v any, _ *sql.ColumnType) string { return string(v.([]byte)) },
	} {
		t.Run(name, func(t *testing.T) {
			got := rowOf(t, t.Context(), format, nil, []byte(nil), []byte{}, []byte{0xff})
			if !got[0].GetIsNull() || !got[1].GetIsNull() || got[2].GetIsNull() || got[2].GetText() != "" || got[3].GetText() != `\xff` {
				t.Errorf("%v", got)
			}
		})
	}
}
