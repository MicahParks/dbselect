package sqlite

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestKeysAlike: a number and the same text are two keys of a column without a type, and shown alike.
func TestKeysAlike(t *testing.T) {
	db, _ := prepared(t)
	enginetest.Exec(t, db, "CREATE TABLE alike_rows (id NOT NULL PRIMARY KEY, name TEXT)", "CREATE TABLE alike_of (of_id REFERENCES alike_rows (id))",
		"INSERT INTO alike_rows VALUES (42, 'number'), ('42', 'text'), (43, 'alone')", "INSERT INTO alike_of VALUES ('42')")
	enginetest.KeysAlike(t, db, Schema, "alike_rows", "42", "43")
}
