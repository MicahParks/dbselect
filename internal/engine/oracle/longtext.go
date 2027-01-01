package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/sijms/go-ora/v3/types"

	"github.com/MicahParks/dbselect/internal/engine"
)

// longestCalled is the most bytes of text that go-ora sends as a VARCHAR2. Longer text goes as a LONG, which a column
// takes and a function does not.
const longestCalled = 32767

// calls are what the parameter of a column's Write is handed to.
var calls = []string{"JSON(", "XMLTYPE(", "TO_VECTOR(", typedCall}

// execLong runs a statement of a sync, a convert, or an undo. Text too long for a function it is handed to goes as a
// CLOB of the session's own, freed once the statement has run.
func execLong(ctx context.Context, conn *sql.Conn, query string, args []any) (sql.Result, error) {
	sent := slices.Clone(args)
	for i, arg := range args {
		text, ok := arg.(string)
		if !ok || len(text) <= longestCalled || !handedOn(query, dialect.Param(i+1)) {
			continue
		}
		clob := new(types.Clob)
		var stream types.LobStreamer
		if _, err := conn.ExecContext(ctx, "--CREATE-LOB-STREAM--", &stream); err != nil {
			return nil, fmt.Errorf("failed to make a CLOB: %w", err)
		}
		clob.SetStreamer(stream)
		clob.UploadCtx = ctx
		if err := clob.SetValue(text); err != nil {
			return nil, fmt.Errorf("failed to make a CLOB: %w", err)
		}
		if err := clob.Upload(); err != nil {
			return nil, fmt.Errorf("failed to send a CLOB: %w", err)
		}
		defer func() { _ = clob.Free() }()
		sent[i] = clob
	}
	return conn.ExecContext(ctx, query, sent...)
}

func handedOn(query, param string) bool {
	return slices.ContainsFunc(calls, func(call string) bool {
		for _, rest := range strings.Split(query, call+param)[1:] {
			if rest == "" || rest[0] < '0' || rest[0] > '9' {
				return true
			}
		}
		return false
	})
}

// execData is DataConn.ExecData with execLong.
func execData(ctx context.Context, conn *sql.Conn, stmts []engine.DataStatement) ([]int64, error) {
	changed := make([]int64, 0, len(stmts))
	for _, st := range stmts {
		result, err := execLong(ctx, conn, st.SQL, st.Args)
		if err != nil {
			return changed, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return changed, err
		}
		changed = append(changed, n)
	}
	return changed, nil
}
