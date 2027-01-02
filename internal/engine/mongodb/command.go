package mongodb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// errConsole is a statement the console reads but cannot run as it is written.
var errConsole = errors.New("the console cannot run the statement")

func consoleError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errConsole, fmt.Sprintf(format, args...))
}

// operation is one statement compiled: the command it runs, on which database, and how its reply is shown.
type operation struct {
	database string
	command  bson.D
	// cursor is a command whose reply is a cursor of documents, each a row.
	cursor bool
	// verb is the command tag's word.
	verb string
	// shape turns a reply that is no cursor into its rows and what it changed.
	shape func(reply bson.Raw) ([]bson.Raw, uint64)
	// counts is a write whose command tag counts what it changed.
	counts bool
	// explain is a chain ending .explain(): its plan, ANALYZE where its verbosity runs the statement.
	explain, analyze bool
	// local is a statement the console runs itself: use, and a transaction's calls.
	local func(ctx context.Context, c *console) (string, []bson.Raw, error)
}

// explainable are the commands explain takes.
var explainable = []string{"find", "aggregate", "count", "distinct", "update", "delete", "findAndModify"}

// commented are the commands that take a comment, which Cancel finds the running one by in $currentOp.
var commented = []string{"find", "aggregate", "count", "distinct", "insert", "update", "delete", "findAndModify", "createIndexes", "mapReduce"}

// cursorCommands answer a cursor: typed as a document, the console reads all of it.
var cursorCommands = []string{"find", "aggregate", "listCollections", "listIndexes", "listSearchIndexes"}

// dbMethods are the db methods the console knows, so a collection of one's name is reached by getCollection.
var dbMethods = map[string]bool{
	"getSiblingDB": true, "getCollection": true, "runCommand": true, "adminCommand": true, "getCollectionNames": true,
	"getCollectionInfos": true, "createCollection": true, "createView": true, "dropDatabase": true, "aggregate": true,
	"stats": true, "getName": true, "version": true, "getMongo": true,
}

// noise are a reply's fields that say nothing of the command's result.
var noise = []string{"ok", "$clusterTime", "operationTime", "electionId", "opTime", "$gleStats", "lastCommittedOpTime", "$configServerState", "$topologyTime", "$replData"}

func (o *operation) name() string {
	if len(o.command) == 0 {
		return ""
	}
	return o.command[0].Key
}

// set replaces a command's field, or adds it.
func set(cmd bson.D, key string, value any) bson.D {
	for i, e := range cmd {
		if e.Key == key {
			cmd[i].Value = value
			return cmd
		}
	}
	return append(cmd, bson.E{Key: key, Value: value})
}

func has(cmd bson.D, key string) bool {
	return slices.ContainsFunc(cmd, func(e bson.E) bool { return e.Key == key })
}

// merged adds an options document's fields to a command.
func merged(cmd bson.D, opts bson.Raw) bson.D {
	elems, _ := opts.Elements()
	for _, e := range elems {
		cmd = set(cmd, e.Key(), e.Value())
	}
	return cmd
}

// replyRow is a reply without its noise, as one row; none where nothing is left.
func replyRow(reply bson.Raw) []bson.Raw {
	d := bson.D{}
	elems, _ := reply.Elements()
	for _, e := range elems {
		if !slices.Contains(noise, e.Key()) {
			d = append(d, bson.E{Key: e.Key(), Value: e.Value()})
		}
	}
	if len(d) == 0 {
		return nil
	}
	return []bson.Raw{docOf(d)}
}

func docOf(d bson.D) bson.Raw {
	raw, err := bson.Marshal(d)
	if err != nil {
		return nil
	}
	return raw
}

// itemsOf are the documents of a reply's array, or of its scalars as a column of their own.
func itemsOf(reply bson.Raw, key, column string) []bson.Raw {
	array, ok := reply.Lookup(key).ArrayOK()
	if !ok {
		return nil
	}
	values, _ := array.Values()
	rows := make([]bson.Raw, len(values))
	for i, v := range values {
		if doc, ok := v.DocumentOK(); ok && column == "" {
			rows[i] = doc
		} else {
			rows[i] = docOf(bson.D{{Key: column, Value: v}})
		}
	}
	return rows
}

func countOf(reply bson.Raw, key string) uint64 {
	n, _ := reply.Lookup(key).AsInt64OK()
	return uint64(max(n, 0))
}

// args reads a call's arguments by their kinds.
type args struct {
	method string
	values []bson.RawValue
}

