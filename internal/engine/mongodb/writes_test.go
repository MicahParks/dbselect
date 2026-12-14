package mongodb

import "testing"

func TestMayWrite(t *testing.T) {
	tests := map[string]struct {
		text      string
		explained bool
		want      bool
	}{
		"find":                        {text: `db.orders.find({status: "open"}).sort({at: -1}).limit(5)`},
		"findOne":                     {text: `db.orders.findOne({_id: 1})`},
		"a find's count":              {text: `db.orders.find({}).count()`},
		"aggregate":                   {text: `db.orders.aggregate([{$match: {status: "open"}}, {$group: {_id: "$customer"}}])`},
		"aggregate sorted":            {text: `db.orders.aggregate([{$match: {}}]).sort({at: 1})`},
		"aggregate with $out":         {text: `db.orders.aggregate([{$match: {}}, {$out: "copy"}])`, want: true},
		"aggregate with $merge":       {text: `db.orders.aggregate([{$merge: {into: "copy"}}])`, want: true},
		"$out as a field's value":     {text: `db.orders.aggregate([{$match: {note: "$out"}}])`},
		"a database's aggregate":      {text: `db.aggregate([{$currentOp: {}}])`},
		"countDocuments":              {text: `db.orders.countDocuments({})`},
		"estimatedDocumentCount":      {text: `db.orders.estimatedDocumentCount()`},
		"distinct":                    {text: `db.orders.distinct("status")`},
		"getIndexes":                  {text: `db.orders.getIndexes()`},
		"a collection's stats":        {text: `db.orders.stats()`},
		"a database's stats":          {text: `db.stats()`},
		"getCollectionNames":          {text: `db.getCollectionNames()`},
		"getCollectionInfos":          {text: `db.getCollectionInfos()`},
		"version":                     {text: `db.version()`},
		"show collections":            {text: `show collections`},
		"show dbs":                    {text: `show dbs`},
		"use":                         {text: `use shop`},
		"a transaction's start":       {text: `session.startTransaction()`},
		"a transaction's commit":      {text: `session.commitTransaction()`},
		"insertOne":                   {text: `db.orders.insertOne({a: 1})`, want: true},
		"insertMany":                  {text: `db.orders.insertMany([{a: 1}])`, want: true},
		"updateOne":                   {text: `db.orders.updateOne({a: 1}, {$set: {a: 2}})`, want: true},
		"updateMany":                  {text: `db.orders.updateMany({}, {$set: {a: 2}})`, want: true},
		"replaceOne":                  {text: `db.orders.replaceOne({a: 1}, {a: 2})`, want: true},
		"deleteOne":                   {text: `db.orders.deleteOne({a: 1})`, want: true},
		"deleteMany":                  {text: `db.orders.deleteMany({})`, want: true},
		"findOneAndUpdate":            {text: `db.orders.findOneAndUpdate({a: 1}, {$set: {a: 2}})`, want: true},
		"findOneAndDelete":            {text: `db.orders.findOneAndDelete({a: 1})`, want: true},
		"createIndex":                 {text: `db.orders.createIndex({a: 1})`, want: true},
		"dropIndexes":                 {text: `db.orders.dropIndexes()`, want: true},
		"drop":                        {text: `db.orders.drop()`, want: true},
		"renameCollection":            {text: `db.orders.renameCollection("sales")`, want: true},
		"createCollection":            {text: `db.createCollection("sales")`, want: true},
		"dropDatabase":                {text: `db.dropDatabase()`, want: true},
		"another database's write":    {text: `db.getSiblingDB("shop").getCollection("orders").deleteMany({})`, want: true},
		"a read command document":     {text: `{ping: 1}`},
		"runCommand that reads":       {text: `db.runCommand({listCollections: 1})`},
		"runCommand that writes":      {text: `db.runCommand({delete: "orders", deletes: [{q: {}, limit: 0}]})`, want: true},
		"an aggregate command's $out": {text: `db.runCommand({aggregate: "orders", pipeline: [{$out: "copy"}], cursor: {}})`, want: true},
		"an unknown command":          {text: `db.adminCommand({shutdown: 1})`, want: true},
		"an explained update":         {text: `db.orders.updateOne({a: 1}, {$set: {a: 2}}).explain()`},
		"an explained $out":           {text: `db.orders.aggregate([{$out: "copy"}]).explain()`, want: true},
		"a delete under Explain":      {text: `db.orders.deleteMany({})`, explained: true},
		"a method it does not know":   {text: `db.orders.mapReduce()`},
		"what it cannot read":         {text: `db.orders.find({`},
	}
	c := &console{database: "test"}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := c.mayWrite(tc.text, tc.explained); got != tc.want {
				t.Errorf("mayWrite(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}
