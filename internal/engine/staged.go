package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// ErrNotStagedAgainst is a change to a table StagedAgainst leaves out, so nothing says what it was staged against.
var ErrNotStagedAgainst = errors.New("the changes come without the table they were staged against")

// ChangedSince reads each table the changes alter, drop, or create, and lists the ones that are not as the changes
// were staged against: a table was's holds that has gone or differs, and a name to create that is taken.
func ChangedSince(ctx context.Context, db DB, schema string, changes []*dbselectv1.SchemaChange, was *dbselectv1.StagedAgainst) ([]*dbselectv1.ChangedTable, error) {
	held := map[string]*dbselectv1.RelationDetails{}
	for _, t := range was.GetTables() {
		held[t.GetName()] = t
	}
	var out []*dbselectv1.ChangedTable
	changed := func(name string, reason dbselectv1.ChangedTableReason, differs ...string) {
		out = append(out, dbselectv1.ChangedTable_builder{Name: new(name), Reason: reason.Enum(), Differs: differs}.Build())
	}
	read := map[string]bool{}
	for _, c := range changes {
		var name string
		create := c.HasCreateTable()
		switch c.WhichChange() {
		case dbselectv1.SchemaChange_CreateTable_case:
			name = c.GetCreateTable().GetName()
		case dbselectv1.SchemaChange_AlterTable_case:
			name = c.GetAlterTable().GetName()
		case dbselectv1.SchemaChange_DropTable_case:
			name = c.GetDropTable()
		default:
			continue
		}
		if read[name] {
			continue
		}
		read[name] = true
		now, err := db.Relation(ctx, schema, name)
		gone := errors.Is(err, ErrRelationNotFound)
		if err != nil && !gone {
			return nil, err
		}
		if create {
			if !gone {
				changed(name, dbselectv1.ChangedTableReason_CHANGED_TABLE_REASON_EXISTS)
			}
			continue
		}
		before, ok := held[name]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNotStagedAgainst, name)
		}
		if gone {
			changed(name, dbselectv1.ChangedTableReason_CHANGED_TABLE_REASON_GONE)
		} else if differs := Differs(before, now); len(differs) > 0 {
			changed(name, dbselectv1.ChangedTableReason_CHANGED_TABLE_REASON_DIFFERS, differs...)
		}
	}
	return out, nil
}

// Differs names each part of a table's structure that is not in now as it is in was: added, changed, or gone. What a
// table holds, and where and how much, is no part of its structure.
func Differs(was, now *dbselectv1.RelationDetails) []string {
	var out []string
	if was.GetKind() != now.GetKind() {
		out = append(out, "kind")
	}
	if was.GetComment() != now.GetComment() {
		out = append(out, "comment")
	}
	if !slices.Equal(was.GetPrimaryKey(), now.GetPrimaryKey()) {
		out = append(out, "primary key")
	}
	out = append(out, differing("column", was.GetColumns(), now.GetColumns(), nil)...)
	out = append(out, differing("key", was.GetConstraints(), now.GetConstraints(), nil)...)
	out = append(out, differing("index", was.GetIndexes(), now.GetIndexes(), func(i *dbselectv1.Index) { i.ClearSizeBytes() })...)
	return append(out, differing("trigger", was.GetTriggers(), now.GetTriggers(), nil)...)
}

// part is one of a table's columns, keys, indexes, or triggers.
type part interface {
	proto.Message
	GetName() string
}

// differing names the parts of one kind that differ once each is settled, which clears what is no structure of it.
// Parts of one name, as two keys SQLite left unnamed, are told apart by the order they come in.
func differing[P part](kind string, was, now []P, settle func(P)) []string {
	type place struct {
		name string
		nth  int
	}
	index := func(parts []P) (map[place]P, []place) {
		by := map[place]P{}
		seen := map[string]int{}
		var order []place
		for _, p := range parts {
			c := proto.CloneOf(p)
			if settle != nil {
				settle(c)
			}
			at := place{name: p.GetName(), nth: seen[p.GetName()]}
			seen[p.GetName()]++
			by[at] = c
			order = append(order, at)
		}
		return by, order
	}
	before, order := index(was)
	after, added := index(now)
	var out []string
	say := func(at place) { out = append(out, strings.TrimSpace(kind+" "+at.name)) }
	for _, at := range order {
		if p, ok := after[at]; !ok || !proto.Equal(before[at], p) {
			say(at)
		}
	}
	for _, at := range added {
		if _, ok := before[at]; !ok {
			say(at)
		}
	}
	return out
}