func (a args) has(i int) bool {
	return i < len(a.values) && a.values[i].Type != bson.TypeUndefined
}

func (a args) doc(i int, what string) (bson.Raw, error) {
	if !a.has(i) {
		return bson.Raw(docOf(bson.D{})), nil
	}
	doc, ok := a.values[i].DocumentOK()
	if !ok {
		return nil, consoleError("%s's %s is a document", a.method, what)
	}
	return doc, nil
}

func (a args) needDoc(i int, what string) (bson.Raw, error) {
	if !a.has(i) {
		return nil, consoleError("%s takes %s", a.method, what)
	}
	return a.doc(i, what)
}

func (a args) array(i int, what string) (bson.RawValue, error) {
	if !a.has(i) || a.values[i].Type != bson.TypeArray {
		return bson.RawValue{}, consoleError("%s takes %s, an array", a.method, what)
	}
	return a.values[i], nil
}

func (a args) str(i int, what string) (string, error) {
	if !a.has(i) {
		return "", consoleError("%s takes %s", a.method, what)
	}
	s, ok := a.values[i].StringValueOK()
	if !ok {
		return "", consoleError("%s's %s is a string", a.method, what)
	}
	return s, nil
}

func (a args) int(i int, what string) (int64, error) {
	if !a.has(i) {
		return 0, consoleError("%s takes %s", a.method, what)
	}
	n, ok := a.values[i].AsInt64OK()
	if !ok {
		return 0, consoleError("%s's %s is a number", a.method, what)
	}
	return n, nil
}

// compile turns a statement read into what it runs, the console's database where it names none.
func (c *console) compile(ch *chain) (*operation, error) {
	switch ch.root {
	case "{":
		return documentOperation(c.database, ch.document), nil
	case "use":
		name := ch.word
		return &operation{verb: "USE", local: func(_ context.Context, c *console) (string, []bson.Raw, error) {
			c.database = name
			return "USE " + name, nil, nil
		}}, nil
	case "show":
		switch ch.word {
		case "dbs", "databases":
			return &operation{database: authDatabase, command: bson.D{{Key: "listDatabases", Value: 1}, {Key: "authorizedDatabases", Value: true}}, verb: "SHOW",
				shape: func(reply bson.Raw) ([]bson.Raw, uint64) { return itemsOf(reply, "databases", ""), 0 }}, nil
		case "collections", "tables":
			return &operation{database: c.database, command: bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}, {Key: "authorizedCollections", Value: true}}, cursor: true, verb: "SHOW"}, nil
		}
		return nil, consoleError("show takes dbs or collections")
	case "", "session":
		if len(ch.members) == 1 && ch.members[0].call {
			switch ch.members[0].name {
			case "startTransaction":
				return &operation{verb: "START TRANSACTION", local: beginTyped}, nil
			case "commitTransaction":
				return &operation{verb: "COMMIT", local: commitTyped}, nil
			case "abortTransaction":
				return &operation{verb: "ROLLBACK", local: abortTyped}, nil
			}
		}
		return nil, consoleError("a statement begins with db, use, show, startTransaction(), commitTransaction(), abortTransaction(), or a command document")
	case "db":
	default:
		return nil, consoleError("%s is not something the console knows: a statement begins with db", ch.root)
	}

	database := c.database
	members := ch.members
	if len(members) > 0 && members[0].name == "getSiblingDB" && members[0].call {
		name, err := args{method: "getSiblingDB", values: members[0].args}.str(0, "a database's name")
		if err != nil {
			return nil, err
		}
		database = name
		members = members[1:]
	}
	if len(members) == 0 {
		return nil, consoleError("db is a database: call one of its methods, or name a collection")
	}
	var collection string
	switch m := members[0]; {
	case m.call && m.name == "getCollection":
		name, err := args{method: m.name, values: m.args}.str(0, "a collection's name")
		if err != nil {
			return nil, err
		}
		collection, members = name, members[1:]
	case m.call:
		op, err := dbOperation(database, m.name, args{method: m.name, values: m.args})
		if err != nil {
			return nil, err
		}
		return chained(op, members[1:])
	default:
		var parts []string
		for len(members) > 0 && !members[0].call {
			parts = append(parts, members[0].name)
			members = members[1:]
		}
		collection = strings.Join(parts, ".")
	}
	if len(members) == 0 {
		return nil, consoleError("db.%s is a collection: call one of its methods, such as find()", collection)
	}
	m := members[0]
	op, err := collectionOperation(database, collection, m.name, args{method: m.name, values: m.args})
	if err != nil {
		return nil, err
	}
	return chained(op, members[1:])
}

