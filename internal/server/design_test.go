package server

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// tablesChanged are the tables a refusal names as not what the changes were staged against, each with why.
func tablesChanged(t *testing.T, err error) []string {
	t.Helper()
	wantCode(t, err, connect.CodeFailedPrecondition)
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, not a connect error", err)
	}
	var out []string
	for _, detail := range cerr.Details() {
		msg, err := connectproto.UnmarshalErrorDetail(detail)
		if err != nil {
			t.Fatal(err)
		}
		changed, ok := msg.(*dbselectv1.TablesChanged)
		if !ok {
			continue
		}
		for _, table := range changed.GetTables() {
			reason := strings.TrimPrefix(table.GetReason().String(), "CHANGED_TABLE_REASON_")
			out = append(out, strings.TrimSpace(table.GetName()+" "+reason+" "+strings.Join(table.GetDiffers(), ", ")))
		}
	}
	return out
}

// TestApplySchemaChanges holds the changes an ER diagram stages to what they were staged against, to the customer's
// yes on a connection that confirms writes, and to a read-only session.
func TestApplySchemaChanges(t *testing.T) {
	file := newFile(t)
	cfg := markedConfig(file)
	cfg.Connections = append(cfg.Connections, config.Connection{Name: "notes-reading", Engine: "sqlite", File: file, ReadOnly: true})
	s := start(t, cfg)
	b := s.browser(t)
	ctx := t.Context()
	run := func(t *testing.T, id, sql string) {
		t.Helper()
		if got, err := b.execute(ctx, query(id, sql)); err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("%s: %v: %v", sql, err, got)
		}
	}
	plain := b.connect(t, saved("notes")).GetId()
	run(t, plain, seedSQL)
	relation := func(t *testing.T, name string) *dbselectv1.RelationDetails {
		t.Helper()
		r, err := b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: proto.String(plain), Schema: proto.String("main"), Name: proto.String(name)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return r.GetRelation()
	}
	columns := func(t *testing.T, name string) string {
		t.Helper()
		var names []string
		for _, c := range relation(t, name).GetColumns() {
			names = append(names, c.GetName())
		}
		return strings.Join(names, " ")
	}
	spec := func(name string) *dbselectv1.ColumnSpec {
		return dbselectv1.ColumnSpec_builder{Name: proto.String(name), DataType: proto.String("INTEGER"), Nullable: proto.Bool(true)}.Build()
	}
	adds := func(table, name string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{
			Name:    proto.String(table),
			Changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AddColumn: spec(name)}.Build()},
		}.Build()}.Build()
	}
	creates := func(table string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{
			Name:  proto.String(table),
			Table: dbselectv1.TableSpec_builder{Columns: []*dbselectv1.ColumnSpec{spec("id")}}.Build(),
		}.Build()}.Build()
	}
	apply := func(id string, was *dbselectv1.StagedAgainst, confirmed bool, changes ...*dbselectv1.SchemaChange) ([]string, error) {
		resp, err := b.db.ApplySchemaChanges(ctx, dbselectv1.ApplySchemaChangesRequest_builder{
			Target:          dbselectv1.SchemaRef_builder{ConnectionId: proto.String(id), Schema: proto.String("main")}.Build(),
			Changes:         changes,
			StagedAgainst:   was,
			WritesConfirmed: proto.Bool(confirmed),
		}.Build())
		return resp.GetStatements(), err
	}
	against := func(tables ...*dbselectv1.RelationDetails) *dbselectv1.StagedAgainst {
		return dbselectv1.StagedAgainst_builder{Tables: tables}.Build()
	}

	t.Run("a table changed since is refused by name, and nothing runs", func(t *testing.T) {
		was := relation(t, "people")
		run(t, plain, "ALTER TABLE people ADD COLUMN team TEXT")
		_, err := apply(plain, against(was), false, adds("people", "age"), creates("teams"))
		if got := tablesChanged(t, err); !slices.Equal(got, []string{"people DIFFERS column team"}) {
			t.Errorf("changed = %q", got)
		}
		if got := columns(t, "people"); got != "id name score team" {
			t.Errorf("people has %s after a refused apply", got)
		}
		_, err = apply(plain, against(was), false, creates("people"))
		if got := tablesChanged(t, err); !slices.Equal(got, []string{"people EXISTS"}) {
			t.Errorf("a name taken: %q", got)
		}
		_, err = apply(plain, against(), false, adds("people", "age"))
		wantCode(t, err, connect.CodeInvalidArgument)
	})
	t.Run("as it was staged against, it applies", func(t *testing.T) {
		if _, err := apply(plain, against(relation(t, "people")), false, adds("people", "age"), creates("teams")); err != nil {
			t.Fatal(err)
		}
		if got := columns(t, "people"); got != "id name score team age" {
			t.Errorf("people has %s", got)
		}
	})
	t.Run("a connection that confirms writes asks first", func(t *testing.T) {
		guarded := b.connect(t, saved("notes-guarded")).GetId()
		_, err := apply(guarded, nil, false, adds("teams", "lead"))
		if writes := writesToConfirm(t, err); len(writes) != 1 || !strings.Contains(writes[0], "ALTER TABLE") {
			t.Errorf("writes = %q", writes)
		}
		if got := columns(t, "teams"); got != "id" {
			t.Errorf("teams has %s after an apply nobody confirmed", got)
		}
		if _, err := apply(guarded, nil, true, adds("teams", "lead")); err != nil {
			t.Fatal(err)
		}
		if got := columns(t, "teams"); got != "id lead" {
			t.Errorf("teams has %s", got)
		}
	})
	t.Run("a read-only session applies nothing", func(t *testing.T) {
		reading := b.connect(t, saved("notes-reading")).GetId()
		_, err := apply(reading, nil, true, adds("teams", "more"))
		wantCode(t, err, connect.CodeFailedPrecondition)
		if got := columns(t, "teams"); got != "id lead" {
			t.Errorf("teams has %s", got)
		}
	})
}
