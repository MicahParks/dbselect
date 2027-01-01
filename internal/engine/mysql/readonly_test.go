package mysql

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestMayRead(t *testing.T) {
	for name, tt := range map[string]struct {
		sql  string
		want error
	}{
		"a select":                       {sql: "SELECT * FROM o"},
		"a select in parentheses":        {sql: "(SELECT 1) UNION (SELECT 2)"},
		"after a comment":                {sql: "/* why */ -- how\nSELECT 1"},
		"a common table expression":      {sql: "WITH a AS (SELECT 1) SELECT * FROM a"},
		"a listing":                      {sql: "SHOW TABLES"},
		"a description":                  {sql: "DESCRIBE o"},
		"a plan":                         {sql: "EXPLAIN SELECT 1"},
		"a measured plan":                {sql: "ANALYZE FORMAT=JSON SELECT 1"},
		"a procedure":                    {sql: "CALL report()"},
		"INTO in a string":               {sql: "SELECT 'INTO', `into` FROM o"},
		"a write":                        {sql: "DELETE FROM o", want: errNotRead},
		"a setting for one statement":    {sql: "SET STATEMENT tx_read_only=0 FOR DELETE FROM o", want: errNotRead},
		"a statement in a string":        {sql: "EXECUTE IMMEDIATE 'DELETE FROM o'", want: errNotRead},
		"a program":                      {sql: "BEGIN NOT ATOMIC DELETE FROM o; END", want: errNotRead},
		"a program's IF":                 {sql: "IF 1 THEN DELETE FROM o; END IF", want: errNotRead},
		"a program labeled HELP":         {sql: "HELP: LOOP DELETE FROM o; END LOOP", want: errNotRead},
		"a program labeled in backticks": {sql: "`SELECT`: LOOP DELETE FROM o; END LOOP", want: errNotRead},
		"a prepared statement":           {sql: "PREPARE s FROM 'DELETE FROM o'", want: errNotRead},
		"a setting":                      {sql: "SET GLOBAL read_only = 0", want: errNotRead},
		"another session's end":          {sql: "KILL 1", want: errNotRead},
		"a table analyzed":               {sql: "ANALYZE TABLE o", want: errNotRead},
		"a measured write":               {sql: "ANALYZE DELETE FROM o", want: errNotRead},
		"a measured write, formatted":    {sql: "ANALYZE FORMAT=JSON DELETE FROM o", want: errNotRead},
		"a plan's measured write":        {sql: "EXPLAIN ANALYZE DELETE FROM o", want: errNotRead},
		"one in a format":                {sql: "EXPLAIN ANALYZE FORMAT='brief' DELETE FROM o", want: errNotRead},
		"one of a format's name":         {sql: "DESC ANALYZE FORMAT = JSON UPDATE o SET id = 1", want: errNotRead},
		"an insert, its name quoted":     {sql: "EXPLAIN ANALYZE FORMAT='brief' INSERT `o` SELECT 1", want: errNotRead},
		"a replace for a schema":         {sql: "EXPLAIN ANALYZE FOR SCHEMA `s` REPLACE `o` VALUES (1)", want: errNotRead},
		"one of a common table":          {sql: "EXPLAIN ANALYZE WITH a AS (SELECT 1) DELETE FROM o", want: errWrites},
		"a write of a common table":      {sql: "WITH a AS (SELECT 1) DELETE FROM o", want: errWrites},
		"an update of a common table":    {sql: "WITH a AS (SELECT 1 b) UPDATE o, a SET o.id = b", want: errWrites},
		"a plan of a write":              {sql: "EXPLAIN DELETE FROM o"},
		"a plan measured":                {sql: "EXPLAIN ANALYZE SELECT 1"},
		"a plan measured, in a format":   {sql: "EXPLAIN ANALYZE FORMAT='brief' SELECT 1"},
		"a plan measured, as a tree":     {sql: "EXPLAIN ANALYZE FORMAT=TREE WITH a AS (SELECT 1) SELECT * FROM a"},
		"a plan measured, in a schema":   {sql: "EXPLAIN ANALYZE FORMAT = TREE FOR SCHEMA `s` (SELECT 1)"},
		"a read that locks":              {sql: "WITH a AS (SELECT 1) SELECT * FROM o FOR UPDATE"},
		"a column named for a write":     {sql: "WITH a AS (SELECT 1) SELECT o.delete, o.update FROM o"},
		"nothing":                        {sql: "/* */", want: errNotRead},
		"a file after a number":          {sql: "SELECT 1e5INTO OUTFILE '/tmp/o'", want: errInto},
		"TiDB's comment":                 {sql: "SELECT 1 /*T! INTO OUTFILE '/tmp/o' */", want: errHidden},
		"TiDB's comment of a feature":    {sql: "SELECT 1 /*T![auto_rand] INTO OUTFILE '/tmp/o' */", want: errHidden},
		"a file":                         {sql: "SELECT * FROM o INTO OUTFILE '/tmp/o'", want: errInto},
		"a file after a query":           {sql: "WITH a AS (SELECT 1) SELECT * FROM a INTO DUMPFILE '/tmp/o'", want: errInto},
		"MySQL's comment":                {sql: "/*! DELETE */ FROM o", want: errHidden},
		"MySQL's comment in a read":      {sql: "SELECT 1 /*!50000 INTO OUTFILE '/tmp/o' */", want: errHidden},
		"MariaDB's comment":              {sql: "/*M! DELETE */ FROM o", want: errHidden},
		"dashes that are no comment":     {sql: "SELECT 1 --1 INTO OUTFILE '/tmp/o'", want: errInto},
	} {
		t.Run(name, func(t *testing.T) {
			if err := mayRead(tt.sql, sqlsplit.MySQL); err != tt.want {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}