// documentOperation is a command document typed alone, run on the console's database.
func documentOperation(database string, doc bson.Raw) *operation {
	elems, _ := doc.Elements()
	cmd := bson.D{}
	for _, e := range elems {
		cmd = append(cmd, bson.E{Key: e.Key(), Value: e.Value()})
	}
	op := &operation{database: database, command: cmd}
	name := op.name()
	op.verb = strings.ToUpper(name)
	op.cursor = slices.Contains(cursorCommands, name)
	switch name {
	case "insert", "delete":
		op.counts = true
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) { return replyRow(reply), countOf(reply, "n") }
	case "update":
		op.counts = true
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) { return replyRow(reply), countOf(reply, "nModified") }
	}
	return op
}

// dbOperation is a method of db.
func dbOperation(database, method string, a args) (*operation, error) {
	op := &operation{database: database, verb: strings.ToUpper(method)}
	switch method {
	case "runCommand", "adminCommand":
		doc, err := a.needDoc(0, "a command document")
		if err != nil {
			return nil, err
		}
		if method == "adminCommand" {
			database = authDatabase
		}
		return documentOperation(database, doc), nil
	case "getCollectionNames":
		op.command = bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}, {Key: "authorizedCollections", Value: true}}
		op.cursor = true
	case "getCollectionInfos":
		filter, err := a.doc(0, "filter")
		if err != nil {
			return nil, err
		}
		op.command = bson.D{{Key: "listCollections", Value: 1}, {Key: "filter", Value: filter}}
		op.cursor = true
	case "createCollection":
		name, err := a.str(0, "the collection's name")
		if err != nil {
			return nil, err
		}
		opts, err := a.doc(1, "options")
		if err != nil {
			return nil, err
		}
		op.command = merged(bson.D{{Key: "create", Value: name}}, opts)
	case "createView":
		name, err := a.str(0, "the view's name")
		if err != nil {
			return nil, err
		}
		source, err := a.str(1, "the collection it is a view of")
		if err != nil {
			return nil, err
		}
		pipeline, err := a.array(2, "a pipeline")
		if err != nil {
			return nil, err
		}
		opts, err := a.doc(3, "options")
		if err != nil {
			return nil, err
		}
		op.command = merged(bson.D{{Key: "create", Value: name}, {Key: "viewOn", Value: source}, {Key: "pipeline", Value: pipeline}}, opts)
	case "dropDatabase":
		op.command = bson.D{{Key: "dropDatabase", Value: 1}}
	case "aggregate":
		pipeline, err := a.array(0, "a pipeline")
		if err != nil {
			return nil, err
		}
		opts, err := a.doc(1, "options")
		if err != nil {
			return nil, err
		}
		op.command = merged(bson.D{{Key: "aggregate", Value: 1}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}, opts)
		op.cursor = true
	case "stats":
		op.command = bson.D{{Key: "dbStats", Value: 1}}
	case "version":
		op.command = bson.D{{Key: "buildInfo", Value: 1}}
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
			return []bson.Raw{docOf(bson.D{{Key: "version", Value: reply.Lookup("version")}})}, 0
		}
	case "getName":
		op.local = func(context.Context, *console) (string, []bson.Raw, error) {
			return "GETNAME", []bson.Raw{docOf(bson.D{{Key: "name", Value: database}})}, nil
		}
	default:
		return nil, consoleError("db.%s() is not a method the console knows: runCommand, adminCommand, getSiblingDB, getCollection, getCollectionNames, getCollectionInfos, createCollection, createView, dropDatabase, aggregate, stats, version", method)
	}
	return op, nil
}

