package mongodb

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// errFilter is a filter whose bound is not a number or a date, or a condition that is not a filter document.
var errFilter = errors.New("the filter cannot be read")

// path is a field a query names as itself: one that holds no dot and begins with no $. Any other is reached by
// $getField in an expression.
func path(name string) bool {
	return !strings.Contains(name, ".") && !strings.HasPrefix(name, "$")
}

// fieldExpr is the field's value in an aggregation expression.
func fieldExpr(name string) any {
	if path(name) {
		return "$" + name
	}
	return bson.D{{Key: "$getField", Value: bson.D{{Key: "field", Value: bson.D{{Key: "$literal", Value: name}}}, {Key: "input", Value: "$$CURRENT"}}}}
}

// match is one condition on a field: by its own name where it is a path, else as an expression.
func match(name, op string, value any) bson.D {
	if path(name) {
		return bson.D{{Key: name, Value: bson.D{{Key: op, Value: value}}}}
	}
	exprOp := map[string]string{"$in": "$in", "$gte": "$gte", "$lte": "$lte", "$lt": "$lt", "$eq": "$eq"}[op]
	if exprOp == "$in" {
		return bson.D{{Key: "$expr", Value: bson.D{{Key: "$in", Value: bson.A{fieldExpr(name), value}}}}}
	}
	return bson.D{{Key: "$expr", Value: bson.D{{Key: exprOp, Value: bson.A{fieldExpr(name), value}}}}}
}

// filterOf is a browse's filter document: the column filters, each read by its field's sampled types, and the
// condition typed, a filter document in the console's language. It is nil where nothing filters.
func filterOf(s sample, filters []*dbselectv1.ColumnFilter, where string) (any, error) {
	var conds bson.A
	for _, f := range filters {
		name := f.GetColumn()
		types := s.types(name)
		switch {
		case f.HasContains():
			pattern := regexp.QuoteMeta(f.GetContains())
			if path(name) && len(types) > 0 && !slices.ContainsFunc(types, func(t string) bool { return t != tString && t != tNull }) {
				conds = append(conds, bson.D{{Key: name, Value: bson.D{{Key: "$regex", Value: pattern}, {Key: "$options", Value: "i"}}}})
				continue
			}
			conds = append(conds, bson.D{{Key: "$expr", Value: bson.D{{Key: "$regexMatch", Value: bson.D{
				{Key: "input", Value: bson.D{{Key: "$convert", Value: bson.D{
					{Key: "input", Value: fieldExpr(name)}, {Key: "to", Value: "string"}, {Key: "onError", Value: ""}, {Key: "onNull", Value: ""},
				}}}},
				{Key: "regex", Value: pattern},
				{Key: "options", Value: "i"},
			}}}}})
		case f.HasEquals():
			conds = append(conds, match(name, "$in", bson.A(candidates(f.GetEquals(), types))))
		case f.HasNumberRange():
			r := f.GetNumberRange()
			for _, bound := range []struct{ text, op string }{{r.GetMin(), "$gte"}, {r.GetMax(), "$lte"}} {
				if bound.text == "" {
					continue
				}
				n, err := number(bound.text)
				if err != nil {
					return nil, err
				}
				conds = append(conds, match(name, bound.op, n))
			}
		case f.HasDateRange():
			r := f.GetDateRange()
			if r.GetFrom() != "" {
				from, err := day(r.GetFrom())
				if err != nil {
					return nil, err
				}
				conds = append(conds, match(name, "$gte", from))
			}
			if r.GetTo() != "" {
				to, err := day(r.GetTo())
				if err != nil {
					return nil, err
				}
				conds = append(conds, match(name, "$lt", to.Time().AddDate(0, 0, 1)))
			}
		case f.HasIn():
			set := f.GetIn()
			var values bson.A
			for _, v := range set.GetValues() {
				values = append(values, candidates(v, types)...)
			}
			if set.GetIncludeNull() {
				values = append(values, nil)
			}
			if len(values) > 0 {
				conds = append(conds, match(name, "$in", values))
			}
		default:
			return nil, errors.New("a column filter needs a match")
		}
	}
	if strings.TrimSpace(where) != "" {
		doc, err := filterDocument(where)
		if err != nil {
			return nil, err
		}
		conds = append(conds, doc)
	}
	switch len(conds) {
	case 0:
		return nil, nil
	case 1:
		return conds[0], nil
	}
	return bson.D{{Key: "$and", Value: conds}}, nil
}

// filterDocument reads a condition typed on the rows toolbar: a filter document, its braces optional.
func filterDocument(where string) (bson.Raw, error) {
	text := strings.TrimSpace(where)
	if !strings.HasPrefix(text, "{") {
		text = "{" + text + "}"
	}
	p := &parser{runes: []rune(text)}
	v, err := p.value()
	if err == nil {
		err = p.end()
	}
	if err != nil {
		return nil, fmt.Errorf("%w: a condition is a filter document, such as {status: \"shipped\"}: %v", errFilter, err)
	}
	doc, err := toDocument(v)
	if err != nil || doc == nil {
		return nil, fmt.Errorf("%w: a condition is a filter document, such as {status: \"shipped\"}", errFilter)
	}
	return doc, nil
}

