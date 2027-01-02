package mongodb

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/MicahParks/dbselect/internal/engine"
)

// TestArguments runs what mongosh refuses, which must leave every document, and chains whose every step must hold.
func TestArguments(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_MONGODB_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_MONGODB_URL is not set")
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 4, ConnectTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	documents := db.(*ReplicaSet).client.Database("dbselect").Collection("arguments")
	_ = documents.Drop(t.Context())
	t.Cleanup(func() { _ = documents.Drop(t.Context()) })
	var docs []any
	for i := range 6 {
		docs = append(docs, bson.D{{Key: "_id", Value: i}, {Key: "b", Value: i % 2}})
	}
	if _, err := documents.InsertMany(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()

	for _, text := range []string{
		"deleteMany()", "deleteMany(undefined)", "deleteOne()", "findOneAndDelete()", "updateMany(undefined, {$set: {z: 1}})",
		"deleteOne({b: 1}, {limit: 0})", "updateOne({b: 1}, {$set: {z: 1}}, {multi: true})", "updateOne({b: 1}, {z: 1})", "dropIndex()",
	} {
		if ev := run(t, console, engine.ExecParams{SQL: "db.arguments." + text}); len(ev.failed) != 1 {
			t.Errorf("%s was not refused", text)
		}
	}
	untouched, err := documents.CountDocuments(t.Context(), bson.D{{Key: "z", Value: bson.D{{Key: "$exists", Value: false}}}})
	if err != nil || untouched != 6 {
		t.Fatalf("%d documents are as they were, %v", untouched, err)
	}

	for text, want := range map[string]string{
		"aggregate([{$match: {b: 1}}]).sort({_id: -1}).limit(2).sort({_id: 1})": "3 5",
		"aggregate([{$match: {b: 1}}]).sort({_id: 1}).sort({_id: -1})":          "5 3 1",
		"aggregate([{$match: {b: 1}}]).sort({_id: 1}).skip(1)":                  "3 5",
		"find({b: 1}).sort({_id: -1}).skip(1).limit(1)":                         "3",
	} {
		ev := run(t, console, engine.ExecParams{SQL: "db.arguments." + text})
		if len(ev.failed) > 0 {
			t.Errorf("%s: %v", text, ev.failed)
		} else if got := ev.column(t, "_id"); !slices.Equal(got, strings.Fields(want)) {
			t.Errorf("%s is %v, want %s", text, got, want)
		}
	}
	for text, want := range map[string]string{
		"find().limit(2).count()": "2", "find({b: 1}).skip(1).count()": "2", "countDocuments({}, {limit: 3, skip: 4})": "2",
	} {
		ev := run(t, console, engine.ExecParams{SQL: "db.arguments." + text})
		if len(ev.failed) > 0 {
			t.Errorf("%s: %v", text, ev.failed)
		} else if got := ev.column(t, "count"); len(got) != 1 || got[0] != want {
			t.Errorf("%s is %v, want %s", text, got, want)
		}
	}
	if ev := run(t, console, engine.ExecParams{SQL: "db.arguments.deleteMany({})"}); len(ev.failed) > 0 || ev.done[0].GetRowsAffected() != 6 {
		t.Errorf("deleteMany({}): %v %v", ev.failed, ev.done)
	}
}
