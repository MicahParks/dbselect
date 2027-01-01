package mongodb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// theirs are the documents that were in the collection before the import: _id 500 to 999.
const theirs = 500

// importRows are rows of an _id, from first up, and a value of size bytes.
func importRows(first, n, size int) []*dbselectv1.Row {
	rows := make([]*dbselectv1.Row, n)
	for i := range rows {
		rows[i] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(fmt.Sprint(first + i)), cell(strings.Repeat("x", size))}}.Build()
	}
	return rows
}

func importClient(t *testing.T, env string) (string, *mongo.Collection) {
	t.Helper()
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	client, err := mongo.Connect(options.Client().ApplyURI(raw))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	coll := client.Database(suiteDB).Collection("suite_import_ends")
	if err := coll.Drop(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = coll.Drop(context.Background()) })
	return raw, coll
}

func begin(t *testing.T, raw string) engine.Import {
	t.Helper()
	db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 4, ConnectTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	im, err := db.(engine.Importer).BeginImport(t.Context(), suiteDB, "suite_import_ends", []string{"_id", "name"})
	if err != nil {
		t.Fatal(err)
	}
	return im
}

func counted(t *testing.T, coll *mongo.Collection, filter bson.D) int64 {
	t.Helper()
	n, err := coll.CountDocuments(t.Context(), filter)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

var own = bson.D{{Key: "name", Value: "the customer's own"}}

// However an import ends, the documents that were there before it stay: a file's _id names no document of its own
// until the server says it inserted it.
func TestImportKeepsOthers(t *testing.T) {
	for name, env := range map[string]string{"replica set": env, "standalone": standaloneEnv} {
		t.Run(name, func(t *testing.T) {
			raw, coll := importClient(t, env)
			have := make([]any, theirs)
			for i := range have {
				have[i] = bson.D{{Key: "_id", Value: int32(500 + i)}, own[0]}
			}
			if _, err := coll.InsertMany(t.Context(), have); err != nil {
				t.Fatal(err)
			}
			kept := func(t *testing.T, others int64) {
				t.Helper()
				if n := counted(t, coll, own); n != theirs {
					t.Errorf("%d of the %d documents that were there are left", n, theirs)
				}
				if n := counted(t, coll, bson.D{}) - theirs; n != others {
					t.Errorf("the import left %d documents, want %d", n, others)
				}
			}
			refused := func(t *testing.T, im engine.Import, err error) {
				t.Helper()
				var re *engine.RowError
				if !errors.As(err, &re) || re.Row != 1501 {
					t.Errorf("the refused row: %.200v", err)
				}
				if left := im.(engine.Leaver).Left(); left != (engine.RowRange{}) {
					t.Errorf("rows %v are said to be left", left)
				}
			}

			t.Run("refused", func(t *testing.T) {
				im := begin(t, raw)
				if err := im.Insert(t.Context(), importRows(10_000, 1000, 1)); err != nil {
					t.Fatal(err)
				}
				refused(t, im, im.Insert(t.Context(), importRows(0, 1000, 1)))
				kept(t, 0)
			})

			t.Run("cancelled before the send", func(t *testing.T) {
				im := begin(t, raw)
				if err := im.Insert(t.Context(), importRows(10_000, 1000, 1)); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if err := im.Insert(ctx, importRows(0, 1000, 1)); !errors.Is(err, context.Canceled) {
					t.Errorf("err = %v", err)
				}
				if left := im.(engine.Leaver).Left(); left != (engine.RowRange{}) {
					t.Errorf("rows %v are said to be left", left)
				}
				kept(t, 0)
			})

			t.Run("cancelled before the answer", func(t *testing.T) {
				proxied, answer := answering(t, raw)
				im := begin(t, proxied)
				if err := im.Insert(t.Context(), importRows(10_000, 1000, 1)); err != nil {
					t.Fatal(err)
				}
				answer.Store(late)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				time.AfterFunc(lateBy/2, cancel)
				err := im.Insert(ctx, importRows(0, 1000, 2000))
				if ctx.Err() == nil {
					t.Error("the answer came before the cancel, which proves nothing")
				}
				refused(t, im, err)
				kept(t, 0)
			})

			t.Run("the connection lost before the answer", func(t *testing.T) {
				proxied, answer := answering(t, raw)
				im := begin(t, proxied)
				if err := im.Insert(t.Context(), importRows(10_000, 1000, 1)); err != nil {
					t.Fatal(err)
				}
				answer.Store(lost)
				err := im.Insert(t.Context(), importRows(0, 1000, 2000))
				if err == nil || describe(err) != nil {
					t.Fatalf("err = %v", err)
				}
				if left := im.(engine.Leaver).Left(); left != (engine.RowRange{First: 1001, Last: 2000}) {
					t.Errorf("rows %v are said to be left", left)
				}
				kept(t, 500)
				if n := counted(t, coll, bson.D{{Key: "_id", Value: bson.D{{Key: "$gte", Value: 10_000}}}}); n != 0 {
					t.Errorf("%d documents the server had said it inserted are left", n)
				}
				if _, err := coll.DeleteMany(t.Context(), bson.D{{Key: "_id", Value: bson.D{{Key: "$lt", Value: 500}}}}); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

const (
	// late and lost are what an answering proxy does, once, to the server's answer to the next large message: it holds
	// the answer for lateBy, or ends the connection in its place.
	late   = 1
	lost   = 2
	lateBy = 400 * time.Millisecond
)

// answering is raw through a proxy on this machine.
func answering(t *testing.T, raw string) (string, *atomic.Int32) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	server := u.Host
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	answer := &atomic.Int32{}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go relay(client, server, answer)
		}
	}()
	u.Host = listener.Addr().String()
	q := u.Query()
	q.Del("replicaSet")
	q.Set("directConnection", "true")
	u.RawQuery = q.Encode()
	return u.String(), answer
}

func relay(client net.Conn, address string, answer *atomic.Int32) {
	defer func() { _ = client.Close() }()
	server, err := net.Dial("tcp", address)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	var sent atomic.Int64
	go func() {
		defer func() { _ = server.Close() }()
		buf := make([]byte, 64<<10)
		for {
			n, err := client.Read(buf)
			if answer.Load() != 0 {
				sent.Add(int64(n))
			}
			if err != nil {
				return
			}
			if _, err := server.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 64<<10)
	for {
		n, err := server.Read(buf)
		if err != nil {
			return
		}
		if sent.Load() > 1<<20 {
			switch answer.Swap(0) {
			case late:
				time.Sleep(lateBy)
			case lost:
				return
			}
			sent.Store(0)
		}
		if _, err := client.Write(buf[:n]); err != nil {
			return
		}
	}
}

// A time series holds documents of one _id, as a sharded collection does on two shards, so taking back a row of the
// file would delete the one that was there too.
func TestImportSharedID(t *testing.T) {
	const at = "2026-12-31T00:00:00Z"
	day, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		env  string
		make func(t *testing.T, coll *mongo.Collection)
	}{
		"time series": {env, func(t *testing.T, coll *mongo.Collection) {
			if err := coll.Database().CreateCollection(t.Context(), coll.Name(), options.CreateCollection().SetTimeSeriesOptions(options.TimeSeries().SetTimeField("at"))); err != nil {
				t.Fatal(err)
			}
		}},
		"shards": {shardedEnv, func(t *testing.T, coll *mongo.Collection) {
			admin, full := coll.Database().Client().Database("admin"), suiteDB+"."+coll.Name()
			for _, command := range []bson.D{
				{{Key: "shardCollection", Value: full}, {Key: "key", Value: bson.D{{Key: "region", Value: 1}}}},
				{{Key: "split", Value: full}, {Key: "middle", Value: bson.D{{Key: "region", Value: "m"}}}},
				{{Key: "moveChunk", Value: full}, {Key: "find", Value: bson.D{{Key: "region", Value: "a"}}}, {Key: "to", Value: "sh0"}},
				{{Key: "moveChunk", Value: full}, {Key: "find", Value: bson.D{{Key: "region", Value: "z"}}}, {Key: "to", Value: "sh1"}},
			} {
				if err := admin.RunCommand(t.Context(), command).Err(); err != nil {
					t.Fatalf("%v: %v", command, err)
				}
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, coll := importClient(t, c.env)
			c.make(t, coll)
			if _, err := coll.InsertOne(t.Context(), bson.D{{Key: "_id", Value: int32(7)}, {Key: "at", Value: day}, {Key: "region", Value: "a"}, own[0]}); err != nil {
				t.Fatal(err)
			}
			db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 4, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			im, err := db.(engine.Importer).BeginImport(t.Context(), suiteDB, coll.Name(), []string{"_id", "at", "region"})
			if err != nil {
				t.Fatal(err)
			}
			row := func(id string) *dbselectv1.Row {
				return dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(id), cell(at), cell("z")}}.Build()
			}
			err = im.Insert(t.Context(), []*dbselectv1.Row{row("8"), row("7"), row("9")})
			var re *engine.RowError
			if !errors.As(err, &re) || re.Row != 2 || !strings.Contains(err.Error(), "the _id 7 already") {
				t.Errorf("err = %v", err)
			}
			im.Rollback()
			if n := counted(t, coll, own); n != 1 {
				t.Errorf("%d of the document that was there", n)
			}
			if n := counted(t, coll, bson.D{}); n != 1 {
				t.Errorf("%d documents in all", n)
			}
		})
	}
}
