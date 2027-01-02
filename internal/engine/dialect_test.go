package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var numbered = Dialect{
	Quote:       func(parts ...string) string { return `"` + strings.Join(parts, `"."`) + `"` },
	Param:       func(n int) string { return fmt.Sprintf("$%d", n) },
	Text:        func(expr string) string { return expr + "::text" },
	Like:        "ILIKE",
	Day:         func(param string) string { return param + "::date" },
	NextDay:     func(param string) string { return param + "::date + 1" },
	EmptyInsert: "DEFAULT VALUES",
}

var backslashed = func() Dialect {
	d := numbered
	d.Escape = '\\'
	return d
}()

var positional = Dialect{
	Quote:       func(parts ...string) string { return "`" + strings.Join(parts, "`.`") + "`" },
	Param:       func(int) string { return "?" },
	Text:        func(expr string) string { return "CAST(" + expr + " AS CHAR)" },
	Like:        "LIKE",
	Day:         func(param string) string { return "DATE(" + param + ")" },
	NextDay:     func(param string) string { return "DATE(" + param + ") + INTERVAL 1 DAY" },
	EmptyInsert: "() VALUES ()",
}

// strict is a dialect of a database that converts no text: a value is cast to its column's type, and a pattern
// is folded as the text it matches is.
var strict = Dialect{
	Quote:   numbered.Quote,
	Param:   func(int) string { return "?" },
	Text:    func(expr string) string { return "lower(CAST(" + expr + " AS varchar))" },
	Like:    "LIKE",
	Pattern: func(param string) string { return "lower(" + param + ")" },
	Value:   func(column, param string) string { return "CAST(" + param + " AS type_of_" + column + ")" },
	Day:     func(param string) string { return "CAST(" + param + " AS date)" },
	NextDay: func(param string) string { return "CAST(" + param + " AS date) + 1" },
}

func cell(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

func null() *dbselectv1.Cell {
	return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
}

func texts(cells []*dbselectv1.Cell) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = c.GetText()
		if c.GetIsNull() {
			out[i] = "<null>"
		}
	}
	return out
}

