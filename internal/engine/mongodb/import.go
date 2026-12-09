package mongodb

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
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
	inserted   []any
	rows       uint64
	ended      bool
}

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
	return &importing{d: d, database: schema, collection: name, columns: columns, types: types}, nil
}

func (im *importing) Insert(ctx context.Context, rows []*dbselectv1.Row) error {
	if im.ended {
		return engine.ErrImportEnded
	}
	first := im.rows + 1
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
	reply, err := im.d.client.Database(im.database).RunCommand(ctx, bson.D{
		{Key: "insert", Value: im.collection}, {Key: "documents", Value: documents}, {Key: "ordered", Value: true},
	}).Raw()
	if err == nil {
		err = replyRefusal(reply)
	}
	if err != nil {
		if index, ok := refusedAt(err); ok && index < len(ids) {
			im.inserted = append(im.inserted, ids[:index]...)
			im.Rollback()
			return &engine.RowError{Row: first + uint64(index), Err: err}
		}
		im.inserted = append(im.inserted, ids...)
		im.Rollback()
		return err
	}
	im.inserted = append(im.inserted, ids...)
	im.rows += uint64(len(rows))
	return nil
}

// refusedAt is the place among a write's documents of the one the server refused.
func refusedAt(err error) (int, bool) {
	var we mongo.WriteException
	if errors.As(err, &we) && len(we.WriteErrors) > 0 {
		return we.WriteErrors[0].Index, true
	}
	var re *replyError
	if errors.As(err, &re) {
		return re.index, true
	}
	return 0, false
}

// Commit ends the import: its documents are in already.
func (im *importing) Commit(context.Context) error {
	if im.ended {
		return engine.ErrImportEnded
	}
	im.ended = true
	return nil
}

// Rollback deletes every document the import inserted.
func (im *importing) Rollback() {
	if im.ended {
		return
	}
	im.ended = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	coll := im.d.client.Database(im.database).Collection(im.collection)
	for len(im.inserted) > 0 {
		n := min(len(im.inserted), 1000)
		_, _ = coll.DeleteMany(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: bson.A(im.inserted[:n])}}}})
		im.inserted = im.inserted[n:]
	}
}
