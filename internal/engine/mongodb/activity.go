package mongodb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Activity lists the operations running, which MongoDB lists in place of sessions: every user's where the login
// holds inprog, else its own.
func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	ops, err := d.currentOps(ctx, true)
	var ce mongo.CommandError
	if errors.As(err, &ce) && ce.HasErrorCode(13) {
		ops, err = d.currentOps(ctx, false)
	}
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to list the running operations: %w", err)
	}
	out := make([]*dbselectv1.BackendActivity, 0, len(ops))
	for _, op := range ops {
		client := str(op, "client")
		if client == "" {
			// A shard's operation names mongos's connection, and the client's address is in its metadata.
			client, _ = op.Lookup("clientMetadata", "mongos", "client").StringValueOK()
		}
		a := dbselectv1.BackendActivity_builder{
			State:           proto.String("idle"),
			BackendType:     proto.String(str(op, "op")),
			ApplicationName: proto.String(str(op, "appName")),
			ClientAddress:   proto.String(client),
			Client:          proto.Bool(client != ""),
		}
		if active, _ := op.Lookup("active").BooleanOK(); active {
			a.State = proto.String("active")
		}
		switch id := op.Lookup("opid"); id.Type {
		case bson.TypeInt32, bson.TypeInt64:
			a.Pid = proto.Int64(id.AsInt64())
		default:
			a.QueryId = proto.String(textOf(id))
		}
		if ns := str(op, "ns"); ns != "" {
			database, _, _ := strings.Cut(ns, ".")
			a.Database = proto.String(database)
		}
		if users, ok := op.Lookup("effectiveUsers").ArrayOK(); ok {
			if values, _ := users.Values(); len(values) > 0 {
				a.Username = proto.String(str(values[0].Document(), "user"))
			}
		}
		if cmd, ok := op.Lookup("command").DocumentOK(); ok {
			a.Query = proto.String(shellDoc(cmd))
			if c, _ := cmd.Lookup("comment").StringValueOK(); strings.HasPrefix(c, "dbselect ") {
				a.IsSelf = proto.Bool(true)
			}
		}
		if d.params.ApplicationName != "" && str(op, "appName") == d.params.ApplicationName {
			a.IsSelf = proto.Bool(true)
		}
		if at, ok := op.Lookup("currentOpTime").StringValueOK(); ok {
			if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
				a.QueryStartTime = timestamppb.New(t)
			}
		}
		out = append(out, a.Build())
	}
	return engine.Activity{Backends: out}, nil
}

func (d *DB) currentOps(ctx context.Context, allUsers bool) ([]bson.Raw, error) {
	cursor, err := d.client.Database(authDatabase).Aggregate(ctx, bson.A{
		bson.D{{Key: "$currentOp", Value: bson.D{{Key: "allUsers", Value: allUsers}, {Key: "idleConnections", Value: false}}}},
	})
	if err != nil {
		return nil, err
	}
	var ops []bson.Raw
	if err := cursor.All(ctx, &ops); err != nil {
		return nil, err
	}
	return ops, nil
}

func str(doc bson.Raw, key string) string {
	s, _ := doc.Lookup(key).StringValueOK()
	return s
}

// CancelQuery kills an operation: by its opid, or on a sharded cluster by its shard's.
func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	op := any(s.PID)
	if s.QueryID != "" {
		op = s.QueryID
	}
	return d.client.Database(authDatabase).RunCommand(ctx, bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: op}}).Err()
}