func TestDialectPredicate(t *testing.T) {
	contains := dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("50%_a!")}.Build()
	equals := dbselectv1.ColumnFilter_builder{Column: proto.String("id"), Equals: proto.String("7")}.Build()
	numbers := dbselectv1.ColumnFilter_builder{
		Column:      proto.String("qty"),
		NumberRange: dbselectv1.NumberRange_builder{Min: proto.String("1")}.Build(),
	}.Build()
	dates := dbselectv1.ColumnFilter_builder{
		Column:    proto.String("at"),
		DateRange: dbselectv1.DateRange_builder{From: proto.String("2026-01-01"), To: proto.String("2026-01-31")}.Build(),
	}.Build()
	set := dbselectv1.ColumnFilter_builder{
		Column: proto.String("state"),
		In:     dbselectv1.ValueSet_builder{Values: []string{"a", "b"}, IncludeNull: proto.Bool(true)}.Build(),
	}.Build()
	emptySet := dbselectv1.ColumnFilter_builder{Column: proto.String("state"), In: &dbselectv1.ValueSet{}}.Build()

	tests := map[string]struct {
		dialect  Dialect
		filters  []*dbselectv1.ColumnFilter
		raw      string
		want     string
		wantArgs []string
		wantErr  bool
	}{
		"nothing":  {dialect: numbered, want: ""},
		"raw only": {dialect: numbered, raw: "id > 1", want: " WHERE (id > 1)"},
		"contains escapes the pattern's metacharacters": {
			dialect:  numbered,
			filters:  []*dbselectv1.ColumnFilter{contains},
			want:     ` WHERE "name"::text ILIKE $1 ESCAPE '!'`,
			wantArgs: []string{`%50!%!_a!!%`},
		},
		"contains escaped by a backslash": {
			dialect:  backslashed,
			filters:  []*dbselectv1.ColumnFilter{contains},
			want:     ` WHERE "name"::text ILIKE $1 ESCAPE '\'`,
			wantArgs: []string{`%50\%\_a!%`},
		},
		"contains in a positional dialect": {
			dialect:  positional,
			filters:  []*dbselectv1.ColumnFilter{contains},
			want:     " WHERE CAST(`name` AS CHAR) LIKE ? ESCAPE '!'",
			wantArgs: []string{`%50!%!_a!!%`},
		},
		"equals": {dialect: numbered, filters: []*dbselectv1.ColumnFilter{equals}, want: ` WHERE "id" = $1`, wantArgs: []string{"7"}},
		"open number range": {
			dialect:  numbered,
			filters:  []*dbselectv1.ColumnFilter{numbers},
			want:     ` WHERE "qty" >= $1`,
			wantArgs: []string{"1"},
		},
		"date range is inclusive by day": {
			dialect:  numbered,
			filters:  []*dbselectv1.ColumnFilter{dates},
			want:     ` WHERE "at" >= $1::date AND "at" < $2::date + 1`,
			wantArgs: []string{"2026-01-01", "2026-01-31"},
		},
		"date range in a positional dialect": {
			dialect:  positional,
			filters:  []*dbselectv1.ColumnFilter{dates},
			want:     " WHERE `at` >= DATE(?) AND `at` < DATE(?) + INTERVAL 1 DAY",
			wantArgs: []string{"2026-01-01", "2026-01-31"},
		},
		"set with null": {
			dialect:  numbered,
			filters:  []*dbselectv1.ColumnFilter{set},
			want:     ` WHERE ("state" IN ($1, $2) OR "state" IS NULL)`,
			wantArgs: []string{"a", "b"},
		},
		"empty set is no condition": {dialect: numbered, filters: []*dbselectv1.ColumnFilter{emptySet}, want: ""},
		"filters and raw combine, parameters numbered across them": {
			dialect:  numbered,
			filters:  []*dbselectv1.ColumnFilter{equals, numbers},
			raw:      "deleted_at IS NULL",
			want:     ` WHERE "id" = $1 AND "qty" >= $2 AND (deleted_at IS NULL)`,
			wantArgs: []string{"7", "1"},
		},
		"a strict dialect casts each value to its column's type and folds a pattern": {
			dialect: strict,
			filters: []*dbselectv1.ColumnFilter{contains, equals, numbers, set, dates},
			want: ` WHERE lower(CAST("name" AS varchar)) LIKE lower(?) ESCAPE '!' AND "id" = CAST(? AS type_of_id) AND "qty" >= CAST(? AS type_of_qty)` +
				` AND ("state" IN (CAST(? AS type_of_state), CAST(? AS type_of_state)) OR "state" IS NULL) AND "at" >= CAST(? AS date) AND "at" < CAST(? AS date) + 1`,
			wantArgs: []string{`%50!%!_a!!%`, "7", "1", "a", "b", "2026-01-01", "2026-01-31"},
		},
		"missing match": {
			dialect: numbered,
			filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("x")}.Build()},
			wantErr: true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, args, err := tt.dialect.Predicate(tt.filters, tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if !slices.Equal(args, tt.wantArgs) {
				t.Errorf("args = %q, want %q", args, tt.wantArgs)
			}
		})
	}
}

