package firebird

import (
	"fmt"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	uuidText = `HEX_DECODE(TRIM(LEADING '\x' FROM CAST(%s AS VARCHAR(34) CHARACTER SET ASCII)))`
	blobText = `HEX_DECODE(TRIM(LEADING '\x' FROM CAST(%s AS BLOB SUB_TYPE TEXT)))`
)

func TestTyped(t *testing.T) {
	typed := typedFor([]declaredColumn{
		{name: "ID", declared: "char(16) character set octets"},
		{name: "HASH", declared: "varchar(32) character set octets"},
		{name: "WIDE", declared: "varchar(20000) character set octets"},
		{name: "PHOTO", declared: "blob sub_type binary"},
		{name: "N", declared: "integer"},
		{name: "NAME", declared: "char(16)"},
		{name: "TAGS", declared: "char(4) character set octets[3]"},
	})
	const hexed, text = "LOWER(CAST(HEX_ENCODE(%s) AS BLOB SUB_TYPE TEXT))", "CAST(%s AS BLOB SUB_TYPE TEXT CHARACTER SET UTF8) COLLATE UNICODE_CI"
	tests := map[string]struct {
		column   string
		value    string
		contains string
	}{
		"a UUID, as \\x and its 32 digits": {column: "ID", value: fmt.Sprintf(uuidText, "?"), contains: hexed},
		"a VARCHAR of bytes":               {column: "HASH", value: `HEX_DECODE(TRIM(LEADING '\x' FROM CAST(? AS VARCHAR(66) CHARACTER SET ASCII)))`, contains: hexed},
		"bytes longer than a VARCHAR":      {column: "WIDE", value: fmt.Sprintf(blobText, "?"), contains: hexed},
		"a binary BLOB":                    {column: "PHOTO", value: fmt.Sprintf(blobText, "?"), contains: hexed},
		"a number":                         {column: "N", value: "?", contains: text},
		"text":                             {column: "NAME", value: "?", contains: text},
		"an array of bytes":                {column: "TAGS", value: "?", contains: text},
		"no column of the relation":        {column: "OTHER", value: "?", contains: text},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got, want := typed.InsertSQL(quote("T"), []string{tt.column}, 1), `INSERT INTO "T" ("`+tt.column+`") VALUES (`+tt.value+")"; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			filter := dbselectv1.ColumnFilter_builder{Column: proto.String(tt.column), Contains: proto.String("ab")}.Build()
			where, _, err := typed.Predicate([]*dbselectv1.ColumnFilter{filter}, "")
			if want := " WHERE " + fmt.Sprintf(tt.contains, quote(tt.column)) + " LIKE ? ESCAPE '!'"; err != nil || where != want {
				t.Errorf("got %s, %v; want %s", where, err, want)
			}
		})
	}
}

func TestTypedChanges(t *testing.T) {
	typed := typedFor([]declaredColumn{{name: "ID", declared: "char(16) character set octets"}, {name: "N", declared: "integer"}})
	const id, next = `\x00112233445566778899aabbccddeeff`, `\xffeeddccbbaa99887766554433221100`
	set := func(column, text string) *dbselectv1.CellChange { return change(column, cell(text)) }
	decoded := func(param string) string { return fmt.Sprintf(uuidText, param) }
	tests := map[string]struct {
		changes engine.Changes
		sql     string
		display string
	}{
		"an edit of the key, found by it": {
			changes: engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(id), Changes: []*dbselectv1.CellChange{set("ID", next), set("N", "2")}}.Build()}},
			sql:     `UPDATE "T" SET "ID" = ` + decoded("?") + `, "N" = ? WHERE "ID" = ` + decoded("?"),
			display: `UPDATE "T" SET "ID" = ` + decoded(`'`+next+`'`) + `, "N" = 2 WHERE "ID" = ` + decoded(`'`+id+`'`) + ";",
		},
		"a delete by the key": {
			changes: engine.Changes{Deletes: []*dbselectv1.RowKey{key(id)}},
			sql:     `DELETE FROM "T" WHERE "ID" = ` + decoded("?"),
			display: `DELETE FROM "T" WHERE "ID" = ` + decoded(`'`+id+`'`) + ";",
		},
		"an insert": {
			changes: engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{set("ID", id), set("N", "1")}}.Build()}},
			sql:     `INSERT INTO "T" ("ID", "N") VALUES (` + decoded("?") + `, ?)`,
			display: `INSERT INTO "T" ("ID", "N") VALUES (` + decoded(`'`+id+`'`) + `, 1);`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stmts, err := typed.Changes(quote("T"), []string{"ID"}, tt.changes)
			if err != nil || len(stmts) != 1 {
				t.Fatalf("%v, %v", stmts, err)
			}
			if stmts[0].SQL != tt.sql || stmts[0].Display != tt.display {
				t.Errorf("SQL = %s\nshown = %s\nwant %s\nand %s", stmts[0].SQL, stmts[0].Display, tt.sql, tt.display)
			}
		})
	}
}

func TestParamBytes(t *testing.T) {
	tests := map[string]struct {
		declared string
		want     int
	}{
		"a UUID's text, \\x and its 32 digits": {declared: "char(16) character set octets", want: 34 + 2 + 2},
		"bytes past a VARCHAR, a BLOB's id":    {declared: "varchar(20000) character set octets", want: 8 + 2},
		"text of up to four bytes a character": {declared: "varchar(10)", want: 40 + 2 + 2},
		"an integer":                           {declared: "integer", want: 8 + 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := paramBytes(tt.declared); got != tt.want {
				t.Errorf("paramBytes(%s) = %d, want %d", tt.declared, got, tt.want)
			}
		})
	}
}
