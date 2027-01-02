package mongodb

import (
	"context"
	"errors"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/connstring"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	env           = "DBSELECT_TEST_MONGODB_URL"
	standaloneEnv = "DBSELECT_TEST_MONGODB_STANDALONE_URL"
	shardedEnv    = "DBSELECT_TEST_MONGODB_SHARDED_URL"
	suiteDB       = "dbselect"
)

var (
	ids = []bson.ObjectID{
		mustID("65a1b2c3d4e5f60718293a01"), mustID("65a1b2c3d4e5f60718293a02"), mustID("65a1b2c3d4e5f60718293a03"),
		mustID("65a1b2c3d4e5f60718293a04"), mustID("65a1b2c3d4e5f60718293a05"),
	}
	seedDay = time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC)
)

func mustID(hex string) bson.ObjectID {
	id, err := bson.ObjectIDFromHex(hex)
	if err != nil {
		panic(err)
	}
	return id
}

// orders are the suite's documents: a total of two types, a field one lacks and one holds null, nested values.
func orders() []any {
	return []any{
		bson.D{{Key: "_id", Value: ids[0]}, {Key: "status", Value: "A"}, {Key: "total", Value: int32(10)}, {Key: "at", Value: seedDay}, {Key: "tags", Value: bson.A{"x", "y"}}, {Key: "address", Value: bson.D{{Key: "city", Value: "Oslo"}, {Key: "zip", Value: int64(150)}}}, {Key: "note", Value: "fragile"}},
		bson.D{{Key: "_id", Value: ids[1]}, {Key: "status", Value: "B"}, {Key: "total", Value: 20.5}, {Key: "at", Value: seedDay.AddDate(0, 0, 1)}, {Key: "tags", Value: bson.A{}}, {Key: "note", Value: nil}},
		bson.D{{Key: "_id", Value: ids[2]}, {Key: "status", Value: "A"}, {Key: "total", Value: int32(30)}, {Key: "at", Value: seedDay.AddDate(0, 0, 2)}},
		bson.D{{Key: "_id", Value: ids[3]}, {Key: "status", Value: "C; with a semicolon"}, {Key: "total", Value: int32(40)}, {Key: "at", Value: seedDay.AddDate(0, 0, 3)}},
		bson.D{{Key: "_id", Value: ids[4]}, {Key: "status", Value: "A"}, {Key: "total", Value: int32(50)}, {Key: "at", Value: seedDay.AddDate(0, 0, 4)}, {Key: "code", Value: "42"}},
	}
}

// seed makes the suite's collections again: orders, a view of it, and a collection with a validator and a unique
// index.
func seed(t *testing.T, raw string) *mongo.Database {
	t.Helper()
	client, err := mongo.Connect(options.Client().ApplyURI(raw))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	ctx := t.Context()
	db := client.Database(suiteDB)
	for _, name := range []string{"suite_orders", "suite_view", "suite_checked", "suite_import", "suite_drop", "suite_console", "suite_slow"} {
		if err := db.Collection(name).Drop(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Collection("suite_orders").InsertMany(ctx, orders()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection("suite_orders").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "status", Value: 1}, {Key: "at", Value: -1}}}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateView(ctx, "suite_view", "suite_orders", bson.A{bson.D{{Key: "$match", Value: bson.D{{Key: "status", Value: "A"}}}}}); err != nil {
		t.Fatal(err)
	}
	validator := bson.D{{Key: "$jsonSchema", Value: bson.D{{Key: "required", Value: bson.A{"sku"}}, {Key: "properties", Value: bson.D{{Key: "sku", Value: bson.D{{Key: "bsonType", Value: "string"}}}}}}}}
	if err := db.CreateCollection(ctx, "suite_checked", options.CreateCollection().SetValidator(validator)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection("suite_checked").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "sku", Value: 1}}, Options: options.Index().SetUnique(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection("suite_checked").InsertMany(ctx, []any{bson.D{{Key: "sku", Value: "a"}}, bson.D{{Key: "sku", Value: "b"}}}); err != nil {
		t.Fatal(err)
	}
	return db
}

// events runs text on console and gathers its events.
type events struct {
	columns []string
	rows    [][]*dbselectv1.Cell
	done    []*dbselectv1.StatementDone
	failed  []*dbselectv1.QueryError
	query   *dbselectv1.QueryDone
}

