package mysql

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestAlterKeeps reads each column back as SHOW CREATE TABLE declares it.
func TestAlterKeeps(t *testing.T) {
	for name, server := range map[string]struct {
		env     string
		mariaDB bool
	}{
		"MySQL": {env: "DBSELECT_TEST_MYSQL_URL"}, "MySQL 8.0": {env: "DBSELECT_TEST_MYSQL80_URL"},
		"MariaDB": {env: "DBSELECT_TEST_MARIADB_URL", mariaDB: true}, "MariaDB 11.4": {env: "DBSELECT_TEST_MARIADB114_URL", mariaDB: true},
		"MariaDB 10.11": {env: "DBSELECT_TEST_MARIADB1011_URL", mariaDB: true}, "MariaDB 10.6": {env: "DBSELECT_TEST_MARIADB106_URL", mariaDB: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testAlterKeeps(t, open(t, server.env, false), server.mariaDB)
		})
	}
}

func testAlterKeeps(t *testing.T, db *DB, mariaDB bool) {
	var whole engine.DB = &MySQL{DB: db}
	setup := []string{
		"DROP TABLE IF EXISTS kept",
		`CREATE TABLE kept (id INT PRIMARY KEY, code VARCHAR(20) CHARACTER SET latin1 COLLATE latin1_bin NOT NULL DEFAULT 'x' COMMENT 'a code',
			seen TIMESTAMP NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP COMMENT 'when', hidden INT DEFAULT (1 + 2) INVISIBLE,
			total INT GENERATED ALWAYS AS (id + 1) STORED COMMENT 'one more') DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_bin`,
	}
	t.Cleanup(func() { et.Exec(t, whole, "DROP TABLE IF EXISTS kept") })
	read := func(t *testing.T, column string) string {
		t.Helper()
		var table, declared string
		if err := db.db.QueryRowContext(t.Context(), "SHOW CREATE TABLE kept").Scan(&table, &declared); err != nil {
			t.Fatal(err)
		}
		definition, _ := columnDefinition(declared, column)
		// MariaDB's versions write these two their own ways.
		return strings.NewReplacer("x'78'", "'x'", "INVISIBLE DEFAULT (1 + 2)", "DEFAULT (1 + 2) INVISIBLE").Replace(definition)
	}
	change := func(changes ...*dbselectv1.TableChange) []*dbselectv1.TableChange { return changes }
	expression, hidden, seen, big, generated := "((1 + 2))", "/*!80023 INVISIBLE */", "CURRENT_TIMESTAMP", "bigint", "((`id` + 1))"
	zero := "'2020-01-01 00:00:00'"
	if mariaDB {
		expression, hidden, seen, big, generated = "(1 + 2)", "INVISIBLE", "current_timestamp()", "bigint(20)", "(`id` + 1)"
	}
	tests := map[string]et.Kept{
		"a longer type": {Column: "code", Changes: change(et.Retype("code", "varchar(40)")),
			Want: "varchar(40) CHARACTER SET latin1 COLLATE latin1_bin NOT NULL DEFAULT 'x' COMMENT 'a code'", Shows: "varchar(40) CHARACTER SET latin1 COLLATE latin1_bin NOT NULL"},
		"whether it takes NULL": {Column: "code", Changes: change(et.SetNullable("code", true)),
			Want: "varchar(20) CHARACTER SET latin1 COLLATE latin1_bin DEFAULT 'x' COMMENT 'a code'"},
		"a type that is not text": {Column: "code", Changes: change(et.Retype("code", "varbinary(40)")), Want: "varbinary(40) NOT NULL DEFAULT 'x' COMMENT 'a code'"},
		"a new default":           {Column: "seen", Changes: change(et.SetDefault("seen", zero)), Want: "timestamp NULL DEFAULT " + zero + " ON UPDATE " + seen + " COMMENT 'when'"},
		"a type and a default":    {Column: "seen", Changes: change(et.Retype("seen", "timestamp"), et.SetDefault("seen", zero)), Want: "timestamp NULL DEFAULT " + zero + " ON UPDATE " + seen + " COMMENT 'when'"},
		"an invisible column":     {Column: "hidden", Changes: change(et.Retype("hidden", "bigint")), Want: big + " DEFAULT " + expression + " " + hidden},
		"a generated column":      {Column: "total", Changes: change(et.Retype("total", "bigint")), Want: big + " GENERATED ALWAYS AS " + generated + " STORED COMMENT 'one more'"},
	}
	if mariaDB {
		tests["no default"] = et.Kept{Column: "seen", Changes: change(et.SetDefault("seen", "")), Want: "timestamp NULL DEFAULT NULL ON UPDATE " + seen + " COMMENT 'when'"}
	} else {
		tests["no default"] = et.Kept{Column: "seen", Changes: change(et.SetDefault("seen", "")), Want: "timestamp NULL ON UPDATE " + seen + " COMMENT 'when'"}
		tests["a generated column that takes no NULL"] = et.Kept{Column: "total", Changes: change(et.SetNullable("total", false)),
			Want: "int GENERATED ALWAYS AS " + generated + " STORED NOT NULL COMMENT 'one more'"}
	}
	et.Keeps(t, whole, "dbselect", "kept", setup, read, tests)
}
