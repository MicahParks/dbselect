package mongodb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// previewDocs is how many documents a preview shows.
	previewDocs = 10
	// previewCount is where the count of what comes out of a sample stops.
	previewCount = 100_000
	// drawnAge is how long a sample is read again before another is drawn.
	drawnAge = 5 * time.Minute
)

// previewOptions are the aggregate's own options a preview keeps. It keeps no other: one that writes, waits, or
// explains is not the preview's to send.
var previewOptions = []string{"let", "collation", "allowDiskUse"}

// leads are the stages that must begin a pipeline and read the collection themselves, so a sample is cut after them.
var leads = []string{"$geoNear", "$search", "$searchMeta", "$vectorSearch", "$rankFusion", "$scoreFusion"}

// sources are the stages that begin a pipeline with what they make, not a collection's documents: nothing is there to
// sample.
var sources = []string{
	"$changeStream", "$collStats", "$currentOp", "$documents", "$indexStats", "$listCatalog", "$listClusterCatalog",
	"$listExtensions", "$listLocalSessions", "$listSampledQueries", "$listSearchIndexes", "$listSessions",
	"$planCacheStats", "$querySettings", "$queryStats", "$shardedDataDistribution",
}

// drawn is a sample kept by its documents' _id, so every stage's preview reads the same documents and a change of
// what comes out is the stage's.
type drawn struct {
	key string
	ids bson.A
	at  time.Time
	// all is a sample that holds every document there was.
	all bool
}

// maxDrawn is how many samples a connection keeps.
const maxDrawn = 16

type previewer struct {
	d        *DB
	database string
	// target is the collection, or 1 for the database itself.
	target  any
	options bson.D
	comment string
	// head is what the pipeline was sent with in place of its first cut stages.
	head bson.A
	cut  int
}

