package dynamodb

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	env = "DBSELECT_TEST_DYNAMODB_URL"
	// items is the suite's table of every kind, keyed by a partition and a sort key, with a secondary index;
	// single, a table keyed by its partition key alone.
	items  = "dbselect_suite_items"
	single = "dbselect_suite_single"
)

func open(t *testing.T) *DB {
	t.Helper()
	url := os.Getenv(env)
	if url == "" {
		t.Skip(env + " is not set")
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, ConnectTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }
func n(v string) types.AttributeValue { return &types.AttributeValueMemberN{Value: v} }

// seed makes the suite's tables again, empty, and writes their items.
func seed(t *testing.T, d *DB) {
	t.Helper()
	ctx := t.Context()
	for _, name := range []string{items, single} {
		_, err := d.client.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: new(name)})
		if _, missing := errors.AsType[*types.ResourceNotFoundException](err); err != nil && !missing {
			t.Fatal(err)
		}
	}
	_, err := d.client.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: new(items),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: new("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: new("sk"), AttributeType: types.ScalarAttributeTypeN},
			{AttributeName: new("city"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: new("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: new("sk"), KeyType: types.KeyTypeRange},
		},
		GlobalSecondaryIndexes: []types.GlobalSecondaryIndex{{
			IndexName:  new("byCity"),
			KeySchema:  []types.KeySchemaElement{{AttributeName: new("city"), KeyType: types.KeyTypeHash}},
			Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
		}},
		BillingMode: types.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.client.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName:               new(items),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{AttributeName: new("expires"), Enabled: new(true)},
	}); err != nil {
		t.Fatal(err)
	}
	_, err = d.client.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:             new(single),
		AttributeDefinitions:  []types.AttributeDefinition{{AttributeName: new("id"), AttributeType: types.ScalarAttributeTypeS}},
		KeySchema:             []types.KeySchemaElement{{AttributeName: new("id"), KeyType: types.KeyTypeHash}},
		ProvisionedThroughput: &types.ProvisionedThroughput{ReadCapacityUnits: new(int64(5)), WriteCapacityUnits: new(int64(3))},
	})
	if err != nil {
		t.Fatal(err)
	}
	put := func(table string, item map[string]types.AttributeValue) {
		if _, err := d.client.PutItem(ctx, &dynamodb.PutItemInput{TableName: new(table), Item: item}); err != nil {
			t.Fatal(err)
		}
	}
	put(items, map[string]types.AttributeValue{
		"pk": s("a"), "sk": n("1"), "city": s("Oslo"), "count": n("10"), "ok": &types.AttributeValueMemberBOOL{Value: true},
		"raw":  &types.AttributeValueMemberB{Value: []byte{0xde, 0xad}},
		"tags": &types.AttributeValueMemberSS{Value: []string{"x", "y"}},
		"nums": &types.AttributeValueMemberNS{Value: []string{"1", "2"}},
		"doc":  &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{"k": s("v"), "n": &types.AttributeValueMemberNULL{Value: true}}},
		"list": &types.AttributeValueMemberL{Value: []types.AttributeValue{n("1"), s("two")}},
		"gone": &types.AttributeValueMemberNULL{Value: true},
	})
	for i, city := range []string{"Oslo", "Lima", "Oslo", "Kyiv", "Lima", "Oslo"} {
		put(items, map[string]types.AttributeValue{"pk": s("a"), "sk": n(string(rune('2' + i))), "city": s(city), "count": n(string(rune('0' + i)))})
	}
	put(items, map[string]types.AttributeValue{"pk": s("b"), "sk": n("1"), "city": s("Rome"), "note": s("it's 100%")})
	put(single, map[string]types.AttributeValue{"id": s("one"), "v": n("1")})
}

func eq(column, value string) *dbselectv1.ColumnFilter {
	return dbselectv1.ColumnFilter_builder{Column: proto.String(column), Equals: proto.String(value)}.Build()
}

