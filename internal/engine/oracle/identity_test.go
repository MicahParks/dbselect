package oracle

import (
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestIdentityOfAnOlderFile compares a schema with its snapshot file of 1.2.0, which has "identity" for an identity
// GENERATED ALWAYS too.
func TestIdentityOfAnOlderFile(t *testing.T) {
	snapshot := func(identity string) *engine.SchemaSnapshot {
		return &engine.SchemaSnapshot{Schema: "S", Relations: []*dbselectv1.RelationDetails{dbselectv1.RelationDetails_builder{
			Schema: proto.String("S"), Name: proto.String("T"), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
			Columns: []*dbselectv1.ColumnDetails{dbselectv1.ColumnDetails_builder{
				Name: proto.String("ID"), DataType: proto.String("NUMBER"), Identity: proto.String(identity),
			}.Build()},
		}.Build()}}
	}
	for _, tt := range []struct {
		source, target string
		same           bool
	}{{"identity", alwaysIdentity, true}, {alwaysIdentity, "identity", true}, {"", alwaysIdentity, false}} {
		found := engine.Compare(snapshot(tt.source), snapshot(tt.target), (*DB)(nil).Comparison())
		if same := len(found) == 0; same != tt.same {
			t.Errorf("%q and %q: %v", tt.source, tt.target, found)
		}
	}
}
