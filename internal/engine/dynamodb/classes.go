package dynamodb

import (
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// cellIn is a value as the grid shows it in a column of these kinds, with its class where its text does not tell the
// value: a string that reads as another of them, and a set or bytes within a document.
func cellIn(kinds []string, v types.AttributeValue) *dbselectv1.Cell {
	cell := cellOf(v)
	if v == nil || cell.GetIsNull() {
		return cell
	}
	kind := kindOf(v)
	if (kind == kindM || kind == kindL) && hides(v) {
		cell.SetClass(dbselectv1.CellClass_CELL_CLASS_ENCODED)
		return cell
	}
	if len(kinds) < 2 {
		return cell
	}
	if read, err := valueOf(kinds, cell); err != nil || kindOf(read) != kind {
		cell.SetClass(dbselectv1.CellClass_CELL_CLASS_ENCODED)
		if kind == kindS {
			cell.SetClass(dbselectv1.CellClass_CELL_CLASS_TEXT)
		}
	}
	return cell
}

// hides reports a document that holds a set, which JSON shows as a list, or bytes, which it shows as their base64.
func hides(v types.AttributeValue) bool {
	switch v := v.(type) {
	case *types.AttributeValueMemberB, *types.AttributeValueMemberSS, *types.AttributeValueMemberNS, *types.AttributeValueMemberBS:
		return true
	case *types.AttributeValueMemberM:
		for _, item := range v.Value {
			if hides(item) {
				return true
			}
		}
	case *types.AttributeValueMemberL:
		for _, item := range v.Value {
			if hides(item) {
				return true
			}
		}
	}
	return false
}
