package postgres

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

// unpooledHint is a prepared statement refused on a connection that does not know it is through a pooler.
const unpooledHint = "dbSelect reached the server through a connection pooler in transaction mode, which lends each transaction whichever of its server connections is free: edit the connection and turn on Through a connection pooler."

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func describe(err error) *dbselectv1.QueryError {
	if qe := kerberos.Describe(err); qe != nil {
		return qe
	}
	var parseErr *pgconn.ParseConfigError
	if errors.As(err, &parseErr) {
		return dbselectv1.QueryError_builder{Message: proto.String(parseErr.Error())}.Build()
	}
	if refused, ok := errors.AsType[*pooledRefusal](err); ok {
		return dbselectv1.QueryError_builder{Message: proto.String(refused.message), Hint: proto.String(refused.hint), Severity: proto.String("ERROR")}.Build()
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return nil
	}
	b := dbselectv1.QueryError_builder{
		Message:  proto.String(pgErr.Message),
		Code:     proto.String(pgErr.Code),
		Severity: proto.String(pgErr.Severity),
		Detail:   proto.String(pgErr.Detail),
		Hint:     proto.String(pgErr.Hint),
		Where:    proto.String(pgErr.Where),
	}
	if pgErr.Position > 0 {
		b.Position = proto.Uint32(uint32(pgErr.Position))
	}
	// pgx's own statements are named stmtcache_: one missing, or there already, is a pooler in transaction mode,
	// which lent the statement's next run another server connection, or this connection one another client used.
	if (pgErr.Code == "26000" || pgErr.Code == "42P05") && strings.Contains(pgErr.Message, `"stmtcache_`) {
		b.Hint = proto.String(unpooledHint)
	}
	// 23503 is also a row naming a key that is not there: "insert or update on table", CockroachDB's "insert on
	// table". CockroachDB names the refused statement alone: "delete on table", "update on table". PostgreSQL 18
	// codes a key's RESTRICT 23001.
	if (pgErr.Code == "23503" || pgErr.Code == "23001") && (strings.HasPrefix(pgErr.Message, "update or delete on table") ||
		strings.HasPrefix(pgErr.Message, "delete on table") || strings.HasPrefix(pgErr.Message, "update on table")) {
		b.Referenced = proto.Bool(true)
	}
	return b.Build()
}
