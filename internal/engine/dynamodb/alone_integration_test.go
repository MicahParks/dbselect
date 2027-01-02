package dynamodb

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestAloneHeard(t *testing.T) {
	const table = "dbselect_suite_alone"
	d := open(t)
	remove := func() {
		_, _ = d.client.DeleteTable(context.WithoutCancel(t.Context()), &dynamodb.DeleteTableInput{TableName: new(table)})
	}
	remove()
	if _, err := d.client.CreateTable(t.Context(), &dynamodb.CreateTableInput{
		TableName:            new(table),
		AttributeDefinitions: []types.AttributeDefinition{{AttributeName: new("pk"), AttributeType: types.ScalarAttributeTypeS}},
		KeySchema:            []types.KeySchemaElement{{AttributeName: new("pk"), KeyType: types.KeyTypeHash}},
		BillingMode:          types.BillingModePayPerRequest,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	enginetest.AloneHeard(t, enginetest.Alone{Driver: Driver{}, URL: os.Getenv(env),
		Run: func(ctx context.Context, db engine.DB, name string) error {
			stmts, err := db.(engine.Editor).Plan(ctx, d.info.Database, table, engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
				dbselectv1.CellChange_builder{Column: new("pk"), Value: dbselectv1.Cell_builder{Text: new(name)}.Build()}.Build(),
			}}.Build()}})
			if err != nil {
				t.Fatal(err)
			}
			return db.(engine.Editor).Apply(ctx, stmts)
		},
		There: func(t *testing.T, _ engine.DB, name string) bool {
			got, err := d.client.GetItem(context.WithoutCancel(t.Context()), &dynamodb.GetItemInput{TableName: new(table), Key: map[string]types.AttributeValue{"pk": s(name)}, ConsistentRead: new(true)})
			if err != nil {
				t.Fatal(err)
			}
			return len(got.Item) > 0
		},
		Sent: func(sent []byte, _ string) bool { return bytes.Contains(sent, []byte("ExecuteTransaction")) },
	})
}
