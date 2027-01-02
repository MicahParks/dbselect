package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dbml"
)

// fileWords are an engine's as a test needs them: a few types, and a name found in any case.
var fileWords = FileWords{
	Engine: "TestSQL", Folds: true, Identity: "always",
	Types: map[string]FileType{
		"int": {Name: "integer"}, "integer": {Name: "integer"}, "text": {Name: "text"}, "varchar": {Name: "varchar%", Min: 1, Max: 1},
		"decimal": {Name: "decimal%", Max: 2, Scaled: true}, "timestamp": {Name: "timestamp%", Max: 1},
	},
}

func compareText(t *testing.T, text string, target *SchemaSnapshot, w FileWords) ([]*dbselectv1.SchemaDifference, *dbselectv1.SchemaFileReport) {
	t.Helper()
	file, err := dbml.Parse(t.Context(), text)
	if err != nil {
		t.Fatal(err)
	}
	differences, report, err := CompareDBML(t.Context(), file, "", FileTarget{Schema: target, Listed: &dbselectv1.Schema{}, Comparison: testComparison, Words: w, Comments: true})
	if err != nil {
		t.Fatal(err)
	}
	return differences, report
}

func ids(ds []*dbselectv1.SchemaDifference) []string {
	var out []string
	for _, d := range ds {
		id := d.GetId() + " " + strings.ToLower(strings.TrimPrefix(d.GetAction().String(), "DIFFERENCE_ACTION_"))
		if !d.HasChange() {
			id += " by hand"
		}
		out = append(out, id)
	}
	return out
}

