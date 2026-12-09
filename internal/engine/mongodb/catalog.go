package mongodb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	// sampleSize is how many documents a collection's fields are read from, by $sample.
	sampleSize = 200
	// sampleAge is how long a sample stands for its collection's fields, for a browse, a filter, or an edit.
	sampleAge = time.Minute
)

// systemDatabases are MongoDB's own: the catalog shows them with the system's schemas.
var systemDatabases = []string{"admin", "config", "local"}

// field is one top-level field of a collection's sampled documents: how many held it, and each of its types'
// counts, the most common first.
type field struct {
	name  string
	held  int
	types []typeCount
}

type typeCount struct {
	name  string
	count int
}

// typeNames are the field's types, the most common first, null among them.
func (f field) typeNames() []string {
	names := make([]string, len(f.types))
	for i, t := range f.types {
		names[i] = t.name
	}
	return names
}

// dataType is the field's types as the Structure tab shows them: long | string.
func (f field) dataType() string {
	var names []string
	for _, t := range f.types {
		if t.name != tNull {
			names = append(names, t.name)
		}
	}
	if len(names) == 0 {
		return tNull
	}
	return strings.Join(names, " | ")
}

func (f field) category() dbselectv1.TypeCategory {
	for _, t := range f.types {
		if t.name != tNull {
			return categoryOf(t.name)
		}
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_UNSPECIFIED
}

// sample is a collection's fields as its sampled documents hold them, _id first and the rest in the order they
// were first seen.
type sample struct {
	fields []field
	docs   int
	at     time.Time
}

func (s sample) field(name string) (field, bool) {
	for _, f := range s.fields {
		if f.name == name {
			return f, true
		}
	}
	return field{}, false
}

func (s sample) names() []string {
	names := make([]string, len(s.fields))
	for i, f := range s.fields {
		names[i] = f.name
	}
	return names
}

// types are a field's sampled types, none for one the sample did not see.
func (s sample) types(name string) []string {
	f, _ := s.field(name)
	return f.typeNames()
}

// fieldsOf reads the top-level fields of docs.
func fieldsOf(docs []bson.Raw) sample {
	var fields []*field
	index := map[string]*field{}
	for _, doc := range docs {
		elems, err := doc.Elements()
		if err != nil {
			continue
		}
		for _, e := range elems {
			f := index[e.Key()]
			if f == nil {
				f = &field{name: e.Key()}
				index[e.Key()] = f
				if e.Key() == "_id" {
					fields = append([]*field{f}, fields...)
				} else {
					fields = append(fields, f)
				}
			}
			f.held++
			t := typeOf(e.Value())
			if i := slices.IndexFunc(f.types, func(c typeCount) bool { return c.name == t }); i >= 0 {
				f.types[i].count++
			} else {
				f.types = append(f.types, typeCount{name: t, count: 1})
			}
		}
	}
	out := sample{docs: len(docs), at: time.Now()}
	for _, f := range fields {
		slices.SortStableFunc(f.types, func(a, b typeCount) int { return b.count - a.count })
		out.fields = append(out.fields, *f)
	}
	return out
}

func sampleKey(database, collection string) string {
	return database + "\x00" + collection
}

// fields samples a collection, or takes a sample younger than sampleAge.
func (d *DB) fields(ctx context.Context, database, collection string) (sample, error) {
	d.mu.Lock()
	s, ok := d.sampled[sampleKey(database, collection)]
	d.mu.Unlock()
	if ok && time.Since(s.at) < sampleAge {
		return s, nil
	}
	return d.resample(ctx, database, collection)
}

func (d *DB) resample(ctx context.Context, database, collection string) (sample, error) {
	cursor, err := d.client.Database(database).Collection(collection).Aggregate(ctx, bson.A{bson.D{{Key: "$sample", Value: bson.D{{Key: "size", Value: sampleSize}}}}})
	if err != nil {
		return sample{}, err
	}
	defer func() { _ = cursor.Close(ctx) }()
	var docs []bson.Raw
	for cursor.Next(ctx) {
		docs = append(docs, slices.Clone(cursor.Current))
	}
	if err := cursor.Err(); err != nil {
		return sample{}, err
	}
	// $sample's order is random: by _id, the fields come in the order the oldest documents hold them.
	slices.SortStableFunc(docs, func(a, b bson.Raw) int { return strings.Compare(textOf(a.Lookup("_id")), textOf(b.Lookup("_id"))) })
	s := fieldsOf(docs)
	d.mu.Lock()
	d.sampled[sampleKey(database, collection)] = s
	d.mu.Unlock()
	return s, nil
}

// collectionInfo is listCollections' entry for one collection or view.
type collectionInfo struct {
	Name    string   `bson:"name"`
	Type    string   `bson:"type"`
	Options bson.Raw `bson:"options"`
}

func (c collectionInfo) view() bool {
	return c.Type == "view"
}

// databases are the databases the login may see: listDatabases names those it holds privileges on where it may
// not list them all. The connection's database is always one, though nothing is written to it yet.
func (d *DB) databases(ctx context.Context) ([]mongo.DatabaseSpecification, error) {
	result, err := d.client.ListDatabases(ctx, bson.D{}, options.ListDatabases().SetAuthorizedDatabases(true))
	if err != nil {
		return nil, err
	}
	specs := result.Databases
	if !slices.ContainsFunc(specs, func(s mongo.DatabaseSpecification) bool { return s.Name == d.info.Database }) {
		specs = append(specs, mongo.DatabaseSpecification{Name: d.info.Database, Empty: true})
	}
	slices.SortFunc(specs, func(a, b mongo.DatabaseSpecification) int { return strings.Compare(a.Name, b.Name) })
	return specs, nil
}

// collections lists a database's collections and views; a login that may not list them all sees those it holds
// privileges on, by name alone.
func (d *DB) collections(ctx context.Context, database string, filter bson.D) ([]collectionInfo, error) {
	db := d.client.Database(database)
	cursor, err := db.ListCollections(ctx, filter)
	var ce mongo.CommandError
	if errors.As(err, &ce) && ce.HasErrorCode(13) {
		cursor, err = db.ListCollections(ctx, filter, options.ListCollections().SetNameOnly(true).SetAuthorizedCollections(true))
	}
	if err != nil {
		return nil, err
	}
	var infos []collectionInfo
	if err := cursor.All(ctx, &infos); err != nil {
		return nil, err
	}
	slices.SortFunc(infos, func(a, b collectionInfo) int { return strings.Compare(a.Name, b.Name) })
	return infos, nil
}

func systemCollection(name string) bool {
	return strings.HasPrefix(name, "system.")
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	specs, err := d.databases(ctx)
	if err != nil {
		return nil, err
	}
	var schemas []*dbselectv1.Schema
	for _, spec := range specs {
		system := slices.Contains(systemDatabases, spec.Name)
		if system && !includeSystem {
			continue
		}
		infos, err := d.collections(ctx, spec.Name, bson.D{})
		if err != nil {
			return nil, fmt.Errorf("failed to list %s's collections: %w", spec.Name, err)
		}
		var relations []*dbselectv1.Relation
		for _, info := range infos {
			if systemCollection(info.Name) && !includeSystem {
				continue
			}
			relations = append(relations, dbselectv1.Relation_builder{
				Name:          proto.String(info.Name),
				Kind:          kindOf(info).Enum(),
				EstimatedRows: proto.Float64(-1),
				Columns:       d.knownFields(spec.Name, info),
			}.Build())
		}
		schemas = append(schemas, dbselectv1.Schema_builder{
			Name:      proto.String(spec.Name),
			System:    proto.Bool(system),
			Relations: relations,
		}.Build())
	}
	return schemas, nil
}

func kindOf(info collectionInfo) dbselectv1.RelationKind {
	if info.view() {
		return dbselectv1.RelationKind_RELATION_KIND_VIEW
	}
	return dbselectv1.RelationKind_RELATION_KIND_TABLE
}

// knownFields are a collection's fields for completion without reading a document: a sample already taken, else
// its validator's $jsonSchema properties.
func (d *DB) knownFields(database string, info collectionInfo) []string {
	d.mu.Lock()
	s, ok := d.sampled[sampleKey(database, info.Name)]
	d.mu.Unlock()
	if ok {
		return s.names()
	}
	properties, ok := info.Options.Lookup("validator", "$jsonSchema", "properties").DocumentOK()
	if !ok {
		return nil
	}
	elems, _ := properties.Elements()
	names := make([]string, len(elems))
	for i, e := range elems {
		names[i] = e.Key()
	}
	return names
}

func (d *DB) infoOf(ctx context.Context, database, name string) (collectionInfo, error) {
	infos, err := d.collections(ctx, database, bson.D{{Key: "name", Value: name}})
	if err != nil {
		return collectionInfo{}, err
	}
	if len(infos) == 0 {
		return collectionInfo{}, engine.ErrRelationNotFound
	}
	return infos[0], nil
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	info, err := d.infoOf(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	s, err := d.resample(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r := dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(name),
		Kind:          kindOf(info).Enum(),
		EstimatedRows: proto.Float64(-1),
		Columns:       columnsOf(s),
	}
	if info.view() {
		r.RowEdits = dbselectv1.RowEdits_ROW_EDITS_NONE.Enum()
		r.Definition = proto.String(viewDefinition(schema, d.info.Database, info))
		return r.Build(), nil
	}
	r.PrimaryKey = []string{"_id"}
	r.RowKey = []string{"_id"}
	r.RowEdits = dbselectv1.RowEdits_ROW_EDITS_ALL.Enum()
	indexes, err := d.indexes(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r.Indexes = indexes
	if validator, ok := info.Options.Lookup("validator").DocumentOK(); ok {
		r.Constraints = []*dbselectv1.Constraint{dbselectv1.Constraint_builder{
			Name:       proto.String("validator"),
			Kind:       dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
			Definition: proto.String(shellDoc(validator)),
		}.Build()}
	}
	if stats, ok := d.stats(ctx, schema, name); ok {
		r.SizeBytes = proto.Uint64(stats.StorageSize)
		r.TotalSizeBytes = proto.Uint64(stats.TotalSize)
		r.EstimatedRows = proto.Float64(float64(stats.Count))
	}
	r.Definition = proto.String(collectionDefinition(schema, d.info.Database, info, indexes))
	return r.Build(), nil
}

// columnsOf are a sample's fields as columns, each held by every sampled document or nullable, with its types.
func columnsOf(s sample) []*dbselectv1.ColumnDetails {
	columns := make([]*dbselectv1.ColumnDetails, len(s.fields))
	for i, f := range s.fields {
		nullable := f.held < s.docs || slices.ContainsFunc(f.types, func(t typeCount) bool { return t.name == tNull })
		c := dbselectv1.ColumnDetails_builder{
			Name:       proto.String(f.name),
			Ordinal:    proto.Uint32(uint32(i + 1)),
			DataType:   proto.String(f.dataType()),
			Category:   f.category().Enum(),
			Nullable:   proto.Bool(nullable),
			PrimaryKey: proto.Bool(f.name == "_id"),
		}
		if f.held < s.docs {
			c.Comment = proto.String(fmt.Sprintf("in %d of %d documents sampled", f.held, s.docs))
		}
		// A new document left without one is given an ObjectId, as mongosh gives it (identified).
		if f.name == "_id" {
			c.DefaultValue = proto.String("ObjectId()")
		}
		columns[i] = c.Build()
	}
	return columns
}

type collStats struct {
	StorageSize uint64
	TotalSize   uint64
	Count       uint64
}

// stats are a collection's sizes and its count, from $collStats; nothing where the login may not read them.
func (d *DB) stats(ctx context.Context, database, name string) (collStats, bool) {
	cursor, err := d.client.Database(database).Collection(name).Aggregate(ctx, bson.A{
		bson.D{{Key: "$collStats", Value: bson.D{{Key: "storageStats", Value: bson.D{}}}}},
	})
	if err != nil {
		return collStats{}, false
	}
	defer func() { _ = cursor.Close(ctx) }()
	var out collStats
	for cursor.Next(ctx) {
		st, _ := cursor.Current.Lookup("storageStats").DocumentOK()
		out.StorageSize += countOf(st, "storageSize")
		out.TotalSize += countOf(st, "totalSize")
		out.Count += countOf(st, "count")
	}
	return out, cursor.Err() == nil
}

func (d *DB) indexes(ctx context.Context, database, name string) ([]*dbselectv1.Index, error) {
	cursor, err := d.client.Database(database).Collection(name).Indexes().List(ctx)
	if err != nil {
		return nil, err
	}
	var specs []bson.Raw
	if err := cursor.All(ctx, &specs); err != nil {
		return nil, err
	}
	indexes := make([]*dbselectv1.Index, len(specs))
	for i, spec := range specs {
		indexName, _ := spec.Lookup("name").StringValueOK()
		key, _ := spec.Lookup("key").DocumentOK()
		elems, _ := key.Elements()
		columns := make([]string, len(elems))
		method := ""
		for j, e := range elems {
			columns[j] = e.Key()
			if kind, ok := e.Value().StringValueOK(); ok {
				method = kind
			}
		}
		unique, _ := spec.Lookup("unique").BooleanOK()
		indexes[i] = dbselectv1.Index_builder{
			Name:       proto.String(indexName),
			Definition: proto.String(indexDefinition(database, d.info.Database, name, spec)),
			Unique:     proto.Bool(unique || indexName == "_id_"),
			Primary:    proto.Bool(indexName == "_id_"),
			Method:     proto.String(method),
			Columns:    columns,
		}.Build()
	}
	return indexes, nil
}

// indexDefinition is the createIndex that makes an index, its options but its key and version.
func indexDefinition(database, defaultDB, collection string, spec bson.Raw) string {
	key, _ := spec.Lookup("key").DocumentOK()
	opts := bson.D{}
	elems, _ := spec.Elements()
	for _, e := range elems {
		if e.Key() != "key" && e.Key() != "v" && e.Key() != "ns" {
			opts = append(opts, bson.E{Key: e.Key(), Value: e.Value()})
		}
	}
	return collectionRef(database, defaultDB, collection) + ".createIndex(" + shellDoc(key) + ", " + shell(rawOf(opts)) + ")"
}

// collectionDefinition is the createCollection that makes a collection, with its options, and each index beside
// _id's.
func collectionDefinition(database, defaultDB string, info collectionInfo, indexes []*dbselectv1.Index) string {
	db := "db"
	if database != defaultDB {
		db = "db.getSiblingDB(" + jsonString(database) + ")"
	}
	lines := []string{db + ".createCollection(" + jsonString(info.Name)}
	if elems, _ := info.Options.Elements(); len(elems) > 0 {
		lines[0] += ", " + shellDoc(info.Options)
	}
	lines[0] += ")"
	for _, index := range indexes {
		if !index.GetPrimary() {
			lines = append(lines, index.GetDefinition())
		}
	}
	return strings.Join(lines, ";\n")
}

func viewDefinition(database, defaultDB string, info collectionInfo) string {
	db := "db"
	if database != defaultDB {
		db = "db.getSiblingDB(" + jsonString(database) + ")"
	}
	source, _ := info.Options.Lookup("viewOn").StringValueOK()
	pipeline := info.Options.Lookup("pipeline")
	if pipeline.Type == 0 {
		pipeline = rawOf(bson.A{})
	}
	return db + ".createView(" + jsonString(info.Name) + ", " + jsonString(source) + ", " + shell(pipeline) + ")"
}

// rawOf is a value as BSON, for shell to show: a document, an array, or a scalar.
func rawOf(v any) bson.RawValue {
	doc, err := bson.Marshal(bson.D{{Key: "v", Value: v}})
	if err != nil {
		return bson.RawValue{Type: bson.TypeNull}
	}
	return bson.Raw(doc).Lookup("v")
}

func (d *DB) Databases(ctx context.Context) ([]*dbselectv1.Database, error) {
	specs, err := d.databases(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*dbselectv1.Database, len(specs))
	for i, spec := range specs {
		out[i] = dbselectv1.Database_builder{
			Name:             proto.String(spec.Name),
			SizeBytes:        proto.Uint64(uint64(max(spec.SizeOnDisk, 0))),
			Current:          proto.Bool(spec.Name == d.info.Database),
			AllowConnections: proto.Bool(true),
		}.Build()
	}
	return out, nil
}

// Clone opens another database on the same server and login, as the console's starting database.
func (d *DB) Clone(ctx context.Context, database string) (engine.DB, error) {
	p := d.params
	if p.URL != "" {
		t, err := targetOf(p)
		if err != nil {
			return nil, err
		}
		t.database = database
		return d.reopen(ctx, t)
	}
	p.Database = database
	t, err := targetOf(p)
	if err != nil {
		return nil, err
	}
	return d.reopen(ctx, t)
}

func (d *DB) reopen(ctx context.Context, t target) (engine.DB, error) {
	var tunnel *sshtunnel.Tunnel
	if d.params.SSH != nil {
		var err error
		if tunnel, err = d.tunnels.Acquire(ctx, *d.params.SSH); err != nil {
			return nil, err
		}
		t.options.SetDialer(tunnel)
	}
	db, err := open(ctx, t, d.params, tunnel, d.tunnels)
	if err != nil {
		tunnel.Close()
		return nil, err
	}
	return db, nil
}