func column(result *dbselectv1.ResultSet, name string) []string {
	i := slices.IndexFunc(result.GetColumns(), func(c *dbselectv1.ResultColumn) bool { return c.GetName() == name })
	var out []string
	for _, row := range result.GetRows() {
		c := row.GetCells()[i]
		switch {
		case c.GetAbsent():
			out = append(out, "absent")
		case c.GetIsNull():
			out = append(out, "NULL")
		default:
			out = append(out, c.GetText())
		}
	}
	return out
}

func TestServer(t *testing.T) {
	d := open(t)
	seed(t, d)
	ctx := t.Context()
	region := d.Info().Database

	t.Run("the declaration holds", func(t *testing.T) {
		enginetest.Holds(t, Driver{}, d)
	})

	t.Run("the catalog", func(t *testing.T) {
		schemas, err := d.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(schemas) != 1 || schemas[0].GetName() != region {
			t.Fatalf("schemas = %v, want one named %s", schemas, region)
		}
		var found []string
		for _, r := range schemas[0].GetRelations() {
			found = append(found, r.GetName())
			if r.GetName() == items && !slices.Equal(r.GetColumns()[:2], []string{"pk", "sk"}) {
				t.Errorf("columns = %q, want the key first", r.GetColumns())
			}
		}
		if !slices.Contains(found, items) || !slices.Contains(found, single) {
			t.Errorf("tables = %q", found)
		}
	})

	t.Run("a table's structure", func(t *testing.T) {
		r, err := d.Relation(ctx, region, items)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.GetPrimaryKey(), []string{"pk", "sk"}) || !slices.Equal(r.GetRowKey(), []string{"pk", "sk"}) {
			t.Errorf("key = %q, row key %q", r.GetPrimaryKey(), r.GetRowKey())
		}
		if r.GetPartitionKey() != "pk" || r.GetSortingKey() != "sk" || r.GetTtl() != "expires" {
			t.Errorf("partition %q, sort %q, ttl %q", r.GetPartitionKey(), r.GetSortingKey(), r.GetTtl())
		}
		if r.GetComment() != "On-demand capacity" {
			t.Errorf("comment = %q", r.GetComment())
		}
		types := map[string]string{}
		for _, c := range r.GetColumns() {
			types[c.GetName()] = c.GetDataType() + " " + c.GetCategory().String()
		}
		for name, want := range map[string]string{
			"pk": "S TYPE_CATEGORY_TEXT", "sk": "N TYPE_CATEGORY_NUMBER", "raw": "B TYPE_CATEGORY_BINARY",
			"ok": "BOOL TYPE_CATEGORY_BOOL", "doc": "M TYPE_CATEGORY_JSON", "tags": "SS TYPE_CATEGORY_JSON",
		} {
			if types[name] != want {
				t.Errorf("%s is %q, want %q", name, types[name], want)
			}
		}
		if len(r.GetIndexes()) != 1 || r.GetIndexes()[0].GetName() != "byCity" || r.GetIndexes()[0].GetMethod() != "GSI" {
			t.Errorf("indexes = %v", r.GetIndexes())
		}
		var def map[string]any
		if err := json.Unmarshal([]byte(r.GetDefinition()), &def); err != nil || def["TableName"] != items || def["BillingMode"] != "PAY_PER_REQUEST" {
			t.Errorf("definition = %s, %v", r.GetDefinition(), err)
		}
		provisioned, err := d.Relation(ctx, region, single)
		if err != nil {
			t.Fatal(err)
		}
		if provisioned.GetComment() != "Provisioned capacity: 5 read and 3 write units" || provisioned.GetSortingKey() != "" {
			t.Errorf("comment = %q, sort key %q", provisioned.GetComment(), provisioned.GetSortingKey())
		}
		if _, err := d.Relation(ctx, region, "dbselect_suite_none"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("a table that is not there: %v", err)
		}
		if _, err := d.Relation(ctx, "other-region", items); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("another schema: %v", err)
		}
	})

	t.Run("every kind's text", func(t *testing.T) {
		result, _, err := d.Rows(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 50, Filters: []*dbselectv1.ColumnFilter{eq("pk", "a"), eq("sk", "1")}})
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{
			"raw": "3q0=", "tags": `["x","y"]`, "nums": "[1,2]", "doc": `{"k":"v","n":null}`, "list": `[1,"two"]`,
			"ok": "true", "gone": "NULL", "note": "absent",
		} {
			if got := column(result, name); !slices.Equal(got, []string{want}) {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
	})

	t.Run("pages by token", func(t *testing.T) {
		var seen []string
		token := ""
		var offset uint64
		for page := 0; ; page++ {
			result, total, next, err := d.RowsPage(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 3, Offset: offset, PageToken: token})
			if err != nil {
				t.Fatal(err)
			}
			for i, pk := range column(result, "pk") {
				seen = append(seen, pk+"/"+column(result, "sk")[i])
			}
			if next == "" {
				if !total.GetExact() || total.GetValue() != 8 {
					t.Errorf("the last page's total = %v", total)
				}
				break
			}
			if total.GetExact() {
				t.Errorf("page %d's total is exact before the end", page)
			}
			token, offset = next, offset+3
		}
		if len(seen) != 8 || len(slices.Compact(slices.Sorted(slices.Values(seen)))) != 8 {
			t.Errorf("read %q, want each of 8 items once", seen)
		}
		skipped, _, err := d.Rows(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 3, Offset: 6})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(skipped.GetRows()); got != 2 {
			t.Errorf("a page by its offset alone has %d rows, want 2", got)
		}
	})

	t.Run("a filter's page ends inside a request", func(t *testing.T) {
		filter := []*dbselectv1.ColumnFilter{eq("city", "Oslo")}
		first, _, next, err := d.RowsPage(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 2, Filters: filter})
		if err != nil {
			t.Fatal(err)
		}
		second, total, _, err := d.RowsPage(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 2, Offset: 2, Filters: filter, PageToken: next})
		if err != nil {
			t.Fatal(err)
		}
		got := append(column(first, "sk"), column(second, "sk")...)
		if len(got) != 4 || len(slices.Compact(slices.Sorted(slices.Values(got)))) != 4 || !total.GetExact() || total.GetValue() != 4 {
			t.Errorf("Oslo's items = %q, total %v", got, total)
		}
		// One request evaluating every item matches all four: the first walk takes two, and the second sends it
		// again and skips them.
		q := query{statement: `SELECT * FROM "dbselect_suite_items" WHERE "city" = ?`, params: []types.AttributeValue{s("Oslo")}, filtered: true}
		var walked []string
		take := func(item map[string]types.AttributeValue) { walked = append(walked, cellOf(item["sk"]).GetText()) }
		mid, more, err := d.walk(ctx, q, cursor{Limit: 100}, 2, take)
		if err != nil || !more || mid.Skip != 2 || mid.Next != "" {
			t.Fatalf("the first walk ended at %+v, more %v, %v", mid, more, err)
		}
		if _, more, err := d.walk(ctx, q, mid, 10, take); err != nil || more {
			t.Fatalf("the second walk: more %v, %v", more, err)
		}
		if len(walked) != 4 || len(slices.Compact(slices.Sorted(slices.Values(walked)))) != 4 {
			t.Errorf("walked %q, want each of Oslo's four once", walked)
		}
	})

	t.Run("filters", func(t *testing.T) {
		tests := map[string]struct {
			filters []*dbselectv1.ColumnFilter
			where   string
			want    int
		}{
			"a number":   {filters: []*dbselectv1.ColumnFilter{eq("count", "10")}, want: 1},
			"a contains": {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("note"), Contains: proto.String("100%")}.Build()}, want: 1},
			"a range": {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{
				Column: proto.String("count"), NumberRange: dbselectv1.NumberRange_builder{Min: proto.String("2"), Max: proto.String("4")}.Build(),
			}.Build()}, want: 3},
			"a set and NULL": {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{
				Column: proto.String("city"), In: dbselectv1.ValueSet_builder{Values: []string{"Kyiv", "Rome"}}.Build(),
			}.Build()}, want: 2},
			"absent as NULL": {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{
				Column: proto.String("note"), In: dbselectv1.ValueSet_builder{IncludeNull: proto.Bool(true)}.Build(),
			}.Build()}, want: 7},
			"a condition": {where: `begins_with("city", 'O') AND "pk" = 'a'`, want: 4},
		}
		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				result, _, err := d.Rows(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 50, Filters: tc.filters, Where: tc.where})
				if err != nil {
					t.Fatal(err)
				}
				if got := len(result.GetRows()); got != tc.want {
					t.Errorf("rows = %d, want %d", got, tc.want)
				}
				count, err := d.Count(ctx, region, items, tc.filters, tc.where)
				if err != nil || count != uint64(tc.want) {
					t.Errorf("count = %d, %v; want %d", count, err, tc.want)
				}
			})
		}
		if _, _, err := d.Rows(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 5, Filters: []*dbselectv1.ColumnFilter{eq("sk", "one")}}); !errors.Is(err, errInvalid) {
			t.Errorf("a key's value of another kind: %v", err)
		}
	})

	t.Run("sorts", func(t *testing.T) {
		desc := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("sk"), Descending: proto.Bool(true)}.Build()}
		server, _, err := d.Rows(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 3, Sort: desc, Filters: []*dbselectv1.ColumnFilter{eq("pk", "a")}})
		if err != nil {
			t.Fatal(err)
		}
		if got := column(server, "sk"); !slices.Equal(got, []string{"7", "6", "5"}) {
			t.Errorf("one partition by its sort key, descending = %q", got)
		}
		page, _, err := d.Rows(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 50, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("count")}.Build()}})
		if err != nil {
			t.Fatal(err)
		}
		if got := column(page, "count"); !slices.Equal(got, []string{"0", "1", "2", "3", "4", "5", "10", "absent"}) {
			t.Errorf("a page sorted by a number = %q", got)
		}
	})

	t.Run("distinct values", func(t *testing.T) {
		values, truncated, err := d.DistinctValues(ctx, region, items, "city", 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(values) != 2 || values[0].GetValue().GetText() != "Oslo" || values[0].GetCount() != 4 || !truncated {
			t.Errorf("values = %v, truncated %v", values, truncated)
		}
	})

	t.Run("edits", func(t *testing.T) {
		key := func(pk, sk string) *dbselectv1.RowKey {
			return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{text(pk), text(sk)}}.Build()
		}
		change := func(column string, cell *dbselectv1.Cell) *dbselectv1.CellChange {
			return dbselectv1.CellChange_builder{Column: proto.String(column), Value: cell}.Build()
		}
		changes := engine.Changes{
			Deletes: []*dbselectv1.RowKey{key("a", "7")},
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("a", "1"), Changes: []*dbselectv1.CellChange{
				change("count", text("11")), change("tags", text(`["z"]`)), change("gone", absentCell),
			}}.Build()},
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
				change("pk", text("c")), change("sk", text("1")), change("doc", text(`{"a":[1,true]}`)),
			}}.Build()},
		}
		stmts, err := d.Plan(ctx, region, items, changes)
		if err != nil {
			t.Fatal(err)
		}
		shown := []string{
			`DELETE FROM "dbselect_suite_items" WHERE "pk" = 'a' AND "sk" = 7`,
			`UPDATE "dbselect_suite_items" SET "count" = 11 SET "tags" = <<'z'>> REMOVE "gone" WHERE "pk" = 'a' AND "sk" = 1`,
			`INSERT INTO "dbselect_suite_items" VALUE {'pk': 'c', 'sk': 1, 'doc': {'a': [1, true]}}`,
		}
		if got := engine.Displays(stmts); !slices.Equal(got, shown) {
			t.Errorf("statements =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(shown, "\n"))
		}
		if err := d.Apply(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		row, _, err := d.Rows(ctx, engine.RowsParams{Schema: region, Name: items, Limit: 5, Filters: []*dbselectv1.ColumnFilter{eq("pk", "a"), eq("sk", "1")}})
		if err != nil {
			t.Fatal(err)
		}
		if got := []string{column(row, "count")[0], column(row, "tags")[0], column(row, "gone")[0]}; !slices.Equal(got, []string{"11", `["z"]`, "absent"}) {
			t.Errorf("the update left %q", got)
		}
		if n, _ := d.Count(ctx, region, items, []*dbselectv1.ColumnFilter{eq("pk", "c")}, ""); n != 1 {
			t.Errorf("the insert left %d items", n)
		}

		// A key taken refuses the commit whole: the update before it stays undone.
		refused, err := d.Plan(ctx, region, items, engine.Changes{
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("a", "1"), Changes: []*dbselectv1.CellChange{change("count", text("99"))}}.Build()},
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("pk", text("c")), change("sk", text("1"))}}.Build()},
		})
		if err != nil {
			t.Fatal(err)
		}
		err = d.Apply(ctx, refused)
		if qe := d.Describe(err); qe == nil || !strings.Contains(qe.GetMessage(), "change 2: ValidationError, Duplicate primary key") {
			t.Errorf("a key taken: %v", err)
		}
		if n, _ := d.Count(ctx, region, items, []*dbselectv1.ColumnFilter{eq("count", "99")}, ""); n != 0 {
			t.Error("a refused commit kept its update")
		}
		missing, err := d.Plan(ctx, region, items, engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("z", "1"), Changes: []*dbselectv1.CellChange{change("count", text("1"))}}.Build()}})
		if err != nil {
			t.Fatal(err)
		}
		if qe := d.Describe(d.Apply(ctx, missing)); qe == nil || !strings.Contains(qe.GetMessage(), "ConditionalCheckFailed") {
			t.Errorf("an update of an item that is not there: %v", qe)
		}
		for name, c := range map[string]engine.Changes{
			"a key's change":    {Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("a", "1"), Changes: []*dbselectv1.CellChange{change("sk", text("9"))}}.Build()}},
			"an insert's key":   {Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("pk", text("d"))}}.Build()}},
			"a number's text":   {Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("a", "1"), Changes: []*dbselectv1.CellChange{change("count", text("ten"))}}.Build()}},
			"a key of one part": {Deletes: []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{text("a")}}.Build()}},
		} {
			if _, err := d.Plan(ctx, region, items, c); !errors.Is(err, errInvalid) {
				t.Errorf("%s: %v", name, err)
			}
		}
		many := make([]engine.Statement, transactionLimit+1)
		if err := d.Apply(ctx, many); !errors.Is(err, errInvalid) {
			t.Errorf("a commit past DynamoDB's transaction: %v", err)
		}
	})

	t.Run("the console", func(t *testing.T) {
		execute := func(p engine.ExecParams) []*dbselectv1.ExecuteQueryResponse {
			console, err := d.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var events []*dbselectv1.ExecuteQueryResponse
			err = console.Execute(ctx, p, func(e *dbselectv1.ExecuteQueryResponse) error {
				events = append(events, e)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return events
		}
		run := func(sql string, maxRows int) []*dbselectv1.ExecuteQueryResponse {
			return execute(engine.ExecParams{SQL: sql, MaxRows: maxRows})
		}
		events := run(`SELECT "city", "pk" FROM "dbselect_suite_items" WHERE "pk" = 'b'; INSERT INTO "dbselect_suite_single" VALUE {'id': 'two'}`, 100)
		var tags []string
		for _, e := range events {
			switch {
			case e.HasColumns():
				var names []string
				for _, c := range e.GetColumns().GetColumns() {
					names = append(names, c.GetName())
				}
				if !slices.Equal(names, []string{"city", "pk"}) {
					t.Errorf("columns = %q, want the SELECT's order", names)
				}
			case e.HasDone():
				tags = append(tags, e.GetDone().GetCommandTag())
			case e.HasFailed():
				t.Errorf("failed: %v", e.GetFailed().GetError())
			}
		}
		if !slices.Equal(tags, []string{"SELECT 1", "INSERT"}) {
			t.Errorf("tags = %q", tags)
		}
		for _, e := range run(`SELECT * FROM "dbselect_suite_items"`, 3) {
			if e.HasDone() && (!e.GetDone().GetTruncated() || !e.GetDone().GetRowCountCapped() || e.GetDone().GetRowCount() != 3) {
				t.Errorf("a result past its rows = %v", e.GetDone())
			}
		}
		all, err := d.Count(ctx, region, items, nil, "")
		if err != nil || all <= 3 {
			t.Fatalf("the table's items = %d: %v", all, err)
		}
		sent := 0
		for _, e := range execute(engine.ExecParams{SQL: `SELECT * FROM "dbselect_suite_items"`, MaxRows: 3, CountAll: true}) {
			sent += len(e.GetRows().GetRows())
			if done := e.GetDone(); e.HasDone() && (!done.GetTruncated() || done.GetRowCountCapped() || done.GetRowCount() != all || done.GetCommandTag() != "SELECT "+strconv.FormatUint(all, 10)) {
				t.Errorf("a result counted past its rows = %v, of %d items", done, all)
			}
		}
		if sent != 3 {
			t.Errorf("a result counted past its rows sent %d", sent)
		}
		failed := false
		for _, e := range run(`SELEC 1; SELECT * FROM "dbselect_suite_items"`, 3) {
			if e.HasFailed() {
				failed = true
				if !strings.Contains(e.GetFailed().GetError().GetMessage(), "wasn't well formed") || e.GetFailed().GetError().GetCode() != "ValidationException" {
					t.Errorf("error = %v", e.GetFailed().GetError())
				}
			}
			if e.HasDone() {
				t.Error("the statement after a failure ran")
			}
		}
		if !failed {
			t.Error("a statement DynamoDB cannot read did not fail")
		}
		if err := engine.Run(ctx, d, engine.ExecParams{SQL: `SELECT * FROM "dbselect_suite_single"`, ReadOnly: true}, nil); !errors.Is(err, engine.ErrUnsupported) {
			t.Errorf("a read-only query: %v", err)
		}
	})

	t.Run("a cancel ends the run", func(t *testing.T) {
		console, err := d.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var cancelled bool
		err = console.Execute(ctx, engine.ExecParams{QueryID: "q", SQL: `SELECT * FROM "dbselect_suite_items"; SELECT * FROM "dbselect_suite_items"`, MaxRows: 100}, func(e *dbselectv1.ExecuteQueryResponse) error {
			if e.HasStarted() && e.GetStarted().GetIndex() == 0 && !d.Cancel("q") {
				t.Error("Cancel found no run")
			}
			if e.HasFinished() {
				cancelled = e.GetFinished().GetCancelled()
			}
			return nil
		})
		if err != nil || !cancelled {
			t.Errorf("err = %v, cancelled %v", err, cancelled)
		}
		if d.Cancel("q") {
			t.Error("a finished run was cancelled")
		}
	})

	t.Run("a refused sign-in", func(t *testing.T) {
		if _, err := (Driver{}).Open(ctx, engine.Params{Host: "localhost", Port: 1, TLSMode: "disable", Username: "k", Password: "s", AWS: &engine.AWS{Region: "us-east-1"}, ConnectTimeout: 5 * time.Second}); err == nil {
			t.Error("an endpoint nothing answers opened")
		}
	})
}
