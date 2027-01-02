package mongodb

import (
	"errors"
	"slices"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestSplit(t *testing.T) {
	tests := map[string]struct {
		text string
		want []string
	}{
		"semicolons":                {"db.a.find(); db.b.find()", []string{"db.a.find()", "db.b.find()"}},
		"lines":                     {"db.a.find()\ndb.b.find()", []string{"db.a.find()", "db.b.find()"}},
		"a call over lines":         {"db.a.find({\n  x: 1\n})\nuse other", []string{"db.a.find({\n  x: 1\n})", "use other"}},
		"a chain on the next line":  {"db.a.find()\n  .sort({x: 1})\n  // a comment\n  .limit(2)\ndb.b.drop()", []string{"db.a.find()\n  .sort({x: 1})\n  // a comment\n  .limit(2)", "db.b.drop()"}},
		"a semicolon in a string":   {`db.a.find({s: "a;b"}); db.b.find({s: 'c;\'d'})`, []string{`db.a.find({s: "a;b"})`, `db.b.find({s: 'c;\'d'})`}},
		"a semicolon in a regex":    {"db.a.find({s: /a;[;/]b/i}); x", []string{"db.a.find({s: /a;[;/]b/i})", "x"}},
		"comments between":          {"// first\ndb.a.find() /* ; */\n\n;;db.b.find()", []string{"db.a.find() /* ; */", "db.b.find()"}},
		"a command document":        {"{ping: 1}\n{buildInfo: 1}", []string{"{ping: 1}", "{buildInfo: 1}"}},
		"nothing":                   {" \n// only\n", nil},
		"an unclosed call runs out": {"db.a.find({\n", []string{"db.a.find({"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, s := range split(tt.text) {
				got = append(got, s.SQL)
				if string([]rune(tt.text)[s.Offset:s.Offset+s.Length]) != s.SQL {
					t.Errorf("offset %d, length %d is not %q", s.Offset, s.Length, s.SQL)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseValues(t *testing.T) {
	tests := map[string]struct {
		text string
		want string
	}{
		"relaxed JSON":        {`{a: 1, 'b': "x", "c": [1.5, true, null,],}`, `{"a": 1, "b": "x", "c": [1.5, true, null]}`},
		"a long and a double": {`{n: 5000000000, d: 2.0, e: 1e3, neg: -7, hex: 0x1F}`, `{"n": {"$numberLong": "5000000000"}, "d": 2.0, "e": 1000.0, "neg": -7, "hex": 31}`},
		"constructors":        {`{id: ObjectId("65a1b2c3d4e5f60718293a4b"), at: ISODate("2026-11-26T10:00:00Z"), l: NumberLong("7"), i: NumberInt(3), dec: NumberDecimal("1.10")}`, `{"id": {"$oid": "65a1b2c3d4e5f60718293a4b"}, "at": {"$date": "2026-11-26T10:00:00.000Z"}, "l": {"$numberLong": "7"}, "i": 3, "dec": {"$numberDecimal": "1.10"}}`},
		"new Date and UUID":   {`{at: new Date("2026-11-26"), u: UUID("6ba7b810-9dad-11d1-80b4-00c04fd430c8")}`, `{"at": {"$date": "2026-11-26T00:00:00.000Z"}, "u": {"$binary": {"base64": "a6e4EJ2tEdGAtADAT9QwyA==", "subType": "04"}}}`},
		"a regex literal":     {`{name: /^a.b\//im}`, `{"name": {"$regularExpression": {"pattern": "^a.b\\/", "options": "im"}}}`},
		"canonical EJSON":     {`{"n": {"$numberLong": "9"}, "at": {"$date": {"$numberLong": "0"}}}`, `{"n": {"$numberLong": "9"}, "at": {"$date": "1970-01-01T00:00:00.000Z"}}`},
		"escapes":             {`{s: 'tab\thereé\u{1F600}'}`, `{"s": "tab\there` + "é😀" + `"}`},
		"timestamps and keys": {`{t: Timestamp({t: 5, i: 1}), lo: MinKey(), hi: MaxKey()}`, `{"t": {"$timestamp": {"t": 5, "i": 1}}, "lo": {"$minKey": 1}, "hi": {"$maxKey": 1}}`},
		"NaN and Infinity":    {`{a: NaN, b: -Infinity}`, `{"a": {"$numberDouble": "NaN"}, "b": {"$numberDouble": "-Infinity"}}`},
		"comments in a value": {"{a: 1, // one\n /* two */ b: 2}", `{"a": 1, "b": 2}`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := &parser{runes: []rune(tt.text)}
			v, err := p.value()
			if err != nil {
				t.Fatal(err)
			}
			doc, err := toDocument(v)
			if err != nil {
				t.Fatal(err)
			}
			if got := ejson(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: doc}); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestParseRefuses(t *testing.T) {
	tests := map[string]struct {
		text string
		at   int
	}{
		"a bare word":            {`db.a.find({s: shipped})`, 14},
		"an unknown constructor": {`db.a.find({s: Code("x")})`, 14},
		"a bad ObjectId":         {`db.a.find({_id: ObjectId("zz")})`, 16},
		"a missing colon":        {`db.a.find({a 1})`, 13},
		"an unclosed string":     {`db.a.find({a: "x})`, 14},
		"text after":             {`db.a.find() db.b.find()`, 12},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parse(tt.text)
			var pe *parseError
			if !errors.As(err, &pe) {
				t.Fatalf("got %v, want a parse error", err)
			}
			if pe.at != tt.at {
				t.Errorf("at %d, want %d: %v", pe.at, tt.at, err)
			}
		})
	}
}

func TestCompile(t *testing.T) {
	tests := map[string]struct {
		text     string
		database string
		command  string
		cursor   bool
	}{
		"find with its cursor's methods": {`db.orders.find({status: "A"}, {total: 1}).sort({total: -1}).limit(5).skip(10)`, "shop",
			`{"find": "orders", "filter": {"status": "A"}, "projection": {"total": 1}, "sort": {"total": -1}, "limit": {"$numberLong": "5"}, "skip": {"$numberLong": "10"}}`, true},
		"a collection by getCollection on another database": {`db.getSiblingDB("other").getCollection("a b").findOne({})`, "other",
			`{"find": "a b", "filter": {}, "limit": 1, "singleBatch": true}`, true},
		"a dotted collection": {`db.system.users.find()`, "shop", `{"find": "system.users", "filter": {}}`, true},
		"aggregate":           {`db.orders.aggregate([{$group: {_id: "$status", n: {$sum: 1}}}])`, "shop", `{"aggregate": "orders", "pipeline": [{"$group": {"_id": "$status", "n": {"$sum": 1}}}], "cursor": {}}`, true},
		"countDocuments":      {`db.orders.countDocuments({a: 1}, {limit: 3})`, "shop", `{"aggregate": "orders", "pipeline": [{"$match": {"a": 1}}, {"$limit": 3}, {"$group": {"_id": null, "count": {"$sum": 1}}}, {"$project": {"_id": 0, "count": 1}}], "cursor": {}}`, true},
		"countDocuments skips before its limit": {`db.orders.countDocuments({}, {limit: 3, skip: 2, hint: "a_1"})`, "shop",
			`{"aggregate": "orders", "pipeline": [{"$match": {}}, {"$skip": 2}, {"$limit": 3}, {"$group": {"_id": null, "count": {"$sum": 1}}}, {"$project": {"_id": 0, "count": 1}}], "cursor": {}, "hint": "a_1"}`, true},
		"an aggregate's cursor methods, in their order": {`db.orders.aggregate([{$match: {a: 1}}]).sort({a: 1}).limit(5).sort({b: -1}).skip(1).projection({a: 1}).batchSize(10)`, "shop",
			`{"aggregate": "orders", "pipeline": [{"$match": {"a": 1}}, {"$sort": {"a": 1}}, {"$limit": {"$numberLong": "5"}}, {"$sort": {"b": -1}}, {"$skip": {"$numberLong": "1"}}, {"$project": {"a": 1}}], "cursor": {"batchSize": {"$numberLong": "10"}}}`, true},
		"a find's count keeps its limit": {`db.orders.find({a: 1}).sort({a: 1}).skip(2).limit(5).hint("a_1").count()`, "shop",
			`{"count": "orders", "query": {"a": 1}, "skip": {"$numberLong": "2"}, "limit": {"$numberLong": "5"}, "hint": "a_1"}`, false},
		"distinct's options": {`db.orders.distinct("a", {}, {collation: {locale: "en"}})`, "shop", `{"distinct": "orders", "key": "a", "query": {}, "collation": {"locale": "en"}}`, false},
		"deleteMany of all":  {`db.orders.deleteMany({}, {writeConcern: {w: 1}, hint: "a_1"})`, "shop", `{"delete": "orders", "deletes": [{"q": {}, "limit": 0, "hint": "a_1"}], "writeConcern": {"w": 1}}`, false},
		"findOneAndUpdate": {`db.orders.findOneAndUpdate({a: 1}, [{$set: {b: 2}}], {returnDocument: "after", projection: {b: 1}})`, "shop",
			`{"findAndModify": "orders", "query": {"a": 1}, "update": [{"$set": {"b": 2}}], "new": true, "fields": {"b": 1}}`, false},
		"stats with a scale": {`db.orders.stats(1024)`, "shop", `{"collStats": "orders", "scale": 1024}`, false},
		"updateMany":         {`db.orders.updateMany({a: 1}, {$set: {b: 2}}, {upsert: true})`, "shop", `{"update": "orders", "updates": [{"q": {"a": 1}, "u": {"$set": {"b": 2}}, "multi": true, "upsert": true}]}`, false},
		"deleteOne":          {`db.orders.deleteOne({a: 1})`, "shop", `{"delete": "orders", "deletes": [{"q": {"a": 1}, "limit": 1}]}`, false},
		"a command document": {`{collMod: "orders", validationLevel: "off"}`, "shop", `{"collMod": "orders", "validationLevel": "off"}`, false},
		"adminCommand":       {`db.adminCommand({listDatabases: 1})`, "admin", `{"listDatabases": 1}`, false},
		"createIndex":        {`db.orders.createIndex({status: 1, at: -1}, {unique: true})`, "shop", `{"createIndexes": "orders", "indexes": [{"key": {"status": 1, "at": -1}, "name": "status_1_at_-1", "unique": true}]}`, false},
		"renameCollection":   {`db.orders.renameCollection("old")`, "admin", `{"renameCollection": "shop.orders", "to": "shop.old", "dropTarget": false}`, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ch, err := parse(tt.text)
			if err != nil {
				t.Fatal(err)
			}
			op, err := (&console{database: "shop"}).compile(ch)
			if err != nil {
				t.Fatal(err)
			}
			if got := ejson(rawOf(op.command)); got != tt.command {
				t.Errorf("command\n got  %s\n want %s", got, tt.command)
			}
			if op.database != tt.database || op.cursor != tt.cursor {
				t.Errorf("database %q, cursor %v", op.database, op.cursor)
			}
		})
	}
}

func TestParseRefusesTwoCalls(t *testing.T) {
	if _, err := parse(`db.orders.deleteMany({a: 1})({})`); !errors.Is(err, errParse) {
		t.Errorf("got %v", err)
	}
}

func TestCompileRefuses(t *testing.T) {
	for _, text := range []string{`db`, `db.orders`, `db.orders.find().sort()`, `db.orders.mapReduce()`, `db.orders.countDocuments().limit(1)`, `show users`, `db.orders.insertOne()`, `db.nope()`, `print("x")`,
		// A filter left out is not every document.
		`db.orders.deleteOne()`, `db.orders.deleteMany()`, `db.orders.deleteMany(undefined)`, `db.orders.deleteMany(null)`, `db.orders.findOneAndDelete()`,
		`db.orders.updateOne(undefined, {$set: {a: 1}})`, `db.orders.updateMany(undefined, {$set: {a: 1}})`, `db.orders.updateMany(null, {$set: {a: 1}})`,
		`db.orders.replaceOne(undefined, {a: 1})`, `db.orders.findOneAndUpdate(undefined, {$set: {a: 1}})`, `db.orders.findOneAndReplace(undefined, {a: 1})`,
		// An option takes the place of nothing the method says.
		`db.orders.deleteOne({a: 1}, {limit: 0})`, `db.orders.deleteMany({a: 1}, {q: {}})`, `db.orders.updateOne({a: 1}, {$set: {a: 1}}, {multi: true})`,
		`db.orders.findOneAndDelete({a: 1}, {query: {}})`, `db.orders.find({a: 1}, {}, {filter: {}})`, `db.orders.aggregate([{$match: {a: 1}}], {pipeline: []})`,
		`db.orders.countDocuments({a: 1}, {aggregate: "other"})`, `db.orders.createIndex({a: 1}, {key: {b: 1}})`,
		// A document is no update, and operators are no document.
		`db.orders.updateOne({a: 1}, {b: 1})`, `db.orders.updateOne({a: 1}, {})`, `db.orders.updateMany({a: 1}, [])`, `db.orders.findOneAndUpdate({a: 1}, {b: 1})`,
		`db.orders.replaceOne({a: 1}, {$set: {b: 1}})`, `db.orders.findOneAndReplace({a: 1}, {$set: {b: 1}})`, `db.orders.replaceOne({a: 1}, [{$set: {b: 1}}])`,
		`db.orders.findOneAndUpdate({a: 1}, {$set: {b: 1}}, {returnDocument: "After"})`,
		// Nothing typed is dropped without a word.
		`db.orders.dropIndex()`, `db.orders.dropIndex("*")`, `db.orders.dropIndex(["a_1"])`, `db.orders.drop("other")`, `db.orders.renameCollection("other", "true")`, `db.dropDatabase("other")`,
		`db.orders.deleteMany({a: 1}, {}, {})`, `db.orders.getIndexes({a: 1})`, `db.getCollectionNames({name: "a"})`, `db.runCommand({count: "orders"}, {query: {}})`, `db.orders.find().limit(1, 2)`,
		`db.orders.findOne().limit(5)`, `db.orders.find().min({a: 1}).count()`, `db.orders.find().explain("plan")`} {
		ch, err := parse(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if _, err := (&console{database: "shop"}).compile(ch); !errors.Is(err, errConsole) {
			t.Errorf("%s: got %v", text, err)
		}
	}
}
