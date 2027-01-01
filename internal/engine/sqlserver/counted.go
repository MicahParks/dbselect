package sqlserver

import (
	"context"
	"database/sql"

	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	// rowsColumn names the count that ends a batch, which the rows a trigger answers with come before.
	rowsColumn = "dbselect_rows"
	// countRows follows an edit in its batch: the statement's own count, which the driver's adds a trigger's rows to.
	countRows = ";\nSELECT CAST(@@ROWCOUNT AS BIGINT) AS " + rowsColumn
)

// countedEdit runs a batch whose last query begins with countRows, and reads the answer to its end. A statement with
// parameters that is refused lets the batch go on to count zero rows, and the refusal comes at the end of the answer:
// a sql.Row closes it after the first row, and the driver then drops what has not arrived yet.
func countedEdit(ctx context.Context, q sqldb.Queryer, batch string, args []any, dest ...any) error {
	rows, err := q.QueryContext(ctx, batch, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	found := false
	for more := true; more; more = rows.NextResultSet() {
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		own := len(columns) == len(dest) && columns[0] == rowsColumn
		for rows.Next() {
			if !own {
				continue
			}
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !found {
		return sql.ErrNoRows
	}
	return nil
}
