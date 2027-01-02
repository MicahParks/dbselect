package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/sijms/go-ora/v3/types"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	emptyCLOB = "EMPTY_CLOB()"
	emptyBLOB = "EMPTY_BLOB()"
)

// noText and noBytes are the parameters that hold an empty LOB: Oracle takes empty text and no bytes as NULL.
type (
	noText  struct{}
	noBytes struct{}
)

// lobArg is DataColumn.Arg of a LOB.
func lobArg(value []byte) (any, error) {
	if len(value) == 0 {
		return noText{}, nil
	}
	return string(value), nil
}

func blobArg(value []byte) (any, error) {
	if len(value) == 0 {
		return noBytes{}, nil
	}
	return value, nil
}

// emptyOf is what writes an empty value of a type, where that is not NULL.
func emptyOf(declared string) string {
	switch declared {
	case "CLOB", "NCLOB":
		return emptyCLOB
	case "BLOB":
		return emptyBLOB
	}
	return ""
}

// emptyShown is the cell of an empty value of a type, nil where that is NULL.
func emptyShown(declared string) *dbselectv1.Cell {
	switch emptyOf(declared) {
	case emptyCLOB:
		return engine.CellOf([]byte{})
	case emptyBLOB:
		return engine.CellOf([]byte(`\x`))
	}
	return nil
}

// asLOB renders a parameter of the array of a bulk insert, or of one of an import's rows, as a LOB.
func asLOB(declared string) func(param string) string {
	return func(param string) string { return "TO_" + declared + "(" + param + ")" }
}

// madeCLOB is a CLOB of the session's own that holds text, which may be empty.
func madeCLOB(ctx context.Context, conn *sql.Conn, text string) (*types.Clob, error) {
	stream, err := lobStream(ctx, conn)
	if err != nil {
		return nil, err
	}
	clob := new(types.Clob)
	clob.SetStreamer(stream)
	clob.UploadCtx = ctx
	if text == "" {
		return clob, madeEmpty(ctx, stream, 1)
	}
	if err := clob.SetValue(text); err != nil {
		return nil, fmt.Errorf("failed to make a CLOB: %w", err)
	}
	if err := clob.Upload(); err != nil {
		return nil, fmt.Errorf("failed to send a CLOB: %w", err)
	}
	return clob, nil
}

func emptyBlob(ctx context.Context, conn *sql.Conn) (*types.Blob, error) {
	stream, err := lobStream(ctx, conn)
	if err != nil {
		return nil, err
	}
	blob := new(types.Blob)
	blob.SetStreamer(stream)
	return blob, madeEmpty(ctx, stream, 0)
}

func lobStream(ctx context.Context, conn *sql.Conn) (types.LobStreamer, error) {
	var stream types.LobStreamer
	if _, err := conn.ExecContext(ctx, "--CREATE-LOB-STREAM--", &stream); err != nil {
		return nil, fmt.Errorf("failed to make a LOB: %w", err)
	}
	return stream, nil
}

// madeEmpty makes stream's LOB, a BLOB where form is 0.
func madeEmpty(ctx context.Context, stream types.LobStreamer, form int) error {
	charset := 0
	if form != 0 {
		conv, err := stream.GetStringCoder().GetStringCoder(0, form)
		if err != nil {
			return fmt.Errorf("failed to make a LOB: %w", err)
		}
		charset = conv.GetLangID()
	}
	done := stream.StartContext(ctx)
	defer stream.EndContext(done)
	if _, err := stream.CreateTemporaryLocator(charset, form); err != nil {
		return fmt.Errorf("failed to make a LOB: %w", err)
	}
	return nil
}

// arraysOf is a bulk load's insert of arrays some of whose LOBs are empty, and its arguments. A parameter beside such a
// column's says which.
func (l *bulkLoad) arraysOf() (string, []any) {
	names, values := make([]string, len(l.columns)), make([]string, len(l.columns))
	var args []any
	next := func(arg any) string {
		args = append(args, arg)
		return dialect.Param(len(args))
	}
	for i, c := range l.columns {
		names[i] = quote(c.Name)
		if slices.Contains(l.empties[i], any("1")) {
			which := next(l.empties[i])
			value := next(l.arrays[i])
			values[i] = "CASE WHEN " + which + " = '1' THEN " + emptyAs(c.Declared) + " ELSE " + asLOB(c.Declared)(value) + " END"
			continue
		}
		values[i] = next(l.arrays[i])
		if c.Write != nil {
			values[i] = c.Write(values[i])
		}
	}
	return "INSERT INTO " + l.rel + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")", args
}

// emptyAs is an empty value beside another of declared in one expression.
func emptyAs(declared string) string {
	if declared == "NCLOB" {
		return "TO_NCLOB(" + emptyCLOB + ")"
	}
	return emptyOf(declared)
}

// findsEmpty finds an empty LOB. The parameter is NULL, and is named since a statement takes no more than it names.
func findsEmpty(column, param string) string {
	return "(SYS.DBMS_LOB.GETLENGTH(" + column + ") = 0 AND " + param + " IS NULL)"
}