func run(t *testing.T, console engine.Console, p engine.ExecParams) events {
	t.Helper()
	if p.MaxRows == 0 {
		p.MaxRows = 100
	}
	var ev events
	err := console.Execute(t.Context(), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasColumns():
			ev.columns = nil
			for _, c := range e.GetColumns().GetColumns() {
				ev.columns = append(ev.columns, c.GetName())
			}
		case e.HasRows():
			for _, r := range e.GetRows().GetRows() {
				ev.rows = append(ev.rows, r.GetCells())
			}
		case e.HasDone():
			ev.done = append(ev.done, e.GetDone())
		case e.HasFailed():
			ev.failed = append(ev.failed, e.GetFailed().GetError())
		case e.HasFinished():
			ev.query = e.GetFinished()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func (ev events) column(t *testing.T, name string) []string {
	t.Helper()
	i := slices.Index(ev.columns, name)
	if i < 0 {
		t.Fatalf("no column %s in %v", name, ev.columns)
	}
	out := make([]string, len(ev.rows))
	for j, row := range ev.rows {
		switch c := row[i]; {
		case c.GetAbsent():
			out[j] = "<absent>"
		case c.GetIsNull():
			out[j] = "<null>"
		default:
			out[j] = c.GetText()
		}
	}
	return out
}

func cell(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

func key(id bson.ObjectID) *dbselectv1.RowKey {
	return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(id.Hex())}}.Build()
}

func change(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
	return dbselectv1.CellChange_builder{Column: proto.String(column), Value: value}.Build()
}

func texts(result *dbselectv1.ResultSet, column string) []string {
	i := slices.IndexFunc(result.GetColumns(), func(c *dbselectv1.ResultColumn) bool { return c.GetName() == column })
	var out []string
	for _, row := range result.GetRows() {
		c := row.GetCells()[i]
		switch {
		case c.GetAbsent():
			out = append(out, "<absent>")
		case c.GetIsNull():
			out = append(out, "<null>")
		default:
			out = append(out, c.GetText())
		}
	}
	return out
}

// slow starts a run on console that sleeps a tenth of a second for each of fifty documents, until it is stopped.
func slow(t *testing.T, direct *mongo.Database, console engine.Console, queryID string) <-chan events {
	t.Helper()
	if n, err := direct.Collection("suite_slow").CountDocuments(t.Context(), bson.D{}); err != nil || n == 0 {
		many := make([]any, 50)
		for i := range many {
			many[i] = bson.D{{Key: "slow", Value: i}}
		}
		if _, err := direct.Collection("suite_slow").InsertMany(t.Context(), many); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan events, 1)
	go func() {
		done <- run(t, console, engine.ExecParams{QueryID: queryID, SQL: `db.suite_slow.find({slow: {$gte: 0}, $where: "sleep(100) || true"})`})
	}()
	return done
}

// gone waits a second for no operation of the server's to hold text.
func gone(t *testing.T, db engine.DB, text string) {
	t.Helper()
	for stop := time.Now().Add(time.Second); listed(t, db, text); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(stop) {
			t.Fatalf("an operation of %s still runs on the server", text)
		}
	}
}

// listed reports an operation of the server's that holds text.
func listed(t *testing.T, db engine.DB, text string) bool {
	t.Helper()
	activity, err := db.(engine.ActivityLister).Activity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(activity.Backends, func(a *dbselectv1.BackendActivity) bool { return strings.Contains(a.GetQuery(), text) })
}

// TestServer runs the suite on the compose replica set and on the sharded cluster's mongos, one after the other:
// each opens an SSH tunnel, whose settings are the process's (enginetest.Tunnel).
func TestServer(t *testing.T) {
	servers := map[string]struct {
		env     string
		sharded bool
	}{
		"a replica set":     {env: env},
		"a sharded cluster": {env: shardedEnv, sharded: true},
	}
	for name, s := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(s.env)
			if raw == "" {
				t.Skip(s.env + " is not set")
			}
			testServer(t, raw, s.sharded)
		})
	}
}

// shards are the sharded cluster's: replica sets of one node each.
var shards = []string{"sh0", "sh1"}

// shardOrders shards suite_orders by _id across both shards: its first two documents on the database's primary
// shard, the rest on the other.
func shardOrders(t *testing.T, direct *mongo.Database) {
	t.Helper()
	ctx := t.Context()
	var database struct {
		Primary string `bson:"primary"`
	}
	if err := direct.Client().Database("config").Collection("databases").FindOne(ctx, bson.D{{Key: "_id", Value: suiteDB}}).Decode(&database); err != nil {
		t.Fatal(err)
	}
	other := shards[0]
	if database.Primary == other {
		other = shards[1]
	}
	ns := suiteDB + ".suite_orders"
	for _, cmd := range []bson.D{
		{{Key: "shardCollection", Value: ns}, {Key: "key", Value: bson.D{{Key: "_id", Value: 1}}}},
		{{Key: "split", Value: ns}, {Key: "middle", Value: bson.D{{Key: "_id", Value: ids[2]}}}},
		{{Key: "moveChunk", Value: ns}, {Key: "find", Value: bson.D{{Key: "_id", Value: ids[2]}}}, {Key: "to", Value: other}, {Key: "_waitForDelete", Value: true}},
	} {
		if err := direct.Client().Database("admin").RunCommand(ctx, cmd).Err(); err != nil {
			t.Fatal(cmd[0].Key, err)
		}
	}
}

// below are a plan node's children's operations, in order, and the documents they returned.
func below(n *dbselectv1.PlanNode) ([]string, float64) {
	var names []string
	var rows float64
	for _, c := range n.GetChildren() {
		names = append(names, c.GetOperation())
		rows += c.GetActualRows()
	}
	slices.Sort(names)
	return names, rows
}

