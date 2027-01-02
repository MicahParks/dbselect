package dynamodb

import (
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCopies(t *testing.T) {
	const from, to = "copied_from", "copied_to"
	db := open(t)
	drop := func() {
		for _, name := range []string{from, to} {
			_, _ = db.client.DeleteTable(t.Context(), &dynamodb.DeleteTableInput{TableName: new(name)})
		}
	}
	drop()
	defer drop()
	for _, name := range []string{from, to} {
		if _, err := db.client.CreateTable(t.Context(), &dynamodb.CreateTableInput{
			TableName:            new(name),
			AttributeDefinitions: []types.AttributeDefinition{{AttributeName: new("id"), AttributeType: types.ScalarAttributeTypeS}},
			KeySchema:            []types.KeySchemaElement{{AttributeName: new("id"), KeyType: types.KeyTypeHash}},
			BillingMode:          types.BillingModePayPerRequest,
		}); err != nil {
			t.Fatal(err)
		}
	}
	list := func(of ...types.AttributeValue) types.AttributeValue {
		return &types.AttributeValueMemberL{Value: of}
	}
	document := func(of map[string]types.AttributeValue) types.AttributeValue {
		return &types.AttributeValueMemberM{Value: of}
	}
	yes, null, bytes := &types.AttributeValueMemberBOOL{Value: true}, &types.AttributeValueMemberNULL{Value: true}, &types.AttributeValueMemberB{Value: []byte{0xde, 0xad}}
	words, numbers := &types.AttributeValueMemberSS{Value: []string{"[", "it's"}}, &types.AttributeValueMemberNS{Value: []string{"-1.5", "2"}}
	stored := map[string]map[string]types.AttributeValue{
		"all":     {"s": s("it's \"a\" \\ b\n;--é😀"), "n": n("-12345678901234567890123456789012345678"), "ok": yes, "none": null, "it's \"odd\"": s("")},
		"numbers": {"n": n("0.00000000000000000000000000000000000001"), "ns": numbers, "any": n("42")},
		"texts":   {"s": s("42"), "ss": words, "any": s("42")},
		"list":    {"any": list(s(`it's "a" \ b`), n("1.5"), yes, null, list([]types.AttributeValue{}...), document(map[string]types.AttributeValue{}))},
		"listed":  {"any": s(`[1]`)},
		"map":     {"m": document(map[string]types.AttributeValue{"it's": s("2"), `"k"`: n("2"), "in": document(map[string]types.AttributeValue{"é": list(n("1"))})}), "any": yes},
		"true":    {"any": s("true")},
	}
	// PartiQL writes no bytes, and JSON shows a set as a list, which others have in the same attribute.
	untrue := map[string]map[string]types.AttributeValue{
		"bytes":  {"b": bytes, "bs": &types.AttributeValueMemberBS{Value: [][]byte{{1}}}},
		"sets":   {"any": numbers},
		"hidden": {"m": document(map[string]types.AttributeValue{"b": bytes, "s": list(words)})},
	}
	for _, items := range []map[string]map[string]types.AttributeValue{stored, untrue} {
		for id, item := range items {
			item["id"] = s(id)
			if _, err := db.client.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: new(from), Item: item}); err != nil {
				t.Fatal(err)
			}
		}
	}
	enginetest.CopiesRows(t, db, db.Info().DefaultSchema, from, `SELECT * FROM "copied_from"`, func(row *dbselectv1.Row, insert string) {
		id := row.GetCells()[0].GetText()
		key := map[string]types.AttributeValue{"id": s(id)}
		out, err := db.client.DeleteItem(t.Context(), &dynamodb.DeleteItemInput{TableName: new(to), Key: key, ReturnValues: types.ReturnValueAllOld})
		if err != nil {
			t.Fatal(err)
		}
		want, ok := stored[id]
		if says := strings.Contains(insert, " /* Not exact: "); says == ok {
			t.Errorf("says that it is not exact: %v\n%s", says, insert)
		}
		if ok && !reflect.DeepEqual(out.Attributes, want) {
			t.Errorf("%s holds %s of %s\n%s", id, literal(document(out.Attributes)), literal(document(want)), insert)
		}
	})
}
