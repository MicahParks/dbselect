package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sijms/go-ora/v3/network"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	// tableChanged is ORA-01466, "table definition has changed": a snapshot reads no table made, truncated, or altered
	// after it, or in the second or two before it.
	tableChanged = 1466
	// settled is how old the last such change is to be, in seconds, before a snapshot reads every table, and settling
	// bounds the wait of one that has read nothing yet.
	settled  = 3
	settling = 15 * time.Second
)

const readOnly = "SET TRANSACTION READ ONLY"

func tooYoung(err error) bool {
	var refused *network.OracleError
	return errors.As(err, &refused) && refused.ErrCode == tableChanged
}

// described are the schemas whose tables were described, and so may be read.
type described struct {
	mu      sync.Mutex
	schemas []string
}

func (s *described) add(schema string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.schemas, schema) {
		s.schemas = append(s.schemas, schema)
	}
}

func (s *described) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.schemas)
}

const lastChangeSQL = `
SELECT ROUND((SYSDATE - MAX(last_ddl_time)) * 86400) FROM sys.all_objects
WHERE owner IN (%s) AND object_type IN ('TABLE', 'TABLE PARTITION', 'TABLE SUBPARTITION', 'MATERIALIZED VIEW')`

// settle waits until the last change of a table in the schemas described is old enough for a snapshot to read them all.
func (d *DB) settle(ctx context.Context) error {
	schemas := d.described.list()
	if len(schemas) == 0 {
		return nil
	}
	params, args := make([]string, len(schemas)), make([]any, len(schemas))
	for i, schema := range schemas {
		params[i], args[i] = dialect.Param(i+1), schema
	}
	var age sql.NullFloat64
	if err := d.one(ctx, fmt.Sprintf(lastChangeSQL, strings.Join(params, ", ")), args...).Scan(&age); err != nil {
		return fmt.Errorf("failed to read when a table last changed: %w", err)
	}
	if !age.Valid || age.Float64 >= settled {
		return nil
	}
	return pause(ctx, min(time.Duration(settled-age.Float64)*time.Second, settled*time.Second))
}

func pause(ctx context.Context, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(wait):
		return nil
	}
}

// moment reads the database at one moment. It takes another where that one is refused before anything was read.
type moment struct {
	*sqldb.DataConn
	read bool
}

func (d *DB) DataReader(ctx context.Context, _ bool) (engine.DataReader, error) {
	if err := d.settle(ctx); err != nil {
		return nil, err
	}
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Ready: holdTransactions, Setup: []string{dataSession, readOnly}})
	if err != nil {
		return nil, err
	}
	return &moment{DataConn: conn}, nil
}

func (m *moment) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func(values [][]byte) error) error {
	for began := time.Now(); ; {
		err := m.DataConn.ReadData(ctx, st, columns, func(values [][]byte) error {
			m.read = true
			return row(values)
		})
		if err == nil {
			m.read = true
		}
		if m.read || !tooYoung(err) || time.Since(began) > settling {
			return err
		}
		if err := pause(ctx, time.Second/4); err != nil {
			return err
		}
		for _, statement := range []string{"ROLLBACK", readOnly} {
			if _, err := m.Conn().ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("%s: %w", statement, err)
			}
		}
	}
}
