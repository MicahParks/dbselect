package redis

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Activity is CLIENT LIST: a session a client connection, its last command its query. A replica's and a primary's
// links are the server's own.
func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	list, err := d.client(d.index).ClientList(ctx).Result()
	if err != nil {
		return engine.Activity{}, err
	}
	now := time.Now()
	var out []*dbselectv1.BackendActivity
	for line := range strings.Lines(list) {
		f := map[string]string{}
		for part := range strings.FieldsSeq(line) {
			if k, v, ok := strings.Cut(part, "="); ok {
				f[k] = v
			}
		}
		id, err := strconv.ParseInt(f["id"], 10, 64)
		if err != nil {
			continue
		}
		age, _ := strconv.ParseInt(f["age"], 10, 64)
		idle, _ := strconv.ParseInt(f["idle"], 10, 64)
		flags := f["flags"]
		state := "idle"
		switch {
		case strings.Contains(flags, "b"):
			state = "blocked"
		case strings.Contains(flags, "x"):
			state = "in MULTI"
		case idle == 0:
			state = "active"
		}
		server := strings.ContainsAny(flags, "MS")
		backend := "client"
		switch {
		case strings.Contains(flags, "M"):
			backend = "primary"
		case strings.Contains(flags, "S"):
			backend = "replica"
		case strings.Contains(flags, "P"):
			backend = "pub/sub"
		}
		out = append(out, dbselectv1.BackendActivity_builder{
			Pid:              proto.Int64(id),
			Database:         proto.String(f["db"]),
			Username:         proto.String(f["user"]),
			ApplicationName:  proto.String(f["name"]),
			ClientAddress:    proto.String(f["addr"]),
			BackendType:      proto.String(backend),
			State:            proto.String(state),
			Query:            proto.String(strings.ReplaceAll(f["cmd"], "|", " ")),
			BackendStartTime: timestamppb.New(now.Add(-time.Duration(age) * time.Second)),
			StateChangeTime:  timestamppb.New(now.Add(-time.Duration(idle) * time.Second)),
			IsSelf:           proto.Bool(d.opts.ClientName != "" && f["name"] == d.opts.ClientName),
			Client:           proto.Bool(!server),
		}.Build())
	}
	return engine.Activity{Backends: out, ReadTime: now}, nil
}

// Terminate closes another client's connection, which discards what it queued in a MULTI.
func (d *DB) Terminate(ctx context.Context, s engine.Session) error {
	n, err := d.client(d.index).ClientKillByFilter(ctx, "ID", strconv.FormatInt(s.PID, 10)).Result()
	if err != nil {
		return err
	}
	if n == 0 {
		return refused("no client %d is connected", s.PID)
	}
	return nil
}

// ReadOnlyLoginScript makes an ACL user that reads every key of every database and writes none: +@read and
// +@connection less @write and @dangerous, and INFO back, which the app reads its version by. It is not written to
// an ACL file or the config file: the script says how.
func (d *DB) ReadOnlyLoginScript(_ context.Context, login engine.Login) (string, error) {
	if strings.ContainsAny(login.Username, " \t\r\n\x00") {
		return "", fmt.Errorf("an ACL user's name holds no white space")
	}
	return strings.Join([]string{
		"# An ACL user AI clients sign in as: it reads every key and writes none.",
		"# Where the server keeps its users in an ACL file, ACL SAVE writes it there; where in its config file, CONFIG REWRITE.",
		text([]string{"ACL", "SETUSER", login.Username, "reset", "on", ">" + login.Password, "~*", "resetchannels", "-@all", "+@read", "+@connection", "-@write", "-@dangerous", "+info"}),
	}, "\n") + "\n", nil
}
