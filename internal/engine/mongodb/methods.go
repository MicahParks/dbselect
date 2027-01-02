package mongodb

import (
	"context"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// method is one the console knows, of db or of a collection.
type method struct {
	// takes is the most arguments it takes: one more is refused.
	takes int
	// verb is the command tag's word where that is not the method's name.
	verb string
	// compile gives op its command and how its reply is shown.
	compile func(op *operation, a args) error
}

var dbMethods = map[string]method{
	"runCommand":         {takes: 1, compile: commandDocument},
	"adminCommand":       {takes: 1, compile: commandDocument},
	"getCollectionNames": {takes: 0, compile: getCollectionNames},
	"getCollectionInfos": {takes: 2, compile: getCollectionInfos},
	"createCollection":   {takes: 2, compile: createCollection},
	"createView":         {takes: 4, compile: createView},
	"dropDatabase":       {takes: 1, compile: dropDatabase},
	"aggregate":          {takes: 2, compile: func(op *operation, a args) error { return aggregate(op, 1, a) }},
	"stats":              {takes: 1, compile: dbStats},
	"getName":            {takes: 0, compile: getName},
	"version":            {takes: 0, compile: version},
}

// dbWords are names of db's that are not in dbMethods, and name no collection either.
var dbWords = []string{"getSiblingDB", "getCollection", "getMongo"}

var collectionMethods = map[string]method{
	"find":                   {takes: 3, verb: "FIND", compile: find},
	"findOne":                {takes: 3, verb: "FIND", compile: find},
	"aggregate":              {takes: 2, compile: func(op *operation, a args) error { return aggregate(op, a.collection, a) }},
	"countDocuments":         {takes: 2, verb: "COUNT", compile: countDocuments},
	"estimatedDocumentCount": {takes: 1, verb: "COUNT", compile: estimatedDocumentCount},
	"distinct":               {takes: 3, compile: distinct},
	"insertOne":              {takes: 2, verb: "INSERT", compile: insertOne},
	"insertMany":             {takes: 2, verb: "INSERT", compile: insertMany},
	"updateOne":              {takes: 3, verb: "UPDATE", compile: update},
	"updateMany":             {takes: 3, verb: "UPDATE", compile: update},
	"replaceOne":             {takes: 3, verb: "UPDATE", compile: update},
	"deleteOne":              {takes: 2, verb: "DELETE", compile: deleteDocuments},
	"deleteMany":             {takes: 2, verb: "DELETE", compile: deleteDocuments},
	"findOneAndUpdate":       {takes: 3, verb: "FINDANDMODIFY", compile: findAndModify},
	"findOneAndReplace":      {takes: 3, verb: "FINDANDMODIFY", compile: findAndModify},
	"findOneAndDelete":       {takes: 2, verb: "FINDANDMODIFY", compile: findAndModify},
	"createIndex":            {takes: 3, verb: "CREATE INDEX", compile: createIndex},
	"dropIndex":              {takes: 1, verb: "DROP INDEX", compile: dropIndex},
	"dropIndexes":            {takes: 1, verb: "DROP INDEX", compile: dropIndexes},
	"getIndexes":             {takes: 0, compile: getIndexes},
	"drop":                   {takes: 1, compile: dropCollection},
	"renameCollection":       {takes: 2, verb: "RENAME", compile: renameCollection},
	"stats":                  {takes: 1, compile: collectionStats},
}

// call compiles a call of m, a method of db or of a collection of database's.
func (m method) call(database string, a args) (*operation, error) {
	if err := a.most(m.takes); err != nil {
		return nil, err
	}
	op := &operation{database: database, verb: m.verb}
	if op.verb == "" {
		op.verb = strings.ToUpper(a.method)
	}
	if err := m.compile(op, a); err != nil {
		return nil, err
	}
	return op, nil
}

func commandDocument(op *operation, a args) error {
	doc, err := a.needDoc(0, "a command document")
	if err != nil {
		return err
	}
	database := op.database
	if a.method == "adminCommand" {
		database = authDatabase
	}
	*op = *documentOperation(database, doc)
	return nil
}

func getCollectionNames(op *operation, _ args) error {
	op.command = collectionNames()
	op.cursor = true
	return nil
}

func getCollectionInfos(op *operation, a args) error {
	filter, err := a.doc(0, "filter")
	if err != nil {
		return err
	}
	op.cursor = true
	op.command, err = a.options(1, bson.D{{Key: "listCollections", Value: 1}, {Key: "filter", Value: filter}})
	return err
}

func createCollection(op *operation, a args) error {
	name, err := a.str(0, "the collection's name")
	if err != nil {
		return err
	}
	op.command, err = a.options(1, bson.D{{Key: "create", Value: name}})
	return err
}

func createView(op *operation, a args) error {
	name, err := a.str(0, "the view's name")
	if err != nil {
		return err
	}
	source, err := a.str(1, "the collection it is a view of")
	if err != nil {
		return err
	}
	pipeline, err := a.array(2, "a pipeline")
	if err != nil {
		return err
	}
	op.command, err = a.options(3, bson.D{{Key: "create", Value: name}, {Key: "viewOn", Value: source}, {Key: "pipeline", Value: pipeline}})
	return err
}

func dropDatabase(op *operation, a args) error {
	op.command = bson.D{{Key: "dropDatabase", Value: 1}}
	if a.has(0) {
		concern, ok := a.values[0].DocumentOK()
		if !ok {
			return consoleError("dropDatabase() drops the database it is called on: db.getSiblingDB(name).dropDatabase() drops another")
		}
		op.command = append(op.command, bson.E{Key: "writeConcern", Value: concern})
	}
	return nil
}

func dbStats(op *operation, a args) (err error) {
	op.command, err = a.scaled(bson.D{{Key: "dbStats", Value: 1}})
	return err
}

func version(op *operation, _ args) error {
	op.command = bson.D{{Key: "buildInfo", Value: 1}}
	op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
		return []bson.Raw{docOf(bson.D{{Key: "version", Value: reply.Lookup("version")}})}, 0
	}
	return nil
}

