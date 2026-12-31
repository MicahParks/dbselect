package mongodb

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestPipelines runs on each of the suite's servers, one after the other, as TestServer does.
func TestPipelines(t *testing.T) {
	for _, name := range []string{env, shardedEnv, standaloneEnv} {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(name)
			if raw == "" {
				t.Skip(name + " is not set")
			}
			testPipelines(t, raw, name == env)
		})
	}
}

// names are the collections of the suite's database, and how many documents its source holds.
func names(t *testing.T, direct *mongo.Database) []string {
	t.Helper()
	list, err := direct.ListCollectionNames(t.Context(), bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	n, err := direct.Collection("suite_pipeline").CountDocuments(t.Context(), bson.D{{Key: "n", Value: bson.D{{Key: "$gte", Value: 0}}}})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(list)
	return append(list, strconv.FormatInt(n, 10))
}

func testPipelines(t *testing.T, raw string, waits bool) {
	direct := seed(t, raw)
	ctx := t.Context()
	for _, name := range []string{"suite_pipeline", "suite_pipeline_out"} {
		if err := direct.Collection(name).Drop(ctx); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { _ = direct.Collection("suite_pipeline").Drop(context.Background()) }()
	many := make([]any, 1500)
	for i := range many {
		many[i] = bson.D{{Key: "_id", Value: i}, {Key: "n", Value: i}, {Key: "third", Value: i % 3}, {Key: "text", Value: "a"}}
	}
	if _, err := direct.Collection("suite_pipeline").InsertMany(ctx, many); err != nil {
		t.Fatal(err)
	}
	opened := enginetest.OpenURL(t, Driver{}, raw)
	db := opened.(engine.PipelineEditor)
	const first, random, whole = dbselectv1.PipelineSample_PIPELINE_SAMPLE_FIRST, dbselectv1.PipelineSample_PIPELINE_SAMPLE_RANDOM, dbselectv1.PipelineSample_PIPELINE_SAMPLE_WHOLE
	preview := func(t *testing.T, p engine.PreviewParams) *dbselectv1.PipelinePreview {
		t.Helper()
		if !strings.Contains(p.SQL, "aggregate(") {
			p.SQL = "db.suite_pipeline.aggregate([" + p.SQL + "])"
		}
		out, err := db.PreviewPipeline(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	writes := map[string]struct {
		pipeline string
		// stage is the one that writes.
		stage int
	}{
		"$out alone":                    {pipeline: `{$out: "suite_pipeline_out"}`},
		"$merge alone":                  {pipeline: `{$merge: "suite_pipeline_out"}`},
		"$out last":                     {pipeline: `{$match: {}}, {$out: "suite_pipeline_out"}`, stage: 1},
		"$merge last":                   {pipeline: `{$match: {}}, {$merge: {into: "suite_pipeline_out"}}`, stage: 1},
		"$out over the source":          {pipeline: `{$limit: 1}, {$out: "suite_pipeline"}`, stage: 1},
		"$merge into the source":        {pipeline: `{$set: {n: -1}}, {$merge: "suite_pipeline"}`, stage: 1},
		"$out, then a $match":           {pipeline: `{$out: "suite_pipeline_out"}, {$match: {}}`},
		"$out in $facet":                {pipeline: `{$facet: {a: [{$match: {}}, {$out: "suite_pipeline_out"}]}}`},
		"$merge in $facet":              {pipeline: `{$facet: {a: [{$merge: "suite_pipeline_out"}]}}`},
		"$out in $lookup":               {pipeline: `{$lookup: {from: "suite_orders", pipeline: [{$out: "suite_pipeline_out"}], as: "o"}}`},
		"$merge in $lookup":             {pipeline: `{$lookup: {from: "suite_orders", pipeline: [{$merge: "suite_pipeline_out"}], as: "o"}}`},
		"$out in $unionWith":            {pipeline: `{$unionWith: {coll: "suite_orders", pipeline: [{$out: "suite_pipeline_out"}]}}`},
		"$merge in $unionWith":          {pipeline: `{$unionWith: {coll: "suite_orders", pipeline: [{$merge: "suite_pipeline_out"}]}}`},
		"quoted":                        {pipeline: `{'$out': 'suite_pipeline_out'}`},
		"escaped":                       {pipeline: `{"\u0024out": "suite_pipeline_out"}`},
		"escaped otherwise":             {pipeline: `{"\x24m\u0065rge": "suite_pipeline_out"}`},
		"behind comments":               {pipeline: "/* {$match: {}} */ {// $match\n $out /* : */ : /* {} */ \"suite_pipeline_out\"}"},
		"after a string of brackets":    {pipeline: `{$match: {a: "}, // ["}}, {$out: "suite_pipeline_out"}`, stage: 1},
		"after a stage turned off":      {pipeline: "\n// {$match: {}},\n{$out: \"suite_pipeline_out\"}", stage: 1},
		"escaped, in $facet's $lookup":  {pipeline: `{$facet: {a: [{$lookup: {from: "suite_orders", pipeline: [{'\u0024merge': "suite_pipeline_out"}], as: "o"}}]}}`},
		"beside another operator":       {pipeline: `{$match: {}, $out: "suite_pipeline_out"}`},
		"in the text of another option": {pipeline: `{$match: {}}], {comment: "a"}); db.suite_pipeline.aggregate([{$out: "suite_pipeline_out"}`},
	}
	before := names(t, direct)
	for name, tc := range writes {
		t.Run("no preview writes: "+name, func(t *testing.T) {
			sql := "db.suite_pipeline.aggregate([" + tc.pipeline + "])"
			for _, sample := range []dbselectv1.PipelineSample{first, whole} {
				for _, stage := range []int{tc.stage, tc.stage + 1} {
					cursor := strings.LastIndex(sql, "db.suite_pipeline.")
					got, err := db.PreviewPipeline(ctx, engine.PreviewParams{SQL: sql, Cursor: cursor, Stage: stage, Sample: sample, Count: true, DrawAgain: true})
					if err != nil {
						// The stage after the last.
						if !strings.Contains(err.Error(), "has no stage") {
							t.Error(err)
						}
						continue
					}
					if !got.GetWrites() || int(got.GetStage()) != tc.stage || len(got.GetDocuments()) > 0 {
						t.Errorf("stage %d: %v", stage, got)
					}
				}
			}
			if after := names(t, direct); !slices.Equal(after, before) {
				t.Errorf("the database holds %v, held %v", after, before)
			}
		})
	}

	t.Run("the server refuses a preview that writes, were one sent", func(t *testing.T) {
		d := base(t, opened)
		for name, tc := range writes {
			pl, refused := readPipeline("db.suite_pipeline.aggregate(["+tc.pipeline+"])", 1<<20)
			if refused != nil {
				t.Fatal(name, refused.fault)
			}
			var pipeline bson.A
			for _, e := range pl.entries {
				if !e.off {
					pipeline = append(pipeline, e.value)
				}
			}
			v := &previewer{d: d, database: suiteDB, target: "suite_pipeline", comment: "suite"}
			for _, end := range []bson.D{{{Key: "$limit", Value: 11}}, {{Key: "$count", Value: "n"}}} {
				if _, err := v.run(ctx, append(slices.Clone(pipeline), end)); err == nil {
					t.Errorf("%s ran", name)
				}
			}
		}
		if after := names(t, direct); !slices.Equal(after, before) {
			t.Errorf("the database holds %v, held %v", after, before)
		}
	})

	t.Run("a sample says it is one, and is the same documents for each stage", func(t *testing.T) {
		const pipeline = `{$match: {n: {$gte: 100}}}, {$group: {_id: "$third", n: {$sum: 1}}}, {$sort: {_id: 1}}, {$match: {_id: 5}}`
		got := preview(t, engine.PreviewParams{SQL: pipeline, Stage: 2, Sample: first})
		if got.GetRead() != engine.PipelineSampleSize || got.GetReadAll() || got.GetCut() != 1 || got.GetSampleSize() != engine.PipelineSampleSize || got.GetOut() != 3 || got.GetMore() {
			t.Errorf("a sample %v", got)
		}
		if docs := got.GetDocuments(); len(docs) != 3 || !strings.Contains(docs[0], "33") {
			t.Errorf("groups of the sample %v", docs)
		}
		if got := preview(t, engine.PreviewParams{SQL: pipeline, Stage: 3, Sample: first}); !got.HasOut() || got.GetOut() != 0 || len(got.GetDocuments()) != 0 {
			t.Errorf("nothing %v", got)
		}
		got = preview(t, engine.PreviewParams{SQL: pipeline, Stage: 0, Sample: first})
		if len(got.GetDocuments()) != previewDocs || !got.GetMore() || got.GetOut() != engine.PipelineSampleSize || got.GetOutCapped() {
			t.Errorf("more than are shown %v", got)
		}
		all := preview(t, engine.PreviewParams{SQL: `{$group: {_id: "$third", n: {$sum: 1}}}, {$sort: {_id: 1}}`, Stage: 1, Sample: whole})
		if all.GetSample() != whole || all.HasRead() || all.HasSampleSize() || !strings.Contains(all.GetDocuments()[0], "500") {
			t.Errorf("the whole %v", all)
		}
		few := preview(t, engine.PreviewParams{SQL: `{$match: {n: {$lt: 20}}}`, Sample: first})
		if few.GetRead() != 20 || !few.GetReadAll() || few.GetOut() != 20 {
			t.Errorf("every document there is %v", few)
		}
	})

	t.Run("a random sample is kept until another is asked for", func(t *testing.T) {
		p := engine.PreviewParams{SQL: `{$sort: {n: 1}}`, Sample: random}
		one, again := preview(t, p), preview(t, p)
		p.DrawAgain = true
		other := preview(t, p)
		if one.GetRead() != engine.PipelineSampleSize || !slices.Equal(one.GetDocuments(), again.GetDocuments()) || slices.Equal(one.GetDocuments(), other.GetDocuments()) {
			t.Errorf("samples\n%v\n%v\n%v", one, again, other)
		}
	})

	t.Run("the whole is counted only when it is asked for", func(t *testing.T) {
		p := engine.PreviewParams{SQL: `{$match: {}}`, Sample: whole}
		if got := preview(t, p); got.HasOut() || !got.GetMore() {
			t.Errorf("not asked %v", got)
		}
		p.Count = true
		if got := preview(t, p); got.GetOut() != 1500 || got.GetOutCapped() {
			t.Errorf("asked %v", got)
		}
	})

	t.Run("more comes out of a sample than is counted", func(t *testing.T) {
		got := preview(t, engine.PreviewParams{SQL: `{$set: {a: {$range: [0, 200]}}}, {$unwind: "$a"}`, Stage: 1, Sample: first})
		if got.GetOut() != previewCount || !got.GetOutCapped() {
			t.Errorf("got %v", got)
		}
	})

	t.Run("the stage that fails is named", func(t *testing.T) {
		tests := map[string]struct {
			pipeline string
			stage    int
			want     string
		}{
			"an operator there is not": {pipeline: `{$match: {}}, {$grup: {_id: 1}}, {$limit: 1}`, stage: 1, want: "$grup"},
			"an option it has not":     {pipeline: `{$match: {}}, {$sort: {n: 1}}, {$group: {_id: 1, n: 5}}, {$limit: 1}`, stage: 2, want: "accumulator"},
			"a document it fails on":   {pipeline: `{$match: {n: {$gte: 5}}}, {$sort: {n: 1}}, {$set: {a: {$divide: ["$n", "$text"]}}}, {$project: {a: 1}}`, stage: 2, want: "$divide"},
			"in the text":              {pipeline: `{$match: {}}, {$sort: {n: -}}, {$limit: 1}`, stage: 1, want: "a number"},
		}
		for name, tc := range tests {
			got := preview(t, engine.PreviewParams{SQL: tc.pipeline, Stage: strings.Count(tc.pipeline, "}, {"), Sample: first})
			if !got.HasStage() || int(got.GetStage()) != tc.stage || !strings.Contains(got.GetError().GetMessage(), tc.want) || len(got.GetDocuments()) != 0 {
				t.Errorf("%s: %v", name, got)
			}
			if tc.stage > 0 {
				if got := preview(t, engine.PreviewParams{SQL: tc.pipeline, Stage: tc.stage - 1, Sample: first}); got.HasError() || len(got.GetDocuments()) == 0 {
					t.Errorf("%s: the stage before it: %v", name, got)
				}
			}
		}
	})

	t.Run("sources that are no collection's documents", func(t *testing.T) {
		if got := preview(t, engine.PreviewParams{SQL: `db.aggregate([{$documents: [{a: 1}, {a: 2}]}, {$match: {a: 2}}])`, Stage: 1, Sample: first}); got.GetOut() != 1 || got.HasSampleSize() {
			t.Errorf("$documents %v", got)
		}
		if got := preview(t, engine.PreviewParams{SQL: `{$collStats: {count: {}}}`, Sample: first}); len(got.GetDocuments()) == 0 || got.HasSampleSize() {
			t.Errorf("$collStats %v", got)
		}
		if got := preview(t, engine.PreviewParams{SQL: `db.suite_view.aggregate([{$sort: {total: 1}}])`, Sample: first}); got.GetOut() != 3 || got.GetSampleSize() != engine.PipelineSampleSize || got.HasRead() {
			t.Errorf("a view %v", got)
		}
		if got := preview(t, engine.PreviewParams{SQL: `db.suite_none.aggregate([{$match: {}}])`, Sample: first}); got.HasError() || got.GetOut() != 0 || !got.GetReadAll() {
			t.Errorf("no collection %v", got)
		}
	})

	t.Run("its database and options are the statement's", func(t *testing.T) {
		if got := preview(t, engine.PreviewParams{SQL: `{$match: {}}`, Database: "suite_elsewhere", Sample: first}); got.GetOut() != 0 {
			t.Errorf("the console's database %v", got)
		}
		if got := preview(t, engine.PreviewParams{SQL: `db.getSiblingDB("dbselect").suite_pipeline.aggregate([{$match: {}}])`, Database: "suite_elsewhere", Sample: first}); got.GetOut() != engine.PipelineSampleSize {
			t.Errorf("the statement's database %v", got)
		}
		if got := preview(t, engine.PreviewParams{SQL: `db.suite_pipeline.aggregate([{$match: {$expr: {$eq: ["$n", "$$a"]}}}], {let: {a: 7}, explain: true})`, Sample: first}); got.GetOut() != 1 {
			t.Errorf("its variables %v", got)
		}
		if got := preview(t, engine.PreviewParams{SQL: `db.suite_pipeline.aggregate([{$match: {text: "A"}}, {$limit: 5}], {collation: {locale: "en", strength: 2}})`, Stage: 1, Sample: first}); got.GetOut() != 5 {
			t.Errorf("its collation %v", got)
		}
	})

	const asleep = `{$set: {a: {$function: {body: "function() { sleep(200); return 1 }", args: [], lang: "js"}}}}, {$sort: {a: 1, n: 1}}`
	t.Run("one that is stopped ends on the server", func(t *testing.T) {
		stopped, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		cancelled, cancel := context.WithCancel(ctx)
		context.AfterFunc(stopped, cancel)
		_, err := db.PreviewPipeline(cancelled, engine.PreviewParams{SQL: "db.suite_pipeline.aggregate([" + asleep + "])", Stage: 1, Sample: first})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("stopped with %v", err)
		}
		gone(t, opened, "sleep(200)")
	})

	if waits {
		t.Run("one that takes too long is stopped", func(t *testing.T) {
			start := time.Now()
			got := preview(t, engine.PreviewParams{SQL: asleep, Stage: 1, Sample: first})
			if took := time.Since(start); !got.GetTimedOut() || got.HasError() || took > engine.PipelinePreviewTime+3*time.Second {
				t.Errorf("after %s: %v", took, got)
			}
			gone(t, opened, "sleep(200)")
		})
	}

	t.Run("each stage the server knows is offered, or is known not to be", func(t *testing.T) {
		var status struct {
			Metrics struct {
				AggStageCounters map[string]any `bson:"aggStageCounters"`
			} `bson:"metrics"`
		}
		if err := direct.RunCommand(ctx, bson.D{{Key: "serverStatus", Value: 1}}).Decode(&status); err != nil {
			t.Fatal(err)
		}
		if len(status.Metrics.AggStageCounters) < 40 {
			t.Fatalf("the server names %d stages", len(status.Metrics.AggStageCounters))
		}
		offered := map[string]bool{}
		for _, op := range db.PipelineOperators() {
			offered[op.GetName()] = true
			if _, known := status.Metrics.AggStageCounters[op.GetName()]; !known {
				t.Errorf("%s is offered, and the server does not know it", op.GetName())
			}
		}
		for name := range status.Metrics.AggStageCounters {
			if !strings.HasPrefix(name, "$_") && !offered[name] && !slices.Contains(serverStages, name) {
				t.Errorf("%s is not offered", name)
			}
		}
	})

	if after := names(t, direct); !slices.Equal(after, before) {
		t.Errorf("the previews left %v, found %v", after, before)
	}
}

func base(t *testing.T, db engine.DB) *DB {
	t.Helper()
	switch d := db.(type) {
	case *DB:
		return d
	case *ReplicaSet:
		return d.DB
	}
	t.Fatalf("opened as %T", db)
	return nil
}
