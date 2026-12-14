package mongodb

import "slices"

// reads are the commands that change nothing the server holds: those the console's read methods run, and what a
// command document commonly asks of a server. An aggregate reads unless a stage of its pipeline writes.
var reads = []string{
	"find", "aggregate", "count", "distinct", "listCollections", "listIndexes", "listSearchIndexes", "listDatabases",
	"dbStats", "collStats", "dataSize", "buildInfo", "ping", "hello", "isMaster", "ismaster", "serverStatus", "hostInfo",
	"connectionStatus", "currentOp", "explain", "getParameter", "getCmdLineOpts", "getLog", "listCommands",
	"usersInfo", "rolesInfo", "replSetGetStatus", "replSetGetConfig", "whatsmyuri",
}

// writingStages are the pipeline stages that write a collection.
var writingStages = []string{"$out", "$merge"}

// mayWrite reports a statement that may change what the server holds: a command that is not one of reads, or an
// aggregate whose pipeline writes. Explained, by its own explain() or by the run, a command is planned and its
// write not made; use and a transaction's calls are the console's own; and a statement the console cannot read
// runs nothing.
func (c *console) mayWrite(text string, explained bool) bool {
	ch, err := parse(text)
	if err != nil {
		return false
	}
	op, err := c.compile(ch)
	if err != nil || op.local != nil {
		return false
	}
	name := op.name()
	if name == "aggregate" && op.writingPipeline() {
		return true
	}
	if explained || op.explain {
		return false
	}
	return !slices.Contains(reads, name)
}

// writingPipeline reports an aggregate whose pipeline holds a stage that writes.
func (o *operation) writingPipeline() bool {
	pipeline, ok := docOf(o.command).Lookup("pipeline").ArrayOK()
	if !ok {
		return false
	}
	stages, _ := pipeline.Values()
	for _, stage := range stages {
		doc, ok := stage.DocumentOK()
		if !ok {
			continue
		}
		elems, _ := doc.Elements()
		if len(elems) > 0 && slices.Contains(writingStages, elems[0].Key()) {
			return true
		}
	}
	return false
}