func getName(op *operation, _ args) error {
	name := docOf(bson.D{{Key: "name", Value: op.database}})
	op.local = func(context.Context, *console) (string, []bson.Raw, error) { return "GETNAME", []bson.Raw{name}, nil }
	return nil
}

func find(op *operation, a args) error {
	filter, err := a.doc(0, "filter")
	if err != nil {
		return err
	}
	cmd := bson.D{{Key: "find", Value: a.collection}, {Key: "filter", Value: filter}}
	if a.has(1) {
		projection, err := a.doc(1, "projection")
		if err != nil {
			return err
		}
		cmd = append(cmd, bson.E{Key: "projection", Value: projection})
	}
	if cmd, err = a.options(2, cmd); err != nil {
		return err
	}
	if op.single = a.method == "findOne"; op.single {
		cmd = set(set(cmd, "limit", 1), "singleBatch", true)
	}
	op.command, op.cursor = cmd, true
	return nil
}

// aggregate is a collection's, or the database's where target is 1.
func aggregate(op *operation, target any, a args) error {
	pipeline, err := a.array(0, "a pipeline")
	if err != nil {
		return err
	}
	op.cursor = true
	op.command, err = a.options(1, bson.D{{Key: "aggregate", Value: target}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}, "cursor")
	return err
}

func countDocuments(op *operation, a args) error {
	filter, err := a.doc(0, "filter")
	if err != nil {
		return err
	}
	pipeline := bson.A{bson.D{{Key: "$match", Value: filter}}}
	cmd, err := a.options(1, bson.D{{Key: "aggregate", Value: a.collection}, {Key: "pipeline", Value: nil}, {Key: "cursor", Value: bson.D{}}})
	if err != nil {
		return err
	}
	for _, option := range []string{"skip", "limit"} {
		if n := lookupD(cmd, option); n != nil {
			pipeline = append(pipeline, bson.D{{Key: "$" + option, Value: n}})
			cmd = slices.DeleteFunc(cmd, func(e bson.E) bool { return e.Key == option })
		}
	}
	pipeline = append(pipeline, bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: nil}, {Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "count", Value: 1}}}})
	op.command, op.cursor = set(cmd, "pipeline", pipeline), true
	return nil
}

