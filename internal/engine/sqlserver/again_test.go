package sqlserver

import (
	"errors"
	"fmt"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
)

func TestAgain(t *testing.T) {
	victim := fmt.Errorf("failed to list relations: %w", mssql.Error{Number: deadlockVictim})
	other := errors.New("refused")
	tests := map[string]struct {
		fails []error
		reads int
		err   error
	}{
		"no deadlock":        {reads: 1},
		"a victim twice":     {fails: []error{victim, victim}, reads: 3},
		"a victim each time": {fails: []error{victim, victim, victim, victim, victim, victim}, reads: mostReads, err: victim},
		"another error":      {fails: []error{other}, reads: 1, err: other},
		"another error then": {fails: []error{victim, other}, reads: 2, err: other},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			reads := 0
			got, err := again(func() (int, error) {
				reads++
				if reads <= len(tt.fails) {
					return 0, tt.fails[reads-1]
				}
				return reads, nil
			})
			if reads != tt.reads || !errors.Is(err, tt.err) || err == nil && got != reads {
				t.Errorf("got %d after %d reads, %v, want %d reads, %v", got, reads, err, tt.reads, tt.err)
			}
		})
	}
}
