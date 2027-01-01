package engine

import (
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestConditions(t *testing.T) {
	postgres := ConditionText{Syntax: sqlsplit.PostgreSQL}
	mysql := ConditionText{Syntax: sqlsplit.MySQL, Fold: true}
	oracle := ConditionText{Syntax: sqlsplit.Oracle}
	other := Condition{}
	equal := func(column string) Condition { return Condition{Kind: ConditionEqual, Column: column} }
	ranged := func(column string) Condition { return Condition{Kind: ConditionRange, Column: column} }
	for name, tt := range map[string]struct {
		text   ConditionText
		filter string
		want   []Condition
		fails  bool
	}{
		"none": {text: postgres},
		"PostgreSQL's, each kind": {text: postgres,
			filter: `(o.flag AND (NOT o.gone) AND (o.created_at > $3) AND (o.amount <> 5.5) AND (o.ip << '1.1.1.0/24'::inet) AND (o.customer_id = $1) AND (o.id = ANY ($4)) AND (o.note IS NULL) AND (o.status = ANY ('{a,b}'::text[])) AND (o.kind = ANY (ARRAY[$5, $6])))`,
			want: []Condition{equal("flag"), equal("gone"), ranged("created_at"), other, other, equal("customer_id"),
				{Kind: ConditionIn, Column: "id"}, {Kind: ConditionNull, Column: "note"}, {Kind: ConditionIn, Column: "status", Value: ConditionValue{Text: true}}, {Kind: ConditionIn, Column: "kind", Values: 2}},
		},
		"a name in quotes, a conversion, a call": {text: postgres,
			filter: `(("Orders".status IS NOT NULL) AND (("Orders".status)::text = 'a'::text) AND (("Orders".customer_id)::numeric = 5.5) AND (lower("Orders".status) = 'x'::text) AND ((o.at)::timestamp(3) without time zone = $1))`,
			want: []Condition{other, {Kind: ConditionEqual, Column: "status", As: "text", Value: ConditionValue{Text: true}},
				{Kind: ConditionEqual, Column: "customer_id", As: "numeric", Value: ConditionValue{Number: true}},
				{Kind: ConditionEqual, Column: "status", Function: "lower", Value: ConditionValue{Text: true}}, other},
		},
		"an OR is one condition": {text: postgres, filter: `((o.status = 'a'::text) AND ((o.amount = '3'::numeric) OR (o.id = 4)))`,
			want: []Condition{{Kind: ConditionEqual, Column: "status", Value: ConditionValue{Text: true}}, other}},
		"an OR at the top": {text: postgres, filter: `((o.a = 1) OR (o.b = 2))`, want: []Condition{other}},
		"a part it does not know hides no other": {text: postgres, filter: `((o.a = 1) AND (EXTRACT(year FROM o.at) = '2026'::numeric) AND (o.b IS DISTINCT FROM 3) AND (o.c = (InitPlan 1).col1) AND (ANY (o.d = (hashed SubPlan 2).col1)))`,
			want: []Condition{{Kind: ConditionEqual, Column: "a", Value: ConditionValue{Number: true}}, other, other, equal("c"), other}},
		"a comparison of the table with itself": {text: postgres, filter: `((o.a = o.b) AND (o.c = (o.d + 1)) AND (o.e > (now() - '7 days'::interval)))`,
			want: []Condition{other, other, ranged("e")}},
		"a subquery is not a value": {text: postgres, filter: `(o.a = (SubPlan 1))`, want: []Condition{other}},
		"a row is no column":        {text: postgres, filter: `(ROW(o.a, o.b) < ROW($1, $2))`, want: []Condition{other}},
		"another table's column": {text: postgres, filter: `(c.id = o.customer_id)`,
			want: []Condition{{Kind: ConditionEqual, Column: "customer_id", Value: ConditionValue{Table: "c", Column: "id"}}}},
		"a value on the left": {text: postgres, filter: `($1 <= o.a)`, want: []Condition{ranged("a")}},
		"every value of an array": {text: postgres, filter: `((o.a = ALL ('{7,7}'::integer[])) AND (o.b > ALL ($1)) AND (o.c = 7))`,
			want: []Condition{other, other, {Kind: ConditionEqual, Column: "c", Value: ConditionValue{Number: true}}}},
		"a collation":           {text: postgres, filter: `(o.a = ('x'::text COLLATE "C"))`, want: []Condition{{Kind: ConditionEqual, Column: "a", Collated: true, Value: ConditionValue{Text: true}}}},
		"a name that is a word": {text: postgres, filter: `(o."and" = 1)`, want: []Condition{{Kind: ConditionEqual, Column: "and", Value: ConditionValue{Number: true}}}},
		"a string that looks like SQL": {text: postgres, filter: `((o.a = 'x'' OR (o.b = 1) AND '::text) AND (o.c = 2))`,
			want: []Condition{{Kind: ConditionEqual, Column: "a", Value: ConditionValue{Text: true}}, {Kind: ConditionEqual, Column: "c", Value: ConditionValue{Number: true}}}},
		"an unclosed text": {text: postgres, filter: `(o.a = 1`, fails: true},
		"two filters":      {text: postgres, filter: `(o.a = 1) (o.b = 1)`, fails: true},

		"MySQL's": {text: mysql,
			filter: "((`shop`.`o`.`status` = 'a') and (`shop`.`o`.`Phone` = 5) and (`shop`.`o`.`at` >= <cache>((now() - interval 7 day))) and (`shop`.`o`.`k` between 1 and 3) and (`shop`.`o`.`id` in (1,2,3)) and (`shop`.`o`.`n` like 'x%') and (`shop`.`o`.`z` is null) and (`shop`.`o`.`c` = `shop`.`c`.`id`) and (cast(`shop`.`o`.`at` as date) = DATE'2026-01-01'))",
			want: []Condition{{Kind: ConditionEqual, Column: "status", Value: ConditionValue{Text: true}}, {Kind: ConditionEqual, Column: "Phone", Value: ConditionValue{Number: true}},
				ranged("at"), {Kind: ConditionRange, Column: "k", Value: ConditionValue{Number: true}}, {Kind: ConditionIn, Column: "id", Values: 3, Value: ConditionValue{Number: true}},
				other, {Kind: ConditionNull, Column: "z"}, {Kind: ConditionEqual, Column: "c", Value: ConditionValue{Table: "c", Column: "id"}},
				{Kind: ConditionEqual, Column: "at", As: "date", Value: ConditionValue{Text: true}}}},
		"MySQL's conversions": {text: mysql,
			filter: "((cast(`shop`.`o`.`code` as double) = cast(`shop`.`c`.`id` as double)) and (`shop`.`o`.`a` = 0x6b35) and (`shop`.`o`.`b` in (1,'2')) and (`shop`.`o`.`c` = convert(`shop`.`c`.`c` using utf8mb4)) and (cast(`shop`.`o`.`d` as char(10) charset utf8mb4) = 'x'))",
			want: []Condition{{Kind: ConditionEqual, Column: "code", As: "double", Value: ConditionValue{Table: "c", Column: "id"}}, {Kind: ConditionEqual, Column: "a", Value: ConditionValue{Text: true}},
				other, other, {Kind: ConditionEqual, Column: "d", As: "char(10) charset utf8mb4", Value: ConditionValue{Text: true}}}},
		"a subquery's one value": {text: mysql,
			filter: "((`shop`.`o`.`a` = (/* select#2 */ select max(`shop`.`c`.`id`) from `shop`.`customers` `c` where (`shop`.`c`.`n` = 'o.x'))) and (`shop`.`o`.`b` = (select `shop`.`c`.`id` from `shop`.`c` where (`shop`.`c`.`n` = `shop`.`o`.`n`))) and (`shop`.`o`.`c` in (select `shop`.`c`.`id` from `shop`.`c`)))",
			want:   []Condition{equal("a"), other, other}},
		"MariaDB's, with no parentheses": {text: mysql,
			filter: "o.status = 'a' and o.k between 1 and 3 and o.b <> 4 and (o.c = 1 or o.d = 2) and o.e not in (1,2) and o.f is not null and o.g > -5 and !(o.h = 1)",
			fails:  true},
		"MariaDB's": {text: mysql,
			filter: "o.status = 'a' and o.k between 1 and 3 and o.b <> 4 and (o.c = 1 or o.d = 2) and o.e not in (1,2) and o.f is not null and o.g > -5 or o.a = 1",
			want:   []Condition{other}},
		"MariaDB's, one of them with an OR": {text: mysql,
			filter: "o.status = 'a' and o.k between 1 and 3 and o.b <> 4 and (o.c = 1 or o.d = 2) and o.e not in (1,2) and o.f is not null and o.g > -5 and o.x + 1 = 3",
			want: []Condition{{Kind: ConditionEqual, Column: "status", Value: ConditionValue{Text: true}}, {Kind: ConditionRange, Column: "k", Value: ConditionValue{Number: true}},
				other, other, other, other, {Kind: ConditionRange, Column: "g", Value: ConditionValue{Number: true}}, other}},

		"Oracle's": {text: oracle,
			filter: `"T"."A"=:B1 AND "T"."B">=TO_DATE(' 2026-01-01 00:00:00', 'syyyy-mm-dd hh24:mi:ss') AND ("T"."C"=1 OR "T"."C"=2) AND TO_NUMBER("T"."PHONE")=5 AND "T"."D" IS NOT NULL AND "T"."E" LIKE 'a%' AND "T"."F"(+)="U"."ID" AND INTERNAL_FUNCTION("T"."G")>SYSTIMESTAMP(6)-1`,
			want: []Condition{equal("A"), ranged("B"), {Kind: ConditionIn, Column: "C", Values: 2, Value: ConditionValue{Number: true}}, {Kind: ConditionEqual, Column: "PHONE", Function: "to_number", Value: ConditionValue{Number: true}}, other, other,
				{Kind: ConditionEqual, Column: "F", Value: ConditionValue{Table: "U", Column: "ID"}}, {Kind: ConditionRange, Column: "G", Function: "internal_function"}}},
		"Oracle's, of one table alone": {text: ConditionText{Syntax: sqlsplit.Oracle, Bare: "o"}, filter: `"A"=:B1 AND "B"='x'`,
			want: []Condition{equal("A"), {Kind: ConditionEqual, Column: "B", Value: ConditionValue{Text: true}}}},
		"Oracle's conversions": {text: ConditionText{Syntax: sqlsplit.Oracle, Bare: "o"},
			filter: `SYS_OP_C2C("A")=U'k7' AND NLSSORT("B",'nls_sort=''BINARY_CI''')=HEXTORAW('00') AND ("C"='x' OR "C"=:1 OR "D"=3) AND "E"= (SELECT MAX("ID") FROM "C" "C" WHERE "R"=5) AND "F"= (SELECT "ID" FROM "C" "C" WHERE "R"=:B1)`,
			want:   []Condition{{Kind: ConditionEqual, Column: "A", Function: "sys_op_c2c", Value: ConditionValue{Text: true}}, {Kind: ConditionEqual, Column: "B", Collated: true}, other, equal("E"), other}},
		"a name of no known table": {text: oracle, filter: `"A"=:B1`, want: []Condition{other}},
	} {
		t.Run(name, func(t *testing.T) {
			table := "o"
			switch name {
			case "a name in quotes, a conversion, a call":
				table = "Orders"
			case "Oracle's":
				table = "T"
			}
			got, err := tt.text.Conditions(tt.filter, table)
			if (err != nil) != tt.fails {
				t.Fatalf("error %v", err)
			}
			for i := range got {
				if got[i].Unseen && got[i].Value != (ConditionValue{}) {
					t.Errorf("%+v shows the value it does not", got[i])
				}
				got[i].Unseen = false
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("read\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

func TestSortColumns(t *testing.T) {
	text := ConditionText{Syntax: sqlsplit.PostgreSQL}
	got, ok := text.SortColumns([]string{"o.created_at DESC", `o."Id"`, "o.a DESC NULLS LAST"}, "o")
	if want := []IndexPart{{Column: "created_at", Order: "DESC"}, {Column: "Id"}, {Column: "a", Order: "DESC NULLS LAST"}}; !ok || !slices.Equal(got, want) {
		t.Errorf("read %+v, %v", got, ok)
	}
	for _, key := range []string{"(o.a + 1)", "c.a", "o.a USING >", "count(*)", "", `o.a COLLATE "C"`, "a"} {
		if got, ok := text.SortColumns([]string{key}, "o"); ok {
			t.Errorf("%q is read as %+v", key, got)
		}
	}
}

func TestConditionsOfAParameter(t *testing.T) {
	for filter, want := range map[string]bool{
		"(o.a > $1)":                                  true,
		"(o.a > 5)":                                   false,
		"(o.a > (now() - '7 days'::interval))":        false,
		"(o.a > (now() - ($1)::interval))":            true,
		"(o.a = ANY ($1))":                            true,
		"(o.a = ANY (ARRAY[1, $2]))":                  true,
		"(o.a = ANY ('{1,2}'::integer[]))":            false,
		"(o.a > c.b)":                                 false,
		"((o.a)::numeric > ($1 * '2'::numeric))":      true,
		"(o.a = '$1'::text)":                          false,
		"(o.a = COALESCE($1, 'x'::text))":             true,
		"(o.a >= date_trunc('day'::text, LOCALTIME))": false,
	} {
		got, err := ConditionText{Syntax: sqlsplit.PostgreSQL}.Conditions(filter, "o")
		if err != nil || len(got) != 1 || got[0].Unseen != want {
			t.Errorf("%s: %+v, %v", filter, got, err)
		}
	}
}
