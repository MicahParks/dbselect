package dynamodb

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) {
	db := open(t)
	seed(t, db)
	for id, v := range map[string]types.AttributeValue{
		"text": s("5"), "number": n("5"), "big": n("-12345678901234567890123456789012345678"), "list": &types.AttributeValueMemberL{Value: []types.AttributeValue{s(`it's "a" \ b`), n("1.5"), &types.AttributeValueMemberBOOL{Value: false}}},
	} {
		if _, err := db.client.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: new(single), Item: map[string]types.AttributeValue{"id": s(id), "v": v}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{items, single} {
		enginetest.Finds(t, db, db.Info().DefaultSchema, name, 10)
	}
}