// collectionOperation is a method of a collection.
func collectionOperation(database, collection, method string, a args) (*operation, error) {
	op := &operation{database: database, verb: strings.ToUpper(method)}
	switch method {
	case "find", "findOne":
		filter, err := a.doc(0, "filter")
		if err != nil {
			return nil, err
		}
		op.command = bson.D{{Key: "find", Value: collection}, {Key: "filter", Value: filter}}
		if a.has(1) {
			projection, err := a.doc(1, "projection")
			if err != nil {
				return nil, err
			}
			op.command = append(op.command, bson.E{Key: "projection", Value: projection})
		}
		opts, err := a.doc(2, "options")
		if err != nil {
			return nil, err
		}
		op.command = merged(op.command, opts)
		if method == "findOne" {
			op.command = set(set(op.command, "limit", 1), "singleBatch", true)
		}
		op.cursor, op.verb = true, "FIND"
	case "aggregate":
		pipeline, err := a.array(0, "a pipeline")
		if err != nil {
			return nil, err
		}
		opts, err := a.doc(1, "options")
		if err != nil {
			return nil, err
		}
		op.command = merged(bson.D{{Key: "aggregate", Value: collection}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}, opts)
		op.cursor = true
	case "countDocuments":
		filter, err := a.doc(0, "filter")
		if err != nil {
			return nil, err
		}
		opts, err := a.doc(1, "options")
		if err != nil {
			return nil, err
		}
		pipeline := bson.A{bson.D{{Key: "$match", Value: filter}}}
		cmd := bson.D{{Key: "aggregate", Value: collection}}
		elems, _ := opts.Elements()
		for _, e := range elems {
			switch e.Key() {
			case "skip":
				pipeline = append(pipeline, bson.D{{Key: "$skip", Value: e.Value()}})
			case "limit":
				pipeline = append(pipeline, bson.D{{Key: "$limit", Value: e.Value()}})
			default:
				cmd = set(cmd, e.Key(), e.Value())
			}
		}
		pipeline = append(pipeline, bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: nil}, {Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}}}}},
			bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "count", Value: 1}}}})
		op.command = append(cmd, bson.E{Key: "pipeline", Value: pipeline}, bson.E{Key: "cursor", Value: bson.D{}})
		op.cursor, op.verb = true, "COUNT"
	case "estimatedDocumentCount":
		op.command = bson.D{{Key: "count", Value: collection}}
		op.verb = "COUNT"
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
			return []bson.Raw{docOf(bson.D{{Key: "count", Value: reply.Lookup("n")}})}, 0
		}
	case "distinct":
		key, err := a.str(0, "the field")
		if err != nil {
			return nil, err
		}
		filter, err := a.doc(1, "filter")
		if err != nil {
			return nil, err
		}
		op.command = bson.D{{Key: "distinct", Value: collection}, {Key: "key", Value: key}, {Key: "query", Value: filter}}
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) { return itemsOf(reply, "values", key), 0 }
	case "insertOne", "insertMany":
		var docs []bson.Raw
		if method == "insertOne" {
			doc, err := a.needDoc(0, "a document")
			if err != nil {
				return nil, err
			}
			docs = []bson.Raw{doc}
		} else {
			list, err := a.array(0, "documents")
			if err != nil {
				return nil, err
			}
			values, _ := list.Array().Values()
			for _, v := range values {
				doc, ok := v.DocumentOK()
				if !ok {
					return nil, consoleError("insertMany takes documents")
				}
				docs = append(docs, doc)
			}
		}
		opts, err := a.doc(1, "options")
		if err != nil {
			return nil, err
		}
		ids := bson.A{}
		documents := bson.A{}
		for _, doc := range docs {
			withID, id := identified(doc)
			documents = append(documents, withID)
			ids = append(ids, id)
		}
		op.command = merged(bson.D{{Key: "insert", Value: collection}, {Key: "documents", Value: documents}}, opts)
		op.verb, op.counts = "INSERT", true
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
			if method == "insertOne" {
				return []bson.Raw{docOf(bson.D{{Key: "acknowledged", Value: true}, {Key: "insertedId", Value: ids[0]}})}, countOf(reply, "n")
			}
			return []bson.Raw{docOf(bson.D{{Key: "acknowledged", Value: true}, {Key: "insertedIds", Value: ids}})}, countOf(reply, "n")
		}
	case "updateOne", "updateMany", "replaceOne":
		filter, err := a.doc(0, "filter")
		if err != nil {
			return nil, err
		}
		if !a.has(1) || (a.values[1].Type != bson.TypeEmbeddedDocument && a.values[1].Type != bson.TypeArray) {
			return nil, consoleError("%s takes a filter and %s", method, map[bool]string{true: "a document", false: "an update document or pipeline"}[method == "replaceOne"])
		}
		opts, err := a.doc(2, "options")
		if err != nil {
			return nil, err
		}
		update := bson.D{{Key: "q", Value: filter}, {Key: "u", Value: a.values[1]}, {Key: "multi", Value: method == "updateMany"}}
		update = merged(update, opts)
		op.command = bson.D{{Key: "update", Value: collection}, {Key: "updates", Value: bson.A{update}}}
		op.verb, op.counts = "UPDATE", true
		op.shape = updateShape
	case "deleteOne", "deleteMany":
		filter, err := a.doc(0, "filter")
		if err != nil {
			return nil, err
		}
		opts, err := a.doc(1, "options")
		if err != nil {
			return nil, err
		}
		limit := 0
		if method == "deleteOne" {
			limit = 1
		}
		del := merged(bson.D{{Key: "q", Value: filter}, {Key: "limit", Value: limit}}, opts)
		op.command = bson.D{{Key: "delete", Value: collection}, {Key: "deletes", Value: bson.A{del}}}
		op.verb, op.counts = "DELETE", true
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
			n := countOf(reply, "n")
			return []bson.Raw{docOf(bson.D{{Key: "acknowledged", Value: true}, {Key: "deletedCount", Value: int64(n)}})}, n
		}
	case "findOneAndUpdate", "findOneAndReplace", "findOneAndDelete":
		filter, err := a.doc(0, "filter")
		if err != nil {
			return nil, err
		}
		cmd := bson.D{{Key: "findAndModify", Value: collection}, {Key: "query", Value: filter}}
		next := 1
		if method == "findOneAndDelete" {
			cmd = append(cmd, bson.E{Key: "remove", Value: true})
		} else {
			if !a.has(1) {
				return nil, consoleError("%s takes a filter and an update", method)
			}
			cmd = append(cmd, bson.E{Key: "update", Value: a.values[1]})
			next = 2
		}
		opts, err := a.doc(next, "options")
		if err != nil {
			return nil, err
		}
		elems, _ := opts.Elements()
		for _, e := range elems {
			switch e.Key() {
			case "returnDocument":
				after, _ := e.Value().StringValueOK()
				cmd = set(cmd, "new", after == "after")
			case "returnNewDocument":
				cmd = set(cmd, "new", e.Value())
			case "projection":
				cmd = set(cmd, "fields", e.Value())
			default:
				cmd = set(cmd, e.Key(), e.Value())
			}
		}
		op.command = cmd
		op.verb = "FINDANDMODIFY"
		op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
			if doc, ok := reply.Lookup("value").DocumentOK(); ok {
				return []bson.Raw{doc}, 1
			}
			return nil, 0
		}
	case "createIndex":
		keys, err := a.needDoc(0, "the index's keys")
		if err != nil {
			return nil, err
		}
		opts, err := a.doc(1, "options")
		if err != nil {
			return nil, err
		}
		index := merged(bson.D{{Key: "key", Value: keys}, {Key: "name", Value: indexName(keys)}}, opts)
		op.command = bson.D{{Key: "createIndexes", Value: collection}, {Key: "indexes", Value: bson.A{index}}}
		op.verb = "CREATE INDEX"
	case "dropIndex", "dropIndexes":
		index := any("*")
		if a.has(0) {
			index = a.values[0]
		}
		op.command = bson.D{{Key: "dropIndexes", Value: collection}, {Key: "index", Value: index}}
		op.verb = "DROP INDEX"
	case "getIndexes":
		op.command = bson.D{{Key: "listIndexes", Value: collection}}
		op.cursor = true
	case "drop":
		op.command = bson.D{{Key: "drop", Value: collection}}
		op.verb = "DROP"
	case "renameCollection":
		to, err := a.str(0, "the new name")
		if err != nil {
			return nil, err
		}
		dropTarget := a.has(1) && a.values[1].Type == bson.TypeBoolean && a.values[1].Boolean()
		op.database = authDatabase
		op.command = bson.D{{Key: "renameCollection", Value: database + "." + collection}, {Key: "to", Value: database + "." + to}, {Key: "dropTarget", Value: dropTarget}}
		op.verb = "RENAME"
	case "stats":
		op.command = bson.D{{Key: "collStats", Value: collection}}
	default:
		return nil, consoleError("%s() is not a collection's method the console knows: find, findOne, aggregate, countDocuments, estimatedDocumentCount, distinct, insertOne, insertMany, updateOne, updateMany, replaceOne, deleteOne, deleteMany, findOneAndUpdate, findOneAndReplace, findOneAndDelete, createIndex, dropIndex, dropIndexes, getIndexes, drop, renameCollection, stats", method)
	}
	return op, nil
}

