package mongodb

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// errGone is a change of a document that is not there, or of two that share the text of a key.
var errGone = errors.New("the document the change finds")

// planned is an edit's command as a Statement carries it: its database and the command, as canonical Extended
// JSON, so Apply runs exactly what Plan made.
type planned struct {
	Database string   `bson:"db"`
	Command  bson.Raw `bson:"cmd"`
}

func statementOf(database string, cmd bson.D, display string) (engine.Statement, error) {
	raw, err := bson.MarshalExtJSON(bson.D{{Key: "db", Value: database}, {Key: "cmd", Value: cmd}}, true, false)
	if err != nil {
		return engine.Statement{}, err
	}
	return engine.Statement{SQL: string(raw), Display: display}, nil
}

func plannedOf(st engine.Statement) (planned, error) {
	var p planned
	err := bson.UnmarshalExtJSON([]byte(st.SQL), true, &p)
	return p, err
}

// Plan renders a collection's pending changes as the commands Apply runs: each document found by its _id, read
// first so that a field keeps its type and the key matches the one document it was read as.
func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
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
	ref := collectionRef(schema, d.info.Database, name)
	var keys []*dbselectv1.RowKey
	keys = append(keys, c.Deletes...)
	for _, u := range c.Updates {
		keys = append(keys, u.GetKey())
	}
	found, err := d.byKey(ctx, schema, name, s, keys)
	if err != nil {
		return nil, err
	}
	var stmts []engine.Statement
	for _, key := range c.Deletes {
		doc := found[keyText(key)]
		q := bson.D{{Key: "_id", Value: doc.Lookup("_id")}}
		st, err := statementOf(schema, bson.D{{Key: "delete", Value: name}, {Key: "deletes", Value: bson.A{bson.D{{Key: "q", Value: q}, {Key: "limit", Value: 1}}}}},
			ref+".deleteOne("+shell(rawOf(q))+")")
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, st)
	}
	for _, u := range c.Updates {
		if len(u.GetChanges()) == 0 {
			return nil, errors.New("an update needs at least one change")
		}
		doc := found[keyText(u.GetKey())]
		sets, unsets := bson.D{}, bson.D{}
		for _, change := range u.GetChanges() {
			column := change.GetColumn()
			if err := editable(column); err != nil {
				return nil, err
			}
			if change.GetValue().GetAbsent() {
				unsets = append(unsets, bson.E{Key: column, Value: ""})
				continue
			}
			types := s.types(column)
			if v, err := doc.LookupErr(column); err == nil {
				types = append([]string{typeOf(v)}, types...)
			}
			v, err := valueFor(column, change.GetValue(), types)
			if err != nil {
				return nil, err
			}
			sets = append(sets, bson.E{Key: column, Value: v})
		}
		update := bson.D{}
		if len(sets) > 0 {
			update = append(update, bson.E{Key: "$set", Value: sets})
		}
		if len(unsets) > 0 {
			update = append(update, bson.E{Key: "$unset", Value: unsets})
		}
		q := bson.D{{Key: "_id", Value: doc.Lookup("_id")}}
		st, err := statementOf(schema, bson.D{{Key: "update", Value: name}, {Key: "updates", Value: bson.A{bson.D{{Key: "q", Value: q}, {Key: "u", Value: update}}}}},
			ref+".updateOne("+shell(rawOf(q))+", "+shell(rawOf(update))+")")
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, st)
	}
	for _, row := range c.Inserts {
		doc := bson.D{}
		for _, change := range row.GetValues() {
			column := change.GetColumn()
			if change.GetValue().GetAbsent() {
				continue
			}
			if err := editable(column); err != nil && column != "_id" {
				return nil, err
			}
			v, err := valueFor(column, change.GetValue(), s.types(column))
			if err != nil {
				return nil, err
			}
			doc = append(doc, bson.E{Key: column, Value: v})
		}
		shown := shell(rawOf(doc))
		withID, _ := identified(docOf(doc))
		st, err := statementOf(schema, bson.D{{Key: "insert", Value: name}, {Key: "documents", Value: bson.A{withID}}}, ref+".insertOne("+shown+")")
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, st)
	}
	return stmts, nil
}

