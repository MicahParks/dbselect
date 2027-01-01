package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMigrationClient runs a migration's files in SQL*Plus, whatever their text holds.
func TestMigrationClient(t *testing.T) { eachServer(t, testMigrationClient) }

func testMigrationClient(t *testing.T, s server) {
	url := enginetest.As(t, s.url(), "system", "dbselect-sys")
	// The server's own settings have its tools log in by Kerberos.
	const login = `echo "SQLNET.AUTHENTICATION_SERVICES = (NONE)" > "$dir/sqlnet.ora"
export TNS_ADMIN=$dir PATH=$PATH:$ORACLE_HOME/bin
sqlplus -S -L "$username/$password@//localhost/$service" "@$file" < /dev/null`
	m := enginetest.Migrating{
		DB: enginetest.OpenURL(t, Driver{}, url), Driver: Driver{}, Schema: "DBSELECT_CLIENT", Alike: alike,
		Client: enginetest.Within(t, url, []string{"NLS_LANG=.AL32UTF8"}, login),
		Drop:   []string{"DROP USER {schema} CASCADE"},
		Setup:  []string{"CREATE USER {schema} IDENTIFIED BY dbselect QUOTA UNLIMITED ON USERS"},
	}
	m.Pairs = map[string]enginetest.Pair{
		"lines a client misreads": {
			Old: []string{"CREATE TABLE {schema}.t (id NUMBER(10))"},
			New: []string{
				`CREATE TABLE {schema}.t (id NUMBER(10), "&x;" VARCHAR2(4000) DEFAULT '` + enginetest.Commented() + "')",
				"COMMENT ON TABLE {schema}.t IS '" + enginetest.Commented() + "'",
				"COMMENT ON COLUMN {schema}.t.id IS 'a hyphen -\nat the first line''s end'",
				"CREATE VIEW {schema}.v AS SELECT " + enginetest.Named("id", "go", "delimiter") + " FROM {schema}.t",
				"CREATE PROCEDURE {schema}.p IS\n" + enginetest.Program() + "x VARCHAR2(4000) := '" + enginetest.Commented() + "';\nBEGIN NULL; END;",
				"CREATE PROCEDURE {schema}.plain IS\n------\n  -- a banner -\nBEGIN\n\n  NULL;\nEND;",
				"CREATE PROCEDURE {schema}.lengthy IS\n" + strings.Repeat("-- it's a line\n/*\n#\n*/\n", 2000) + "BEGIN NULL; END;",
			},
		},
	}
	enginetest.MigrationSuite(t, m)

	refused := enginetest.Refusal{
		Migrating: m, Says: "ORA-02299",
		Old: []string{
			"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10))", "INSERT INTO {schema}.t SELECT LEVEL, 1 FROM dual CONNECT BY LEVEL < 3",
			"CREATE TABLE {schema}.gone (id NUMBER(10))",
		},
		New: []string{"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10) UNIQUE, b NUMBER(10))"},
	}
	t.Run("refused half way", refused.Refuse)
	key := refused
	key.Whole, key.Says = true, "do not fit the primary key (A)"
	key.Old = []string{
		"CREATE TABLE {schema}.p (id NUMBER(10) PRIMARY KEY, a NUMBER(10) NOT NULL)", "INSERT INTO {schema}.p SELECT LEVEL, 1 FROM dual CONNECT BY LEVEL < 3",
		"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), CONSTRAINT t_p FOREIGN KEY (id) REFERENCES {schema}.p (id))",
	}
	key.New = []string{
		"CREATE TABLE {schema}.p (id NUMBER(10) NOT NULL, a NUMBER(10) PRIMARY KEY)",
		"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (a))",
	}
	t.Run("a key that the rows refuse", key.Refuse)
	uncompiled := refused
	uncompiled.New = []string{"CREATE TABLE {schema}.t (id NUMBER(10), b NUMBER(10))", "CREATE PROCEDURE {schema}.p IS works VARCHAR2(9) := 'é'; BEGIN NULL; END;"}
	uncompiled.Says = "did not compile, such as PROCEDURE"
	uncompiled.Break = func(up string) string { return strings.Replace(up, "BEGIN NULL; END;", "BEGIN missing; END;", 1) }
	t.Run("a program that does not compile", uncompiled.Refuse)
	misread := uncompiled
	misread.Whole, misread.Break = true, nil
	misread.Client = enginetest.Within(t, url, []string{"NLS_LANG=.WE8MSWIN1252"}, login)
	misread.Says = "set NLS_LANG to .AL32UTF8"
	t.Run("read in another character set", misread.Refuse)
}
