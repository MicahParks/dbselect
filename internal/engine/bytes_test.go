package engine

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var withBytes = positional.WithBytes(map[string]Bytes{"id": {
	Decode: func(param string) string { return "UNHEX(" + param + ")" },
	Hex:    func(expr string) string { return "HEX(" + expr + ")" },
}})

func TestWithBytesPredicate(t *testing.T) {
	filter := func(column string, set func(*dbselectv1.ColumnFilter_builder)) *dbselectv1.ColumnFilter {
		b := dbselectv1.ColumnFilter_builder{Column: proto.String(column)}
		set(&b)
		return b.Build()
	}
	contains := func(column, text string) *dbselectv1.ColumnFilter {
		return filter(column, func(b *dbselectv1.ColumnFilter_builder) { b.Contains = proto.String(text) })
	}
	tests := map[string]struct {
		filter *dbselectv1.ColumnFilter
		where  string
		args   []string
	}{
		"contains matches the hex past its \\x, in lower case": {
			filter: contains("id", `\xCAFE`),
			where:  " WHERE HEX(`id`) LIKE ? ESCAPE '!'",
			args:   []string{"%cafe%"},
		},
		"contains of the hex alone":  {filter: contains("id", "Fe0"), where: " WHERE HEX(`id`) LIKE ? ESCAPE '!'", args: []string{"%fe0%"}},
		"contains of another column": {filter: contains("name", `\xCAFE`), where: " WHERE CAST(`name` AS CHAR) LIKE ? ESCAPE '!'", args: []string{`%\xCAFE%`}},
		"equals is decoded": {
			filter: filter("id", func(b *dbselectv1.ColumnFilter_builder) { b.Equals = proto.String(`\x00ff`) }),
			where:  " WHERE `id` = UNHEX(?)",
			args:   []string{`\x00ff`},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			where, args, err := withBytes.Predicate([]*dbselectv1.ColumnFilter{tt.filter}, "")
			if err != nil || where != tt.where || !slices.Equal(args, tt.args) {
				t.Errorf("got %q %q, %v; want %q %q", where, args, err, tt.where, tt.args)
			}
		})
	}
}

func TestWithBytesChanges(t *testing.T) {
	key := func(text string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
	}
	set := func(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
		return dbselectv1.CellChange_builder{Column: proto.String(column), Value: value}.Build()
	}
	update := func(k string, changes ...*dbselectv1.CellChange) Changes {
		return Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(k), Changes: changes}.Build()}}
	}
	insert := func(values ...*dbselectv1.CellChange) Changes {
		return Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: values}.Build()}}
	}
	tests := map[string]struct {
		changes Changes
		display string
		refused bool
	}{
		"an edit of the key, found by it": {
			changes: update(`\x00ff`, set("id", cell("0a0b")), set("name", cell(`\x`))),
			display: "UPDATE `t` SET `id` = UNHEX('0a0b'), `name` = '\\x' WHERE `id` = UNHEX('\\x00ff');",
		},
		"a delete": {
			changes: Changes{Deletes: []*dbselectv1.RowKey{key(`\x00ff`)}},
			display: "DELETE FROM `t` WHERE `id` = UNHEX('\\x00ff');",
		},
		"an insert of empty bytes and NULL": {
			changes: insert(set("id", cell(`\x`)), set("name", null())),
			display: "INSERT INTO `t` (`id`, `name`) VALUES (UNHEX('\\x'), NULL);",
		},
		"NULL for bytes":              {changes: update(`\x00`, set("id", null())), display: "UPDATE `t` SET `id` = UNHEX(NULL) WHERE `id` = UNHEX('\\x00');"},
		"text that is not hex":        {changes: update(`\x00`, set("id", cell("hello"))), refused: true},
		"an odd number of hex digits": {changes: insert(set("id", cell(`\xabc`))), refused: true},
		"hex after a \\X":             {changes: insert(set("id", cell(`\Xab`))), refused: true},
		"a key that is not hex":       {changes: Changes{Deletes: []*dbselectv1.RowKey{key("0x00")}}, refused: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stmts, err := withBytes.Changes("`t`", []string{"id"}, tt.changes)
			if tt.refused {
				if !errors.Is(err, ErrNotHex) {
					t.Errorf("err = %v", err)
				}
				return
			}
			if err != nil || len(stmts) != 1 || stmts[0].Display != tt.display {
				t.Errorf("got %v, %v; want %s", Displays(stmts), err, tt.display)
			}
		})
	}
}

func TestCheckBytes(t *testing.T) {
	row := func(cells ...*dbselectv1.Cell) *dbselectv1.Row { return dbselectv1.Row_builder{Cells: cells}.Build() }
	tests := map[string]struct {
		rows []*dbselectv1.Row
		row  uint64
	}{
		"hex, with its \\x or without, and NULL": {rows: []*dbselectv1.Row{row(cell(`\x00ff`), cell("x")), row(cell("00FF"), cell("y")), row(null(), cell("z"))}},
		"the second row's text that is not hex":  {rows: []*dbselectv1.Row{row(cell("00"), cell("x")), row(cell("hello"), cell("y"))}, row: 11},
		"another column's text":                  {rows: []*dbselectv1.Row{row(cell("00"), cell("hello"))}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := withBytes.CheckBytes([]string{"id", "name"}, tt.rows, 10)
			var refused *RowError
			if tt.row == 0 && err != nil || tt.row != 0 && (!errors.As(err, &refused) || refused.Row != tt.row || !errors.Is(err, ErrNotHex)) {
				t.Errorf("err = %v", err)
			}
		})
	}
}
