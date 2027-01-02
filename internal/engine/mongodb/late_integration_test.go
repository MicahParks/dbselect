package mongodb

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLateCancel cancels a command that the server has not got yet.
func TestLateCancel(t *testing.T) {
	for name, env := range map[string]string{"a replica set": env, "a sharded cluster": shardedEnv} {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skip(env + " is not set")
			}
			client, err := mongo.Connect(options.Client().ApplyURI(raw))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Disconnect(context.Background()) }()
			rows := client.Database(suiteDB).Collection("suite_late")
			if err := rows.Drop(t.Context()); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Drop(context.Background()) }()
			many := make([]any, 300)
			for i := range many {
				many[i] = bson.D{{Key: "n", Value: i}}
			}
			if _, err := rows.InsertMany(t.Context(), many); err != nil {
				t.Fatal(err)
			}
			// The proxy's address, and no other of the set's.
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			q.Del("replicaSet")
			q.Set("directConnection", "true")
			u.RawQuery = q.Encode()
			open := func(t *testing.T, raw string) engine.DB {
				t.Helper()
				db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 4, ConnectTimeout: 10 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(db.Close)
				return db
			}
			// The server itself ends a read whose client has gone, and no write.
			for name, statement := range map[string]string{
				"a read":  `db.suite_late.find({late_statement: null, $where: "sleep(100) || true"})`,
				"a write": `db.suite_late.updateMany({late_statement: null, $where: "sleep(100) || true"}, {$set: {written: true}})`,
			} {
				t.Run(name, func(t *testing.T) {
					enginetest.LateCancel{URL: u.String(), Open: open, SQL: statement, Marker: "late_statement"}.Run(t)
				})
			}
			if n, err := rows.CountDocuments(t.Context(), bson.D{{Key: "written", Value: true}}); err != nil || n > 100 {
				t.Errorf("%d rows written: %v", n, err)
			}
		})
	}
}
