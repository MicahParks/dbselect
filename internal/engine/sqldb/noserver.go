package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
)

// NoServer is a database that refuses every read, so a planner that makes one for a file fails rather than write it
// without what it read.
func NoServer() *sql.DB { return sql.OpenDB(noServer{}) }

type noServer struct{}

func (noServer) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("no database is read for a file")
}

func (noServer) Driver() driver.Driver { return nil }
