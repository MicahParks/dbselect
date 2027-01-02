package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestCommitsIn(t *testing.T) {
	const nothing, itself, may, is = engine.CommitsNothing, engine.CommitsItself, engine.MayCommit, engine.IsCommit
	for sql, want := range map[string][2]engine.Commits{
		// Without a transaction, and in one.
		"COMMIT": {nothing, is},
		"commit tran [a name] WITH (DELAYED_DURABILITY = ON)": {nothing, is},
		"COMMIT TRANSACTION named":                            {nothing, is},
		"COMMIT WORK;":                                        {nothing, is},
		"COMMIT; SELECT 1":                                    {may, may},
		"COMMIT TRAN SELECT 1":                                {may, may},
		"INSERT INTO t VALUES (1)":                            {itself, nothing},
		"WITH c AS (SELECT 1 AS i) DELETE FROM c":             {itself, nothing},
		"INSERT INTO t VALUES (1) INSERT INTO t VALUES (2)":   {may, nothing},
		"UPDATE t SET i = 1 DROP TABLE u":                     {may, nothing},
		"CREATE TABLE t (i INT)":                              {may, nothing},
		"EXEC p":                                              {may, may},
		"p 1":                                                 {may, may},
		"INSERT INTO t EXEC p":                                {may, may},
		"ROLLBACK INSERT INTO t VALUES (1)":                   {may, may},
		"ROLLBACK":                                            {nothing, nothing},
		"BEGIN TRAN INSERT INTO t VALUES (1)":                 {nothing, nothing},
		"BEGIN TRAN INSERT INTO t VALUES (1) COMMIT":          {may, may},
		"BEGIN TRY INSERT INTO t VALUES (1) END TRY BEGIN CATCH END CATCH": {may, nothing},
		"SELECT 'COMMIT'": {nothing, nothing},
		"-- a comment":    {nothing, nothing},
	} {
		for i, open := range []bool{false, true} {
			if got := commitsIn(sql, sqlsplit.TSQL, open); got != want[i] {
				t.Errorf("%s, open %t: %d, want %d", sql, open, got, want[i])
			}
		}
	}
}
