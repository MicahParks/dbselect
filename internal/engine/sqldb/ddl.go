package sqldb

import (
	"context"
	"errors"
	"slices"

	"github.com/MicahParks/dbselect/internal/engine"
)

// ApplyDDL runs schema changes on one connection: in a transaction where the kit says the engine rolls them
// back, and otherwise one by one, stopping at the first the database refuses. It returns how many stay applied.
func (r *Runner) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	if len(stmts) == 0 {
		return 0, errors.New("nothing to change")
	}
	if !r.kit.TransactionalDDL {
		conn, err := r.db.Conn(ctx)
		if err != nil {
			return 0, err
		}
		end := func() { _ = conn.Close() }
		defer func() { end() }()
		if slices.ContainsFunc(stmts, func(st engine.Statement) bool { return st.Session }) {
			if _, err := conn.ExecContext(ctx, r.kit.SaveSession); err != nil {
				return 0, err
			}
			end = func() { r.release(conn) }
		}
		for applied, st := range stmts {
			if ctx.Err() != nil && !st.Follows {
				return applied, ctx.Err()
			}
			runs := ctx
			if st.Uncut {
				runs = context.WithoutCancel(ctx)
			}
			if _, err := conn.ExecContext(runs, st.SQL); err != nil {
				return applied, engine.Alone(err, func(err error) bool {
					return r.answered(err) || r.kit.Unmade != nil && r.kit.Unmade(err)
				})
			}
		}
		return len(stmts), nil
	}
	tx, err := r.BeginKept(ctx, r.db, r.kit.DDLTx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, st := range stmts {
		if _, err := tx.ExecContext(ctx, st.SQL); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(stmts), nil
}
