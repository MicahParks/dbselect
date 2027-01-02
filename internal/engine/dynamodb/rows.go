package dynamodb

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// maxEvaluated is the most items one request evaluates where a filter may keep few of them.
	maxEvaluated = 1000
	// distinctSample is how many items DistinctValues reads.
	distinctSample = 10000
)

// query is a statement and its parameters, as ExecuteStatement takes them.
type query struct {
	statement string
	params    []types.AttributeValue
	// filtered is a statement whose WHERE may keep fewer items than a request evaluates.
	filtered bool
	// ordered is a statement whose ORDER BY a request evaluates maxEvaluated items for: DynamoDB Local orders
	// only the items one request evaluates, so fewer would sort a page's alone.
	ordered bool
}

// hash names a statement and its parameters, so a page token is taken back only by the browse that made it.
func (s query) hash() string {
	h := sha256.New()
	h.Write([]byte(s.statement))
	for _, p := range s.params {
		h.Write(wire(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// predicate renders column filters and a raw condition as PartiQL's WHERE and its typed parameters, each value
// read as its column's kinds. A contains filter is DynamoDB's contains, which minds case.
func (t *table) predicate(filters []*dbselectv1.ColumnFilter, raw string) (string, []types.AttributeValue, error) {
	var conds []string
	var params []types.AttributeValue
	bind := func(v types.AttributeValue) string {
		params = append(params, v)
		return "?"
	}
	typed := func(column, text string) (string, error) {
		v, err := valueOf(t.kindsOf(column), dbselectv1.Cell_builder{Text: proto.String(text)}.Build())
		if err != nil {
			return "", err
		}
		return bind(v), nil
	}
	for _, f := range filters {
		col := quote(f.GetColumn())
		switch {
		case f.HasContains():
			conds = append(conds, "contains("+col+", "+bind(&types.AttributeValueMemberS{Value: f.GetContains()})+")")
		case f.HasEquals():
			p, err := typed(f.GetColumn(), f.GetEquals())
			if err != nil {
				return "", nil, err
			}
			conds = append(conds, col+" = "+p)
		case f.HasNumberRange():
			r := f.GetNumberRange()
			for _, bound := range []struct{ op, text string }{{">=", r.GetMin()}, {"<=", r.GetMax()}} {
				if bound.text == "" {
					continue
				}
				v, err := parse(kindN, bound.text)
				if err != nil {
					return "", nil, err
				}
				conds = append(conds, col+" "+bound.op+" "+bind(v))
			}
		case f.HasDateRange():
			// DynamoDB has no date: a date is a string, ISO 8601's, which sorts as its time does.
			r := f.GetDateRange()
			if r.GetFrom() != "" {
				conds = append(conds, col+" >= "+bind(&types.AttributeValueMemberS{Value: r.GetFrom()}))
			}
			if r.GetTo() != "" {
				day, err := time.Parse(time.DateOnly, r.GetTo())
				if err != nil {
					return "", nil, fmt.Errorf("%w: %q is not a date, YYYY-MM-DD", errInvalid, r.GetTo())
				}
				conds = append(conds, col+" < "+bind(&types.AttributeValueMemberS{Value: day.AddDate(0, 0, 1).Format(time.DateOnly)}))
			}
		case f.HasIn():
			set := f.GetIn()
			var parts []string
			if len(set.GetValues()) > 0 {
				members := make([]string, len(set.GetValues()))
				for i, v := range set.GetValues() {
					p, err := typed(f.GetColumn(), v)
					if err != nil {
						return "", nil, err
					}
					members[i] = p
				}
				parts = append(parts, col+" IN ["+strings.Join(members, ", ")+"]")
			}
			if set.GetIncludeNull() {
				parts = append(parts, col+" IS NULL", col+" IS MISSING")
			}
			if len(parts) > 0 {
				conds = append(conds, "("+strings.Join(parts, " OR ")+")")
			}
		default:
			return "", nil, fmt.Errorf("%w: a column filter needs a match", errInvalid)
		}
	}
	if strings.TrimSpace(raw) != "" {
		conds = append(conds, "("+raw+")")
	}
	if len(conds) == 0 {
		return "", nil, nil
	}
	return " WHERE " + strings.Join(conds, " AND "), params, nil
}

// fixesPartition reports filters that name one value of the partition key, which turns a scan into a query: one
// that may be ordered by the sort key.
func (t *table) fixesPartition(filters []*dbselectv1.ColumnFilter) bool {
	for _, f := range filters {
		if f.GetColumn() == t.partition && f.HasEquals() {
			return true
		}
	}
	return false
}

// browse is a page's statement: every attribute, filtered, ordered on the server only where DynamoDB can, by the
// sort key of one partition. sorted reports the server's order as the one asked for.
func (t *table) browse(p engine.RowsParams) (s query, sorted bool, err error) {
	where, params, err := t.predicate(p.Filters, p.Where)
	if err != nil {
		return query{}, false, err
	}
	s = query{statement: "SELECT * FROM " + quote(t.name) + where, params: params, filtered: where != ""}
	if len(p.Sort) == 1 && t.sort != "" && p.Sort[0].GetColumn() == t.sort && t.fixesPartition(p.Filters) {
		s.ordered = true
		s.statement += " ORDER BY " + quote(t.sort)
		if p.Sort[0].GetDescending() {
			s.statement += " DESC"
		}
		return s, true, nil
	}
	return s, len(p.Sort) == 0, nil
}

// cursor is where a page starts: the request ExecuteStatement is sent again with, NextToken and Limit, and how
// many of its items an earlier page took. A request evaluates Limit items and keeps those the WHERE matches, so a
// page that ends inside one starts the next by sending it again.
type cursor struct {
	Hash  string `json:"h"`
	Next  string `json:"n,omitempty"`
	Limit int32  `json:"l,omitempty"`
	Skip  int    `json:"s,omitempty"`
}

func (c cursor) token() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// cursorOf reads a page token, false where it is not one this browse made.
func cursorOf(token, hash string) (cursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return cursor{}, false
	}
	var c cursor
	if json.Unmarshal(b, &c) != nil || c.Hash != hash {
		return cursor{}, false
	}
	return c, true
}

// walk reads n items of s from c, handing each to take where it is set, and returns where the next item is, or
// false where s has none left. A request evaluates as many items as are wanted, more where a filter keeps few,
// up to maxEvaluated.
func (d *DB) walk(ctx context.Context, s query, c cursor, n int, take func(map[string]types.AttributeValue)) (cursor, bool, error) {
	evaluated := func(n int) int32 {
		if s.ordered {
			return maxEvaluated
		}
		return int32(min(max(n, 1), maxEvaluated))
	}
	limit := c.Limit
	if limit == 0 {
		limit = evaluated(n)
	}
	next, skip := c.Next, c.Skip
	for n > 0 {
		in := &dynamodb.ExecuteStatementInput{Statement: &s.statement, Parameters: s.params, Limit: &limit}
		if next != "" {
			in.NextToken = &next
		}
		out, err := d.client.ExecuteStatement(ctx, in)
		if err != nil {
			return cursor{}, false, err
		}
		items := out.Items[min(skip, len(out.Items)):]
		if len(items) > n {
			for _, item := range items[:n] {
				take(item)
			}
			return cursor{Hash: s.hash(), Next: next, Limit: limit, Skip: skip + n}, true, nil
		}
		for _, item := range items {
			take(item)
		}
		n -= len(items)
		if deref(out.NextToken) == "" {
			return cursor{}, false, nil
		}
		next, skip = *out.NextToken, 0
		limit = evaluated(n)
		if s.filtered && len(items) < n {
			limit = int32(min(int(limit)*4, maxEvaluated))
		}
	}
	return cursor{Hash: s.hash(), Next: next, Limit: limit}, true, nil
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	p.PageToken = ""
	result, total, _, err := d.RowsPage(ctx, p)
	return result, total, err
}

// RowsPage is a page of a table's items, every attribute a column, by the token of the page before it or else by
// reading Offset items from the start. A sort DynamoDB cannot make is the page's own, its items sorted after they
// are read.
func (d *DB) RowsPage(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, string, error) {
	t, err := d.table(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, "", err
	}
	s, sorted, err := t.browse(p)
	if err != nil {
		return nil, nil, "", err
	}
	start, ok := cursorOf(p.PageToken, s.hash())
	if !ok {
		start = cursor{}
		if p.Offset > 0 {
			var more bool
			start, more, err = d.walk(ctx, s, cursor{}, int(p.Offset), func(map[string]types.AttributeValue) {})
			if err != nil {
				return nil, nil, "", err
			}
			if !more {
				return resultOf(t, nil), dbselectv1.RowCount_builder{Value: proto.Uint64(p.Offset), Exact: proto.Bool(true)}.Build(), "", nil
			}
		}
	}
	var items []map[string]types.AttributeValue
	next, more, err := d.walk(ctx, s, start, int(p.Limit), func(item map[string]types.AttributeValue) { items = append(items, item) })
	if err != nil {
		return nil, nil, "", err
	}
	t.read(items)
	if !sorted {
		sortItems(items, p.Sort)
	}
	seen := p.Offset + uint64(len(items))
	total := dbselectv1.RowCount_builder{Value: proto.Uint64(seen), Exact: proto.Bool(true)}
	if more {
		// What is left is unknown: an unfiltered table's count is DynamoDB's estimate, updated every six hours.
		estimate := seen + 1
		if !s.filtered {
			estimate = max(estimate, uint64(max(deref(t.description.ItemCount), 0)))
		}
		total = dbselectv1.RowCount_builder{Value: proto.Uint64(estimate), Exact: proto.Bool(false)}
	}
	token := ""
	if more {
		token = next.token()
	}
	return resultOf(t, items), total.Build(), token, nil
}

// resultOf is items as rows of the table's columns, the attributes the sample and this page hold.
func resultOf(t *table, items []map[string]types.AttributeValue) *dbselectv1.ResultSet {
	columns := t.columns()
	kinds := t.kindsIn(columns)
	rows := make([]*dbselectv1.Row, len(items))
	for i, item := range items {
		cells := make([]*dbselectv1.Cell, len(columns))
		for j, name := range columns {
			cells[j] = cellIn(kinds[j], item[name])
		}
		rows[i] = dbselectv1.Row_builder{Cells: cells}.Build()
	}
	return dbselectv1.ResultSet_builder{Columns: t.resultColumns(columns), Rows: rows}.Build()
}

// sortItems sorts one page's items by the sort keys: a number by its value, anything else by its text, an item
// without the attribute last.
func sortItems(items []map[string]types.AttributeValue, sort []*dbselectv1.SortKey) {
	if len(sort) == 0 {
		return
	}
	slices.SortStableFunc(items, func(a, b map[string]types.AttributeValue) int {
		for _, key := range sort {
			c := compareValues(a[key.GetColumn()], b[key.GetColumn()])
			if key.GetDescending() {
				c = -c
			}
			if c != 0 {
				return c
			}
		}
		return 0
	})
}

func compareValues(a, b types.AttributeValue) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	an, aNumber := a.(*types.AttributeValueMemberN)
	bn, bNumber := b.(*types.AttributeValueMemberN)
	if aNumber && bNumber {
		x, xok := new(big.Float).SetString(an.Value)
		y, yok := new(big.Float).SetString(bn.Value)
		if xok && yok {
			return x.Cmp(y)
		}
	}
	return cmp.Or(cmp.Compare(kindOf(a), kindOf(b)), cmp.Compare(cellOf(a).GetText(), cellOf(b).GetText()))
}

// Count reads every item the filters keep, its key alone: what a scan costs, which the docs' page says.
func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error) {
	t, err := d.table(ctx, schema, name)
	if err != nil {
		return 0, err
	}
	predicate, params, err := t.predicate(filters, where)
	if err != nil {
		return 0, err
	}
	in := &dynamodb.ExecuteStatementInput{
		Statement:  new("SELECT " + quote(t.partition) + " FROM " + quote(t.name) + predicate),
		Parameters: params,
	}
	var n uint64
	for {
		out, err := d.client.ExecuteStatement(ctx, in)
		if err != nil {
			return 0, err
		}
		n += uint64(len(out.Items))
		if deref(out.NextToken) == "" {
			return n, nil
		}
		in.NextToken = out.NextToken
	}
}

// DistinctValues counts an attribute's values over the first distinctSample items, truncated where the table
// holds more or the values outnumber limit.
func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	t, err := d.table(ctx, schema, name)
	if err != nil {
		return nil, false, err
	}
	s := query{statement: "SELECT " + quote(column) + " FROM " + quote(t.name)}
	type counted struct {
		value types.AttributeValue
		count uint64
	}
	counts := map[string]*counted{}
	_, more, err := d.walk(ctx, s, cursor{Limit: maxEvaluated}, distinctSample, func(item map[string]types.AttributeValue) {
		v := item[column]
		key := string(wire(v))
		if c, ok := counts[key]; ok {
			c.count++
			return
		}
		counts[key] = &counted{value: v, count: 1}
	})
	if err != nil {
		return nil, false, err
	}
	list := make([]*counted, 0, len(counts))
	for _, c := range counts {
		list = append(list, c)
	}
	slices.SortFunc(list, func(a, b *counted) int {
		return cmp.Or(cmp.Compare(b.count, a.count), compareValues(a.value, b.value))
	})
	truncated := more || len(list) > int(limit)
	list = list[:min(len(list), int(limit))]
	out := make([]*dbselectv1.DistinctValue, len(list))
	for i, c := range list {
		cell := cellOf(c.value)
		if c.value == nil {
			cell = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
		}
		out[i] = dbselectv1.DistinctValue_builder{Value: cell, Count: proto.Uint64(c.count)}.Build()
	}
	return out, truncated, nil
}
