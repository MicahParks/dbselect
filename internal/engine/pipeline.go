package engine

import (
	"context"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	// PipelineSampleSize is how many documents of its source a sampled preview reads.
	PipelineSampleSize = 1000
	// PipelinePreviewTime bounds one stage's preview.
	PipelinePreviewTime = 10 * time.Second
)

// PipelineEditor is an engine whose aggregate pipelines a query tab shows as stages: MongoDB. The text is the truth:
// a reading holds places in it, and an edit is its own text changed.
type PipelineEditor interface {
	// ReadPipeline reads the statement at cursor, a character of sql, and finds every aggregate sql holds. It asks
	// the database nothing.
	ReadPipeline(sql string, cursor int) (*dbselectv1.Pipeline, []*dbselectv1.PipelinePlace)
	// EditPipeline is sql with one change made to the pipeline at cursor.
	EditPipeline(sql string, cursor int, edit *dbselectv1.PipelineEdit) (string, error)
	// PreviewPipeline reads some of the documents that come out of a stage. It sends no stage that writes.
	PreviewPipeline(ctx context.Context, p PreviewParams) (*dbselectv1.PipelinePreview, error)
	PipelineOperators() []*dbselectv1.PipelineOperator
}

type PreviewParams struct {
	SQL    string
	Cursor int
	// Database is the query tab's current one, empty where it has not run anything.
	Database string
	Stage    int
	Sample   dbselectv1.PipelineSample
	// DrawAgain takes a new sample in place of the one kept.
	DrawAgain bool
	// Count reads the whole collection to its end to count what comes out.
	Count bool
}

// Placed is a console whose current database a statement may change, as MongoDB's use does.
type Placed interface{ CurrentDatabase() string }