func number(text string) (any, error) {
	if n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil {
		return n, nil
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("%w: %q is not a number", errFilter, text)
}

func day(text string) (bson.DateTime, error) {
	d, ok := parseDate(text)
	if !ok {
		return 0, fmt.Errorf("%w: %q is not a date", errFilter, text)
	}
	t := d.Time().UTC()
	return bson.NewDateTimeFromTime(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)), nil
}

// sortOf is a browse's sort, then _id, so a page holds the same documents each time it is read; with none chosen,
// _id alone.
func sortOf(keys []*dbselectv1.SortKey, view bool) bson.D {
	sort := bson.D{}
	for _, k := range keys {
		dir := 1
		if k.GetDescending() {
			dir = -1
		}
		sort = append(sort, bson.E{Key: k.GetColumn(), Value: dir})
	}
	if !view && !slices.ContainsFunc(keys, func(k *dbselectv1.SortKey) bool { return k.GetColumn() == "_id" }) {
		sort = append(sort, bson.E{Key: "_id", Value: 1})
	}
	return sort
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	info, err := d.infoOf(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	s, err := d.fields(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	filter, err := filterOf(s, p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	filtered := filter != nil
	if !filtered {
		filter = bson.D{}
	}
	coll := d.client.Database(p.Schema).Collection(p.Name)
	opts := options.Find().SetLimit(int64(p.Limit)).SetSkip(int64(p.Offset))
	if sort := sortOf(p.Sort, info.view()); len(sort) > 0 {
		opts.SetSort(sort)
	}
	cursor, err := coll.Find(ctx, filter, opts)
	if err != nil {
		return nil, nil, err
	}
	var docs []bson.Raw
	for cursor.Next(ctx) {
		docs = append(docs, slices.Clone(cursor.Current))
	}
	if err := cursor.Err(); err != nil {
		_ = cursor.Close(ctx)
		return nil, nil, err
	}
	_ = cursor.Close(ctx)
	result := resultOf(s, docs)

	if !filtered && !info.view() {
		estimate, err := coll.EstimatedDocumentCount(ctx)
		if err != nil {
			return nil, nil, err
		}
		if uint64(estimate) > p.ExactCountThreshold {
			return result, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(estimate)), Exact: proto.Bool(false)}.Build(), nil
		}
	}
	n, err := coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	return result, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(n)), Exact: proto.Bool(true)}.Build(), nil
}

// resultOf is documents as rows: a column for each sampled field, then each field the documents hold that the
// sample did not see, and an absent cell where a document lacks one.
func resultOf(s sample, docs []bson.Raw) *dbselectv1.ResultSet {
	names := s.names()
	types := map[string]field{}
	for _, f := range s.fields {
		types[f.name] = f
	}
	page := fieldsOf(docs)
	for _, f := range page.fields {
		if _, ok := types[f.name]; !ok {
			names = append(names, f.name)
			types[f.name] = f
		}
	}
	columns := make([]*dbselectv1.ResultColumn, len(names))
	for i, name := range names {
		f := types[name]
		columns[i] = dbselectv1.ResultColumn_builder{
			Name:     proto.String(name),
			DataType: proto.String(f.dataType()),
			Category: f.category().Enum(),
		}.Build()
	}
	return dbselectv1.ResultSet_builder{Columns: columns, Rows: rowsOf(names, docs)}.Build()
}

func rowsOf(names []string, docs []bson.Raw) []*dbselectv1.Row {
	rows := make([]*dbselectv1.Row, len(docs))
	for i, doc := range docs {
		cells := make([]*dbselectv1.Cell, len(names))
		for j, name := range names {
			v, err := doc.LookupErr(name)
			if err != nil {
				cells[j] = absentCell
				continue
			}
			cells[j] = cellOf(v)
		}
		rows[i] = dbselectv1.Row_builder{Cells: cells}.Build()
	}
	return rows
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error) {
	s, err := d.fields(ctx, schema, name)
	if err != nil {
		return 0, err
	}
	filter, err := filterOf(s, filters, where)
	if err != nil {
		return 0, err
	}
	if filter == nil {
		filter = bson.D{}
	}
	n, err := d.client.Database(schema).Collection(name).CountDocuments(ctx, filter)
	return uint64(n), err
}

// DistinctValues groups by the field's value, so each is the text a browse shows for it; a document that lacks
// the field groups with null.
func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	cursor, err := d.client.Database(schema).Collection(name).Aggregate(ctx, bson.A{
		bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: fieldExpr(column)}, {Key: "n", Value: bson.D{{Key: "$sum", Value: 1}}}}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "n", Value: -1}, {Key: "_id", Value: 1}}}},
		bson.D{{Key: "$limit", Value: int64(limit) + 1}},
	})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = cursor.Close(ctx) }()
	var values []*dbselectv1.DistinctValue
	for cursor.Next(ctx) {
		values = append(values, dbselectv1.DistinctValue_builder{
			Value: cellOf(cursor.Current.Lookup("_id")),
			Count: proto.Uint64(countOf(cursor.Current, "n")),
		}.Build())
	}
	if err := cursor.Err(); err != nil {
		return nil, false, err
	}
	truncated := uint32(len(values)) > limit
	if truncated {
		values = values[:limit]
	}
	return values, truncated, nil
}