func TestDialectOrderBy(t *testing.T) {
	sort := []*dbselectv1.SortKey{
		dbselectv1.SortKey_builder{Column: proto.String("a")}.Build(),
		dbselectv1.SortKey_builder{Column: proto.String("b c"), Descending: proto.Bool(true)}.Build(),
	}
	tests := map[string]struct {
		sort []*dbselectv1.SortKey
		want string
	}{
		"two keys": {sort: sort, want: ` ORDER BY "a" ASC, "b c" DESC`},
		"no sort":  {want: ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := numbered.OrderBy(tt.sort); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDialectEdits(t *testing.T) {
	change := func(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
		return dbselectv1.CellChange_builder{Column: proto.String(column), Value: value}.Build()
	}
	key := func(cells ...*dbselectv1.Cell) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: cells}.Build()
	}
	update := dbselectv1.RowUpdate_builder{
		Key:     key(cell("7"), cell("eu")),
		Changes: []*dbselectv1.CellChange{change("name", cell("it's")), change("note", null())},
	}.Build()
	pk := []string{"id", "region"}

	tests := map[string]struct {
		build       func(d Dialect) ([]Statement, error)
		dialect     Dialect
		wantSQL     string
		wantArgs    []string
		wantDisplay string
		wantErr     bool
	}{
		"update, parameters numbered through the key": {
			dialect:     numbered,
			build:       func(d Dialect) ([]Statement, error) { return d.updates(`"s"."t"`, pk, []*dbselectv1.RowUpdate{update}) },
			wantSQL:     `UPDATE "s"."t" SET "name" = $1, "note" = $2 WHERE "id" = $3 AND "region" = $4`,
			wantArgs:    []string{"it's", "<null>", "7", "eu"},
			wantDisplay: `UPDATE "s"."t" SET "name" = 'it''s', "note" = NULL WHERE "id" = '7' AND "region" = 'eu';`,
		},
		"update in a positional dialect": {
			dialect:     positional,
			build:       func(d Dialect) ([]Statement, error) { return d.updates("`s`.`t`", pk, []*dbselectv1.RowUpdate{update}) },
			wantSQL:     "UPDATE `s`.`t` SET `name` = ?, `note` = ? WHERE `id` = ? AND `region` = ?",
			wantArgs:    []string{"it's", "<null>", "7", "eu"},
			wantDisplay: "UPDATE `s`.`t` SET `name` = 'it''s', `note` = NULL WHERE `id` = '7' AND `region` = 'eu';",
		},
		"update in a dialect that casts each value to its column's type": {
			dialect:     strict,
			build:       func(d Dialect) ([]Statement, error) { return d.updates(`"s"."t"`, pk, []*dbselectv1.RowUpdate{update}) },
			wantSQL:     `UPDATE "s"."t" SET "name" = CAST(? AS type_of_name), "note" = CAST(? AS type_of_note) WHERE "id" = CAST(? AS type_of_id) AND "region" = CAST(? AS type_of_region)`,
			wantArgs:    []string{"it's", "<null>", "7", "eu"},
			wantDisplay: `UPDATE "s"."t" SET "name" = CAST('it''s' AS type_of_name), "note" = CAST(NULL AS type_of_note) WHERE "id" = CAST('7' AS type_of_id) AND "region" = CAST('eu' AS type_of_region);`,
		},
		"update with no change": {
			dialect: numbered,
			build: func(d Dialect) ([]Statement, error) {
				return d.updates(`"t"`, pk, []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(cell("7"), cell("eu"))}.Build()})
			},
			wantErr: true,
		},
		"a key of the wrong length": {
			dialect: numbered,
			build: func(d Dialect) ([]Statement, error) {
				return d.deletes(`"t"`, pk, []*dbselectv1.RowKey{key(cell("7"))})
			},
			wantErr: true,
		},
		"delete": {
			dialect: numbered,
			build: func(d Dialect) ([]Statement, error) {
				return d.deletes(`"t"`, pk, []*dbselectv1.RowKey{key(cell("7"), cell("eu"))})
			},
			wantSQL:     `DELETE FROM "t" WHERE "id" = $1 AND "region" = $2`,
			wantArgs:    []string{"7", "eu"},
			wantDisplay: `DELETE FROM "t" WHERE "id" = '7' AND "region" = 'eu';`,
		},
		"insert": {
			dialect: numbered,
			build: func(d Dialect) ([]Statement, error) {
				row := dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("name", cell("Ada")), change("note", null())}}.Build()
				return d.inserts(`"t"`, []*dbselectv1.NewRow{row})
			},
			wantSQL:     `INSERT INTO "t" ("name", "note") VALUES ($1, $2)`,
			wantArgs:    []string{"Ada", "<null>"},
			wantDisplay: `INSERT INTO "t" ("name", "note") VALUES ('Ada', NULL);`,
		},
		"delete in a dialect that casts each key to its column's type": {
			dialect: strict,
			build: func(d Dialect) ([]Statement, error) {
				return d.deletes(`"t"`, pk, []*dbselectv1.RowKey{key(cell("7"), cell("eu"))})
			},
			wantSQL:     `DELETE FROM "t" WHERE "id" = CAST(? AS type_of_id) AND "region" = CAST(? AS type_of_region)`,
			wantArgs:    []string{"7", "eu"},
			wantDisplay: `DELETE FROM "t" WHERE "id" = CAST('7' AS type_of_id) AND "region" = CAST('eu' AS type_of_region);`,
		},
		"a column of numbers shown bare": {
			dialect: numbered.WithNumbers([]string{"id", "score"}),
			build: func(d Dialect) ([]Statement, error) {
				row := dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
					change("id", cell("1529")), change("score", cell("-1.5e3")), change("name", cell("42")),
				}}.Build()
				return d.inserts(`"t"`, []*dbselectv1.NewRow{row})
			},
			wantSQL:     `INSERT INTO "t" ("id", "score", "name") VALUES ($1, $2, $3)`,
			wantArgs:    []string{"1529", "-1.5e3", "42"},
			wantDisplay: `INSERT INTO "t" ("id", "score", "name") VALUES (1529, -1.5e3, '42');`,
		},
		"a column of numbers keeps what is not a numeral quoted": {
			dialect: numbered.WithNumbers([]string{"id", "region"}),
			build: func(d Dialect) ([]Statement, error) {
				return d.deletes(`"t"`, pk, []*dbselectv1.RowKey{key(cell("NaN"), cell("1; DROP TABLE t"))})
			},
			wantSQL:     `DELETE FROM "t" WHERE "id" = $1 AND "region" = $2`,
			wantArgs:    []string{"NaN", "1; DROP TABLE t"},
			wantDisplay: `DELETE FROM "t" WHERE "id" = 'NaN' AND "region" = '1; DROP TABLE t';`,
		},
		"insert in a dialect that casts each value to its column's type": {
			dialect: strict,
			build: func(d Dialect) ([]Statement, error) {
				row := dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("name", cell("Ada"))}}.Build()
				return d.inserts(`"t"`, []*dbselectv1.NewRow{row})
			},
			wantSQL:     `INSERT INTO "t" ("name") VALUES (CAST(? AS type_of_name))`,
			wantArgs:    []string{"Ada"},
			wantDisplay: `INSERT INTO "t" ("name") VALUES (CAST('Ada' AS type_of_name));`,
		},
		"insert of defaults": {
			dialect:     numbered,
			build:       func(d Dialect) ([]Statement, error) { return d.inserts(`"t"`, []*dbselectv1.NewRow{{}}) },
			wantSQL:     `INSERT INTO "t" DEFAULT VALUES`,
			wantDisplay: `INSERT INTO "t" DEFAULT VALUES;`,
		},
		"insert of defaults in a positional dialect": {
			dialect:     positional,
			build:       func(d Dialect) ([]Statement, error) { return d.inserts("`t`", []*dbselectv1.NewRow{{}}) },
			wantSQL:     "INSERT INTO `t` () VALUES ()",
			wantDisplay: "INSERT INTO `t` () VALUES ();",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stmts, err := tt.build(tt.dialect)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(stmts) != 1 {
				t.Fatalf("got %d statements", len(stmts))
			}
			st := stmts[0]
			if st.SQL != tt.wantSQL {
				t.Errorf("sql = %q, want %q", st.SQL, tt.wantSQL)
			}
			if got := texts(st.Args); !slices.Equal(got, tt.wantArgs) {
				t.Errorf("args = %q, want %q", got, tt.wantArgs)
			}
			if got := st.Display; got != tt.wantDisplay {
				t.Errorf("display = %q, want %q", got, tt.wantDisplay)
			}
		})
	}
}

