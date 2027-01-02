package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestInexact holds the rare values whose text stores another to what an edit says of them, and the common ones beside
// them to nothing.
func TestInexact(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, url string) {
		enginetest.Inexact(t, enginetest.Inexactness{
			DB: openAs(t, url, "dbselect"), Schema: "dbo",
			Stored: func(columnType string) string {
				if columnType == "NTEXT" {
					return "CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), CONVERT(NVARCHAR(MAX), c)), 2)"
				}
				return "CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), c), 2)"
			},
			Values: []enginetest.Rare{
				{Type: "NVARCHAR(20)", Value: "N'a' + NCHAR(0xD83D) + N'b'", Page: half, Query: mayHalf}, {Type: "NVARCHAR(MAX)", Value: "N'a' + NCHAR(65533) + NCHAR(0xDE00)", Page: half, Query: mayHalf},
				{Type: "NTEXT", Value: "N'a' + NCHAR(0xD83D)", Page: half, Query: mayHalf}, {Type: "SQL_VARIANT", Value: "N'a' + NCHAR(0xD83D)", Page: half, Query: mayHalf},
				{Type: "NVARCHAR(20)", Value: "N'a' + NCHAR(65533) + N'b'", Query: mayHalf}, {Type: "NCHAR(5)", Value: "N'😀é'"}, {Type: "VARCHAR(20) COLLATE Latin1_General_100_CI_AS_SC_UTF8", Value: "N'a' + NCHAR(65533)", Query: mayHalf},
				{Type: "FLOAT", Value: "-1E0 * 0E0"}, {Type: "REAL", Value: "CONVERT(REAL, -1E0 * 0E0)"},
				{Type: "FLOAT", Value: "0"}, {Type: "FLOAT", Value: "-1E-300"}, {Type: "DECIMAL(5, 2)", Value: "-0.00"},
			},
		})
	})
}