func estimatedDocumentCount(op *operation, a args) (err error) {
	op.shape = countShape
	op.command, err = a.options(0, bson.D{{Key: "count", Value: a.collection}})
	return err
}

func distinct(op *operation, a args) error {
	key, err := a.str(0, "the field")
	if err != nil {
		return err
	}
	filter, err := a.doc(1, "filter")
	if err != nil {
		return err
	}
	op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) { return itemsOf(reply, "values", key), 0 }
	op.command, err = a.options(2, bson.D{{Key: "distinct", Value: a.collection}, {Key: "key", Value: key}, {Key: "query", Value: filter}})
	return err
}

func insertOne(op *operation, a args) error {
	doc, err := a.needDoc(0, "a document")
	if err != nil {
		return err
	}
	withID, id := identified(doc)
	return op.insert(a, bson.A{withID}, bson.E{Key: "insertedId", Value: id})
}

func insertMany(op *operation, a args) error {
	list, err := a.array(0, "documents")
	if err != nil {
		return err
	}
	values, _ := list.Array().Values()
	documents, ids := bson.A{}, bson.A{}
	for _, v := range values {
		doc, ok := v.DocumentOK()
		if !ok {
			return consoleError("insertMany takes documents")
		}
		withID, id := identified(doc)
		documents, ids = append(documents, withID), append(ids, id)
	}
	return op.insert(a, documents, bson.E{Key: "insertedIds", Value: ids})
}

// insert is the command of both, whose reply is shown with the _ids given here.
func (o *operation) insert(a args, documents bson.A, inserted bson.E) (err error) {
	o.counts = true
	o.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
		return []bson.Raw{docOf(bson.D{{Key: "acknowledged", Value: true}, inserted})}, countOf(reply, "n")
	}
	o.command, err = a.options(1, bson.D{{Key: "insert", Value: a.collection}, {Key: "documents", Value: documents}})
	return err
}

func update(op *operation, a args) error {
	filter, err := a.filter()
	if err != nil {
		return err
	}
	change, err := a.change(a.method == "replaceOne")
	if err != nil {
		return err
	}
	statement, err := a.options(2, bson.D{{Key: "q", Value: filter}, {Key: "u", Value: change}, {Key: "multi", Value: a.method == "updateMany"}})
	if err != nil {
		return err
	}
	op.command = oneStatement(bson.D{{Key: "update", Value: a.collection}}, "updates", statement)
	op.counts, op.shape = true, updateShape
	return nil
}

func deleteDocuments(op *operation, a args) error {
	filter, err := a.filter()
	if err != nil {
		return err
	}
	limit := 0
	if a.method == "deleteOne" {
		limit = 1
	}
	statement, err := a.options(1, bson.D{{Key: "q", Value: filter}, {Key: "limit", Value: limit}})
	if err != nil {
		return err
	}
	op.command = oneStatement(bson.D{{Key: "delete", Value: a.collection}}, "deletes", statement)
	op.counts = true
	op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
		n := countOf(reply, "n")
		return []bson.Raw{docOf(bson.D{{Key: "acknowledged", Value: true}, {Key: "deletedCount", Value: int64(n)}})}, n
	}
	return nil
}

func findAndModify(op *operation, a args) error {
	filter, err := a.filter()
	if err != nil {
		return err
	}
	cmd := bson.D{{Key: "findAndModify", Value: a.collection}, {Key: "query", Value: filter}}
	next := 1
	if a.method == "findOneAndDelete" {
		cmd = append(cmd, bson.E{Key: "remove", Value: true})
	} else {
		change, err := a.change(a.method == "findOneAndReplace")
		if err != nil {
			return err
		}
		cmd = append(cmd, bson.E{Key: "update", Value: change})
		next = 2
	}
	if cmd, err = a.options(next, cmd); err != nil {
		return err
	}
	for _, e := range cmd {
		switch e.Key {
		case "returnDocument":
			which, _ := e.Value.(bson.RawValue).StringValueOK()
			if which != "before" && which != "after" {
				return consoleError(`%s's returnDocument is "before" or "after"`, a.method)
			}
			op.command = set(op.command, "new", which == "after")
		case "returnNewDocument":
			op.command = set(op.command, "new", e.Value)
		case "projection":
			op.command = set(op.command, "fields", e.Value)
		default:
			op.command = set(op.command, e.Key, e.Value)
		}
	}
	op.shape = func(reply bson.Raw) ([]bson.Raw, uint64) {
		if doc, ok := reply.Lookup("value").DocumentOK(); ok {
			return []bson.Raw{doc}, 1
		}
		return nil, 0
	}
	return nil
}