func TestDialectChanges(t *testing.T) {
	key := func(id string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(id)}}.Build()
	}
	readFrom := func(id string, columns ...string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(id)}, Columns: columns}.Build()
	}
	update := func(id string) *dbselectv1.RowUpdate {
		change := dbselectv1.CellChange_builder{Column: proto.String("name"), Value: cell("new")}.Build()
		return dbselectv1.RowUpdate_builder{Key: key(id), Changes: []*dbselectv1.CellChange{change}}.Build()
	}
	tests := map[string]struct {
		changes  Changes
		pk       []string
		want     []string
		needsKey bool
		wantErr  bool
	}{
		"the deletes, the updates, then the inserts": {
			changes:  Changes{Inserts: []*dbselectv1.NewRow{{}}, Updates: []*dbselectv1.RowUpdate{update("2")}, Deletes: []*dbselectv1.RowKey{key("1"), key("3")}},
			pk:       []string{"id"},
			needsKey: true,
			want: []string{
				`DELETE FROM "t" WHERE "id" = '1';`,
				`DELETE FROM "t" WHERE "id" = '3';`,
				`UPDATE "t" SET "name" = 'new' WHERE "id" = '2';`,
				`INSERT INTO "t" DEFAULT VALUES;`,
			},
		},
		"inserts alone need no key": {
			changes: Changes{Inserts: []*dbselectv1.NewRow{{}}},
			want:    []string{`INSERT INTO "t" DEFAULT VALUES;`},
		},
		"nothing": {},
		"a delete without the key's columns": {
			changes:  Changes{Deletes: []*dbselectv1.RowKey{key("1")}},
			needsKey: true,
			wantErr:  true,
		},
		"a key read from the table's own key columns": {
			changes:  Changes{Deletes: []*dbselectv1.RowKey{readFrom("1", "id")}},
			pk:       []string{"id"},
			needsKey: true,
			want:     []string{`DELETE FROM "t" WHERE "id" = '1';`},
		},
		"a key read from a column that is the key no more": {
			changes:  Changes{Deletes: []*dbselectv1.RowKey{readFrom("1", "id")}},
			pk:       []string{"code"},
			needsKey: true,
			wantErr:  true,
		},
		"an update that changes nothing": {
			changes:  Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("1")}.Build()}},
			pk:       []string{"id"},
			needsKey: true,
			wantErr:  true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tt.changes.NeedsKey(); got != tt.needsKey {
				t.Errorf("needs key = %t", got)
			}
			stmts, err := numbered.Changes(`"t"`, tt.pk, tt.changes)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := Displays(stmts); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDialectTypedValues(t *testing.T) {
	typed := positional
	typed.Value = func(column, param string) string { return "CAST(" + param + " AS " + column + "_type)" }
	typed.Escape = '\\'

	tests := map[string]struct {
		filters []*dbselectv1.ColumnFilter
		where   string
		args    []string
	}{
		"equals is cast": {
			filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("id"), Equals: proto.String("5")}.Build()},
			where:   " WHERE `id` = CAST(? AS id_type)",
			args:    []string{"5"},
		},
		"contains escapes with a backslash": {
			filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("s"), Contains: proto.String(`a%_\`)}.Build()},
			where:   " WHERE CAST(`s` AS CHAR) LIKE ? ESCAPE '\\'",
			args:    []string{`%a\%\_\\%`},
		},
		"a set is cast value by value": {
			filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{
				Column: proto.String("n"),
				In:     dbselectv1.ValueSet_builder{Values: []string{"1", "2"}}.Build(),
			}.Build()},
			where: " WHERE (`n` IN (CAST(? AS n_type), CAST(? AS n_type)))",
			args:  []string{"1", "2"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			where, args, err := typed.Predicate(tt.filters, "")
			if err != nil {
				t.Fatal(err)
			}
			if where != tt.where || !slices.Equal(args, tt.args) {
				t.Fatalf("got %q %q, want %q %q", where, args, tt.where, tt.args)
			}
		})
	}

	key := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("1")}}.Build()
	stmts, err := typed.Changes("`t`", []string{"id"}, Changes{
		Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
			Key:     key,
			Changes: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: proto.String("s"), Value: cell("it's")}.Build()},
		}.Build()},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantSQL := "UPDATE `t` SET `s` = CAST(? AS s_type) WHERE `id` = CAST(? AS id_type)"
	wantShown := "UPDATE `t` SET `s` = CAST('it''s' AS s_type) WHERE `id` = CAST('1' AS id_type);"
	if stmts[0].SQL != wantSQL || stmts[0].Display != wantShown {
		t.Fatalf("got %q / %q", stmts[0].SQL, stmts[0].Display)
	}
}

func TestCheckColumns(t *testing.T) {
	check := func(definition string, columns ...string) *dbselectv1.Constraint {
		return dbselectv1.Constraint_builder{
			Kind:       dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
			Definition: proto.String(definition),
			Columns:    columns,
		}.Build()
	}
	cases := map[string]struct {
		columns    []string
		constraint *dbselectv1.Constraint
		syntax     sqlsplit.Syntax
		want       []string
	}{
		"the names in their first order, once each": {
			columns:    []string{"qty", "score", "kind"},
			constraint: check("ifNull(score, 0) >= qty AND score < 10"),
			syntax:     sqlsplit.ClickHouse,
			want:       []string{"score", "qty"},
		},
		"a function of a column's name is no column": {
			columns:    []string{"lower", "name"},
			constraint: check("lower(name) = name"),
			syntax:     sqlsplit.ClickHouse,
			want:       []string{"name"},
		},
		"a bare name in another case, where one column alone is": {
			columns:    []string{"SCORE", "Kind", "kind"},
			constraint: check("CHECK (score >= 0 AND KIND <> 'x')"),
			syntax:     sqlsplit.Firebird,
			want:       []string{"SCORE"},
		},
		"a quoted name keeps its case": {
			columns:    []string{"Qty"},
			constraint: check(`"qty" > 0 AND "Qty" < 9`),
			syntax:     sqlsplit.Trino,
			want:       []string{"Qty"},
		},
		"a string is no name": {
			columns:    []string{"score", "kind"},
			constraint: check("(`score` >= 0) and (\"kind\" <> 'kind')"),
			syntax:     sqlsplit.MySQL,
			want:       []string{"score"},
		},
		"a check the catalog gave columns keeps them": {
			columns:    []string{"a", "b"},
			constraint: check("([a]>[b])", "a"),
			syntax:     sqlsplit.TSQL,
			want:       []string{"a"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			columns := make([]*dbselectv1.ColumnDetails, len(tc.columns))
			for i, c := range tc.columns {
				columns[i] = dbselectv1.ColumnDetails_builder{Name: proto.String(c)}.Build()
			}
			r := dbselectv1.RelationDetails_builder{Columns: columns, Constraints: []*dbselectv1.Constraint{tc.constraint}}.Build()
			CheckColumns(r, tc.syntax)
			if got := r.GetConstraints()[0].GetColumns(); !slices.Equal(got, tc.want) {
				t.Fatalf("columns = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDialectLoose(t *testing.T) {
	loose := positional
	loose.Value = func(column, param string) string { return "CAST(" + param + " AS " + column + "_type)" }
	loose = loose.WithLoose(map[string]Loose{
		"doc": {Equal: func(column, param, _ string) string { return "text(" + column + ") = " + param }},
		"n": {Equal: func(column, param, text string) string {
			return map[string]string{"nan": "isnan(" + column + ", " + param + ")"}[text]
		}},
		"year": {Find: func(shown string) string { return "0" + shown }},
		"any": {
			Value: func(param, text string) string {
				if text == "x" {
					return param
				}
				return "number(" + param + ")"
			},
			Literal: func(text string) string { return strings.Trim(text, "x") },
			Equal:   func(column, param, _ string) string { return "text(" + column + ") = " + param },
		},
	})
	filter := func(column string, in ...string) []*dbselectv1.ColumnFilter {
		if len(in) == 1 {
			return []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: &column, Equals: &in[0]}.Build()}
		}
		return []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: &column, In: dbselectv1.ValueSet_builder{Values: in}.Build()}.Build()}
	}
	tests := map[string]struct {
		filters []*dbselectv1.ColumnFilter
		where   string
		args    []string
	}{
		"a condition of its own":       {filters: filter("doc", "a"), where: " WHERE text(`doc`) = CAST(? AS doc_type)", args: []string{"a"}},
		"each value of a set":          {filters: filter("doc", "a", "b"), where: " WHERE ((text(`doc`) = CAST(? AS doc_type) OR text(`doc`) = CAST(? AS doc_type)))", args: []string{"a", "b"}},
		"a set of both, in its order":  {filters: filter("n", "1", "2", "nan", "3"), where: " WHERE ((`n` IN (CAST(? AS n_type), CAST(? AS n_type)) OR isnan(`n`, CAST(? AS n_type)) OR `n` = CAST(? AS n_type)))", args: []string{"1", "2", "nan", "3"}},
		"another text":                 {filters: filter("year", "5"), where: " WHERE `year` = CAST(? AS year_type)", args: []string{"05"}},
		"a value compared as its text": {filters: filter("any", "5"), where: " WHERE text(`any`) = ?", args: []string{"5"}},
		"a column beside them":         {filters: filter("x", "5"), where: " WHERE `x` = CAST(? AS x_type)", args: []string{"5"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			where, args, err := loose.Predicate(tt.filters, "")
			if err != nil {
				t.Fatal(err)
			}
			if where != tt.where || !slices.Equal(args, tt.args) {
				t.Errorf("got %q %q, want %q %q", where, args, tt.where, tt.args)
			}
		})
	}

	key := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("1")}}.Build()
	stmts, err := loose.Changes("`t`", []string{"any"}, Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
		Key:     key,
		Changes: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: proto.String("any"), Value: cell("2")}.Build()},
	}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "UPDATE `t` SET `any` = number(?) WHERE text(`any`) = ?"; stmts[0].SQL != want {
		t.Errorf("got %q, want %q", stmts[0].SQL, want)
	}
	if want := "UPDATE `t` SET `any` = 2 WHERE text(`any`) = '1';"; stmts[0].Display != want {
		t.Errorf("shown %q, want %q", stmts[0].Display, want)
	}

	columns, rows := []string{"any", "doc"}, []*dbselectv1.Row{
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("2"), cell("2")}}.Build(),
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("x"), cell("x")}}.Build(),
	}
	if loose.OwnValues(columns[1:]) || !loose.OwnValues(columns) {
		t.Error("the values of any alone are written by their text")
	}
	if got, want := loose.InsertRowsSQL("`t`", columns, rows), "INSERT INTO `t` (`any`, `doc`) VALUES (number(?), CAST(? AS doc_type)), (?, CAST(? AS doc_type))"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	inserts, err := loose.Changes("`t`", nil, Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{
		Values: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: proto.String("any"), Value: cell("x")}.Build()},
	}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "INSERT INTO `t` (`any`) VALUES ('x');"; inserts[0].Display != want {
		t.Errorf("shown %q, want %q", inserts[0].Display, want)
	}
}
