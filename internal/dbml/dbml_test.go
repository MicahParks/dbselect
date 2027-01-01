package dbml

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// everything uses each construct a schema has in DBML, and those a schema has no place for.
const everything = `---
title: front matter
---
// A comment, and one
/* of two
   lines */
Project shop {
  database_type: 'PostgreSQL'
  Note: '''
    # Shop
  '''
}

Table core.users as U [headercolor: #3498DB, note: 'who buys'] {
  id integer [pk, increment]
  "full name" varchar(255) [not null, unique, note: 'it\'s "quoted"']
  created_at timestamp [default: ` + "`now()`" + `]
  score decimal(10, 2) [default: -1.5, null]
  active bool [default: true]
  manager_id int [ref: > U.id]
  note text [default: 'n']
  indexes varchar
  tags text[] [default: null]
  grid int[3][3]
  status order_status [not null, default: order_status.new]
}

TablePartial base [note: 'from the base'] {
  id bigint [pk]
  made timestamptz [not null]
  indexes {
    made [name: 'made_idx']
  }
}

TablePartial soft {
  made timestamp
  gone timestamptz
  checks {
    ` + "`gone > made`" + ` [name: 'gone_later']
  }
}

Table orders {
  ~base
  user_id integer
  ~soft
  country varchar(2) pk
  "unit price" "numeric(10,2)"
  state core.state [check: ` + "`state <> ''`" + `]

  indexes {
    (user_id, country) [unique, name: "orders_pair", type: btree]
    user_id
    (` + "`lower(country)`" + `, user_id [desc]) [type: hash, note: 'expression']
  }

  checks {
    ` + "`user_id > 0`" + ` [name: 'positive']
  }

  Note: '''
    Of two lines,
      the second indented.
  '''
}

Enum order_status {
  new [note: 'just made']
  "in progress"
  1
}

enum core.state as S { a b }

Ref orders_user: orders.user_id > core.users.id [delete: cascade, update: no action, color: #79AD51]
Ref {
  orders.(user_id, country) <> core.users.(id, "full name")
}
Ref: core.users.id - orders.id
Ref: core.users.id <? orders.user_id [delete: set null]

TableGroup sales [color: #345] {
  orders
  Note: 'grouped'
}

Note sticky { 'on the canvas' }

DiagramView all { Tables { * } }

records orders(id, user_id) {
  1, 2
  3, null
}
`

func TestParse(t *testing.T) {
	file, err := Parse(t.Context(), everything)
	if err != nil {
		t.Fatal(err)
	}
	if file.DatabaseType != "PostgreSQL" || !slices.Equal(file.Schemas(), []string{"core", ""}) || len(file.Passed) != 1 {
		t.Fatalf("got %q, %q, %v", file.DatabaseType, file.Schemas(), file.Passed)
	}
	column := func(c *Column) string {
		out := c.Name + " " + c.Type.Text + c.Type.Array
		for _, setting := range []struct {
			set  bool
			text string
		}{{c.PrimaryKey, "pk"}, {c.Increment, "increment"}, {c.NotNull, "not null"}, {c.Null, "null"}, {c.Unique, "unique"}, {c.Type.Enum != nil, "enum"}} {
			if setting.set {
				out += " " + setting.text
			}
		}
		if c.Default != nil {
			out += fmt.Sprintf(" default %d %s", c.Default.Kind, c.Default.Text)
		}
		for _, check := range c.Checks {
			out += " check " + check.Expression
		}
		if c.Note != "" {
			out += " note " + c.Note
		}
		return out
	}
	want := map[string][]string{
		"users": {
			"id integer pk increment", `full name varchar(255) not null unique note it's "quoted"`, "created_at timestamp default 4 now()",
			"score decimal(10,2) null default 0 -1.5", "active bool default 2 true", "manager_id int", "note text default 1 n", "indexes varchar",
			"tags text[] default 3 ", "grid int[][]", "status order_status not null enum default 1 new",
		},
		"orders": {
			"id bigint pk", "user_id integer", "made timestamp", "gone timestamptz", "country varchar(2) pk", "unit price numeric(10,2)",
			"state core.state enum check state <> ''",
		},
	}
	for _, table := range file.Tables {
		var got []string
		for _, c := range table.Columns {
			got = append(got, column(c))
		}
		if !slices.Equal(got, want[table.Name]) {
			t.Errorf("%s:\n got %q\nwant %q", table.Name, got, want[table.Name])
		}
	}
	orders := file.Tables[1]
	if orders.Note != "Of two lines,\n  the second indented." || file.Tables[0].Note != "who buys" {
		t.Errorf("notes %q and %q", orders.Note, file.Tables[0].Note)
	}
	var indexes []string
	for _, i := range orders.Indexes {
		indexes = append(indexes, fmt.Sprintf("%s%v %t %s", i.Name, i.Parts, i.Unique, i.Method))
	}
	if want := []string{
		"orders_pair[{user_id false false} {country false false}] true btree", "[{user_id false false}] false ",
		"[{lower(country) true false} {user_id false true}] false hash", "made_idx[{made false false}] false ",
	}; !slices.Equal(indexes, want) {
		t.Errorf("indexes %q\nwant %q", indexes, want)
	}
	if len(orders.Checks) != 2 || orders.Checks[0].Name != "positive" || orders.Checks[1].Expression != "gone > made" {
		t.Errorf("checks %v", orders.Checks)
	}
	if labels := file.Enums[0].Labels; !slices.Equal(labels, []string{"new", "in progress", "1"}) {
		t.Errorf("labels %q", labels)
	}
	var refs []string
	for _, r := range file.Refs {
		refs = append(refs, strings.TrimSpace(fmt.Sprintf("%s %s%v>%s%v %s %s %v", r.Name, r.Table.Name, r.Columns, r.To.Name, r.ToColumns, r.OnDelete, r.OnUpdate, r.Many)))
	}
	if want := []string{
		"orders_user orders[user_id]>users[id] CASCADE NO ACTION false", "orders[user_id country]>users[id full name]   true", "orders[id]>users[id]   false",
		"orders[user_id]>users[id] SET NULL  false", "users[manager_id]>users[id]   false",
	}; !slices.Equal(refs, want) {
		t.Errorf("references %q\nwant %q", refs, want)
	}
}

