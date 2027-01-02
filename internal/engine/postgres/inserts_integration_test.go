package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func insertsBytes(t *testing.T, db *DB, big string, session ...string) {
	enginetest.InsertsBytes(t, enginetest.Inserted{
		DB:     db,
		Schema: "public",
		Create: func(table string) string {
			return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, photo BYTEA, photos BYTEA[], label TEXT)"
		},
		Fill: []string{
			`INSERT INTO inserted_from VALUES (1, '\x00ff275c10', ARRAY['\x00ff'::BYTEA, NULL, ''], '\x00ff'), (2, '', '{}', ''), (3, NULL, NULL, 'C:\temp\it''s'), (4, '\x4142', NULL, NULL)`,
			"INSERT INTO inserted_from (id, photo) VALUES (5, " + big + ")",
		},
		Session: session,
		Stored:  "id::TEXT || '|' || COALESCE(encode(photo, 'hex'), 'NULL') || '|' || COALESCE(array_to_string(photos, ',', 'NULL'), 'NULL') || '|' || COALESCE(label, 'NULL')",
		Found:   []string{"photo", "label"},
	})
}

const bigBytes = `decode(repeat('00ff275c', 50000), 'hex')`

func TestInsertsBytes(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		insertsBytes(t, openDB(t, url), bigBytes)
	})
}

// A server of before 19 may read a backslash in any literal as an escape.
func TestInsertsBytesEscaped(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		db := openDB(t, url)
		if _, err := db.pool.Exec(t.Context(), "SET standard_conforming_strings = off"); err != nil {
			t.Skip(err)
		}
		insertsBytes(t, openDB(t, url), bigBytes, "SET standard_conforming_strings = off")
	})
}

func TestCockroachInsertsBytes(t *testing.T) {
	for name, raw := range cockroachServers(t) {
		t.Run(name, func(t *testing.T) {
			insertsBytes(t, cockroachDB(t, raw), bigBytes)
		})
	}
}