// PreviewPipeline reads the documents that come out of a stage, from the text alone: what it sends it builds itself.
//
// Nothing it sends can write. A stage that holds $out or $merge at any depth is not sent, nor any after it, and what
// is sent always ends in a $limit or a $count: MongoDB refuses a pipeline whose $out or $merge is not its last stage.
func (d *DB) PreviewPipeline(ctx context.Context, p engine.PreviewParams) (*dbselectv1.PipelinePreview, error) {
	pl, refused := readPipeline(p.SQL, p.Cursor)
	if refused != nil {
		return nil, refused.fault
	}
	if p.Stage < 0 || p.Stage >= len(pl.entries) {
		return nil, consoleError("the pipeline has no stage %d", p.Stage+1)
	}
	if p.Sample == dbselectv1.PipelineSample_PIPELINE_SAMPLE_UNSPECIFIED {
		p.Sample = dbselectv1.PipelineSample_PIPELINE_SAMPLE_FIRST
	}
	out := &dbselectv1.PipelinePreview{}
	var pipeline bson.A
	// at is each sent stage's place in the text.
	var at []int
	for i, e := range pl.entries[:p.Stage+1] {
		if e.fault != nil {
			out.SetStage(uint32(i))
			out.SetError(describe(e.fault))
			return out, nil
		}
		if e.off {
			continue
		}
		if _, writes := writesInto(e.value); writes {
			out.SetStage(uint32(i))
			out.SetWrites(true)
			return out, nil
		}
		pipeline, at = append(pipeline, e.value), append(at, i)
	}
	op, err := pl.operation(cmpOr(p.Database, d.info.Database))
	if err != nil {
		return nil, err
	}
	// The driver sends a maxTimeMS of its own for a context that has a deadline, beside which the preview's is refused,
	// so the commands' context is ended without one.
	asked := ctx
	ctx, cancel := context.WithCancel(context.WithoutCancel(asked))
	defer cancel()
	defer context.AfterFunc(asked, cancel)()
	defer time.AfterFunc(engine.PipelinePreviewTime+2*time.Second, cancel).Stop()
	v := &previewer{d: d, database: op.database, target: op.command[0].Value, comment: comment("preview " + bson.NewObjectID().Hex())}
	for _, name := range previewOptions {
		if value := lookupD(op.command, name); value != nil {
			v.options = append(v.options, bson.E{Key: name, Value: value})
		}
	}
	// A cancelled request leaves its operation running on the server, so it is killed there.
	defer context.AfterFunc(ctx, func() {
		kill, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = d.killOps(kill, bson.D{{Key: "command.comment", Value: v.comment}})
	})()
	err = v.read(ctx, out, p, pipeline, at)
	if err == nil {
		return out, nil
	}
	if asked.Err() != nil {
		return nil, asked.Err()
	}
	stopped := &dbselectv1.PipelinePreview{}
	stopped.SetSample(out.GetSample())
	if timedOut(err) || ctx.Err() != nil {
		stopped.SetTimedOut(true)
		return stopped, nil
	}
	qe := describe(err)
	if qe == nil {
		return nil, err
	}
	stopped.SetError(qe)
	if failed := v.failing(ctx, pipeline); failed >= 0 {
		stopped.SetStage(uint32(at[failed]))
	}
	return stopped, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// timedOut reports the server's own time limit, MaxTimeMSExpired.
func timedOut(err error) bool {
	var se mongo.ServerError
	return errors.As(err, &se) && se.HasErrorCode(50)
}

// operation is the statement compiled with no stage, for its database, its collection, and its options.
func (pl *pipeline) operation(database string) (*operation, error) {
	from, to := pl.statement.Offset, pl.statement.Offset+pl.statement.Length
	ch, err := parse(string(pl.runes[from:pl.open]) + string(pl.runes[pl.shut:to]))
	if err != nil {
		// What follows a pipeline is not read where one of its stages is not either.
		if ch, err = parse(string(pl.runes[from:pl.open]) + "])"); err != nil {
			return nil, err
		}
	}
	return (&console{database: database}).compile(ch)
}

// read cuts the pipeline to a sample and reads what comes out of it.
func (v *previewer) read(ctx context.Context, out *dbselectv1.PipelinePreview, p engine.PreviewParams, pipeline bson.A, at []int) error {
	cut, sampled := cutOf(pipeline)
	out.SetSample(dbselectv1.PipelineSample_PIPELINE_SAMPLE_WHOLE)
	if _, ok := v.target.(string); ok && sampled && p.Sample != dbselectv1.PipelineSample_PIPELINE_SAMPLE_WHOLE {
		out.SetSample(p.Sample)
		out.SetSampleSize(engine.PipelineSampleSize)
		if cut > 0 {
			out.SetCut(uint32(at[cut-1] + 1))
		}
		head, err := v.draw(ctx, out, p, pipeline[:cut])
		if err != nil {
			return err
		}
		v.head, v.cut = head, cut
		pipeline = v.sent(pipeline)
	}
	docs, err := v.run(ctx, append(slices.Clone(pipeline), bson.D{{Key: "$limit", Value: previewDocs + 1}}))
	if err != nil {
		return err
	}
	if len(docs) > previewDocs {
		docs = docs[:previewDocs]
		out.SetMore(true)
	} else {
		out.SetOut(uint64(len(docs)))
	}
	texts := make([]string, len(docs))
	for i, doc := range docs {
		texts[i] = ejson(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: doc})
	}
	out.SetDocuments(texts)
	whole := out.GetSample() == dbselectv1.PipelineSample_PIPELINE_SAMPLE_WHOLE
	if !out.GetMore() || whole && !p.Count {
		return nil
	}
	counted := slices.Clone(pipeline)
	if !whole {
		counted = append(counted, bson.D{{Key: "$limit", Value: previewCount}})
	}
	total, err := v.run(ctx, append(counted, bson.D{{Key: "$count", Value: "n"}}))
	if err != nil {
		return err
	}
	if len(total) == 1 {
		n := countOf(total[0], "n")
		out.SetOut(n)
		out.SetOutCapped(!whole && n >= previewCount)
	}
	return nil
}

// sent is a pipeline as a preview sends it, its first stages those of the sample.
func (v *previewer) sent(pipeline bson.A) bson.A {
	if len(pipeline) < v.cut {
		return slices.Clone(pipeline)
	}
	return append(slices.Clone(v.head), pipeline[v.cut:]...)
}

// cutOf is how many stages a sample is taken after: the $match stages a pipeline begins with, which an index serves
// and before which a sample could leave nothing, and a stage that must come first. sampled is false for a pipeline
// that begins with documents of its own.
func cutOf(pipeline bson.A) (cut int, sampled bool) {
	for i, stage := range pipeline {
		name := operatorOf(stage.(bson.RawValue))
		if i == 0 && slices.Contains(sources, name) {
			return 0, false
		}
		if name != "$match" && (i > 0 || !slices.Contains(leads, name)) {
			break
		}
		cut++
	}
	return cut, true
}

