package sqlserver

import (
	"errors"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
)

func TestSessionEnded(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a duplicate":             {mssql.Error{Number: 2627, Class: 14}, false},
		"a deadlock":              {mssql.Error{Number: 1205, Class: 13}, false},
		"a killed session":        {mssql.Error{Number: 596, Class: 21}, true},
		"a shutdown":              {mssql.Error{Number: 6005, Class: 14}, true},
		"a fault":                 {mssql.ServerError{}, true},
		"Azure's moving database": {mssql.Error{Number: 40613, Class: 17}, true},
		"another error":           {errors.New("EOF"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := sessionEnded(c.err); got != c.want {
				t.Errorf("%v, want %v", got, c.want)
			}
		})
	}
}