// TestCompareDBML has a file say less than a table, the same in other words, and more.
func TestCompareDBML(t *testing.T) {
	column := func(name, dataType, value string, nullable bool) *dbselectv1.ColumnDetails {
		return dbselectv1.ColumnDetails_builder{Name: new(name), DataType: new(dataType), DefaultValue: new(value), Nullable: new(nullable)}.Build()
	}
	target := &SchemaSnapshot{Schema: "shop", Relations: []*dbselectv1.RelationDetails{
		dbselectv1.RelationDetails_builder{
			Schema: new("shop"), Name: new("orders"), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Comment: new("all of them"), PrimaryKey: []string{"id"},
			Columns: []*dbselectv1.ColumnDetails{
				column("id", "integer", "", false), column("total", "decimal(10,2)", "0.00", false), column("placed", "timestamp", "now()", true), column("extra", "geometry", "", true),
			},
			Constraints: []*dbselectv1.Constraint{
				dbselectv1.Constraint_builder{Name: new("orders_pkey"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum(), Columns: []string{"id"}}.Build(),
				dbselectv1.Constraint_builder{Name: new("orders_total"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new("(total >= 0)")}.Build(),
			},
			Indexes:  []*dbselectv1.Index{dbselectv1.Index_builder{Name: new("orders_placed"), Columns: []string{"placed"}}.Build()},
			Triggers: []*dbselectv1.Trigger{dbselectv1.Trigger_builder{Name: new("orders_trg"), Enabled: new(true)}.Build()},
		}.Build(),
		dbselectv1.RelationDetails_builder{Schema: new("shop"), Name: new("customers"), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Columns: []*dbselectv1.ColumnDetails{column("id", "integer", "", true)}}.Build(),
		dbselectv1.RelationDetails_builder{Schema: new("shop"), Name: new("recent"), Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), ViewQuery: new("SELECT 1")}.Build(),
	}}
	tests := map[string]struct {
		text                 string
		want, absent, notes  []string
		leftOut, withoutThem []string
	}{
		"the same in other words": {
			text: "Table Orders {\n ID int [pk]\n total \"DECIMAL( 10 , 2 )\" [not null, default: 0]\n placed timestamp [default: `NOW()`]\n checks { `total >= 0` } }",
			absent: []string{
				"comment on orders", "orders.extra", "index orders_placed on orders", "customers",
			},
		},
		"says nothing of what it has": {
			text: "Table orders { id int\n extra geometry }",
			absent: []string{
				"comment on orders", "NOT NULL on orders.id", "orders.total", "orders.placed", "primary key orders_pkey on orders", "check orders_total on orders",
				"index orders_placed on orders", "customers",
			},
		},
		"changes": {
			text: "Table orders [note: 'new'] { id int [pk]\n total decimal(12,2) [null, default: null]\n placed timestamp [default: '2026']\n indexes { (placed, id) [name: 'orders_placed'] } }",
			want: []string{
				"table:orders/index:orders_placed change", "table:orders/column:placed change", "table:orders/column:total change", "table:orders/comment change",
			},
			absent: []string{"orders.extra", "check orders_total on orders", "customers"},
		},
		"a type it does not know": {
			text: "Table orders { id int\n total money2\n state money3\n indexes { state } }\nTable lines { id int [pk]\n total money2 [unique]\n note varchar }\nTable bare { id money2 [pk]\n b int }",
			want: []string{"table:bare add by hand", "table:lines add"},
			absent: []string{
				"comment on orders", "NOT NULL on orders.id", "orders.placed", "orders.extra", "primary key orders_pkey on orders", "check orders_total on orders",
				"index orders_placed on orders", "customers",
			},
			leftOut: []string{
				"orders.total money2: not a type TestSQL has", "orders.state money3: not a type TestSQL has", "lines.total money2: not a type TestSQL has",
				"lines.note varchar: varchar needs a length on TestSQL", "bare.id money2: not a type TestSQL has",
			},
			withoutThem: []string{"bare: id", "lines: total, note"},
			notes:       []string{"an index of orders is left out with its column state", "the unique key of lines is left out with its column total"},
		},
		"references": {
			text: "Table lines { id int [pk]\n order_id int [ref: > orders.id]\n c int }\nTable orders { id int }\nRef: lines.c <> orders.id\nRef named: lines.c > orders.id [delete: cascade]",
			want: []string{"table:lines add"},
			absent: []string{
				"comment on orders", "NOT NULL on orders.id", "orders.total", "orders.placed", "orders.extra", "primary key orders_pkey on orders", "check orders_total on orders",
				"index orders_placed on orders", "customers",
			},
			notes: []string{"lines and orders reference each other many to many, which takes a table between them"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			differences, report := compareText(t, tt.text, target, fileWords)
			if got := ids(differences); !slices.Equal(got, tt.want) {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
			var absent, leftOut, without, notes []string
			for _, a := range report.GetAbsent() {
				absent = append(absent, a.GetName())
			}
			for _, c := range report.GetLeftOut() {
				leftOut = append(leftOut, c.GetTable()+"."+c.GetColumn()+" "+c.GetText()+": "+c.GetReason())
			}
			for _, d := range differences {
				if len(d.GetWithout()) > 0 {
					without = append(without, d.GetObject()+": "+strings.Join(d.GetWithout(), ", "))
				}
			}
			for _, n := range report.GetNotes() {
				notes = append(notes, n.GetText())
			}
			slices.Sort(absent)
			for what, lists := range map[string][2][]string{
				"absent": {absent, slices.Sorted(slices.Values(tt.absent))}, "left out": {leftOut, tt.leftOut}, "without": {without, tt.withoutThem}, "notes": {notes, tt.notes},
			} {
				if !slices.Equal(lists[0], lists[1]) {
					t.Errorf("%s %q\nwant %q", what, lists[0], lists[1])
				}
			}
		})
	}
}

// TestDBMLNeverSaysOtherSQL has a file carry SQL where a type, a default, a check, and a name go.
func TestDBMLNeverSaysOtherSQL(t *testing.T) {
	const attack = "DROP TABLE orders"
	tests := map[string]string{
		"type":                "Table t { id int\n a \"int); DROP TABLE orders; --\" }",
		"type's argument":     "Table t { id int\n a \"varchar(1); DROP TABLE orders\" }",
		"type's words":        "Table t { id int\n a \"int DEFAULT (DROP TABLE orders)\" }",
		"array":               "Table t { id int\n a \"int[]; DROP TABLE orders\" }",
		"default":             "Table t { id int\n a int [default: `0); DROP TABLE orders; --`] }",
		"default's comment":   "Table t { id int\n a int [default: `0 /* DROP TABLE orders */`] }",
		"default's quote":     "Table t { id int\n a int [default: `'\\' || DROP TABLE orders --'`] }",
		"default's query":     "Table t { id int\n a int [default: `(SELECT 1 FROM x) DROP TABLE orders`] }",
		"check":               "Table t { id int\n a int\n checks { `a > 0); DROP TABLE orders; --` } }",
		"check's second word": "Table t { id int\n a int [check: `a > 0 DROP TABLE orders`] }",
		"dollar quote":        "Table t { id int\n a int [default: `$$ DROP TABLE orders $$`] }",
	}
	any := FileWords{Engine: "AnySQL"}
	for name, text := range tests {
		for _, w := range []FileWords{fileWords, any} {
			t.Run(name+" on "+w.Engine, func(t *testing.T) {
				differences, _ := compareText(t, text, &SchemaSnapshot{Schema: "shop"}, w)
				for _, d := range differences {
					if d.HasChange() && strings.Contains(d.GetChange().String(), attack) {
						t.Fatalf("%s", d.GetChange())
					}
				}
			})
		}
	}
	// A text says it as a text alone, whatever is in it.
	text := "Table t { id int\n a text [default: '\\'; DROP TABLE orders; --', note: '\\'; DROP TABLE orders'] }"
	differences, _ := compareText(t, text, &SchemaSnapshot{Schema: "shop"}, fileWords)
	if got := differences[0].GetChange().GetCreateTable().GetTable().GetColumns()[1].GetDefaultValue(); got != "'''; DROP TABLE orders; --'" {
		t.Fatalf("got %s", got)
	}
}

func TestFileExpression(t *testing.T) {
	allowed := []string{
		"now()", "CURRENT_TIMESTAMP", "-1.5e3", "'it''s'", "nextval('a'::regclass)", "('{}'::jsonb)", "gen_random_uuid()", "DATE '2026-01-01'", "N'n'", "a > 0 AND NOT (b IS NULL)",
		"state IN ('a', 'b')", "state = ANY (ARRAY['a'::text, 'b'::text])", "price BETWEEN 0 AND 10", "CASE WHEN a > 0 THEN 1 ELSE 0 END", "CAST(a AS numeric(10,2))",
		"lower(name) LIKE 'a%'", "(1 + 2) * 3", "timezone('utc'::text, now())", "now() AT TIME ZONE 'utc'", "a[1]", `"Unit Price" >= (0)::numeric`, "a || 'b'",
	}
	for _, text := range allowed {
		if err := fileWords.expression(text); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	refused := []string{
		"", ";", "0; DROP TABLE a", "0 -- a", "0 /* a */", "(SELECT 1)", "0 NOT NULL", "0 PRIMARY KEY", "0, b int", "0) , (1", "'a", "'a\\'", "$$a$$", "a b", "DEFAULT 1",
		"0 CHECK (true)", "now() ON UPDATE now()", "1 COLLATE x UNIQUE", "exec('a')", "a AS b", "(0", "0)", "f(", "CASE 1", "a.", "'a' 'b'", "@@version", "{fn now()}", "٣",
		strings.Repeat("(", 100) + "1" + strings.Repeat(")", 100), strings.Repeat("1+", maxExpression) + "1",
	}
	for _, text := range refused {
		if err := fileWords.expression(text); err == nil {
			t.Errorf("%.60s was allowed", text)
		} else if !utf8.ValidString(err.Error()) {
			t.Errorf("%.60s is refused with %q, which no message can hold", text, err)
		}
	}
}

func TestLooseExpression(t *testing.T) {
	tests := map[string]struct {
		a, b string
		same bool
	}{
		"case and space":         {"qty>0", "QTY  >  0", true},
		"parentheses":            {"((qty > 0) AND (total > 0))", "qty > 0 and total > 0", true},
		"cast":                   {"state <> 'a'::text", "state != 'a'", true},
		"quotes":                 {`"qty" > 0`, "qty > 0", true},
		"or in and":              {"(a > 0 OR b > 0) AND c > 0", "a > 0 OR b > 0 AND c > 0", false},
		"and in or":              {"a > 0 OR (b > 0 AND c > 0)", "a > 0 OR b > 0 AND c > 0", false},
		"arithmetic":             {"(a + b) * c > 0", "a + b * c > 0", false},
		"a call":                 {"length(a) > 0", "length a > 0", false},
		"text's case":            {"a = 'B'", "a = 'b'", false},
		"text with parentheses":  {"a = '(b)'", "a = 'b'", false},
		"cast to a long type":    {"a = 'x'::character varying(3) AND b", "a = 'x' AND b", true},
		"cast before a sentence": {"('1'::text OR b)", "'1' OR b", true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if a, b := fileWords.loose(tt.a), fileWords.loose(tt.b); (a == b) != tt.same {
				t.Fatalf("%q and %q", a, b)
			}
		})
	}
}

// TestDBMLText writes names and texts that would end what holds them.
func TestDBMLText(t *testing.T) {
	relation := func(name string, columns ...*dbselectv1.ColumnDetails) *dbselectv1.RelationDetails {
		return dbselectv1.RelationDetails_builder{Schema: new("shop"), Name: new(name), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Columns: columns}.Build()
	}
	awkward := relation("a \"b\"\n// c",
		dbselectv1.ColumnDetails_builder{Name: new("note"), DataType: new("text"), DefaultValue: new("'it''s \\ `one`'"), Comment: new("a'\n''' b"), Nullable: new(true)}.Build(),
		dbselectv1.ColumnDetails_builder{Name: new("b"), DataType: new("text"), DefaultValue: new("f(`x`)"), Nullable: new(true)}.Build(),
	)
	snapshot := &SchemaSnapshot{Schema: "shop", Relations: []*dbselectv1.RelationDetails{relation("z", dbselectv1.ColumnDetails_builder{Name: new("id"), DataType: new("integer")}.Build()), awkward}}
	listed := dbselectv1.Schema_builder{Name: new("shop"), Relations: []*dbselectv1.Relation{
		dbselectv1.Relation_builder{Name: new("v\nTable injected { id int }"), Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum()}.Build(),
	}}.Build()
	text, report, err := DBMLText(snapshot, listed, nil, testComparison, fileWords)
	if err != nil {
		t.Fatal(err)
	}
	want := `// DBML cannot say these, so they are left out:
//   1 default: b of a "b" // c
//   1 view: v Table injected { id int }

Table "a \"b\"\n// c" {
  "note" text [default: 'it\'s \\ ` + "`one`" + `', note: 'a\'\n\'\'\' b']
  b text
}

Table z {
  id integer [not null]
}
`
	if text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", text, want)
	}
	if !strings.HasPrefix(text, report.GetComment()) || report.GetTables() != 2 || report.GetNotes() != 1 {
		t.Errorf("report %s", report)
	}
	file, err := dbml.Parse(t.Context(), text)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Tables) != 2 || file.Tables[0].Name != "a \"b\"\n// c" || file.Tables[0].Columns[0].Note != "a'\n''' b" || file.Tables[0].Columns[0].Default.Text != "it's \\ `one`" {
		t.Errorf("read back %+v", file.Tables[0])
	}
	if _, _, err := DBMLText(snapshot, listed, []string{"gone"}, testComparison, fileWords); err == nil {
		t.Error("a table the schema has not was written")
	}
	if text, report, err := DBMLText(snapshot, listed, []string{"z"}, testComparison, fileWords); err != nil || !strings.HasPrefix(text, "Table z") || len(report.GetLeftOut()) != 0 {
		t.Errorf("one table: %v, %s", err, text)
	}
}