// draw is what a pipeline begins with in place of its first stages: the documents of a sample by their _id, the same
// ones for each stage, or where they cannot be read so, the stages and a cut.
func (v *previewer) draw(ctx context.Context, out *dbselectv1.PipelinePreview, p engine.PreviewParams, head bson.A) (bson.A, error) {
	size := bson.D{{Key: "$limit", Value: engine.PipelineSampleSize}}
	if p.Sample == dbselectv1.PipelineSample_PIPELINE_SAMPLE_RANDOM {
		size = bson.D{{Key: "$sample", Value: bson.D{{Key: "size", Value: engine.PipelineSampleSize}}}}
	}
	plain := append(slices.Clone(head), size)
	collection, _ := v.target.(string)
	// A stage that must come first adds fields of its own, and a collation of the pipeline's would not find an _id by
	// the collection's index.
	if len(head) > 0 && operatorOf(head[0].(bson.RawValue)) != "$match" || has(v.options, "collation") {
		return plain, nil
	}
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%x", v.database, collection, p.Sample, docOf(bson.D{{Key: "head", Value: head}, {Key: "let", Value: lookupD(v.options, "let")}}))
	kept, ok := v.d.drawnFor(key)
	if !ok || p.DrawAgain {
		info, err := v.d.infoOf(ctx, v.database, collection)
		if errors.Is(err, engine.ErrRelationNotFound) {
			out.SetRead(0)
			out.SetReadAll(true)
			return plain, nil
		}
		if err != nil {
			return nil, err
		}
		if info.Type != "collection" {
			return plain, nil
		}
		// One more than the sample holds tells a collection it takes whole.
		more := bson.D{{Key: "$limit", Value: engine.PipelineSampleSize + 1}}
		if p.Sample == dbselectv1.PipelineSample_PIPELINE_SAMPLE_RANDOM {
			more = bson.D{{Key: "$sample", Value: bson.D{{Key: "size", Value: engine.PipelineSampleSize + 1}}}}
		}
		docs, err := v.run(ctx, append(slices.Clone(head), more, bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 1}}}}))
		if err != nil {
			return nil, err
		}
		kept = drawn{key: key, at: time.Now(), all: len(docs) <= engine.PipelineSampleSize, ids: bson.A{}}
		for _, doc := range docs[:min(len(docs), engine.PipelineSampleSize)] {
			kept.ids = append(kept.ids, doc.Lookup("_id"))
		}
		v.d.keepDrawn(kept)
	}
	out.SetRead(uint32(len(kept.ids)))
	out.SetReadAll(kept.all)
	return bson.A{bson.D{{Key: "$match", Value: bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: kept.ids}}}}}}}, nil
}

func (d *DB) drawnFor(key string) (drawn, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.drawn, func(s drawn) bool { return s.key == key && time.Since(s.at) < drawnAge })
	if i < 0 {
		return drawn{}, false
	}
	return d.drawn[i], true
}

func (d *DB) keepDrawn(s drawn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.drawn = slices.DeleteFunc(d.drawn, func(old drawn) bool { return old.key == s.key })
	d.drawn = append(d.drawn, s)
	if len(d.drawn) > maxDrawn {
		d.drawn = d.drawn[1:]
	}
}

// command is a pipeline as it is sent, stopped by the server at the time limit.
func (v *previewer) command(pipeline bson.A) bson.D {
	cmd := bson.D{{Key: "aggregate", Value: v.target}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}
	return append(append(cmd, v.options...), bson.E{Key: "maxTimeMS", Value: engine.PipelinePreviewTime.Milliseconds()}, bson.E{Key: "comment", Value: v.comment})
}

func (v *previewer) run(ctx context.Context, pipeline bson.A) ([]bson.Raw, error) {
	cursor, err := v.d.consoles.Database(v.database).RunCommandCursor(ctx, v.command(pipeline))
	if err != nil {
		return nil, err
	}
	defer func() { _ = cursor.Close(context.Background()) }()
	var docs []bson.Raw
	for cursor.Next(ctx) {
		docs = append(docs, slices.Clone(cursor.Current))
	}
	return docs, cursor.Err()
}

// failing is the first stage a refused pipeline is refused with, -1 for a refusal before any. A stage the server
// cannot read is refused as it plans, and one that fails on a document as it runs.
func (v *previewer) failing(ctx context.Context, pipeline bson.A) int {
	explain := func(n int) error {
		cmd := bson.D{{Key: "aggregate", Value: v.target}, {Key: "pipeline", Value: pipeline[:n]}, {Key: "cursor", Value: bson.D{}}}
		return v.d.consoles.Database(v.database).RunCommand(ctx, bson.D{
			{Key: "explain", Value: append(cmd, v.options...)}, {Key: "verbosity", Value: "queryPlanner"},
			{Key: "maxTimeMS", Value: engine.PipelinePreviewTime.Milliseconds()}, {Key: "comment", Value: v.comment},
		}).Err()
	}
	for n := range len(pipeline) {
		if explain(n+1) != nil {
			return n
		}
	}
	for n := range len(pipeline) {
		// Each document's every field is worked out, which a count alone would pass over.
		if _, err := v.run(ctx, append(v.sent(pipeline[:n+1]), bson.D{{Key: "$limit", Value: engine.PipelineSampleSize}})); err != nil {
			return n
		}
	}
	return len(pipeline) - 1
}