// testServer is the suite on a replica set, or on mongos where sharded: suite_orders across its two shards, and
// no login.
func testServer(t *testing.T, raw string, sharded bool) {
	direct := seed(t, raw)
	ctx := t.Context()
	if sharded {
		shardOrders(t, direct)
	}
	db := enginetest.OpenURL(t, Driver{}, raw)

	t.Run("the declaration holds on a replica set or mongos", func(t *testing.T) {
		enginetest.Holds(t, Driver{}, db)
		if _, ok := db.(*ReplicaSet); !ok {
			t.Errorf("opened as %T", db)
		}
		if v := db.Info().ServerVersion; !strings.HasPrefix(v, "9.") || db.Info().DefaultSchema != suiteDB {
			t.Errorf("info %+v", db.Info())
		}
	})

	t.Run("the catalog lists databases as schemas, collections and views as tables", func(t *testing.T) {
		schemas, err := db.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		var suite *dbselectv1.Schema
		for _, s := range schemas {
			names = append(names, s.GetName())
			if s.GetName() == suiteDB {
				suite = s
			}
		}
		if slices.Contains(names, "admin") || suite == nil {
			t.Fatalf("schemas %v", names)
		}
		kinds := map[string]dbselectv1.RelationKind{}
		for _, r := range suite.GetRelations() {
			kinds[r.GetName()] = r.GetKind()
		}
		if kinds["suite_orders"] != dbselectv1.RelationKind_RELATION_KIND_TABLE || kinds["suite_view"] != dbselectv1.RelationKind_RELATION_KIND_VIEW {
			t.Errorf("relations %v", kinds)
		}
		all, err := db.Catalog(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(all, func(s *dbselectv1.Schema) bool { return s.GetName() == "admin" && s.GetSystem() }) {
			t.Error("the system's databases are not listed with them")
		}
	})

	t.Run("a collection's fields are its sample's, with their types", func(t *testing.T) {
		r, err := db.Relation(ctx, suiteDB, "suite_orders")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range r.GetColumns() {
			got = append(got, c.GetName()+" "+c.GetDataType())
		}
		want := []string{"_id objectId", "status string", "total int | double", "at date", "tags array", "address object", "note string", "code string"}
		if !slices.Equal(got, want) {
			t.Errorf("columns %v", got)
		}
		if r.GetColumns()[0].GetDefaultValue() != "ObjectId()" {
			t.Errorf("_id's default %q", r.GetColumns()[0].GetDefaultValue())
		}
		note := r.GetColumns()[6]
		if !note.GetNullable() || note.GetComment() != "in 2 of 5 documents sampled" {
			t.Errorf("note %v", note)
		}
		if !slices.Equal(r.GetRowKey(), []string{"_id"}) || r.GetRowEdits() != dbselectv1.RowEdits_ROW_EDITS_ALL || r.GetEstimatedRows() != 5 {
			t.Errorf("key %v, edits %v, estimate %v", r.GetRowKey(), r.GetRowEdits(), r.GetEstimatedRows())
		}
		if len(r.GetIndexes()) != 2 || r.GetIndexes()[1].GetName() != "status_1_at_-1" || !slices.Equal(r.GetIndexes()[1].GetColumns(), []string{"status", "at"}) {
			t.Errorf("indexes %v", r.GetIndexes())
		}
		if !strings.Contains(r.GetDefinition(), `db.suite_orders.createIndex({status: 1, at: -1}, {name: "status_1_at_-1"})`) {
			t.Errorf("definition %s", r.GetDefinition())
		}
		checked, err := db.Relation(ctx, suiteDB, "suite_checked")
		if err != nil {
			t.Fatal(err)
		}
		if len(checked.GetConstraints()) != 1 || !strings.Contains(checked.GetConstraints()[0].GetDefinition(), `required: ["sku"]`) {
			t.Errorf("validator %v", checked.GetConstraints())
		}
		view, err := db.Relation(ctx, suiteDB, "suite_view")
		if err != nil {
			t.Fatal(err)
		}
		if view.GetRowEdits() != dbselectv1.RowEdits_ROW_EDITS_NONE || view.GetDefinition() != `db.createView("suite_view", "suite_orders", [{$match: {status: "A"}}])` {
			t.Errorf("view %v %s", view.GetRowEdits(), view.GetDefinition())
		}
		if _, err := db.Relation(ctx, suiteDB, "nonesuch"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("a missing collection: %v", err)
		}
	})

	t.Run("browsing filters, sorts, pages, and counts", func(t *testing.T) {
		rows := func(t *testing.T, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount) {
			t.Helper()
			p.Schema, p.Name, p.ExactCountThreshold = suiteDB, "suite_orders", 1000
			if p.Limit == 0 {
				p.Limit = 10
			}
			result, count, err := db.Rows(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			return result, count
		}
		result, count := rows(t, engine.RowsParams{Limit: 2, Offset: 1})
		if got := texts(result, "_id"); !slices.Equal(got, []string{ids[1].Hex(), ids[2].Hex()}) || count.GetValue() != 5 || !count.GetExact() {
			t.Errorf("page %v, count %v", got, count)
		}
		if got := texts(result, "note"); !slices.Equal(got, []string{"<null>", "<absent>"}) {
			t.Errorf("note %v", got)
		}
		result, _ = rows(t, engine.RowsParams{Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("total"), Descending: proto.Bool(true)}.Build()}, Limit: 2})
		if got := texts(result, "total"); !slices.Equal(got, []string{"50", "40"}) {
			t.Errorf("sorted %v", got)
		}
		filters := map[string]struct {
			filter *dbselectv1.ColumnFilter
			where  string
			want   []string
		}{
			"an ObjectId by its hex":  {dbselectv1.ColumnFilter_builder{Column: proto.String("_id"), Equals: proto.String(ids[3].Hex())}.Build(), "", []string{"40"}},
			"text contains":           {dbselectv1.ColumnFilter_builder{Column: proto.String("status"), Contains: proto.String("semicolon")}.Build(), "", []string{"40"}},
			"a number contains":       {dbselectv1.ColumnFilter_builder{Column: proto.String("total"), Contains: proto.String(".5")}.Build(), "", []string{"20.5"}},
			"a number range":          {dbselectv1.ColumnFilter_builder{Column: proto.String("total"), NumberRange: dbselectv1.NumberRange_builder{Min: proto.String("20"), Max: proto.String("30")}.Build()}.Build(), "", []string{"20.5", "30"}},
			"a day's range":           {dbselectv1.ColumnFilter_builder{Column: proto.String("at"), DateRange: dbselectv1.DateRange_builder{From: proto.String("2026-11-27"), To: proto.String("2026-11-28")}.Build()}.Build(), "", []string{"20.5", "30"}},
			"a set with null":         {dbselectv1.ColumnFilter_builder{Column: proto.String("note"), In: dbselectv1.ValueSet_builder{Values: []string{"fragile"}, IncludeNull: proto.Bool(true)}.Build()}.Build(), "", []string{"10", "20.5", "30", "40", "50"}},
			"a string that is digits": {dbselectv1.ColumnFilter_builder{Column: proto.String("code"), Equals: proto.String("42")}.Build(), "", []string{"50"}},
			"a condition typed":       {nil, `{total: {$gt: 25}, status: /^a$/i}`, []string{"30", "50"}},
			"a condition's braces":    {nil, `status: "B"`, []string{"20.5"}},
		}
		for name, tt := range filters {
			t.Run(name, func(t *testing.T) {
				var fs []*dbselectv1.ColumnFilter
				if tt.filter != nil {
					fs = append(fs, tt.filter)
				}
				result, count := rows(t, engine.RowsParams{Filters: fs, Where: tt.where})
				if got := texts(result, "total"); !slices.Equal(got, tt.want) || count.GetValue() != uint64(len(tt.want)) {
					t.Errorf("got %v, count %v", got, count)
				}
				n, err := db.Count(ctx, suiteDB, "suite_orders", fs, tt.where)
				if err != nil || n != uint64(len(tt.want)) {
					t.Errorf("count %d, %v", n, err)
				}
			})
		}
		if _, _, err := db.Rows(ctx, engine.RowsParams{Schema: suiteDB, Name: "suite_orders", Limit: 1, Where: "total > 3"}); !errors.Is(err, errFilter) {
			t.Errorf("SQL as a condition: %v", err)
		}
		values, truncated, err := db.DistinctValues(ctx, suiteDB, "suite_orders", "status", 2)
		if err != nil || !truncated || len(values) != 2 || values[0].GetValue().GetText() != "A" || values[0].GetCount() != 3 {
			t.Errorf("distinct %v %v %v", values, truncated, err)
		}
		view, _, err := db.Rows(ctx, engine.RowsParams{Schema: suiteDB, Name: "suite_view", Limit: 10, ExactCountThreshold: 1000})
		if err != nil || len(view.GetRows()) != 3 {
			t.Errorf("view %v %v", view, err)
		}
	})

	t.Run("an edit keeps a field's type, unsets one, and commits whole", func(t *testing.T) {
		editor := db.(engine.Editor)
		c := engine.Changes{
			Deletes: []*dbselectv1.RowKey{key(ids[4])},
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(ids[0]), Changes: []*dbselectv1.CellChange{
				change("total", cell("11")),
				change("note", dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()),
				change("address", cell(`{"city": "Bergen", "zip": {"$numberLong": "5003"}}`)),
			}}.Build()},
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
				change("status", cell("D")), change("total", cell("60")), change("at", cell("2026-12-01T00:00:00Z")),
			}}.Build()},
		}
		stmts, err := editor.Plan(ctx, suiteDB, "suite_orders", c)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			`db.suite_orders.deleteOne({_id: ObjectId("` + ids[4].Hex() + `")})`,
			`db.suite_orders.updateOne({_id: ObjectId("` + ids[0].Hex() + `")}, {$set: {total: 11, address: {city: "Bergen", zip: NumberLong("5003")}}, $unset: {note: ""}})`,
			`db.suite_orders.insertOne({status: "D", total: 60, at: ISODate("2026-12-01T00:00:00.000Z")})`,
		}
		if got := engine.Displays(stmts); !slices.Equal(got, want) {
			t.Fatalf("plan\n%s", strings.Join(got, "\n"))
		}
		if err := editor.Apply(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		var first bson.Raw
		if err := direct.Collection("suite_orders").FindOne(ctx, bson.D{{Key: "_id", Value: ids[0]}}).Decode(&first); err != nil {
			t.Fatal(err)
		}
		if first.Lookup("total").Type != bson.TypeInt32 || first.Lookup("address", "zip").Type != bson.TypeInt64 || first.Lookup("note").Type != 0 {
			t.Errorf("after the edit: %s", first)
		}
		if n, _ := direct.Collection("suite_orders").CountDocuments(ctx, bson.D{}); n != 5 {
			t.Errorf("%d documents after a delete and an insert", n)
		}

		// A second change the server refuses, a duplicate key, keeps the first out too.
		refused := engine.Changes{Inserts: []*dbselectv1.NewRow{
			dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("sku", cell("c"))}}.Build(),
			dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("sku", cell("a"))}}.Build(),
		}}
		stmts, err = editor.Plan(ctx, suiteDB, "suite_checked", refused)
		if err != nil {
			t.Fatal(err)
		}
		err = editor.Apply(ctx, stmts)
		if qe := db.Describe(err); qe == nil || qe.GetCode() != "11000" {
			t.Errorf("a duplicate key: %v, %v", err, qe)
		}
		if n, _ := direct.Collection("suite_checked").CountDocuments(ctx, bson.D{}); n != 2 {
			t.Errorf("a refused commit kept %d documents", n)
		}
		// On mongos the update is one shard's and the refused insert the other's.
		across := engine.Changes{
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(ids[1]), Changes: []*dbselectv1.CellChange{change("status", cell("Q"))}}.Build()},
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("_id", cell(ids[3].Hex()))}}.Build()},
		}
		stmts, err = editor.Plan(ctx, suiteDB, "suite_orders", across)
		if err != nil {
			t.Fatal(err)
		}
		if err := editor.Apply(ctx, stmts); db.Describe(err).GetCode() != "11000" {
			t.Errorf("a key taken: %v", err)
		}
		if n, _ := direct.Collection("suite_orders").CountDocuments(ctx, bson.D{{Key: "status", Value: "Q"}}); n != 0 {
			t.Error("a refused commit kept its update")
		}
		if _, err := editor.Plan(ctx, suiteDB, "suite_orders", engine.Changes{Deletes: []*dbselectv1.RowKey{key(ids[4])}}); !errors.Is(err, errGone) {
			t.Errorf("a deleted document's change: %v", err)
		}
		if _, err := editor.Plan(ctx, suiteDB, "suite_orders", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(ids[1]), Changes: []*dbselectv1.CellChange{change("at", cell("soon"))}}.Build()}}); !errors.Is(err, errValue) {
			t.Errorf("a date that is none: %v", err)
		}
	})

	t.Run("the console runs commands as mongosh's shape", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		ev := run(t, console, engine.ExecParams{SQL: `db.suite_orders.find({status: "A"}, {total: 1}).sort({total: -1}).limit(2)`})
		if len(ev.failed) > 0 || ev.column(t, "total")[0] != "30" || ev.done[0].GetCommandTag() != "FIND 2" || !slices.Equal(ev.columns, []string{"_id", "total"}) {
			t.Errorf("find: %v %v %v", ev.columns, ev.failed, ev.done)
		}
		ev = run(t, console, engine.ExecParams{SQL: `db.suite_orders.aggregate([{$group: {_id: "$status", n: {$sum: 1}}}, {$sort: {_id: 1}}])`})
		if got := ev.column(t, "n"); !slices.Equal(got, []string{"2", "1", "1", "1"}) {
			t.Errorf("aggregate %v", got)
		}
		ev = run(t, console, engine.ExecParams{SQL: "db.suite_console.insertOne({a: 1}); db.suite_console.insertMany([{a: 2}, {a: 3}]);\ndb.suite_console.updateMany({a: {$gte: 2}}, {$inc: {a: 10}})\ndb.suite_console.deleteOne({a: 1})"})
		var tags []string
		for _, d := range ev.done {
			tags = append(tags, d.GetCommandTag())
		}
		if !slices.Equal(tags, []string{"INSERT 1", "INSERT 2", "UPDATE 2", "DELETE 1"}) || len(ev.failed) > 0 {
			t.Errorf("writes %v %v", tags, ev.failed)
		}
		ev = run(t, console, engine.ExecParams{SQL: "use admin\ndb.getName()\nuse dbselect\nshow collections"})
		if got := ev.column(t, "name"); !slices.Contains(got, "suite_orders") {
			t.Errorf("show collections %v", got)
		}
		ev = run(t, console, engine.ExecParams{SQL: `{count: "suite_orders", query: {status: "A"}}`})
		if got := ev.column(t, "n"); !slices.Equal(got, []string{"2"}) {
			t.Errorf("a command document %v", got)
		}
		ev = run(t, console, engine.ExecParams{SQL: "db.suite_orders.find()\ndb.suite_orders.find({total: ten})"})
		if len(ev.failed) != 1 || ev.failed[0].GetPosition() != 30 {
			t.Errorf("a parse error: %v", ev.failed)
		}
		ev = run(t, console, engine.ExecParams{SQL: `db.suite_orders.insertOne({_id: ObjectId("` + ids[0].Hex() + `")})`})
		if len(ev.failed) != 1 || ev.failed[0].GetCode() != "DuplicateKey" && ev.failed[0].GetCode() != "11000" {
			t.Errorf("a refused write: %v", ev.failed)
		}
		for name, tt := range map[string]struct {
			writes   bool
			countAll bool
			count    uint64
			capped   bool
		}{
			"a read stops at the rows kept":         {count: 2, capped: true},
			"a read counts all for a run that asks": {countAll: true, count: 5},
			"a statement that may write counts all": {writes: true, count: 5},
		} {
			ev = run(t, console, engine.ExecParams{SQL: "db.suite_orders.find().batchSize(1)", MaxRows: 2, CountAll: tt.countAll, MayWrite: func(string) bool { return tt.writes }})
			if done := ev.done[0]; len(ev.rows) != 2 || done.GetRowCount() != tt.count || !done.GetTruncated() || done.GetRowCountCapped() != tt.capped || done.HasCommandTag() == tt.capped {
				t.Errorf("%s: %d rows, %v", name, len(ev.rows), ev.done)
			}
		}
		ev = run(t, console, engine.ExecParams{SQL: "db.suite_orders.find().batchSize(1)", CountLimit: 3})
		if !ev.done[0].GetRowCountCapped() || ev.done[0].GetRowCount() != 3 {
			t.Errorf("count limit %v", ev.done)
		}
		cursor := 2
		ev = run(t, console, engine.ExecParams{SQL: "db.suite_orders.find({status: 'A'})\ndb.suite_orders.countDocuments({})", Cursor: &cursor})
		if len(ev.done) != 1 || ev.done[0].GetCommandTag() != "FIND 2" {
			t.Errorf("the statement at the cursor: %v", ev.done)
		}
	})

	t.Run("a confirm before writes refuses the run whole and names the writes", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		text := "db.suite_orders.find({status: 'A'})\ndb.suite_confirm.insertOne({a: 1})\ndb.suite_orders.countDocuments({})\ndb.suite_confirm.drop()"
		var refused *engine.WritesNeedConfirming
		err = console.Execute(ctx, engine.ExecParams{SQL: text, MaxRows: 10, ConfirmWrites: true}, func(*dbselectv1.ExecuteQueryResponse) error {
			t.Error("a refused run sent an event")
			return nil
		})
		if !errors.As(err, &refused) {
			t.Fatalf("err %v", err)
		}
		var writes []string
		for _, s := range refused.Statements {
			writes = append(writes, s.SQL)
		}
		if !slices.Equal(writes, []string{"db.suite_confirm.insertOne({a: 1})", "db.suite_confirm.drop()"}) {
			t.Errorf("refused %q", writes)
		}
		ev := run(t, console, engine.ExecParams{SQL: "db.suite_confirm.find({})", ConfirmWrites: true})
		if len(ev.failed) > 0 || len(ev.rows) != 0 {
			t.Errorf("the refused insert ran: %v %v", ev.rows, ev.failed)
		}
		ev = run(t, console, engine.ExecParams{SQL: "db.suite_orders.updateMany({}, {$set: {a: 2}}).explain()", ConfirmWrites: true})
		if len(ev.failed) > 0 {
			t.Errorf("an explained write: %v", ev.failed)
		}
		ev = run(t, console, engine.ExecParams{SQL: "db.suite_orders.deleteMany({})", ConfirmWrites: true, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		if len(ev.failed) > 0 {
			t.Errorf("a write under Explain: %v", ev.failed)
		}
	})

	t.Run("explain reads the plan into the tree", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		ev := run(t, console, engine.ExecParams{SQL: `db.suite_orders.find({status: "A"}).sort({at: -1})`, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		var operations []string
		for node := ev.done[0].GetPlan().GetRoot(); node != nil; {
			operations = append(operations, node.GetOperation()+" "+node.GetRelation())
			if len(node.GetChildren()) == 0 {
				break
			}
			node = node.GetChildren()[0]
		}
		if !slices.Contains(operations, "IXSCAN status_1_at_-1") {
			t.Errorf("plan %v", operations)
		}
		if sharded {
			names, _ := below(ev.done[0].GetPlan().GetRoot())
			// A shard's plan, below its name, holds the namespace on its top and the filter of the shard's chunks.
			if operations[0] != "SHARD_MERGE_SORT " || !slices.Equal(names, shards) || !strings.HasSuffix(operations[2], " dbselect.suite_orders") || !slices.Contains(operations, "SHARDING_FILTER ") || operations[len(operations)-1] != "IXSCAN status_1_at_-1" {
				t.Errorf("mongos's plan %v, its shards %v", operations, names)
			}
		}
		if len(ev.failed) > 0 || len(operations) == 0 || !strings.Contains(ev.done[0].GetPlan().GetRaw(), "status_1_at_-1") {
			t.Errorf("plan %v %v %s", operations, ev.failed, ev.done[0].GetPlan().GetRaw())
		}
		ev = run(t, console, engine.ExecParams{SQL: `db.suite_orders.updateMany({}, {$set: {x: 1}})`, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if len(ev.failed) > 0 || ev.done[0].GetPlan().GetRoot().GetActualRows() == 0 && ev.done[0].GetPlan().GetRoot().GetOperation() == "" {
			t.Errorf("analyze %v %v", ev.failed, ev.done)
		}
		if n, _ := direct.Collection("suite_orders").CountDocuments(ctx, bson.D{{Key: "x", Value: 1}}); n != 0 {
			t.Errorf("an analyzed update wrote %d documents", n)
		}
		ev = run(t, console, engine.ExecParams{SQL: `db.suite_orders.aggregate([{$match: {status: "A"}}, {$group: {_id: "$status", n: {$sum: 1}}}]).explain("executionStats")`})
		var stages []string
		var walk func(*dbselectv1.PlanNode)
		walk = func(n *dbselectv1.PlanNode) {
			stages = append(stages, n.GetOperation())
			for _, c := range n.GetChildren() {
				walk(c)
			}
		}
		walk(ev.done[0].GetPlan().GetRoot())
		root := ev.done[0].GetPlan().GetRoot()
		if len(ev.failed) > 0 || !slices.ContainsFunc(stages, func(s string) bool { return strings.Contains(strings.ToLower(s), "group") }) || !sharded && root.GetActualRows() != 1 {
			t.Errorf("an aggregate's explain %v %v %v", ev.failed, stages, root)
		}
		// mongos merges each shard's groups, one a shard, and counts nothing it merges.
		if sharded {
			merge := root.GetChildren()[0]
			names, rows := below(merge)
			if root.GetOperation() != "$group" || merge.GetOperation() != "$mergeCursors" || !slices.Equal(names, shards) || rows != 2 || !ev.done[0].GetPlan().HasExecutionMillis() {
				t.Errorf("mongos's aggregate %v %v %v, %v ms", stages, names, rows, ev.done[0].GetPlan().GetExecutionMillis())
			}
		}
		ev = run(t, console, engine.ExecParams{SQL: `db.suite_orders.find({total: {$gt: 15}})`, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		root = ev.done[0].GetPlan().GetRoot()
		if _, rows := below(root); len(ev.failed) > 0 || root.GetActualRows() != 4 || sharded && rows != 4 {
			t.Errorf("an analyzed find %v %v", ev.failed, root)
		}
		ev = run(t, console, engine.ExecParams{SQL: `db.suite_orders.insertOne({})`, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		if len(ev.failed) != 1 {
			t.Errorf("an insert's explain %v", ev.done)
		}
	})

	t.Run("a console holds a transaction across runs", func(t *testing.T) {
		count := func() int64 {
			n, err := direct.Collection("suite_console").CountDocuments(ctx, bson.D{{Key: "tx", Value: true}})
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		open, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer open.Close()
		console := open.(engine.Transactor)
		ev := run(t, open, engine.ExecParams{SQL: "startTransaction()\ndb.suite_console.insertOne({tx: true})"})
		if len(ev.failed) > 0 || ev.query.GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN || count() != 0 {
			t.Fatalf("begun %v %v %d", ev.failed, ev.query, count())
		}
		if err := console.Commit(ctx); err != nil || count() != 1 || console.Transaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
			t.Fatalf("commit %v %d", err, count())
		}
		run(t, open, engine.ExecParams{SQL: "startTransaction()\ndb.suite_console.insertOne({tx: true})"})
		if err := console.Rollback(ctx); err != nil || count() != 1 {
			t.Fatalf("rollback %v %d", err, count())
		}
		ev = run(t, open, engine.ExecParams{SQL: "startTransaction()\ndb.suite_console.insertOne({tx: true})\ncommitTransaction()"})
		if len(ev.failed) > 0 || count() != 2 || ev.query.GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
			t.Fatalf("typed %v %d", ev.failed, count())
		}
		run(t, open, engine.ExecParams{SQL: "startTransaction()\ndb.suite_console.insertOne({tx: true})"})
		open.Close()
		if count() != 2 {
			t.Errorf("a closed console kept its transaction: %d", count())
		}
	})

	t.Run("a cancel kills the operation on the server", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		done := slow(t, direct, console, "suite-cancel")
		// One that has not reached the server is TestLateCancel's.
		for stop := time.Now().Add(5 * time.Second); !listed(t, db, "suite-cancel"); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(stop) {
				t.Fatal("the run never showed")
			}
		}
		if !db.Cancel("suite-cancel") {
			t.Fatal("no run to cancel")
		}
		select {
		case ev := <-done:
			if !ev.query.GetCancelled() || len(ev.failed) != 1 {
				t.Errorf("cancelled %v %v", ev.query, ev.failed)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the cancelled run did not end")
		}
		// Five seconds of sleeps a document is gone from the server well before them.
		gone(t, db, "suite-cancel")
	})

	t.Run("the activity view cancels another's operation by its opid", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		done := slow(t, direct, console, "suite-activity")
		var op *dbselectv1.BackendActivity
		for deadline := time.Now().Add(5 * time.Second); op == nil; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the run never showed")
			}
			listed, err := db.(engine.ActivityLister).Activity(ctx)
			activity := listed.Backends
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range activity {
				if strings.Contains(a.GetQuery(), "suite-activity") {
					op = a
				}
			}
		}
		if !op.GetClient() || op.GetClientAddress() == "" || !op.GetIsSelf() || op.GetState() != "active" || op.GetDatabase() != suiteDB {
			t.Errorf("the operation %v", op)
		}
		if sharded && (op.GetPid() != 0 || !regexp.MustCompile(`^sh[01]:\d+$`).MatchString(op.GetQueryId())) || !sharded && (op.GetPid() == 0 || op.GetQueryId() != "") {
			t.Errorf("the operation's opid %d, %q", op.GetPid(), op.GetQueryId())
		}
		if err := db.(engine.QueryCanceller).CancelQuery(ctx, engine.Session{PID: op.GetPid(), QueryID: op.GetQueryId()}); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-done:
			if ev.query.GetCancelled() || len(ev.failed) != 1 || ev.failed[0].GetCode() != "Interrupted" {
				t.Errorf("killed %v %v", ev.query, ev.failed)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the killed run did not end")
		}
		gone(t, db, "suite-activity")
	})

	t.Run("an import keeps every document or none", func(t *testing.T) {
		importer := db.(engine.Importer)
		row := func(values ...string) *dbselectv1.Row {
			cells := make([]*dbselectv1.Cell, len(values))
			for i, v := range values {
				cells[i] = cell(v)
			}
			return dbselectv1.Row_builder{Cells: cells}.Build()
		}
		im, err := importer.BeginImport(ctx, suiteDB, "suite_checked", []string{"sku", "n"})
		if err != nil {
			t.Fatal(err)
		}
		if err := im.Insert(ctx, []*dbselectv1.Row{row("x", "1"), row("y", "2")}); err != nil {
			t.Fatal(err)
		}
		if err := im.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if n, _ := direct.Collection("suite_checked").CountDocuments(ctx, bson.D{{Key: "sku", Value: bson.D{{Key: "$in", Value: bson.A{"x", "y"}}}}}); n != 2 {
			t.Errorf("committed %d", n)
		}
		im, err = importer.BeginImport(ctx, suiteDB, "suite_checked", []string{"sku"})
		if err != nil {
			t.Fatal(err)
		}
		if err := im.Insert(ctx, []*dbselectv1.Row{row("p"), row("q")}); err != nil {
			t.Fatal(err)
		}
		err = im.Insert(ctx, []*dbselectv1.Row{row("r"), row("a")})
		var re *engine.RowError
		if !errors.As(err, &re) || re.Row != 4 {
			t.Errorf("a duplicate's row: %v", err)
		}
		if n, _ := direct.Collection("suite_checked").CountDocuments(ctx, bson.D{}); n != 4 {
			t.Errorf("a refused import kept documents: %d", n)
		}
	})

	t.Run("activity lists operations and cancels one", func(t *testing.T) {
		listed, err := db.(engine.ActivityLister).Activity(ctx)
		activity := listed.Backends
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(activity, func(a *dbselectv1.BackendActivity) bool { return a.GetIsSelf() && a.GetState() == "active" }) {
			t.Errorf("activity %v", activity)
		}
	})

	t.Run("a dropped collection is gone", func(t *testing.T) {
		if _, err := direct.Collection("suite_drop").InsertOne(ctx, bson.D{{Key: "a", Value: 1}}); err != nil {
			t.Fatal(err)
		}
		dropper := db.(engine.TableDropper)
		stmts, err := dropper.PlanDrop(suiteDB, "suite_drop")
		if err != nil || engine.Displays(stmts)[0] != "db.suite_drop.drop()" {
			t.Fatalf("%v %v", stmts, err)
		}
		if n, err := dropper.ApplyDDL(ctx, stmts); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if _, err := db.Relation(ctx, suiteDB, "suite_drop"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("after the drop: %v", err)
		}
	})

	t.Run("the read-only login reads and writes nothing", func(t *testing.T) {
		if sharded {
			t.Skip("the sharded cluster signs in no one")
		}
		enginetest.Login(t, enginetest.Logins{
			Scripter: db,
			Admin:    db,
			Open: func(t *testing.T, username, password string) engine.DB {
				return enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, username, password))
			},
			Username: "dbselect_ai",
			Drop:     []string{`db.getSiblingDB("admin").runCommand({dropUser: "dbselect_ai"})`},
			Read:     "db.suite_orders.find()",
			Refused:  []string{"db.suite_orders.insertOne({a: 1})", "db.suite_orders.drop()", `db.createCollection("suite_ai")`, "db.suite_orders.createIndex({a: 1})"},
		})
	})

	t.Run("other databases and a clone", func(t *testing.T) {
		lister := db.(engine.DatabaseLister)
		databases, err := lister.Databases(ctx)
		if err != nil || !slices.ContainsFunc(databases, func(d *dbselectv1.Database) bool { return d.GetName() == suiteDB && d.GetCurrent() }) {
			t.Fatalf("%v %v", databases, err)
		}
		clone, err := lister.Clone(ctx, "admin")
		if err != nil {
			t.Fatal(err)
		}
		defer clone.Close()
		if clone.Info().DefaultSchema != "admin" {
			t.Errorf("clone %+v", clone.Info())
		}
	})

	t.Run("the fields sign in to admin, and through an SSH tunnel", func(t *testing.T) {
		cs, err := connstring.ParseAndValidate(raw)
		if err != nil {
			t.Fatal(err)
		}
		host, port, _ := net.SplitHostPort(cs.Hosts[0])
		n, _ := strconv.ParseUint(port, 10, 16)
		fields := engine.Params{Host: host, Port: uint32(n), Database: suiteDB, Username: cs.Username, Password: cs.Password, PoolSize: 2, ConnectTimeout: 10 * time.Second}
		opened, err := Driver{}.Open(ctx, fields)
		if err != nil {
			t.Fatal(err)
		}
		opened.Close()
		if wrong := fields; wrong.Username != "" {
			wrong.Password = "wrong"
			if _, err := (Driver{}).Open(ctx, wrong); err == nil {
				t.Error("a wrong password signed in")
			} else if qe := (Driver{}).Describe(err); qe == nil {
				t.Errorf("a wrong password is no refusal: %v", err)
			}
		}
		tunnels, ssh, server := enginetest.Tunnel(t)
		tunneled := fields
		tunneled.SSH = ssh
		through, err := Driver{Tunnels: tunnels}.Open(ctx, tunneled)
		if err != nil {
			t.Fatal(err)
		}
		defer through.Close()
		if _, err := through.Catalog(ctx, false); err != nil || server.Forwards() == 0 {
			t.Errorf("through the tunnel: %v, %d forwards", err, server.Forwards())
		}
	})
}

