package mongodb

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// explain runs a statement under explain: the winning plan, and under ANALYZE (executionStats) each stage's
// documents and time. explain runs no write: an update's or a delete's says what it would change.
func (d *DB) explain(ctx context.Context, client *mongo.Client, op *operation, analyze bool) (*dbselectv1.Plan, error) {
	if !slices.Contains(explainable, op.name()) {
		return nil, consoleError("MongoDB explains find, aggregate, count, distinct, update, delete, and findAndModify")
	}
	verbosity := "queryPlanner"
	if analyze {
		verbosity = "executionStats"
	}
	cmd := bson.D{{Key: "explain", Value: op.command}, {Key: "verbosity", Value: verbosity}}
	reply, err := client.Database(op.database).RunCommand(ctx, cmd).Raw()
	if err != nil {
		return nil, err
	}
	return planOf(reply, analyze), nil
}

// planOf converts explain's reply to the plan tree (explainNode), with the run's time under ANALYZE.
func planOf(reply bson.Raw, analyze bool) *dbselectv1.Plan {
	plan := dbselectv1.Plan_builder{Raw: proto.String(ejsonIndented(replyRow(reply))), Root: explainNode(reply)}
	if analyze {
		if ms, ok := executionMs(reply); ok {
			plan.ExecutionMillis = proto.Float64(ms)
		}
	}
	return plan.Build()
}

// executionMs is a run's time: its own, or on a sharded cluster an aggregate's slowest shard's.
func executionMs(reply bson.Raw) (float64, bool) {
	if ms, ok := reply.Lookup("executionStats", "executionTimeMillis").AsInt64OK(); ok {
		return float64(ms), true
	}
	shards, _ := reply.Lookup("shards").DocumentOK()
	elems, _ := shards.Elements()
	var slowest float64
	var found bool
	for _, e := range elems {
		if doc, ok := e.Value().DocumentOK(); ok {
			if ms, ok := executionMs(doc); ok {
				slowest, found = max(slowest, ms), true
			}
		}
	}
	return slowest, found
}

// explainNode is one explain's tree: an aggregate's stages each above the one that feeds it, a query's plan, or on
// a sharded cluster an aggregate's shards, each its own explain.
func explainNode(reply bson.Raw) *dbselectv1.PlanNode {
	if stages, ok := reply.Lookup("stages").ArrayOK(); ok {
		values, _ := stages.Values()
		var below *dbselectv1.PlanNode
		for _, v := range values {
			stage, _ := v.DocumentOK()
			node := pipelineStage(stage)
			if below != nil {
				node.SetChildren(append([]*dbselectv1.PlanNode{below}, node.GetChildren()...))
			}
			below = node
		}
		return below
	}
	if shards, ok := reply.Lookup("shards").DocumentOK(); ok {
		return shardedPipeline(reply, shards)
	}
	return queryNode(reply)
}

// shardedPipeline is a sharded cluster's aggregate: each shard under its name, and above them, where the pipeline
// was split, the stages that merge what they return.
func shardedPipeline(reply, shards bson.Raw) *dbselectv1.PlanNode {
	elems, _ := shards.Elements()
	var children []*dbselectv1.PlanNode
	for _, e := range elems {
		if doc, ok := e.Value().DocumentOK(); ok {
			children = append(children, shardNode(e.Key(), doc, explainNode(doc)))
		}
	}
	merger, _ := reply.Lookup("splitPipeline", "mergerPart").ArrayOK()
	values, _ := merger.Values()
	if len(values) == 0 && len(children) == 1 {
		return children[0]
	}
	var below *dbselectv1.PlanNode
	for _, v := range values {
		stage, _ := v.DocumentOK()
		node := pipelineStage(stage)
		if below == nil {
			node.SetChildren(children)
		} else {
			node.SetChildren([]*dbselectv1.PlanNode{below})
		}
		below = node
	}
	if below == nil {
		below = dbselectv1.PlanNode_builder{Operation: proto.String(str(reply, "mergeType")), Children: children}.Build()
	}
	return below
}