// TestParsePublic has a file name the schema public in one place and leave it out in another.
func TestParsePublic(t *testing.T) {
	file, err := Parse(t.Context(), "Table public.a { id int [pk] }\nTable b { a_id int [ref: > a.id] }")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(file.Schemas(), []string{"public"}) || len(file.Refs) != 1 {
		t.Fatalf("got %q and %d references", file.Schemas(), len(file.Refs))
	}
}

func TestParseErrors(t *testing.T) {
	tests := map[string]struct{ text, want string }{
		"sql":                {"CREATE TABLE a (id int);", "line 1, column 1: CREATE is none of DBML's elements"},
		"sql comment":        {"-- a dump\nTable a { id int }", "line 1, column 1: expected Table, Enum, Ref"},
		"no name":            {"Table {\n  id int\n}", "line 1, column 7: expected the table's name, found {"},
		"no type":            {"Table a {\n  id\n  b int\n}", "line 3, column 3: column id needs a type, found b"},
		"two word type":      {"Table a {\n  id double precision\n}", "line 2, column 13: expected the column's [settings]"},
		"unknown setting":    {"Table a {\n  id int [pq]\n}", "line 2, column 11: pq is no setting here"},
		"settings unclosed":  {"Table a {\n  id int [pk\n}", "line 3, column 1: expected , or ] after the setting pk"},
		"table unclosed":     {"Table a {\n  id int\n", "line 1, column 9: the table is never closed"},
		"text unclosed":      {"Table a {\n  id int [note: 'n]\n}", "line 2, column 17: the quote opened here is never closed"},
		"block unclosed":     {"Table a {\n  Note: '''n\n}", "line 2, column 9: the quote opened here"},
		"comment unclosed":   {"/* Table a { id int }", "line 1, column 1: the comment opened here"},
		"expression":         {"Table a {\n  id int [default: `now()]\n}", "line 2, column 20: the expression opened here"},
		"no table to":        {"Table a { id int }\nRef: a.id > b.id", "line 2, column 13: the file has no table b"},
		"no column to":       {"Table a { id int }\nRef: a.id > a.b", "line 2, column 13: a has no column b"},
		"uneven":             {"Table a { b int\n c int }\nRef: a.(b, c) > a.b", "line 3, column 6: a reference has as many columns"},
		"table twice":        {"Table a { id int }\nTable a { id int }", "line 2, column 1: the table a is already on line 1"},
		"column twice":       {"Table a {\n  id int\n  id int\n}", "line 3, column 1: a has the column id twice"},
		"value twice":        {"Enum a {\n  b\n  b\n}", "line 3, column 3: the enum a has b twice"},
		"index of nothing":   {"Table a {\n  id int\n  indexes {\n    b\n  }\n}", "line 4, column 1: a has no column b to index"},
		"no partial":         {"Table a {\n  ~b\n}", "line 2, column 4: the file has no partial b"},
		"no column":          {"Table a { }", "line 1, column 1: the table a has no column"},
		"action":             {"Table a { id int }\nRef: a.id > a.id [delete: explode]", "line 2, column 19: delete is cascade"},
		"another file":       {"use * from './other'", "line 1, column 1: use takes tables from another file"},
		"null and not null":  {"Table a { id int [null, not null] }", "column id is both null and not null"},
		"not text":           {"Table a \x00", "line 1, column 1: the file is not text"},
		"zero byte in names": {`Table "a\0b" { id int }`, "has a zero byte"},
		"stray sign":         {"Table a { id int } §", "line 1, column 20: unexpected '§'"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(t.Context(), tt.text)
			var place *Error
			if !errors.As(err, &place) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}

// TestParseHostile has files made to take a parser's stack, memory, or time.
func TestParseHostile(t *testing.T) {
	var wide strings.Builder
	wide.WriteString("TablePartial p {\n")
	for i := range maxParts - 1 {
		fmt.Fprintf(&wide, "c%d int\n", i)
	}
	wide.WriteString("}\n")
	for i := range maxTables - 1 {
		fmt.Fprintf(&wide, "Table t%d { ~p }\n", i)
	}
	var again strings.Builder
	again.WriteString("TablePartial p {\n c int\n indexes {\n")
	for i := range maxParts - 1 {
		fmt.Fprintf(&again, "i%d\n", i)
	}
	again.WriteString("}\n}\nTable a {\n" + strings.Repeat("~p\n", maxParts) + "}\n")
	tests := map[string]string{
		"brackets":     "TableGroup g " + strings.Repeat("{", 1<<20),
		"notes":        "Table a { id int [note: " + strings.Repeat("[", 1<<20),
		"too many":     strings.Repeat("Table a { id int }\n", maxTables+1),
		"partials":     wide.String(),
		"columns":      "Table a {\n" + strings.Repeat("id int\n", 1<<18) + "}",
		"type":         "Table a { id " + strings.Repeat("a.", 1<<20) + "b }",
		"settings":     "Table a { id int [" + strings.Repeat("a: 1,", 1<<18),
		"signs":        "Table a { id int [default: " + strings.Repeat("-", 1<<20) + "1",
		"quotes":       strings.Repeat("'", MaxSize),
		"backslashes":  "Table a { id int [note: '" + strings.Repeat(`\`, 1<<20),
		"front matter": "---\n" + strings.Repeat("a\n", 1<<20),
		"one partial":  again.String(),
		"arrays":       "Table a { id int" + strings.Repeat("[]", 1<<18) + " }",
		"words":        "Table a { id int [" + strings.Repeat("a ", 1<<18) + "] }",
		"value words":  "Table a { id int [default: " + strings.Repeat("a ", 1<<18) + "] }",
		"value names":  "Table a { id int [note: a" + strings.Repeat(".a", 1<<18) + "] }",
		"checks":       "Table a { id int [" + strings.Repeat("check: `a`,", 1<<18) + "] }",
		"larger":       strings.Repeat(" ", MaxSize+1),
	}
	for name, text := range tests {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			if _, err := Parse(t.Context(), text); err == nil {
				t.Fatal("parsed")
			} else if len(err.Error()) > 400 {
				t.Fatalf("an error of %d bytes", len(err.Error()))
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Fatalf("took %s", took)
			}
		})
	}
}

func TestParseCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, text := range map[string]string{
		"as it reads":    "Note a { " + strings.Repeat("a ", 2048),
		"as it resolves": "Table a { id int }",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(ctx, text); !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	f.Add(everything)
	f.Fuzz(func(t *testing.T, text string) {
		file, err := Parse(t.Context(), text)
		var place *Error
		if err != nil && !errors.As(err, &place) && !errors.Is(err, ErrTooLarge) {
			t.Fatal(err)
		}
		if err == nil && file == nil {
			t.Fatal("no file and no error")
		}
	})
}
