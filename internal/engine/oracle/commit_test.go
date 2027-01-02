package oracle

import (
	"errors"
	"testing"

	"github.com/sijms/go-ora/v3/network"
)

func TestSessionEnded(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a duplicate":              {&network.OracleError{ErrCode: 1}, false},
		"a deferred constraint":    {&network.OracleError{ErrCode: 2091}, false},
		"a stopped statement":      {&network.OracleError{ErrCode: 1013}, false},
		"a killed session":         {&network.OracleError{ErrCode: 28}, true},
		"an end of the connection": {&network.OracleError{ErrCode: 3113}, true},
		"a transaction in doubt":   {&network.OracleError{ErrCode: 2054}, true},
		"another error":            {errors.New("EOF"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := sessionEnded(c.err); got != c.want {
				t.Errorf("%v, want %v", got, c.want)
			}
		})
	}
}
