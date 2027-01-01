package sqlserver

import (
	"errors"

	mssql "github.com/microsoft/go-mssqldb"
)

const (
	deadlockVictim = 1205
	// mostReads is how often a read is run before its deadlock is reported.
	mostReads = 5
)

// again runs a read that is in no transaction. SQL Server picks a read of its catalog as the victim of a deadlock with
// other sessions' changes to the schema, asking that it be run again.
func again[T any](read func() (T, error)) (T, error) {
	out, err := read()
	for reads := 1; deadlocked(err) && reads < mostReads; reads++ {
		out, err = read()
	}
	return out, err
}

func deadlocked(err error) bool {
	var refused mssql.Error
	return errors.As(err, &refused) && refused.Number == deadlockVictim
}
