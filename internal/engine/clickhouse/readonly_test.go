package clickhouse

import "testing"

func TestMayRead(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT 1":                                   true,
		"(SELECT 1) UNION ALL (SELECT 2)":            true,
		"-- a\n/* b */ select n from t":              true,
		"WITH 1 AS x SELECT x":                       true,
		"FROM t SELECT n":                            true,
		"SHOW TABLES":                                true,
		"DESCRIBE TABLE t":                           true,
		"EXPLAIN PIPELINE SELECT 1":                  true,
		"EXISTS TABLE t":                             true,
		"CHECK TABLE t":                              true,
		"SELECT 'INSERT', `insert` FROM t -- INSERT": true,
		"": false,
		"INSERT INTO FUNCTION file('a.csv', 'CSV', 'n Int32') SELECT 1":             false,
		"WITH 1 AS x INSERT INTO FUNCTION file('a.csv', 'CSV', 'n Int32') SELECT x": false,
		"EXPLAIN PIPELINE INSERT INTO FUNCTION file('a.csv', 'CSV') SELECT 1":       false,
		"// SELECT\nINSERT INTO FUNCTION null('n Int32') SELECT 1":                  false,
		"SELECT $a$ ' $a$ INSERT INTO FUNCTION null('n Int32') SELECT 1 -- '":       false,
		"BACKUP TABLE t TO File('a')":                                               false,
		"RESTORE TABLE t AS u FROM File('a')":                                       false,
		"KILL QUERY WHERE 1":                                                        false,
		"CREATE TEMPORARY TABLE u (n Int32)":                                        false,
		"SET max_threads = 1":                                                       false,
		"SYSTEM FLUSH LOGS":                                                         false,
	} {
		if err := mayRead(sql); (err == nil) != want {
			t.Errorf("mayRead(%q) = %v", sql, err)
		}
	}
}
