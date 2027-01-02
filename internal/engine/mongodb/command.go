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
	// single is findOne's, whose limit is its own.
	single bool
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

// cursorTakes are the most arguments a cursor's methods take, one where it is not said.
var cursorTakes = map[string]int{"toArray": 0, "pretty": 0, "count": 1}

// countKeeps are what a find's count() keeps of it, and countLoses what it would count other documents without.
var (
	countKeeps = []string{"limit", "skip", "hint", "collation", "maxTimeMS", "readConcern", "comment"}
	countLoses = []string{"min", "max", "let"}
)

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

// replyRow is a reply without its noise, as one row; none where nothing is left.
func replyRow(reply bson.Raw) []bson.Raw {
	d := slices.DeleteFunc(bsonD(reply), func(e bson.E) bool { return slices.Contains(noise, e.Key) })
	if len(d) == 0 {
		return nil
	}
	return []bson.Raw{docOf(d)}
}

func bsonD(doc bson.Raw) bson.D {
	elems, _ := doc.Elements()
	d := make(bson.D, len(elems))
	for i, e := range elems {
		d[i] = bson.E{Key: e.Key(), Value: e.Value()}
	}
	return d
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
			return &operation{database: c.database, command: collectionNames(), cursor: true, verb: "SHOW"}, nil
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
		known, ok := dbMethods[m.name]
		if !ok {
			return nil, consoleError("db.%s() is not a method the console knows: runCommand, adminCommand, getSiblingDB, getCollection, getCollectionNames, getCollectionInfos, createCollection, createView, dropDatabase, aggregate, stats, version", m.name)
		}
		op, err := known.call(database, args{method: m.name, values: m.args})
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
	known, ok := collectionMethods[m.name]
	if !ok {
		return nil, consoleError("%s() is not a collection's method the console knows: find, findOne, aggregate, countDocuments, estimatedDocumentCount, distinct, insertOne, insertMany, updateOne, updateMany, replaceOne, deleteOne, deleteMany, findOneAndUpdate, findOneAndReplace, findOneAndDelete, createIndex, dropIndex, dropIndexes, getIndexes, drop, renameCollection, stats", m.name)
	}
	op, err := known.call(database, args{method: m.name, collection: collection, values: m.args})
	if err != nil {
		return nil, err
	}
	return chained(op, members[1:])
}

// collectionNames lists a database's collections by name alone, as a login that may not read all of them may.
func collectionNames() bson.D {
	return bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}, {Key: "authorizedCollections", Value: true}}
}

// documentOperation is a command document typed alone, run on the console's database.
func documentOperation(database string, doc bson.Raw) *operation {
	op := &operation{database: database, command: bsonD(doc)}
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

// chained applies a find's or an aggregate's cursor methods: sort, limit, skip, and the rest, and explain.
func chained(op *operation, rest []member) (*operation, error) {
	for _, m := range rest {
		if !m.call {
			return nil, consoleError(".%s is not a method of the result", m.name)
		}
		a := args{method: m.name, values: m.args}
		takes, ok := cursorTakes[m.name]
		if !ok {
			takes = 1
		}
		if err := a.most(takes); err != nil {
			return nil, err
		}
		switch m.name {
		case "toArray", "pretty":
			continue
		case "explain":
			verbosity := "queryPlanner"
			if a.has(0) {
				if b, ok := a.values[0].BooleanOK(); ok {
					if b {
						verbosity = "allPlansExecution"
					}
				} else if verbosity, _ = a.values[0].StringValueOK(); !slices.Contains(verbosities, verbosity) {
					return nil, consoleError(".explain() takes %q, %q, or %q", verbosities[0], verbosities[1], verbosities[2])
				}
			}
			op.explain, op.analyze = true, verbosity != "queryPlanner"
			continue
		}
		if op.verb != "FIND" && op.verb != "AGGREGATE" {
			return nil, consoleError(".%s() follows find() or aggregate()", m.name)
		}
		// An aggregate's are stages, each after the one before; a find's last one of a name holds.
		stage := ""
		if op.verb == "AGGREGATE" {
			stage = cursorStages[m.name]
		}
		switch m.name {
		case "sort", "projection", "hint", "collation", "max", "min", "let":
			if !a.has(0) {
				return nil, consoleError(".%s() takes a document", m.name)
			}
			if stage != "" {
				op.addStage(stage, a.values[0])
				continue
			}
			op.command = set(op.command, m.name, a.values[0])
		case "limit", "skip", "batchSize", "maxTimeMS":
			n, err := a.int(0, "a number")
			if err != nil {
				return nil, err
			}
			switch {
			case op.single && m.name == "limit":
				return nil, consoleError("findOne() is one document: find() takes a .limit()")
			case stage != "":
				op.addStage(stage, n)
			case op.verb == "AGGREGATE" && m.name == "batchSize":
				op.command = set(op.command, "cursor", bson.D{{Key: "batchSize", Value: n}})
			default:
				op.command = set(op.command, m.name, n)
			}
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
			count := bson.D{{Key: "count", Value: op.command[0].Value}, {Key: "query", Value: lookupD(op.command, "filter")}}
			for _, e := range op.command {
				if slices.Contains(countLoses, e.Key) {
					return nil, consoleError(".count() counts without .%s(): countDocuments() and aggregate() take the whole condition", e.Key)
				}
				if slices.Contains(countKeeps, e.Key) {
					count = append(count, e)
				}
			}
			op.command = count
			op.cursor, op.verb, op.shape = false, "COUNT", countShape
		default:
			return nil, consoleError(".%s() is not a cursor's method the console knows: sort, limit, skip, projection, hint, collation, batchSize, maxTimeMS, comment, allowDiskUse, count, toArray, explain", m.name)
		}
	}
	return op, nil
}

var verbosities = []string{"queryPlanner", "executionStats", "allPlansExecution"}

// cursorStages are an aggregate's cursor methods that are stages of its pipeline.
var cursorStages = map[string]string{"sort": "$sort", "skip": "$skip", "limit": "$limit", "projection": "$project"}

// addStage puts a stage at the end of an aggregate's pipeline.
func (o *operation) addStage(name string, value any) {
	stages, ok := lookupD(o.command, "pipeline").(bson.A)
	if !ok {
		pipeline, _ := lookupD(o.command, "pipeline").(bson.RawValue)
		array, _ := pipeline.ArrayOK()
		values, _ := array.Values()
		for _, v := range values {
			stages = append(stages, v)
		}
	}
	o.command = set(o.command, "pipeline", append(stages, bson.D{{Key: name, Value: value}}))
}

func lookupD(cmd bson.D, key string) any {
	for _, e := range cmd {
		if e.Key == key {
			return e.Value
		}
	}
	return nil
}
