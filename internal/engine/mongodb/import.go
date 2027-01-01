package mongodb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// answerWait is how long an insert already sent is waited for once its request has ended: without the server's
	// answer, no one can tell its documents from those that were there before.
	answerWait = 30 * time.Second
	// takeBackWait bounds one command of a rollback, and takeBackBatch its documents.
	takeBackWait  = 30 * time.Second
	takeBackBatch = 1000
)

// importing inserts a file's rows as documents as each part arrives, each given its _id here so that a refusal,
// or a rollback, deletes every document the import inserted: MongoDB's transaction ends in a minute, which a large
// file outlasts.
type importing struct {
	d          *DB
	database   string
	collection string
	columns    []string
	types      [][]string
	// shared is a collection that can hold two documents of one _id, and a file that gives its own: the server refuses
	// no second one, and a rollback would delete both.
	shared bool
	// inserted are the _ids of the file's first rows, each of which the server said it inserted: a rollback deletes
	// these and no other.
	inserted []any
	// unanswered is how many rows after those were sent in a command whose answer never came.
	unanswered int
	left       engine.RowRange
	ended      bool
}

var _ engine.Leaver = (*importing)(nil)

func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	if len(columns) == 0 {
		return nil, engine.ErrNoImportColumns
	}
	info, err := d.infoOf(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	if info.view() {
		return nil, engine.ErrNoRowKey
	}
	s, err := d.fields(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	types := make([][]string, len(columns))
	for i, column := range columns {
		if column != "_id" {
			if err := editable(column); err != nil {
				return nil, err
			}
		}
		types[i] = s.types(column)
	}
	shared := (d.sharded || info.Type == "timeseries") && slices.Contains(columns, "_id")
	return &importing{d: d, database: schema, collection: name, columns: columns, types: types, shared: shared}, nil
}

func (im *importing) Insert(ctx context.Context, rows []*dbselectv1.Row) error {
	if im.ended {
		return engine.ErrImportEnded
	}
	first := uint64(len(im.inserted)) + 1
	if err := engine.ImportWidth(rows, len(im.columns), first); err != nil {
		im.Rollback()
		return err
	}
	documents := bson.A{}
	ids := make([]any, 0, len(rows))
	for i, row := range rows {
		doc := bson.D{}
		for j, cell := range row.GetCells() {
			v, err := valueFor(im.columns[j], cell, im.types[j])
			if err != nil {
				im.Rollback()
				return &engine.RowError{Row: first + uint64(i), Err: err}
			}
			doc = append(doc, bson.E{Key: im.columns[j], Value: v})
		}
		withID, id := identified(docOf(doc))
		documents = append(documents, withID)
		ids = append(ids, id)
	}
	if err := im.unclaimed(ctx, ids, first); err != nil {
		im.Rollback()
		return err
	}
	if err := ctx.Err(); err != nil {
		im.Rollback()
		return err
	}
	sent, cancel := engine.Outlive(ctx, answerWait)
	defer cancel()
	reply, err := im.run(sent, bson.D{
		{Key: "insert", Value: im.collection}, {Key: "documents", Value: documents}, {Key: "ordered", Value: true},
	})
	if err == nil {
		err = replyRefusal(reply)
	}
	if err == nil {
		im.inserted = append(im.inserted, ids...)
		return nil
	}
	index, refused := refusedAt(err)
	switch {
	case refused && index >= 0 && index < len(ids):
		// An ordered insert stops at the document it refuses, so those before it are in.
		im.inserted = append(im.inserted, ids[:index]...)
		err = &engine.RowError{Row: first + uint64(index), Err: err}
	case refused:
		im.inserted = append(im.inserted, ids...)
	case !unsent(err):
		im.unanswered = len(ids)
	}
	im.Rollback()
	return err
}

func (im *importing) run(ctx context.Context, command bson.D) (bson.Raw, error) {
	return im.d.client.Database(im.database).RunCommand(ctx, command).Raw()
}

// unclaimed refuses a row whose _id a document has already, where the server itself would take a second one.
func (im *importing) unclaimed(ctx context.Context, ids []any, first uint64) error {
	if !im.shared {
		return nil
	}
	var taken struct {
		ID bson.RawValue `bson:"_id"`
	}
	err := im.d.client.Database(im.database).Collection(im.collection).FindOne(ctx,
		bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: bson.A(ids)}}}},
		options.FindOne().SetProjection(bson.D{{Key: "_id", Value: 1}})).Decode(&taken)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return err
	}
	text := textOf(taken.ID)
	at := slices.IndexFunc(ids, func(id any) bool {
		own, ok := id.(bson.RawValue)
		return ok && textOf(own) == text
	})
	return &engine.RowError{Row: first + uint64(max(0, at)), Err: fmt.Errorf("a document has the _id %s already", text)}
}

// refusedAt is the place among a write's documents of the one the server refused, or -1 where it inserted them all
// and could not meet the write concern.
func refusedAt(err error) (int, bool) {
	var we mongo.WriteException
	if errors.As(err, &we) {
		if len(we.WriteErrors) > 0 {
			return we.WriteErrors[0].Index, true
		}
		return -1, we.WriteConcernError != nil
	}
	var re *replyError
	if errors.As(err, &re) {
		return re.index, true
	}
	return 0, false
}

// unauthorized is the code of a command the login may not run, which the server refuses before it runs.
const unauthorized = 13

// unsent is whether an error says that the command changed nothing: no server was found to send it to, or the login
// may not run it. Any other error but a refusal can follow an insert of some of the documents.
func unsent(err error) bool {
	var none topology.ServerSelectionError
	var refused mongo.CommandError
	return errors.As(err, &none) || errors.As(err, &refused) && refused.Code == unauthorized
}

// Commit ends the import: its documents are in already.
func (im *importing) Commit(context.Context) error {
	if im.ended {
		return engine.ErrImportEnded
	}
	im.ended = true
	return nil
}

// Rollback deletes the documents the server said the import inserted.
func (im *importing) Rollback() {
	if im.ended {
		return
	}
	im.ended = true
	rows, deleted := len(im.inserted)+im.unanswered, 0
	for deleted < len(im.inserted) {
		ids := im.inserted[deleted:min(len(im.inserted), deleted+takeBackBatch)]
		if err := im.takeBack(ids); err != nil {
			break
		}
		deleted += len(ids)
	}
	if deleted < rows {
		im.left = engine.RowRange{First: uint64(deleted) + 1, Last: uint64(rows)}
	}
	im.inserted = nil
}

func (im *importing) takeBack(ids []any) error {
	ctx, cancel := context.WithTimeout(context.Background(), takeBackWait)
	defer cancel()
	reply, err := im.run(ctx, bson.D{
		{Key: "delete", Value: im.collection},
		{Key: "deletes", Value: bson.A{bson.D{
			{Key: "q", Value: bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: bson.A(ids)}}}}},
			{Key: "limit", Value: 0},
		}}},
	})
	if err != nil {
		return err
	}
	return replyRefusal(reply)
}

func (im *importing) Left() engine.RowRange {
	return im.left
}