// shardNode is one shard's part of a plan: named for the shard, its properties the explain's own, above its plan,
// whose documents and time it returned.
func shardNode(name string, shard bson.Raw, plan *dbselectv1.PlanNode) *dbselectv1.PlanNode {
	node := dbselectv1.PlanNode_builder{Operation: proto.String(name)}
	if host, ok := shard.Lookup("host").StringValueOK(); ok {
		node.Properties = append(node.Properties, engine.Property("host", host))
	}
	if plan != nil {
		node.Children = []*dbselectv1.PlanNode{plan}
		if plan.HasActualRows() {
			node.ActualRows = proto.Float64(plan.GetActualRows())
			node.Loops = proto.Float64(1)
		}
		if plan.HasActualMillis() {
			node.ActualMillis = proto.Float64(plan.GetActualMillis())
		}
	}
	return node.Build()
}

// queryNode is a query's plan, the namespace on its top (planNode).
func queryNode(explain bson.Raw) *dbselectv1.PlanNode {
	winning, _ := explain.Lookup("queryPlanner", "winningPlan").DocumentOK()
	stats, ran := explain.Lookup("executionStats").DocumentOK()
	root := planNode(winning, stats, ran)
	if ns, ok := explain.Lookup("queryPlanner", "namespace").StringValueOK(); ok && root.GetRelation() == "" {
		root.SetRelation(ns)
	}
	return root
}

// planNode is a plan from its winning plan and, where it ran, its stats: the classic engine's executed stages, else
// the winning plan. The slot-based engine's executed stages are its slots' program, so its winning plan's
// queryPlan is shown, and its run's documents, time, and reads are the top's. On a sharded cluster the winning plan
// names each shard's, which is under the stage that merges them.
func planNode(winning, stats bson.Raw, ran bool) *dbselectv1.PlanNode {
	executed, executedOK := stats.Lookup("executionStages").DocumentOK()
	if shards, ok := winning.Lookup("shards").ArrayOK(); ok {
		root := stageNode(winning)
		if ran && executedOK {
			root = stageNode(executed)
		}
		values, _ := shards.Values()
		for _, v := range values {
			planned, ok := v.DocumentOK()
			if !ok {
				continue
			}
			name, _ := planned.Lookup("shardName").StringValueOK()
			shard, shardStats, shardRan := planned, bson.Raw(nil), false
			if ran {
				if s, ok := shardOf(executed, name); ok {
					shard, shardStats, shardRan = s, s, true
				}
			}
			shardWinning, _ := planned.Lookup("winningPlan").DocumentOK()
			child := stageNode(shard)
			if ms, ok := shard.Lookup("executionTimeMillis").AsInt64OK(); ok {
				child.SetActualMillis(float64(ms))
			}
			plan := planNode(shardWinning, shardStats, shardRan)
			if ns, ok := planned.Lookup("namespace").StringValueOK(); ok && plan.GetRelation() == "" {
				plan.SetRelation(ns)
			}
			child.SetChildren([]*dbselectv1.PlanNode{plan})
			root.SetChildren(append(root.GetChildren(), child))
		}
		return root
	}
	var root *dbselectv1.PlanNode
	if tree, sbe := winning.Lookup("queryPlan").DocumentOK(); sbe {
		root = stageNode(tree)
		if ran {
			if n, ok := stats.Lookup("nReturned").AsInt64OK(); ok {
				root.SetActualRows(float64(n))
				root.SetLoops(1)
			}
			if ms, ok := stats.Lookup("executionTimeMillis").AsInt64OK(); ok {
				root.SetActualMillis(float64(ms))
			}
			for _, k := range []string{"totalKeysExamined", "totalDocsExamined"} {
				if n, ok := stats.Lookup(k).AsInt64OK(); ok {
					root.SetProperties(append(root.GetProperties(), engine.Property(k, strconv.FormatInt(n, 10))))
				}
			}
		}
	} else if ran && executedOK {
		root = stageNode(executed)
	} else {
		root = stageNode(winning)
	}
	return root
}

