package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestCommits(t *testing.T) {
	const nothing, itself, may, is = engine.CommitsNothing, engine.CommitsItself, engine.MayCommit, engine.IsCommit
	type in struct{ idle, open, failed engine.Commits }
	for sql, want := range map[string]in{
		"COMMIT":                             {nothing, is, nothing},
		"/* c */ commit work":                {nothing, is, nothing},
		"END TRANSACTION":                    {nothing, is, nothing},
		"PREPARE TRANSACTION 'x'":            {nothing, is, nothing},
		"PREPARE p AS SELECT 1":              {itself, nothing, nothing},
		"COMMIT PREPARED 'x'":                {is, is, is},
		"ROLLBACK":                           {nothing, nothing, nothing},
		"SELECT 'COMMIT'":                    {nothing, nothing, nothing},
		"INSERT INTO t VALUES (1)":           {itself, nothing, nothing},
		"WITH d AS (DELETE FROM t) SELECT 1": {itself, nothing, nothing},
		"VACUUM t":                           {itself, nothing, nothing},
		"CREATE TABLE t (i INT)":             {itself, nothing, nothing},
		"CALL p()":                           {may, nothing, nothing},
		"DO $$ BEGIN COMMIT; END $$":         {may, nothing, nothing},
		"-- a comment":                       {nothing, nothing, nothing},
	} {
		for status, want := range map[byte]engine.Commits{'I': want.idle, 'T': want.open, 'E': want.failed} {
			if got := (&DB{}).commits(sql, sqlsplit.PostgreSQL, status); got != want {
				t.Errorf("%s in %c: %d, want %d", sql, status, got, want)
			}
		}
	}
	for sql, want := range map[string]engine.Commits{
		"RELEASE SAVEPOINT cockroach_restart": is,
		"RELEASE SAVEPOINT s":                 nothing,
		"CREATE TABLE t (i INT)":              may,
		"INSERT INTO t VALUES (1)":            nothing,
	} {
		if got := (&DB{cockroach: true}).commits(sql, sqlsplit.PostgreSQL, 'T'); got != want {
			t.Errorf("%s on CockroachDB: %d, want %d", sql, got, want)
		}
	}
}
