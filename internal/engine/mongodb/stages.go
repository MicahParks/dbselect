package mongodb

import (
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// stage is an operator a pipeline may hold, as the add list offers it.
type stage struct {
	name, summary string
	// template is a new stage's text, its places to fill written ${…}.
	template string
	note     string
	// since is the first version that has it, where that is later than the oldest tested.
	since int
}

const (
	atlas    = "Atlas, or a server with MongoDB Search"
	database = "an aggregate of the database: db.aggregate([…])"
	admin    = "an aggregate of the admin database"
	first    = "the first stage"
)

// stages are MongoDB's own, those used most first. The suite holds them to the servers' lists of the stages they
// know.
var stages = []stage{
	{name: "$match", summary: "keep the documents that fit a filter", template: `{ $match: { ${field}: ${"value"} } }`},
	{name: "$group", summary: "one document for each group, with totals", template: `{ $group: { _id: "$${field}", ${count}: { $sum: ${1} } } }`},
	{name: "$project", summary: "choose, rename, and work out fields", template: `{ $project: { ${field}: ${1} } }`},
	{name: "$sort", summary: "put the documents in order", template: `{ $sort: { ${field}: ${-1} } }`},
	{name: "$limit", summary: "keep the first documents", template: `{ $limit: ${10} }`},
	{name: "$lookup", summary: "join another collection's documents", template: `{ $lookup: { from: "${collection}", localField: "${field}", foreignField: "${_id}", as: "${name}" } }`},
	{name: "$unwind", summary: "one document for each item of an array", template: `{ $unwind: "$${field}" }`},
	{name: "$addFields", summary: "add fields, and keep the rest", template: `{ $addFields: { ${field}: "$${other}" } }`},
	{name: "$set", summary: "add fields, and keep the rest", template: `{ $set: { ${field}: "$${other}" } }`},
	{name: "$unset", summary: "take fields away", template: `{ $unset: "${field}" }`},
	{name: "$skip", summary: "pass over the first documents", template: `{ $skip: ${10} }`},
	{name: "$count", summary: "one document, the count of those that reach it", template: `{ $count: "${count}" }`},
	{name: "$sortByCount", summary: "count each value, the most common first", template: `{ $sortByCount: "$${field}" }`},
	{name: "$bucket", summary: "group by ranges you name", template: `{ $bucket: { groupBy: "$${field}", boundaries: [${0, 100, 1000}], default: "${other}" } }`},
	{name: "$bucketAuto", summary: "group by even ranges", template: `{ $bucketAuto: { groupBy: "$${field}", buckets: ${5} } }`},
	{name: "$facet", summary: "several pipelines on the same documents", template: `{ $facet: { ${name}: [{ $count: "${count}" }] } }`},
	{name: "$setWindowFields", summary: "running totals, ranks, and moving averages", template: `{ $setWindowFields: { sortBy: { ${field}: ${1} }, output: { ${total}: { $sum: "$${amount}", window: { documents: ["unbounded", "current"] } } } } }`},
	{name: "$replaceRoot", summary: "put a nested document in the document's place", template: `{ $replaceRoot: { newRoot: "$${field}" } }`},
	{name: "$replaceWith", summary: "put a nested document in the document's place", template: `{ $replaceWith: "$${field}" }`},
	{name: "$graphLookup", summary: "follow references through a collection", template: `{ $graphLookup: { from: "${collection}", startWith: "$${field}", connectFromField: "${field}", connectToField: "${_id}", as: "${name}" } }`},
	{name: "$unionWith", summary: "add another collection's documents", template: `{ $unionWith: "${collection}" }`},
	{name: "$densify", summary: "fill the gaps in a range with documents", template: `{ $densify: { field: "${field}", range: { step: ${1}, bounds: "${full}" } } }`},
	{name: "$fill", summary: "fill in null and missing fields", template: `{ $fill: { output: { ${field}: { value: ${0} } } } }`},
	{name: "$sample", summary: "draw documents at random", template: `{ $sample: { size: ${10} } }`},
	{name: "$redact", summary: "keep or drop parts of a document by its content", template: `{ $redact: { $cond: { if: ${true}, then: "$$DESCEND", else: "$$PRUNE" } } }`},
	{name: "$out", summary: "replace a collection with the documents", template: `{ $out: "${collection}" }`, note: "writes, the last stage"},
	{name: "$merge", summary: "write the documents into a collection", template: `{ $merge: { into: "${collection}" } }`, note: "writes, the last stage"},
	{name: "$geoNear", summary: "the documents nearest to a point", template: `{ $geoNear: { near: { type: "Point", coordinates: [${0}, ${0.0}] }, distanceField: "${distance}" } }`, note: first},
	{name: "$search", summary: "full-text search", template: `{ $search: { text: { query: "${words}", path: "${field}" } } }`, note: atlas},
	{name: "$searchMeta", summary: "a search's counts and facets", template: `{ $searchMeta: { count: { type: "${total}" } } }`, note: atlas},
	{name: "$vectorSearch", summary: "the documents nearest to a vector", template: `{ $vectorSearch: { index: "${index}", path: "${field}", queryVector: [${0}], numCandidates: ${100}, limit: ${10} } }`, note: atlas},
	{name: "$rankFusion", summary: "join several searches by rank", template: `{ $rankFusion: { input: { pipelines: { ${name}: [{ $sort: { ${field}: ${-1} } }] } } } }`, note: first},
	{name: "$scoreFusion", summary: "join several searches by score", template: `{ $scoreFusion: { input: { pipelines: { ${name}: [{ $score: { score: "$${field}" } }] }, normalization: "none" } } }`, note: first, since: 9},
	{name: "$score", summary: "give each document a score", template: `{ $score: { score: "$${field}" } }`, since: 9},
	{name: "$documents", summary: "begin with documents written here", template: `{ $documents: [{ ${field}: ${1} }] }`, note: database},
	{name: "$changeStream", summary: "follow a collection's changes", template: `{ $changeStream: {} }`, note: first},
	{name: "$changeStreamSplitLargeEvent", summary: "split a change too large for one document", template: `{ $changeStreamSplitLargeEvent: {} }`, note: "the last stage of a change stream"},
	{name: "$collStats", summary: "a collection's size and use", template: `{ $collStats: { ${count}: {} } }`, note: first},
	{name: "$indexStats", summary: "how often each index is used", template: `{ $indexStats: {} }`, note: first},
	{name: "$planCacheStats", summary: "the plans the server keeps", template: `{ $planCacheStats: {} }`, note: first},
	{name: "$listSearchIndexes", summary: "a collection's search indexes", template: `{ $listSearchIndexes: {} }`, note: atlas},
	{name: "$currentOp", summary: "the operations running", template: `{ $currentOp: { allUsers: ${true} } }`, note: admin},
	{name: "$listCatalog", summary: "the storage of each collection", template: `{ $listCatalog: {} }`, note: first},
	{name: "$listClusterCatalog", summary: "a cluster's collections", template: `{ $listClusterCatalog: {} }`, note: database},
	{name: "$listLocalSessions", summary: "the sessions this server knows", template: `{ $listLocalSessions: { allUsers: ${true} } }`, note: database},
	{name: "$listSessions", summary: "the sessions the cluster keeps", template: `{ $listSessions: { allUsers: ${true} } }`, note: "config.system.sessions"},
	{name: "$listSampledQueries", summary: "the queries sampled for a shard key", template: `{ $listSampledQueries: {} }`, note: admin},
	{name: "$querySettings", summary: "the settings kept for queries", template: `{ $querySettings: {} }`, note: admin},
	{name: "$queryStats", summary: "the figures kept for queries", template: `{ $queryStats: {} }`, note: admin},
	{name: "$shardedDataDistribution", summary: "how each shard's data is spread", template: `{ $shardedDataDistribution: {} }`, note: admin + ", on mongos"},
	{name: "$listExtensions", summary: "the extensions the server has loaded", template: `{ $listExtensions: {} }`, note: admin, since: 9},
}

// serverStages are stages a server knows and refuses a customer's pipeline, or keeps for its own, so they are not
// offered.
var serverStages = []string{
	"$listCachedAndActiveUsers", "$listMqlEntities", "$listQueryKnobs", "$mergeCursors", "$operationMetrics", "$queue",
	"$searchBeta", "$setMetadata", "$setVariableFromSubPipeline",
}

// major is a version's first number, zero for one that cannot be read.
func major(version string) int {
	number, _, _ := strings.Cut(version, ".")
	n, _ := strconv.Atoi(number)
	return n
}

func (d *DB) PipelineOperators() []*dbselectv1.PipelineOperator {
	version := major(d.info.ServerVersion)
	var out []*dbselectv1.PipelineOperator
	for _, s := range stages {
		if version != 0 && version < s.since {
			continue
		}
		out = append(out, dbselectv1.PipelineOperator_builder{
			Name:     proto.String(s.name),
			Summary:  proto.String(s.summary),
			Template: proto.String(s.template),
			Note:     proto.String(s.note),
		}.Build())
	}
	return out
}
