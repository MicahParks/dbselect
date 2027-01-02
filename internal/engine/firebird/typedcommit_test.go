package firebird

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestCommitsIn(t *testing.T) {
	const nothing, itself, is = engine.CommitsNothing, engine.CommitsItself, engine.IsCommit
	for sql, want := range map[string][2]engine.Commits{
		// Without a transaction, and in one.
		"COMMIT":                            {nothing, is},
		"commit retain":                     {nothing, is},
		"INSERT INTO t VALUES (1)":          {itself, nothing},
		"EXECUTE BLOCK AS BEGIN END":        {itself, nothing},
		"CREATE TABLE t (i INT)":            {itself, nothing},
		"SELECT 'COMMIT' FROM rdb$database": {nothing, nothing},
		"ROLLBACK":                          {nothing, nothing},
	} {
		for i, held := range []bool{false, true} {
			if got := commitsIn(sql, sqlsplit.Firebird, held); got != want[i] {
				t.Errorf("%s, held %t: %d, want %d", sql, held, got, want[i])
			}
		}
	}
}
