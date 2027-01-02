package mysql

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestSessionEnded(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a duplicate":               {&mysql.MySQLError{Number: 1062}, false},
		"a deadlock":                {&mysql.MySQLError{Number: 1213}, false},
		"a stopped statement":       {&mysql.MySQLError{Number: 1317}, false},
		"a shutdown":                {&mysql.MySQLError{Number: 1053}, true},
		"MaxScale's killed session": {&mysql.MySQLError{Number: 1927}, true},
		"ProxySQL's lost server":    {&mysql.MySQLError{Number: 2013}, true},
		"ProxySQL's own":            {&mysql.MySQLError{Number: 9001}, true},
		"Vitess's unknown":          {&mysql.MySQLError{Number: 1105}, true},
		"TiDB's undetermined":       {&mysql.MySQLError{Number: 8501}, true},
		"TiDB's conflict":           {&mysql.MySQLError{Number: 9007}, false},
		"another error":             {errors.New("EOF"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := sessionEnded(c.err); got != c.want {
				t.Errorf("%v, want %v", got, c.want)
			}
		})
	}
}

func TestUnmade(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a statement the server stopped":       {cause(ctx, &mysql.MySQLError{Number: 1317}), true},
		"one whose connection was closed":      {cause(ctx, mysql.ErrInvalidConn), false},
		"one whose server shut down":           {cause(ctx, &mysql.MySQLError{Number: 1053}), false},
		"one that had no connection to run on": {driver.ErrBadConn, true},
		"one whose connection was lost":        {mysql.ErrInvalidConn, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := unmade(c.err); got != c.want {
				t.Errorf("%v: %v, want %v", c.err, got, c.want)
			}
		})
	}
}