// editable refuses a field an edit cannot name: _id, a document's identity, and a name an update would read as a
// path or an operator.
func editable(column string) error {
	switch {
	case column == "_id":
		return fmt.Errorf("%w: a document's _id cannot be changed: insert one with the new _id and delete this one", errValue)
	case !path(column):
		return fmt.Errorf("%w: %s holds a dot or begins with $, which an update reads as a path: change it in the console", errValue, column)
	}
	return nil
}

func keyText(key *dbselectv1.RowKey) string {
	if len(key.GetCells()) == 0 {
		return ""
	}
	return key.GetCells()[0].GetText()
}

// byKey reads the documents the keys name, by every value each key's text reads as among _id's types, and keeps
// for each key the one document whose _id shows as that text: none, or two, refuses the change.
func (d *DB) byKey(ctx context.Context, schema, name string, s sample, keys []*dbselectv1.RowKey) (map[string]bson.Raw, error) {
	found := map[string]bson.Raw{}
	if len(keys) == 0 {
		return found, nil
	}
	ids := bson.A{}
	for _, key := range keys {
		if len(key.GetCells()) != 1 || key.GetCells()[0].GetIsNull() {
			return nil, engine.ErrNoRowKey
		}
		ids = append(ids, candidates(keyText(key), s.types("_id"))...)
	}
	cursor, err := d.client.Database(schema).Collection(name).Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}})
	if err != nil {
		return nil, err
	}
	var docs []bson.Raw
	if err := cursor.All(ctx, &docs); err != nil {
		return nil, err
	}
	matches := map[string]int{}
	for _, doc := range docs {
		text := textOf(doc.Lookup("_id"))
		matches[text]++
		found[text] = doc
	}
	for _, key := range keys {
		switch matches[keyText(key)] {
		case 1:
		case 0:
			return nil, fmt.Errorf("%w by _id %s is gone: reload the rows", errGone, keyText(key))
		default:
			return nil, fmt.Errorf("%w by _id %s is two documents whose _id differ in type: change them in the console", errGone, keyText(key))
		}
	}
	return found, nil
}

// apply runs one planned command, requiring it to change exactly one document.
func apply(ctx context.Context, client *mongo.Client, st engine.Statement) error {
	p, err := plannedOf(st)
	if err != nil {
		return err
	}
	reply, err := client.Database(p.Database).RunCommand(ctx, p.Command).Raw()
	if err != nil {
		return err
	}
	if err := replyRefusal(reply); err != nil {
		return err
	}
	if n := countOf(reply, "n"); n != 1 {
		return fmt.Errorf("%w: %s matched %d documents instead of one, so nothing was changed", errGone, st.Display, n)
	}
	return nil
}

// Apply runs a standalone server's one change: it holds no transaction for more.
func (d *DB) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) != 1 {
		return errors.New("MongoDB applies one change a request on a standalone server: it holds no transaction for more")
	}
	return apply(ctx, d.client, stmts[0])
}

// Apply runs the commands in one transaction, each changing one document, or none is kept.
func (r *ReplicaSet) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) == 0 {
		return errors.New("nothing to change")
	}
	session, err := r.client.StartSession()
	if err != nil {
		return err
	}
	defer session.EndSession(context.Background())
	_, err = session.WithTransaction(ctx, func(ctx context.Context) (any, error) {
		for _, st := range stmts {
			if err := apply(ctx, r.client, st); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}, options.Transaction())
	return err
}

// PlanDrop drops a collection or a view.
func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	st, err := statementOf(schema, bson.D{{Key: "drop", Value: name}}, collectionRef(schema, d.info.Database, name)+".drop()")
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

// ApplyDDL runs a drop, MongoDB's one schema change the app makes.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	for i, st := range stmts {
		p, err := plannedOf(st)
		if err != nil {
			return i, err
		}
		if _, err := d.runOne(ctx, p.Database, bsonD(p.Command)); err != nil {
			return i, err
		}
		d.mu.Lock()
		if name, ok := p.Command.Lookup("drop").StringValueOK(); ok {
			delete(d.sampled, sampleKey(p.Database, name))
		}
		d.mu.Unlock()
	}
	return len(stmts), nil
}

func bsonD(doc bson.Raw) bson.D {
	elems, _ := doc.Elements()
	d := make(bson.D, len(elems))
	for i, e := range elems {
		d[i] = bson.E{Key: e.Key(), Value: e.Value()}
	}
	return d
}
