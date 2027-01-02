package oracle

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/sijms/go-ora/v3/types"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/xmltext"
)

// longestCalled is the most bytes of text that go-ora sends as a VARCHAR2. Longer text goes as a LONG, which a column
// takes and a function does not.
const longestCalled = 32767

// calls are what the parameter of a column's Write, or of a row of an import, is handed to.
var calls = []string{"JSON(", "XMLTYPE(", "TO_VECTOR(", "TO_CLOB(", "TO_NCLOB(", typedCall}

// execLong runs a statement of a sync, a convert, an undo, or an import. Text too long for a function it is handed to and an empty
// LOB go as a LOB of the session's own, freed once the statement has run.
func execLong(ctx context.Context, conn *sql.Conn, query string, args []any) (sql.Result, error) {
	sent := slices.Clone(args)
	var clob *types.Clob
	var blob *types.Blob
	for i, arg := range args {
		switch arg := arg.(type) {
		case noText:
			if clob == nil {
				var err error
				if clob, err = madeCLOB(ctx, conn, ""); err != nil {
					return nil, err
				}
				defer func() { _ = clob.Free() }()
			}
			sent[i] = clob
		case noBytes:
			if blob == nil {
				var err error
				if blob, err = emptyBlob(ctx, conn); err != nil {
					return nil, err
				}
				defer func() { _ = blob.Free() }()
			}
			sent[i] = blob
		case string:
			if handed(query, dialect.Param(i+1), "XMLTYPE(") {
				arg = xmltext.KeepBlank(arg)
				sent[i] = arg
			}
			if len(arg) <= longestCalled || !handedOn(query, dialect.Param(i+1)) {
				continue
			}
			long, err := madeCLOB(ctx, conn, arg)
			if err != nil {
				return nil, err
			}
			defer func() { _ = long.Free() }()
			sent[i] = long
		}
	}
	return conn.ExecContext(ctx, query, sent...)
}

func handedOn(query, param string) bool {
	return slices.ContainsFunc(calls, func(call string) bool { return handed(query, param, call) })
}

func handed(query, param, call string) bool {
	for _, rest := range strings.Split(query, call+param)[1:] {
		if rest == "" || rest[0] < '0' || rest[0] > '9' {
			return true
		}
	}
	return false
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
