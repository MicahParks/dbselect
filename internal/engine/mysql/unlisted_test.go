package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// grantTables answers each read by the next of its errors, and by no row where that is nil.
type grantTables struct {
	driver.Conn
	errs []error
}

func (g *grantTables) Connect(context.Context) (driver.Conn, error) { return g, nil }
func (g *grantTables) Driver() driver.Driver                        { return nil }
func (g *grantTables) Close() error                                 { return nil }

func (g *grantTables) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	err := g.errs[0]
	g.errs = g.errs[1:]
	return noRows{}, err
}

type noRows struct{}

func (noRows) Columns() []string         { return []string{"Db"} }
func (noRows) Close() error              { return nil }
func (noRows) Next([]driver.Value) error { return io.EOF }

func TestUnlistedWritesUnread(t *testing.T) {
	refused := &mysql.MySQLError{Number: tablePrivilege}
	for name, c := range map[string]struct {
		errs   []error
		unread bool
	}{
		"read":                        {errs: []error{nil, nil, nil, nil}},
		"refused":                     {errs: []error{nil, refused, refused, refused}},
		"failed":                      {errs: []error{nil, errors.New("cut"), nil, nil}, unread: true},
		"failed once one was refused": {errs: []error{nil, refused, errors.New("cut"), nil}, unread: true},
	} {
		t.Run(name, func(t *testing.T) {
			db := sql.OpenDB(&grantTables{errs: c.errs})
			t.Cleanup(func() { _ = db.Close() })
			conn, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if why := unlistedWrites(t.Context(), conn, nil, &looked{}); (why != "") != c.unread {
				t.Errorf("said %q, want a refusal: %t", why, c.unread)
			}
		})
	}
}
