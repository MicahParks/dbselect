package postgres

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const columnKeptSQL = `
SELECT pg_catalog.format_type(a.atttypid, a.atttypmod) || ' ' || a.attcollation::pg_catalog.regcollation || ' ' || a.attstorage::text || a.attcompression::text
FROM pg_catalog.pg_attribute a WHERE a.attrelid = 'kept.t'::pg_catalog.regclass AND a.attname = $1`

func TestAlterKeeps(t *testing.T) { eachServer(t, testAlterKeeps) }

func testAlterKeeps(t *testing.T, url string) {
	db := &PostgreSQL{DB: testDB(t, url)}
	t.Cleanup(func() { setUp(t, db, "DROP SCHEMA IF EXISTS kept CASCADE") })
	setUp(t, db, "DROP SCHEMA IF EXISTS kept CASCADE", "CREATE SCHEMA kept")
	read := func(t *testing.T, column string) string {
		t.Helper()
		return texts(t, db, "SELECT kept FROM ("+columnKeptSQL[1:len(columnKeptSQL)-2]+"'"+column+"') k(kept)")[0]
	}
	change := func(changes ...*dbselectv1.TableChange) []*dbselectv1.TableChange { return changes }
	setup := []string{`CREATE SCHEMA IF NOT EXISTS kept`, `DROP TABLE IF EXISTS kept.t`, `CREATE TABLE kept.t (code varchar(20) COLLATE "C" DEFAULT 'x', big text)`,
		`ALTER TABLE kept.t ALTER big SET STORAGE EXTERNAL, ALTER big SET COMPRESSION pglz`}
	et.Keeps(t, db, "kept", "t", setup, read, map[string]et.Kept{
		"a longer type":             {Column: "code", Changes: change(et.Retype("code", "varchar(40)")), Want: `character varying(40) "C" x`, Shows: `TYPE varchar(40) COLLATE pg_catalog."C"`},
		"a type and how to make it": {Column: "code", Changes: change(et.Retype("code", "text USING lower(code)")), Want: `text "C" x`},
		"after a rename":            {Column: "code2", Changes: change(et.RenameColumn("code", "code1"), et.RenameColumn("code1", "code2"), et.Retype("code2", "varchar(40)")), Want: `character varying(40) "C" x`},
		"a type with a collation":   {Column: "code", Changes: change(et.Retype("code", `text COLLATE "POSIX"`)), Want: `text "POSIX" x`},
		"a type that has none":      {Column: "code", Changes: change(et.SetDefault("code", ""), et.Retype("code", "bytea USING code::bytea")), Want: "bytea - x"},
		"how it is stored":          {Column: "big", Changes: change(et.Retype("big", "varchar(500)")), Want: `character varying(500) "default" ep`, Shows: "SET STORAGE EXTERNAL"},
	})
}