// TestCompareDBMLKeptKeys has a table with two keys, two references, and two indexes alike but for their names: the file
// says one of each, and the other is the target's own.
func TestCompareDBMLKeptKeys(t *testing.T) {
	foreignKey := func(name string) *dbselectv1.Constraint {
		return dbselectv1.Constraint_builder{Name: new(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: []string{"a"},
			ReferencedSchema: new("s"), ReferencedTable: new("p"), ReferencedColumns: []string{"id"}}.Build()
	}
	check := func(name string) *dbselectv1.Constraint {
		return dbselectv1.Constraint_builder{Name: new(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new("a > 0")}.Build()
	}
	index := func(name string) *dbselectv1.Index {
		return dbselectv1.Index_builder{Name: new(name), Columns: []string{"a"}, Method: new("btree"), Definition: new("CREATE INDEX " + name + " ON s.t (a)")}.Build()
	}
	table := func(name, column string) *dbselectv1.RelationDetails {
		return dbselectv1.RelationDetails_builder{Schema: new("s"), Name: new(name), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Options: new("WITH (fillfactor=70)"),
			Columns: []*dbselectv1.ColumnDetails{dbselectv1.ColumnDetails_builder{Name: new(column), DataType: new("integer"), Nullable: new(true), Collation: new("COLLATE x"), Beyond: new("INVISIBLE")}.Build()}}.Build()
	}
	held := table("t", "a")
	held.SetConstraints([]*dbselectv1.Constraint{foreignKey("f1"), foreignKey("f2"), check("c1"), check("c2")})
	held.SetIndexes([]*dbselectv1.Index{index("i1"), index("i2")})
	target := &SchemaSnapshot{Schema: "s", Relations: []*dbselectv1.RelationDetails{table("p", "id"), held}}
	for name, said := range map[string]string{
		"one of each, unnamed": "Ref: t.a > p.id",
		"the second of each":   "Ref f2: t.a > p.id",
		"both of each":         "Ref f2: t.a > p.id\nRef f1: t.a > p.id",
		"none":                 "",
	} {
		t.Run(name, func(t *testing.T) {
			body := map[string]string{
				"one of each, unnamed": "checks {\n `a > 0`\n }\n indexes {\n a\n }",
				"the second of each":   "checks {\n `a > 0` [name: 'c2']\n }\n indexes {\n a [name: 'i2']\n }",
				"both of each":         "checks {\n `a > 0` [name: 'c2']\n `a > 0` [name: 'c1']\n }\n indexes {\n a [name: 'i2']\n a [name: 'i1']\n }",
			}[name]
			differences, _ := compareText(t, "Table p {\n id integer\n}\nTable t {\n a integer\n "+body+"\n}\n"+said, target, fileWords)
			if len(differences) > 0 {
				t.Errorf("got %q, want none", ids(differences))
			}
		})
	}
}

// TestCompareDBMLMany compares four tables of 4,999 checks, as many as a file's may have, with themselves and with
// nothing: pair by pair, they would take minutes.
func TestCompareDBMLMany(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var text strings.Builder
	var held []*dbselectv1.RelationDetails
	for n := range 4 {
		r := dbselectv1.RelationDetails_builder{Schema: new("s"), Name: new(fmt.Sprintf("t%d", n)), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
			Columns: []*dbselectv1.ColumnDetails{dbselectv1.ColumnDetails_builder{Name: new("a"), DataType: new("integer"), Nullable: new(true)}.Build()}}.Build()
		fmt.Fprintf(&text, "Table t%d {\n a integer\n checks {\n", n)
		for i := range 4999 {
			condition := fmt.Sprintf("a <> %d", i)
			fmt.Fprintf(&text, "  `%s`\n", condition)
			r.SetConstraints(append(r.GetConstraints(), dbselectv1.Constraint_builder{Name: new(fmt.Sprintf("c%d", i)),
				Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new(condition), Definition: new("CHECK (" + condition + ")")}.Build()))
		}
		text.WriteString(" }\n}\n")
		held = append(held, r)
	}
	file, err := dbml.Parse(ctx, text.String())
	if err != nil {
		t.Fatal(err)
	}
	compare := func(ctx context.Context, relations []*dbselectv1.RelationDetails) ([]*dbselectv1.SchemaDifference, error) {
		differences, _, err := CompareDBML(ctx, file, "", FileTarget{Schema: &SchemaSnapshot{Schema: "s", Relations: relations}, Listed: &dbselectv1.Schema{}, Comparison: testComparison, Words: fileWords})
		return differences, err
	}
	if differences, err := compare(ctx, held); err != nil || len(differences) > 0 {
		t.Errorf("with themselves: %d differences, %v", len(differences), err)
	}
	if differences, err := compare(ctx, nil); err != nil || len(differences) != len(held) {
		t.Errorf("with nothing: %d differences, %v", len(differences), err)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err := compare(stopped, held); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
}
