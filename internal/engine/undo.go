package engine

import (
	"context"
	"errors"
	"strings"
)

// UndoableEditor is an Editor whose commits can be undone: a commit's transaction reads the rows it changes whole,
// before and after, by the columns a data compare reads and writes exactly.
type UndoableEditor interface {
	DataComparer
	Editor
	EditTx(ctx context.Context) (EditTx, error)
}

// EditTx is the transaction of such a commit, on a connection of its own. ReadData and ExecData need the settings a
// data compare fixes, which it begins with. What the customer typed means what it does to Editor.Apply only under the
// connection's own.
type EditTx interface {
	DataWriter
	// ForEdit puts the connection's own settings back, and ForData those of a data compare.
	ForEdit(ctx context.Context) error
	ForData(ctx context.Context) error
	// InsertRow runs an insert whose row's key the database makes, and returns the key as ReadData reads it: nil
	// where the engine cannot say which row the insert made. rel is the table and key its columns.
	InsertRow(ctx context.Context, rel string, st Statement, key []DataColumn) (values [][]byte, changed int64, err error)
}

// ErrNotDelete is a statement that is not the delete of one row by its key.
var ErrNotDelete = errors.New("the statement deletes no row by its key")

// KeyCondition is the condition by which a delete of rel, as Editor.Plan renders it, finds its row.
func KeyCondition(rel string, st Statement) (string, error) {
	where, ok := strings.CutPrefix(st.SQL, "DELETE FROM "+rel+" WHERE ")
	if !ok {
		return "", ErrNotDelete
	}
	return where, nil
}

// DataArgs are a planned statement's parameters as a DataStatement takes them.
func DataArgs(st Statement) []any {
	out := make([]any, len(st.Args))
	for i, c := range st.Args {
		out[i] = Arg(c)
	}
	return out
}

// ReadColumns selects columns as ReadData reads them.
func (d Dialect) ReadColumns(columns []DataColumn) string {
	out := make([]string, len(columns))
	for i, c := range columns {
		out[i] = d.Quote(c.Name)
		if c.Read != nil {
			out[i] = c.Read(out[i])
		}
	}
	return strings.Join(out, ", ")
}

// CloneValues keeps the values ReadData hands over past the row, NULL still nil and empty text still not.
func CloneValues(values [][]byte) [][]byte {
	out := make([][]byte, len(values))
	for i, v := range values {
		if v != nil {
			out[i] = append([]byte{}, v...)
		}
	}
	return out
}

// Returning is EditTx.InsertRow for an engine whose insert takes a RETURNING clause.
func Returning(ctx context.Context, tx EditTx, d Dialect, st Statement, key []DataColumn) ([][]byte, int64, error) {
	var values [][]byte
	var changed int64
	err := tx.ReadData(ctx, DataStatement{SQL: st.SQL + " RETURNING " + d.ReadColumns(key), Args: DataArgs(st)}, key, func(row [][]byte) error {
		changed++
		values = CloneValues(row)
		return nil
	})
	return values, changed, err
}
