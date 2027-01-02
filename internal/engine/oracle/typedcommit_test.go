package oracle

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestCommitsIn(t *testing.T) {
	const nothing, itself, may, is = engine.CommitsNothing, engine.CommitsItself, engine.MayCommit, engine.IsCommit
	for sql, want := range map[string][2]engine.Commits{
		// In a query tab, and in a call's own session.
		"COMMIT":                               {is, is},
		"commit work":                          {is, is},
		"INSERT INTO t VALUES (1)":             {nothing, itself},
		"SELECT 'COMMIT' FROM dual":            {nothing, nothing},
		"ROLLBACK TO s":                        {nothing, nothing},
		"ALTER SESSION SET nls_language = 'X'": {nothing, nothing},
		"ALTER TABLE t ADD (i NUMBER)":         {may, may},
		"CREATE TABLE t (i NUMBER)":            {may, may},
		"BEGIN NULL; END;":                     {may, may},
		"DECLARE n NUMBER; BEGIN COMMIT; END;": {may, may},
		"CALL p()":                             {may, may},
	} {
		for i, holds := range []bool{true, false} {
			if got := commitsIn(sql, sqlsplit.Oracle, holds); got != want[i] {
				t.Errorf("%s, holds %t: %d, want %d", sql, holds, got, want[i])
			}
		}
	}
}
