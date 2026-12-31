package sqlite

import "github.com/MicahParks/dbselect/internal/engine"

// FileWords is SQLite's, which takes any words as a type.
func (*DB) FileWords() engine.FileWords {
	return engine.FileWords{Engine: "SQLite", Parens: true, Identity: "rowid", RowID: true, Restricts: true, Folds: true,
		// DBML gives a column without a type the type any.
		Alike: map[string]string{"int": "integer", "": "any"},
	}
}
