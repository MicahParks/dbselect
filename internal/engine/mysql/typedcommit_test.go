package mysql

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestCommitsIn(t *testing.T) {
	const nothing, itself, may, is = engine.CommitsNothing, engine.CommitsItself, engine.MayCommit, engine.IsCommit
	// held is a session whose autocommit is off and which has written nothing yet.
	type in struct{ idle, open, held engine.Commits }
	for sql, want := range map[string]in{
		"COMMIT":                                {nothing, is, nothing},
		"commit work and chain":                 {nothing, is, nothing},
		"XA COMMIT 'x'":                         {is, is, is},
		"XA PREPARE 'x'":                        {is, is, is},
		"XA END 'x'":                            {nothing, nothing, nothing},
		"INSERT INTO t VALUES (1)":              {itself, nothing, nothing},
		"SELECT 'COMMIT'":                       {nothing, nothing, nothing},
		"ROLLBACK":                              {nothing, nothing, nothing},
		"CREATE TABLE t (i INT)":                {itself, may, itself},
		"CREATE TEMPORARY TABLE t (i INT)":      {itself, nothing, itself},
		"BEGIN":                                 {nothing, may, nothing},
		"LOCK TABLES t WRITE":                   {itself, may, itself},
		"SET autocommit = 1":                    {nothing, may, nothing},
		"SET @@session.autocommit = 1":          {nothing, may, nothing},
		"SET @a = 1":                            {nothing, nothing, nothing},
		"CALL p()":                              {may, may, may},
		"EXECUTE p":                             {may, may, may},
		"BEGIN NOT ATOMIC COMMIT; END":          {may, may, may},
		"INSERT INTO t VALUES (1) /*! , (2) */": {may, may, may},
		"SET STATEMENT max_statement_time=1 FOR COMMIT": {may, may, may},
	} {
		for name, got := range map[string][2]engine.Commits{
			"no transaction": {commitsIn(sql, sqlsplit.MySQL, false, true), want.idle},
			"a transaction":  {commitsIn(sql, sqlsplit.MySQL, true, true), want.open},
			"autocommit off": {commitsIn(sql, sqlsplit.MySQL, false, false), want.held},
		} {
			if got[0] != got[1] {
				t.Errorf("%s in %s: %d, want %d", sql, name, got[0], got[1])
			}
		}
	}
}
