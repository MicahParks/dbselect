package mongodb

import (
	"math"
	"os"
	"strconv"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) {
	raw := os.Getenv(env)
	if raw == "" {
		t.Skip(env + " is not set")
	}
	db := seed(t, raw)
	const name = "suite_conditions"
	kinds := db.Collection(name)
	if err := kinds.Drop(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kinds.Drop(t.Context()) })
	decimal, err := bson.ParseDecimal128("0.1")
	if err != nil {
		t.Fatal(err)
	}
	for field, values := range map[string][]any{
		"int": {int32(-5)}, "long": {int64(math.MaxInt64)}, "double": {0.1, 1e300, math.Inf(-1), math.NaN()}, "decimal": {decimal}, "bool": {true, false},
		"text": {`it's "a" \ b`, "5", ""}, "id": {ids[0]}, "at": {seedDay}, "uuid": {bson.Binary{Subtype: bson.TypeBinaryUUID, Data: make([]byte, 16)}}, "raw": {bson.Binary{Data: []byte{0, 255}}},
		"doc": {bson.D{{Key: "a", Value: 1.5}, {Key: "b", Value: bson.D{{Key: "at", Value: seedDay}}}}, bson.D{}}, "list": {bson.A{"x", int64(1)}, bson.A{}}, "regex": {bson.Regex{Pattern: "^a", Options: "i"}},
		"stamp": {bson.Timestamp{T: 5, I: 1}}, "least": {bson.MinKey{}}, "code": {bson.JavaScript("f()")}, "symbol": {bson.Symbol("s")}, "two words": {"a"},
		"mixed": {int32(5), "5", decimal, "true", true, bson.A{int32(5)}, "[5]", ids[1], ids[1].Hex(), nil},
	} {
		for i, v := range values {
			if _, err := kinds.InsertOne(t.Context(), bson.D{{Key: "_id", Value: field + strconv.Itoa(i)}, {Key: field, Value: v}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	opened := enginetest.OpenURL(t, Driver{}, raw)
	for _, of := range []string{"suite_orders", name} {
		enginetest.Finds(t, opened, suiteDB, of, 100)
	}
}