// shardOf is the shard name's stats among the executed stages' shards.
func shardOf(executed bson.Raw, name string) (bson.Raw, bool) {
	shards, _ := executed.Lookup("shards").ArrayOK()
	values, _ := shards.Values()
	for _, v := range values {
		if s, ok := v.DocumentOK(); ok {
			if n, _ := s.Lookup("shardName").StringValueOK(); n == name {
				return s, true
			}
		}
	}
	return nil, false
}

// pipelineStage is one stage of an aggregate's explain: $cursor's query plan, or a stage's own name and spec.
func pipelineStage(stage bson.Raw) *dbselectv1.PlanNode {
	elems, _ := stage.Elements()
	if len(elems) == 0 {
		return dbselectv1.PlanNode_builder{Operation: proto.String("stage")}.Build()
	}
	name := elems[0].Key()
	if name == "$cursor" {
		cursor, _ := elems[0].Value().DocumentOK()
		return queryNode(cursor)
	}
	node := dbselectv1.PlanNode_builder{
		Operation: proto.String(name),
		Detail:    proto.String(shell(elems[0].Value())),
	}
	if n, ok := stage.Lookup("nReturned").AsInt64OK(); ok {
		node.ActualRows = proto.Float64(float64(n))
		node.Loops = proto.Float64(1)
	}
	if ms, ok := stage.Lookup("executionTimeMillisEstimate").AsInt64OK(); ok {
		node.ActualMillis = proto.Float64(float64(ms))
	}
	return node.Build()
}

// structural are a stage's fields the tree shows by its shape or its columns, not as properties.
var structural = []string{"stage", "inputStage", "inputStages", "shards", "queryPlan", "slotBasedPlan", "nReturned", "executionTimeMillisEstimate", "indexName", "planNodeId", "works", "advanced", "needTime", "needYield", "saveState", "restoreState", "isEOF", "executionTimeMillis", "winningPlan", "executionStages", "rejectedPlans"}

func stageNode(stage bson.Raw) *dbselectv1.PlanNode {
	name, _ := stage.Lookup("stage").StringValueOK()
	if name == "" {
		name, _ = stage.Lookup("shardName").StringValueOK()
	}
	node := dbselectv1.PlanNode_builder{Operation: proto.String(name)}
	if index, ok := stage.Lookup("indexName").StringValueOK(); ok {
		node.Relation = proto.String(index)
	}
	if key, ok := stage.Lookup("keyPattern").DocumentOK(); ok {
		node.Detail = proto.String(shellDoc(key))
	}
	if n, ok := stage.Lookup("nReturned").AsInt64OK(); ok {
		node.ActualRows = proto.Float64(float64(n))
		node.Loops = proto.Float64(1)
	}
	if ms, ok := stage.Lookup("executionTimeMillisEstimate").AsInt64OK(); ok {
		node.ActualMillis = proto.Float64(float64(ms))
	}
	elems, _ := stage.Elements()
	for _, e := range elems {
		if slices.Contains(structural, e.Key()) || e.Key() == "keyPattern" {
			continue
		}
		node.Properties = append(node.Properties, engine.Property(e.Key(), strings.TrimSuffix(textOf(e.Value()), ".0")))
	}
	if input, ok := stage.Lookup("inputStage").DocumentOK(); ok {
		node.Children = append(node.Children, stageNode(input))
	}
	if inputs, ok := stage.Lookup("inputStages").ArrayOK(); ok {
		values, _ := inputs.Values()
		for _, v := range values {
			if doc, ok := v.DocumentOK(); ok {
				node.Children = append(node.Children, stageNode(doc))
			}
		}
	}
	return node.Build()
}

// ejsonIndented is documents as Extended JSON, a document a line: explain's raw text.
func ejsonIndented(docs []bson.Raw) string {
	lines := make([]string, len(docs))
	for i, doc := range docs {
		out, err := bson.MarshalExtJSONIndent(doc, false, false, "", "  ")
		if err != nil {
			lines[i] = ejson(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: doc})
			continue
		}
		lines[i] = string(out)
	}
	return strings.Join(lines, "\n")
}
