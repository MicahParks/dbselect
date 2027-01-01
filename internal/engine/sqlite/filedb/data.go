package filedb

import (
	"context"

	"github.com/MicahParks/dbselect/internal/engine"
)

// DataDialect is the SQL a DataReader runs over the source's tables.
func (d *DB) DataDialect() engine.DataDialect { return d.sql.DataDialect() }

func (d *DB) DataReader(ctx context.Context, beside bool) (engine.DataReader, error) {
	return d.sql.DataReader(ctx, beside)
}

// Comparison is SQLite's, whose indexes have one method.
func (d *DB) Comparison() engine.Comparison { return d.sql.Comparison() }