func updateShape(reply bson.Raw) ([]bson.Raw, uint64) {
	n, modified := countOf(reply, "n"), countOf(reply, "nModified")
	row := bson.D{{Key: "acknowledged", Value: true}}
	var upserted []bson.RawValue
	if array, ok := reply.Lookup("upserted").ArrayOK(); ok {
		upserted, _ = array.Values()
	}
	row = append(row, bson.E{Key: "matchedCount", Value: int64(n) - int64(len(upserted))}, bson.E{Key: "modifiedCount", Value: int64(modified)})
	if len(upserted) > 0 {
		doc, _ := upserted[0].DocumentOK()
		row = append(row, bson.E{Key: "upsertedId", Value: doc.Lookup("_id")})
	}
	return []bson.Raw{docOf(row)}, modified + uint64(len(upserted))
}

// identified is a document with an _id, a new ObjectId first where it has none, as mongosh gives it, and its _id.
func identified(doc bson.Raw) (bson.Raw, any) {
	if id, err := doc.LookupErr("_id"); err == nil {
		return doc, id
	}
	id := bson.NewObjectID()
	d := bson.D{{Key: "_id", Value: id}}
	elems, _ := doc.Elements()
	for _, e := range elems {
		d = append(d, bson.E{Key: e.Key(), Value: e.Value()})
	}
	return docOf(d), id
}