func createIndex(op *operation, a args) error {
	keys, err := a.needDoc(0, "the index's keys")
	if err != nil {
		return err
	}
	index, err := a.options(1, bson.D{{Key: "key", Value: keys}, {Key: "name", Value: indexName(keys)}}, "name")
	if err != nil {
		return err
	}
	op.command = bson.D{{Key: "createIndexes", Value: a.collection}, {Key: "indexes", Value: bson.A{index}}}
	if a.has(2) {
		op.command = append(op.command, bson.E{Key: "commitQuorum", Value: a.values[2]})
	}
	return nil
}

// dropIndex drops one: the command beneath it would take "*" or a list, and no index as all but _id's.
func dropIndex(op *operation, a args) error {
	if a.has(0) {
		if all, _ := a.values[0].StringValueOK(); all != "*" && a.values[0].Type != bson.TypeArray {
			return dropIndexes(op, a)
		}
	}
	return consoleError("dropIndex takes one index, by its name or its keys: dropIndexes() drops all but _id's")
}

func dropIndexes(op *operation, a args) error {
	index := any("*")
	if a.has(0) {
		index = a.values[0]
	}
	op.command = bson.D{{Key: "dropIndexes", Value: a.collection}, {Key: "index", Value: index}}
	return nil
}

func getIndexes(op *operation, a args) error {
	op.command = bson.D{{Key: "listIndexes", Value: a.collection}}
	op.cursor = true
	return nil
}

func dropCollection(op *operation, a args) (err error) {
	op.command, err = a.options(0, bson.D{{Key: "drop", Value: a.collection}})
	return err
}

func renameCollection(op *operation, a args) error {
	to, err := a.str(0, "the new name")
	if err != nil {
		return err
	}
	dropTarget := false
	if a.has(1) {
		var ok bool
		if dropTarget, ok = a.values[1].BooleanOK(); !ok {
			return consoleError("renameCollection's second argument is true or false: whether to drop a collection of the new name")
		}
	}
	op.command = bson.D{{Key: "renameCollection", Value: op.database + "." + a.collection}, {Key: "to", Value: op.database + "." + to}, {Key: "dropTarget", Value: dropTarget}}
	op.database = authDatabase
	return nil
}

func collectionStats(op *operation, a args) (err error) {
	op.command, err = a.scaled(bson.D{{Key: "collStats", Value: a.collection}})
	return err
}

// onCommand are the options of an update's or a delete's that its command takes, and not its one statement.
var onCommand = []string{"writeConcern", "comment", "let", "maxTimeMS", "ordered", "bypassDocumentValidation"}

// oneStatement is an update's or a delete's command of one statement, the options of the command's own beside it.
func oneStatement(cmd bson.D, key string, statement bson.D) bson.D {
	var own, beside bson.D
	for _, e := range statement {
		if slices.Contains(onCommand, e.Key) {
			beside = append(beside, e)
		} else {
			own = append(own, e)
		}
	}
	return append(append(cmd, bson.E{Key: key, Value: bson.A{own}}), beside...)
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

// countShape is the reply of a count.
func countShape(reply bson.Raw) ([]bson.Raw, uint64) {
	return []bson.Raw{docOf(bson.D{{Key: "count", Value: reply.Lookup("n")}})}, 0
}

// identified is a document with an _id, a new ObjectId first where it has none, as mongosh gives it, and its _id.
func identified(doc bson.Raw) (bson.Raw, any) {
	if id, err := doc.LookupErr("_id"); err == nil {
		return doc, id
	}
	id := bson.NewObjectID()
	return docOf(append(bson.D{{Key: "_id", Value: id}}, bsonD(doc)...)), id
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
