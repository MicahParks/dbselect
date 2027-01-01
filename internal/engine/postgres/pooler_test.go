package postgres

import (
	"cmp"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestPooled(t *testing.T) {
	escapes := sqlsplit.PostgreSQL
	escapes.BackslashEscapes = true
	tests := map[string]struct {
		sql           string
		syntax        sqlsplit.Syntax
		inTransaction bool
		refused       bool
	}{
		"a SET":                         {sql: "SET search_path = pg_catalog", refused: true},
		"a SET in a transaction":        {sql: "set search_path = pg_catalog", inTransaction: true, refused: true},
		"SET SESSION":                   {sql: "SET SESSION statement_timeout = 0", refused: true},
		"SET ROLE":                      {sql: "SET ROLE reader", refused: true},
		"SET SESSION CHARACTERISTICS":   {sql: "SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY", refused: true},
		"a RESET":                       {sql: "RESET ALL", refused: true},
		"SET LOCAL":                     {sql: "SET LOCAL search_path = pg_catalog", inTransaction: true},
		"SET TRANSACTION":               {sql: "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE", inTransaction: true},
		"SET CONSTRAINTS":               {sql: "SET CONSTRAINTS ALL DEFERRED", inTransaction: true},
		"a SET after a comment":         {sql: "/* SELECT */ -- note\nSET x = 1", refused: true},
		"LISTEN":                        {sql: "LISTEN jobs", refused: true},
		"UNLISTEN":                      {sql: "UNLISTEN *", refused: true},
		"NOTIFY":                        {sql: "NOTIFY jobs, 'done'"},
		"PREPARE":                       {sql: "PREPARE q AS SELECT 1", refused: true},
		"DEALLOCATE":                    {sql: "DEALLOCATE ALL", refused: true},
		"PREPARE TRANSACTION":           {sql: "PREPARE TRANSACTION 'two'", inTransaction: true},
		"DISCARD":                       {sql: "DISCARD ALL", refused: true},
		"a cursor WITH HOLD":            {sql: "DECLARE c CURSOR WITH HOLD FOR SELECT 1", inTransaction: true, refused: true},
		"a cursor":                      {sql: "DECLARE c CURSOR FOR SELECT 1", inTransaction: true},
		"a session's advisory lock":     {sql: "SELECT pg_advisory_lock(1)", refused: true},
		"one qualified":                 {sql: "SELECT pg_catalog.PG_TRY_ADVISORY_LOCK (1, 2)", refused: true},
		"one released":                  {sql: "SELECT pg_advisory_unlock_all()", refused: true},
		"a transaction's advisory lock": {sql: "SELECT pg_advisory_xact_lock(1)", inTransaction: true},
		"a lock's name in a string":     {sql: "SELECT 'pg_advisory_lock(1)'"},
		"one past a string that a backslash goes on in": {sql: `SELECT 'it\'s', pg_advisory_lock(1) -- '`, syntax: escapes, refused: true},
		"one in such a string":                          {sql: `SELECT 'it\'s pg_advisory_lock(1)'`, syntax: escapes},
		"a temporary table":                             {sql: "CREATE TEMP TABLE t (id int)", refused: true},
		"one ON COMMIT DROP outside":                    {sql: "CREATE TEMP TABLE t (id int) ON COMMIT DROP", refused: true},
		"one in a transaction":                          {sql: "CREATE TEMPORARY TABLE t (id int)", inTransaction: true, refused: true},
		"one ON COMMIT DELETE ROWS":                     {sql: "CREATE TEMP TABLE t (id int) ON COMMIT DELETE ROWS", inTransaction: true, refused: true},
		"one ON COMMIT DROP in a transaction":           {sql: "CREATE GLOBAL TEMPORARY TABLE t (id int) ON COMMIT DROP", inTransaction: true},
		"a temporary view":                              {sql: "CREATE OR REPLACE TEMP VIEW v AS SELECT 1", inTransaction: true, refused: true},
		"a temporary sequence":                          {sql: "CREATE TEMP SEQUENCE s", refused: true},
		"SELECT INTO TEMP":                              {sql: "SELECT 1 AS n INTO TEMP t", refused: true},
		"a table named temp":                            {sql: "CREATE TABLE temp (id int)"},
		"an insert into it":                             {sql: "INSERT INTO temp VALUES (1)"},
		"a function's body that sets":                   {sql: "CREATE FUNCTION f() RETURNS void AS $$ SET x = 1 $$ LANGUAGE sql"},
		"a read":                                        {sql: "SELECT * FROM people WHERE name = 'SET'"},
		"an update that names a column set":             {sql: "UPDATE t SET reset = 1"},
		"an ALTER ROLE that sets a role's value":        {sql: "ALTER ROLE reader SET search_path = app"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := pooled(tt.sql, cmp.Or(tt.syntax, sqlsplit.PostgreSQL), tt.inTransaction)
			if (got != nil) != tt.refused {
				t.Fatalf("refused = %v, want %v", got, tt.refused)
			}
			if got != nil && (got.message == "" || got.hint == "") {
				t.Errorf("refusal = %+v", got)
			}
		})
	}
}
