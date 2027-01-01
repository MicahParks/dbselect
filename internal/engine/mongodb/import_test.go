package mongodb

import (
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"
)

// An insert whose write concern failed has inserted every document, though its reply is a refusal.
func TestRefusedAt(t *testing.T) {
	for name, c := range map[string]struct {
		reply bson.D
		want  int
	}{
		"a document":  {bson.D{{Key: "n", Value: 2}, {Key: "writeErrors", Value: bson.A{bson.D{{Key: "index", Value: 2}, {Key: "code", Value: 11000}, {Key: "errmsg", Value: "E11000"}}}}}, 2},
		"the concern": {bson.D{{Key: "n", Value: 5}, {Key: "writeConcernError", Value: bson.D{{Key: "code", Value: 64}, {Key: "errmsg", Value: "waiting for replication timed out"}}}}, -1},
	} {
		if got, refused := refusedAt(replyRefusal(docOf(c.reply))); !refused || got != c.want {
			t.Errorf("%s: refused at %d, %t, want %d", name, got, refused, c.want)
		}
	}
}

func TestUnsent(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"no server":             {topology.ServerSelectionError{}, true},
		"a login that may not":  {mongo.CommandError{Code: unauthorized}, true},
		"a primary that left":   {mongo.CommandError{Code: 10107, Name: "NotWritablePrimary"}, false},
		"an interrupted insert": {mongo.CommandError{Code: 11601, Name: "Interrupted"}, false},
		"a connection lost":     {mongo.CommandError{Labels: []string{"NetworkError"}}, false},
	} {
		if got := unsent(c.err); got != c.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}