func TestStandalone(t *testing.T) {
	raw := os.Getenv(standaloneEnv)
	if raw == "" {
		t.Skip(standaloneEnv + " is not set")
	}
	seed(t, raw)
	ctx := t.Context()
	db := enginetest.OpenURL(t, Driver{}, raw)
	if _, ok := db.(*DB); !ok || engine.AppliesTogether(db) {
		t.Fatalf("a standalone server opened as %T", db)
	}
	if v := db.Info().ServerVersion; !strings.HasPrefix(v, "8.0") {
		t.Errorf("version %s", v)
	}
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	if _, ok := console.(engine.Transactor); ok {
		t.Error("a standalone server's console holds a transaction")
	}
	if ev := run(t, console, engine.ExecParams{SQL: "startTransaction()"}); len(ev.failed) != 1 || !strings.Contains(ev.failed[0].GetMessage(), "replica set") {
		t.Errorf("a typed transaction %v", ev.failed)
	}
	editor := db.(engine.Editor)
	stmts, err := editor.Plan(ctx, suiteDB, "suite_orders", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(ids[2]), Changes: []*dbselectv1.CellChange{change("status", cell("Z"))}}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := editor.Apply(ctx, stmts); err != nil {
		t.Fatal(err)
	}
	two, err := editor.Plan(ctx, suiteDB, "suite_orders", engine.Changes{Deletes: []*dbselectv1.RowKey{key(ids[0]), key(ids[1])}})
	if err != nil {
		t.Fatal(err)
	}
	if err := editor.Apply(ctx, two); err == nil {
		t.Error("two changes applied without a transaction")
	}
	result, _, err := db.Rows(ctx, engine.RowsParams{Schema: suiteDB, Name: "suite_orders", Limit: 10, ExactCountThreshold: 10})
	if err != nil || texts(result, "status")[2] != "Z" || len(result.GetRows()) != 5 {
		t.Errorf("after: %v %v", result, err)
	}
}