// indexName is the name MongoDB gives an index of these keys: each field and its direction or kind, by _.
func indexName(keys bson.Raw) string {
	elems, _ := keys.Elements()
	parts := make([]string, 0, 2*len(elems))
	for _, e := range elems {
		parts = append(parts, e.Key())
		if s, ok := e.Value().StringValueOK(); ok {
			parts = append(parts, s)
		} else {
			parts = append(parts, strings.TrimSuffix(textOf(e.Value()), ".0"))
		}
	}
	return strings.Join(parts, "_")
}

// chained applies a find's or an aggregate's cursor methods: sort, limit, skip, and the rest, and explain.
func chained(op *operation, rest []member) (*operation, error) {
	for _, m := range rest {
		if !m.call {
			return nil, consoleError(".%s is not a method of the result", m.name)
		}
		a := args{method: m.name, values: m.args}
		name := op.name()
		switch m.name {
		case "toArray", "pretty":
			continue
		case "explain":
			verbosity := "queryPlanner"
			if a.has(0) {
				if b, ok := a.values[0].BooleanOK(); ok && b {
					verbosity = "allPlansExecution"
				} else if s, ok := a.values[0].StringValueOK(); ok {
					verbosity = s
				}
			}
			op.explain, op.analyze = true, verbosity != "queryPlanner"
			continue
		}
		if op.verb != "FIND" && op.verb != "AGGREGATE" {
			return nil, consoleError(".%s() follows find() or aggregate()", m.name)
		}
		switch m.name {
		case "sort", "projection", "hint", "collation", "max", "min", "let":
			if !a.has(0) {
				return nil, consoleError(".%s() takes a document", m.name)
			}
			if name == "aggregate" && m.name == "sort" {
				pipeline, _ := lookupD(op.command, "pipeline").(bson.RawValue)
				array, _ := pipeline.ArrayOK()
				stages, _ := array.Values()
				out := bson.A{}
				for _, s := range stages {
					out = append(out, s)
				}
				op.command = set(op.command, "pipeline", append(out, bson.D{{Key: "$sort", Value: a.values[0]}}))
				continue
			}
			op.command = set(op.command, m.name, a.values[0])
		case "limit", "skip", "batchSize", "maxTimeMS":
			n, err := a.int(0, "a number")
			if err != nil {
				return nil, err
			}
			op.command = set(op.command, m.name, n)
		case "comment", "readConcern", "allowDiskUse", "noCursorTimeout", "returnKey", "showRecordId":
			value := any(true)
			if a.has(0) {
				value = a.values[0]
			}
			op.command = set(op.command, m.name, value)
		case "count":
			if op.verb != "FIND" {
				return nil, consoleError(".count() follows find()")
			}
			op.command = bson.D{{Key: "count", Value: op.command[0].Value}, {Key: "query", Value: lookupD(op.command, "filter")}}
			op.cursor, op.verb = false, "COUNT"
			op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
				return []bson.Raw{docOf(bson.D{{Key: "count", Value: reply.Lookup("n")}})}, 0
			}
		default:
			return nil, consoleError(".%s() is not a cursor's method the console knows: sort, limit, skip, projection, hint, collation, batchSize, maxTimeMS, comment, allowDiskUse, count, toArray, explain", m.name)
		}
	}
	return op, nil
}

func lookupD(cmd bson.D, key string) any {
	for _, e := range cmd {
		if e.Key == key {
			return e.Value
		}
	}
	return nil
}
