package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

func TestConnect(t *testing.T) {
	file := newFile(t)
	s := start(t, sqliteConfig(file))
	tests := map[string]struct {
		req          *dbselectv1.ConnectRequest
		wantCode     connect.Code
		wantSaved    string
		wantReadOnly bool
	}{
		"a saved connection":                     {req: saved("notes"), wantSaved: "notes"},
		"a file by its path":                     {req: byFile(file)},
		"a file by URL":                          {req: dbselectv1.ConnectRequest_builder{Url: proto.String("sqlite://" + file)}.Build()},
		"a URL of no engine's scheme, as sent":   {req: dbselectv1.ConnectRequest_builder{Url: proto.String("file://" + file), Engine: dbselectv1.Engine_ENGINE_SQLITE.Enum()}.Build()},
		"a URL's scheme over the engine sent":    {req: dbselectv1.ConnectRequest_builder{Url: proto.String("sqlite://" + file), Engine: dbselectv1.Engine_ENGINE_ELASTICSEARCH.Enum()}.Build()},
		"read-only by request":                   {req: dbselectv1.ConnectRequest_builder{Fields: byFile(file).GetFields(), ReadOnly: proto.Bool(true)}.Build(), wantReadOnly: true},
		"a saved read-only connection stays so":  {req: dbselectv1.ConnectRequest_builder{SavedName: proto.String("notes-locked"), ReadOnly: proto.Bool(false)}.Build(), wantSaved: "notes-locked", wantReadOnly: true},
		"no source":                              {req: &dbselectv1.ConnectRequest{}, wantCode: connect.CodeInvalidArgument},
		"an unknown saved name":                  {req: saved("nope"), wantCode: connect.CodeInvalidArgument},
		"no file at the path":                    {req: byFile(file + ".typo"), wantCode: connect.CodeInvalidArgument},
		"fields naming neither server nor file":  {req: dbselectv1.ConnectRequest_builder{Fields: dbselectv1.ConnectionFields_builder{Engine: dbselectv1.Engine_ENGINE_SQLITE.Enum()}.Build()}.Build(), wantCode: connect.CodeInvalidArgument},
		"an engine this build has no driver for": {req: dbselectv1.ConnectRequest_builder{Fields: dbselectv1.ConnectionFields_builder{File: proto.String(file)}.Build()}.Build(), wantCode: connect.CodeInvalidArgument},
		"another database of an unknown session": {req: dbselectv1.ConnectRequest_builder{Clone: dbselectv1.CloneSource_builder{ConnectionId: proto.String("nope"), Database: proto.String("x")}.Build()}.Build(), wantCode: connect.CodeUnauthenticated},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			resp, err := s.browser(t).db.Connect(t.Context(), tt.req)
			if tt.wantCode != 0 {
				wantCode(t, err, tt.wantCode)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c := resp.GetConnection()
			if len(c.GetId()) != 32 || c.GetEngine() != dbselectv1.Engine_ENGINE_SQLITE || c.GetFile() != file || c.GetDefaultSchema() != "main" || c.GetSavedName() != tt.wantSaved || c.GetReadOnly() != tt.wantReadOnly || !slices.Equal(c.GetCapabilities(), sqliteCapabilities) {
				t.Errorf("connection = %v", c)
			}
		})
	}
	if _, err := os.Stat(file + ".typo"); !os.IsNotExist(err) {
		t.Errorf("a mistyped path made a file: %v", err)
	}
}

// sqliteCapabilities are what a SQLite connection reports.
var sqliteCapabilities = []dbselectv1.Capability{
	dbselectv1.Capability_CAPABILITY_EXPLAIN,
	dbselectv1.Capability_CAPABILITY_CASCADE_DELETE,
	dbselectv1.Capability_CAPABILITY_ALTER_COLUMN,
	dbselectv1.Capability_CAPABILITY_ALTER_KEYS,
	dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL,
	dbselectv1.Capability_CAPABILITY_EDIT,
	dbselectv1.Capability_CAPABILITY_IMPORT,
	dbselectv1.Capability_CAPABILITY_CREATE_TABLE,
	dbselectv1.Capability_CAPABILITY_ALTER_TABLE,
	dbselectv1.Capability_CAPABILITY_DROP_TABLE,
	dbselectv1.Capability_CAPABILITY_TRANSACTIONS,
	dbselectv1.Capability_CAPABILITY_AI_READ_ONLY,
	dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION,
	dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS,
	dbselectv1.Capability_CAPABILITY_ALTER_CHECKS,
	dbselectv1.Capability_CAPABILITY_CREATE_INDEX,
	dbselectv1.Capability_CAPABILITY_RENAME_TABLE,
	dbselectv1.Capability_CAPABILITY_ALTER_VIEWS,
	dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS,
	dbselectv1.Capability_CAPABILITY_ER_DIAGRAM,
	dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE,
	dbselectv1.Capability_CAPABILITY_DUMP_RESTORE,
	dbselectv1.Capability_CAPABILITY_DATA_COMPARE,
	dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT,
	dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT,
	dbselectv1.Capability_CAPABILITY_CONVERT,
	dbselectv1.Capability_CAPABILITY_TEST_DATA,
	dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS,
	dbselectv1.Capability_CAPABILITY_INDEX_REPORT,
	dbselectv1.Capability_CAPABILITY_DEPENDENCIES,
	dbselectv1.Capability_CAPABILITY_RUN_ON_MANY,
}

func TestListEngines(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	resp, err := s.browser(t).db.ListEngines(t.Context(), &dbselectv1.ListEnginesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var names []dbselectv1.Engine
	for _, e := range resp.GetEngines() {
		names = append(names, e.GetEngine())
		if file := e.GetEngine() == dbselectv1.Engine_ENGINE_SQLITE || e.GetFiles() || e.GetFilePassword(); e.GetFile() != file || (e.GetDefaultPort() == 0) != file {
			t.Errorf("%v: file %v, port %d", e.GetEngine(), e.GetFile(), e.GetDefaultPort())
		}
		if mariadb := e.GetEngine() == dbselectv1.Engine_ENGINE_MARIADB; (e.GetRequestedAs() == dbselectv1.Engine_ENGINE_MYSQL) != mariadb {
			t.Errorf("%v: requested as %v", e.GetEngine(), e.GetRequestedAs())
		}
		// Firebird, DynamoDB's PartiQL, and MongoDB's and Redis's commands, which are not SQL, have no sql-formatter
		// dialect, and so no Format.
		if formats := !slices.Contains([]dbselectv1.Engine{dbselectv1.Engine_ENGINE_FIREBIRD, dbselectv1.Engine_ENGINE_DYNAMODB, dbselectv1.Engine_ENGINE_MONGODB, dbselectv1.Engine_ENGINE_REDIS, dbselectv1.Engine_ENGINE_VALKEY}, e.GetEngine()); e.GetEditorDialect() == "" || (e.GetFormatDialect() != "") != formats || len(e.GetSupport()) != len(dbselectv1.Capability_name)-1 {
			t.Errorf("%v: dialects %q, %q; %d capabilities declared", e.GetEngine(), e.GetEditorDialect(), e.GetFormatDialect(), len(e.GetSupport()))
		}
	}
	want := []dbselectv1.Engine{dbselectv1.Engine_ENGINE_POSTGRESQL, dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB, dbselectv1.Engine_ENGINE_SQLITE, dbselectv1.Engine_ENGINE_SQLSERVER, dbselectv1.Engine_ENGINE_ORACLE, dbselectv1.Engine_ENGINE_CLICKHOUSE, dbselectv1.Engine_ENGINE_TRINO, dbselectv1.Engine_ENGINE_FIREBIRD, dbselectv1.Engine_ENGINE_COCKROACHDB, dbselectv1.Engine_ENGINE_REDIS, dbselectv1.Engine_ENGINE_VALKEY, dbselectv1.Engine_ENGINE_DYNAMODB, dbselectv1.Engine_ENGINE_MONGODB, dbselectv1.Engine_ENGINE_ELASTICSEARCH, dbselectv1.Engine_ENGINE_OPENSEARCH, dbselectv1.Engine_ENGINE_FILES, dbselectv1.Engine_ENGINE_ACCESS}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Errorf("engines = %v, want %v", names, want)
	}
}

func cellTexts(result *dbselectv1.ResultSet, column string) []string {
	i := slices.IndexFunc(result.GetColumns(), func(c *dbselectv1.ResultColumn) bool { return c.GetName() == column })
	out := make([]string, 0, len(result.GetRows()))
	for _, row := range result.GetRows() {
		out = append(out, row.GetCells()[i].GetText())
	}
	return out
}

func TestBrowse(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()

	catalog, err := b.db.GetCatalog(ctx, dbselectv1.GetCatalogRequest_builder{ConnectionId: proto.String(id)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	var relations []string
	for _, r := range catalog.GetSchemas()[0].GetRelations() {
		relations = append(relations, r.GetName())
	}
	if len(catalog.GetSchemas()) != 1 || catalog.GetSchemas()[0].GetName() != "main" || !slices.Contains(relations, "people") || !slices.Contains(relations, "nokey") {
		t.Errorf("catalog = %v", catalog)
	}

	relation, err := b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people")}.Build())
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	for _, c := range relation.GetRelation().GetColumns() {
		columns = append(columns, c.GetName())
	}
	if !slices.Equal(columns, []string{"id", "name", "score"}) || !slices.Equal(relation.GetRelation().GetPrimaryKey(), []string{"id"}) {
		t.Errorf("relation = %v", relation)
	}
	_, err = b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("nope")}.Build())
	wantCode(t, err, connect.CodeNotFound)
	// An engine that defers no definition answers GetRelationDefinition with Relation's.
	definition, err := b.db.GetRelationDefinition(ctx, dbselectv1.GetRelationDefinitionRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people")}.Build())
	if err != nil || relation.GetRelation().GetDefinitionDeferred() || definition.GetDefinition() == "" || definition.GetDefinition() != relation.GetRelation().GetDefinition() {
		t.Errorf("definition = %v, %v", definition, err)
	}
	_, err = b.db.GetRelationDefinition(ctx, dbselectv1.GetRelationDefinitionRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("nope")}.Build())
	wantCode(t, err, connect.CodeNotFound)
	// The service fills what an engine leaves unset: SQLite finds every table's rows by a key, its row id.
	for name, want := range map[string]dbselectv1.RowEdits{"people": dbselectv1.RowEdits_ROW_EDITS_ALL, "nokey": dbselectv1.RowEdits_ROW_EDITS_ALL, "scores": dbselectv1.RowEdits_ROW_EDITS_NONE} {
		r, err := b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String(name)}.Build())
		if err != nil || r.GetRelation().GetRowEdits() != want {
			t.Errorf("%s: row edits %v, %v", name, r.GetRelation().GetRowEdits(), err)
		}
	}
	// Rows are read merged only where an engine merges them.
	_, err = b.db.GetRows(ctx, dbselectv1.GetRowsRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people"), Merged: proto.Bool(true)}.Build())
	wantCode(t, err, connect.CodeUnimplemented)
	_, err = b.db.CountRows(ctx, dbselectv1.CountRowsRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people"), Merged: proto.Bool(true)}.Build())
	wantCode(t, err, connect.CodeUnimplemented)

	byID := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("id")}.Build()}
	tests := map[string]struct {
		limit     uint32
		offset    uint64
		sort      []*dbselectv1.SortKey
		filters   []*dbselectv1.ColumnFilter
		where     string
		wantNames []string
		wantTotal uint64
		wantCode  connect.Code
		wantError string
	}{
		"the default page":  {sort: byID, wantNames: []string{"Ada", "Grace", "Alan", "Linus", "Margaret"}, wantTotal: 5},
		"a first page":      {limit: 2, sort: byID, wantNames: []string{"Ada", "Grace"}, wantTotal: 5},
		"the next page":     {limit: 2, offset: 2, sort: byID, wantNames: []string{"Alan", "Linus"}, wantTotal: 5},
		"sorted descending": {limit: 3, sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("score"), Descending: proto.Bool(true)}.Build()}, wantNames: []string{"Ada", "Grace", "Alan"}, wantTotal: 5},
		"a column filter":   {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("ar")}.Build()}, wantNames: []string{"Margaret"}, wantTotal: 1},
		"a WHERE box":       {sort: byID, where: "score > 6", wantNames: []string{"Ada", "Grace", "Alan"}, wantTotal: 3},
		"a bad WHERE box":   {where: "score >", wantCode: connect.CodeInvalidArgument, wantError: "SQLITE_ERROR"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			resp, err := b.db.GetRows(t.Context(), dbselectv1.GetRowsRequest_builder{
				ConnectionId: proto.String(id),
				Schema:       proto.String("main"),
				Name:         proto.String("people"),
				PageSize:     proto.Uint32(tt.limit),
				Offset:       proto.Uint64(tt.offset),
				Sort:         tt.sort,
				Filters:      tt.filters,
				Where:        proto.String(tt.where),
			}.Build())
			if tt.wantCode != 0 {
				wantCode(t, err, tt.wantCode)
				if got := queryError(t, err).GetCode(); got != tt.wantError {
					t.Errorf("database code = %q, want %q", got, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cellTexts(resp.GetResult(), "name"); !slices.Equal(got, tt.wantNames) {
				t.Errorf("names = %v, want %v", got, tt.wantNames)
			}
			if total := resp.GetTotal(); total.GetValue() != tt.wantTotal || !total.GetExact() {
				t.Errorf("total = %v, want %d exact", total, tt.wantTotal)
			}
		})
	}

	count, err := b.db.CountRows(ctx, dbselectv1.CountRowsRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people"), Where: proto.String("score < 6")}.Build())
	if err != nil || count.GetCount() != 2 {
		t.Errorf("count = %v, %v", count, err)
	}
	distinct, err := b.db.ListDistinctValues(ctx, dbselectv1.ListDistinctValuesRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("nokey"), Column: proto.String("v")}.Build())
	if err != nil || len(distinct.GetValues()) != 1 || distinct.GetValues()[0].GetValue().GetText() != "x" || distinct.GetTruncated() {
		t.Errorf("distinct = %v, %v", distinct, err)
	}
}

func key(id string) *dbselectv1.RowKey {
	return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(id)}.Build()}}.Build()
}

func set(column, text string) *dbselectv1.CellChange {
	return dbselectv1.CellChange_builder{Column: proto.String(column), Value: dbselectv1.Cell_builder{Text: proto.String(text)}.Build()}.Build()
}

func names(t *testing.T, b *browser, id string) []string {
	t.Helper()
	resp, err := b.db.GetRows(t.Context(), dbselectv1.GetRowsRequest_builder{
		ConnectionId: proto.String(id),
		Schema:       proto.String("main"),
		Name:         proto.String("people"),
		Sort:         []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("id")}.Build()},
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return cellTexts(resp.GetResult(), "name")
}

func TestCommitChanges(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	on := func(table string) dbselectv1.CommitChangesRequest_builder {
		return dbselectv1.CommitChangesRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String(table)}
	}
	rename := func(id, name string) []*dbselectv1.RowUpdate {
		return []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(id), Changes: []*dbselectv1.CellChange{set("name", name)}}.Build()}
	}
	kinds := func(resp *dbselectv1.CommitChangesResponse) string {
		words := make([]string, len(resp.GetStatements()))
		for i, statement := range resp.GetStatements() {
			words[i], _, _ = strings.Cut(statement, " ")
		}
		return strings.Join(words, " ")
	}
	before := names(t, b, id)

	every := on("people")
	every.Updates = rename("1", "Ada L.")
	every.Inserts = []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{set("name", "Barbara"), set("score", "6")}}.Build()}
	every.Deletes = []*dbselectv1.RowKey{key("2")}
	every.ValidateOnly = proto.Bool(true)
	planned, err := b.db.CommitChanges(ctx, every.Build())
	if err != nil || planned.GetRowsAffected() != 0 || kinds(planned) != "DELETE UPDATE INSERT" {
		t.Fatalf("validate only = %v, %v", planned, err)
	}
	if got := names(t, b, id); !slices.Equal(got, before) {
		t.Fatalf("validate only changed rows: %v", got)
	}

	every.ValidateOnly = nil
	committed, err := b.db.CommitChanges(ctx, every.Build())
	if err != nil || committed.GetRowsAffected() != 3 || !slices.Equal(committed.GetStatements(), planned.GetStatements()) {
		t.Fatalf("commit = %v, %v", committed, err)
	}
	after := []string{"Ada L.", "Alan", "Linus", "Margaret", "Barbara"}
	if got := names(t, b, id); !slices.Equal(got, after) {
		t.Errorf("after the commit: %v, want %v", got, after)
	}

	refused := on("people")
	refused.Deletes = []*dbselectv1.RowKey{key("5")}
	refused.Updates = rename("3", "Linus")
	_, err = b.db.CommitChanges(ctx, refused.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if got := queryError(t, err).GetCode(); got != "SQLITE_CONSTRAINT_UNIQUE" {
		t.Errorf("a duplicate name: %q", got)
	}
	if got := names(t, b, id); !slices.Equal(got, after) {
		t.Errorf("a refused commit kept changes: %v", got)
	}

	cascade := on("people")
	cascade.Deletes = []*dbselectv1.RowKey{key("1")}
	cascade.Cascade = proto.Bool(true)
	cascade.ValidateOnly = proto.Bool(true)
	_, err = b.db.CommitChanges(ctx, cascade.Build())
	wantCode(t, err, connect.CodeInvalidArgument)

	// A row of SQLite has every column, so no change removes one.
	unset := on("people")
	unset.Updates = []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{
		dbselectv1.CellChange_builder{Column: proto.String("name"), Value: dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()}.Build(),
	}}.Build()}
	_, err = b.db.CommitChanges(ctx, unset.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if got := names(t, b, id); !slices.Equal(got, after) {
		t.Errorf("a refused unset kept changes: %v", got)
	}

	// A view has no row id, and so no key to find a row by.
	view := on("scores")
	view.Deletes = []*dbselectv1.RowKey{key("Ada")}
	_, err = b.db.CommitChanges(ctx, view.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
}

func TestUndoCommit(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	on := func() dbselectv1.CommitChangesRequest_builder {
		return dbselectv1.CommitChangesRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people")}
	}
	rename := func(id, name string) []*dbselectv1.RowUpdate {
		return []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(id), Changes: []*dbselectv1.CellChange{set("name", name)}}.Build()}
	}
	stage := func(undoID string) (*dbselectv1.StageUndoResponse, error) {
		return b.db.StageUndo(ctx, dbselectv1.StageUndoRequest_builder{ConnectionId: proto.String(id), UndoId: proto.String(undoID)}.Build())
	}
	// undoes are the rows of a stage as a client sends them back.
	undoes := func(undoID string, staged *dbselectv1.StageUndoResponse) []*dbselectv1.RowUndo {
		var out []*dbselectv1.RowUndo
		for _, r := range staged.GetRows() {
			out = append(out, dbselectv1.RowUndo_builder{UndoId: proto.String(undoID), Row: proto.Uint32(r.GetRow())}.Build())
		}
		return out
	}
	commit := func(req dbselectv1.CommitChangesRequest_builder) *dbselectv1.CommitUndo {
		t.Helper()
		resp, err := b.db.CommitChanges(ctx, req.Build())
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetUndo().GetUndoId() == "" {
			t.Fatalf("no undo: %v", resp.GetUndo())
		}
		return resp.GetUndo()
	}
	before := names(t, b, id)

	every := on()
	every.Updates = rename("1", "Ada L.")
	every.Deletes = []*dbselectv1.RowKey{key("2")}
	every.Inserts = []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{set("name", "Barbara")}}.Build()}
	first := commit(every).GetUndoId()
	after := names(t, b, id)

	staged, err := stage(first)
	if err != nil || len(staged.GetRows()) != 3 || len(staged.GetLeft()) != 0 {
		t.Fatalf("staged %v, %v", staged, err)
	}
	undo := on()
	undo.Undoes = undoes(first, staged)
	undo.ValidateOnly = proto.Bool(true)
	planned, err := b.db.CommitChanges(ctx, undo.Build())
	if err != nil || len(planned.GetStatements()) != 3 {
		t.Fatalf("the undo's statements = %v, %v", planned, err)
	}
	if got := names(t, b, id); !slices.Equal(got, after) {
		t.Fatalf("an undo only staged wrote %v", got)
	}

	cascade := on()
	cascade.Undoes, cascade.Cascade = undo.Undoes, proto.Bool(true)
	_, err = b.db.CommitChanges(ctx, cascade.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	elsewhere := on()
	elsewhere.Name, elsewhere.Undoes = proto.String("scores"), undo.Undoes
	_, err = b.db.CommitChanges(ctx, elsewhere.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	beyond := on()
	beyond.Undoes = []*dbselectv1.RowUndo{dbselectv1.RowUndo_builder{UndoId: proto.String(first), Row: proto.Uint32(99)}.Build()}
	if _, err = b.db.CommitChanges(ctx, beyond.Build()); err == nil {
		t.Error("a row the commit does not have was put back")
	}

	undo.ValidateOnly = nil
	redo := commit(undo)
	if got := names(t, b, id); !slices.Equal(got, before) {
		t.Errorf("after the undo: %v, want %v", got, before)
	}
	if !slices.Equal(redo.GetDropped(), []string{first}) {
		t.Errorf("a commit put back whole is still held: %v dropped", redo.GetDropped())
	}
	_, err = stage(first)
	wantCode(t, err, connect.CodeNotFound)

	// A row changed once it is staged refuses the whole commit, and one changed before is left out.
	again := on()
	again.Updates = append(rename("1", "Ada again"), rename("3", "Linus again")...)
	second := commit(again).GetUndoId()
	if staged, err = stage(second); err != nil {
		t.Fatal(err)
	}
	theirs := on()
	theirs.Updates = rename("1", "Theirs")
	commit(theirs)
	changed := names(t, b, id)
	late := on()
	late.Undoes = undoes(second, staged)
	_, err = b.db.CommitChanges(ctx, late.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "id = 1 was changed after the commit") {
		t.Errorf("the refusal does not name the row: %v", err)
	}
	if got := names(t, b, id); !slices.Equal(got, changed) {
		t.Errorf("a refused undo wrote %v, want %v", got, changed)
	}
	staged, err = stage(second)
	if err != nil || len(staged.GetRows()) != 1 || len(staged.GetLeft()) != 1 || staged.GetLeft()[0].GetLabel() != "id = 1" {
		t.Errorf("staged %v, %v, want the row changed left out", staged, err)
	}
}

// importing sends an import's requests for one connection's people.
type importing struct {
	b    *browser
	conn *string
}

func (i importing) begin(ctx context.Context, columns ...string) (string, error) {
	resp, err := i.b.db.BeginImport(ctx, dbselectv1.BeginImportRequest_builder{
		ConnectionId: i.conn,
		Schema:       proto.String("main"),
		Name:         proto.String("people"),
		Columns:      columns,
	}.Build())
	return resp.GetImportId(), err
}

// rows sends rows of a name alone and returns the import's count.
func (i importing) rows(ctx context.Context, id string, names ...string) (uint64, error) {
	rows := make([]*dbselectv1.Row, len(names))
	for n, name := range names {
		rows[n] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(name)}.Build()}}.Build()
	}
	resp, err := i.b.db.ImportRows(ctx, dbselectv1.ImportRowsRequest_builder{ConnectionId: i.conn, ImportId: proto.String(id), Rows: rows}.Build())
	return resp.GetRowsInserted(), err
}

func (i importing) commit(ctx context.Context, id string) (uint64, error) {
	resp, err := i.b.db.CommitImport(ctx, dbselectv1.CommitImportRequest_builder{ConnectionId: i.conn, ImportId: proto.String(id)}.Build())
	return resp.GetRowsInserted(), err
}

func (i importing) cancel(ctx context.Context, id string) error {
	_, err := i.b.db.CancelImport(ctx, dbselectv1.CancelImportRequest_builder{ConnectionId: i.conn, ImportId: proto.String(id)}.Build())
	return err
}

func TestImport(t *testing.T) {
	s, b, id := seeded(t)
	ctx := t.Context()
	people := importing{b: b, conn: proto.String(id)}
	seed := []string{"Ada", "Grace", "Alan", "Linus", "Margaret"}
	kept := append(slices.Clone(seed), "Barbara", "Edsger", "Niklaus")
	begin := func(t *testing.T) string {
		t.Helper()
		imp, err := people.begin(ctx, "name")
		if err != nil {
			t.Fatal(err)
		}
		return imp
	}

	t.Run("rows sent in two requests are kept by the commit", func(t *testing.T) {
		imp := begin(t)
		if n, err := people.rows(ctx, imp, "Barbara", "Edsger"); err != nil || n != 2 {
			t.Fatalf("rows = %d, %v", n, err)
		}
		if n, err := people.rows(ctx, imp, "Niklaus"); err != nil || n != 3 {
			t.Fatalf("rows = %d, %v", n, err)
		}
		if n, err := people.commit(ctx, imp); err != nil || n != 3 {
			t.Fatalf("commit = %d, %v", n, err)
		}
		if got := names(t, b, id); !slices.Equal(got, kept) {
			t.Errorf("names = %v", got)
		}
		_, err := people.commit(ctx, imp)
		wantCode(t, err, connect.CodeNotFound)
	})

	t.Run("a refused row is named and nothing is kept", func(t *testing.T) {
		imp := begin(t)
		if _, err := people.rows(ctx, imp, "Donald"); err != nil {
			t.Fatal(err)
		}
		_, err := people.rows(ctx, imp, "Dennis", "Ada", "Ken")
		wantCode(t, err, connect.CodeInvalidArgument)
		if refused := queryError(t, err); refused.GetRow() != 3 || refused.GetCode() != "SQLITE_CONSTRAINT_UNIQUE" {
			t.Errorf("refused = %v", refused)
		}
		_, err = people.rows(ctx, imp, "Ken")
		wantCode(t, err, connect.CodeNotFound)
		_, err = people.commit(ctx, imp)
		wantCode(t, err, connect.CodeNotFound)
		if got := names(t, b, id); !slices.Equal(got, kept) {
			t.Errorf("names = %v", got)
		}
	})

	t.Run("one import at a time, and a cancel keeps nothing", func(t *testing.T) {
		imp := begin(t)
		_, err := people.begin(ctx, "name")
		wantCode(t, err, connect.CodeFailedPrecondition)
		if _, err := people.rows(ctx, imp, "Donald"); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := people.cancel(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}
		if got := names(t, b, id); !slices.Equal(got, kept) {
			t.Errorf("names = %v", got)
		}
		if err := people.cancel(ctx, begin(t)); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an import needs a column, and one the table has", func(t *testing.T) {
		_, err := people.begin(ctx)
		wantCode(t, err, connect.CodeInvalidArgument)
		imp, err := people.begin(ctx, "nope")
		if err == nil {
			_, err = people.rows(ctx, imp, "Donald")
		}
		wantCode(t, err, connect.CodeInvalidArgument)
		if err := people.cancel(ctx, begin(t)); err != nil {
			t.Fatalf("an import after the refusals: %v", err)
		}
	})

	t.Run("an import left idle is rolled back", func(t *testing.T) {
		imp := begin(t)
		if _, err := people.rows(ctx, imp, "Donald"); err != nil {
			t.Fatal(err)
		}
		// Its idle time is the query timeout, read at each sweep, so a change reaches an import already open.
		timeout := func(d time.Duration) {
			t.Helper()
			if _, err := s.store.Update(func(cfg *config.Config) error {
				cfg.QueryTimeout = config.Duration(d)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		s.sessions.Sweep()
		if _, err := people.rows(ctx, imp, "Tony"); err != nil {
			t.Fatalf("an import in use was swept: %v", err)
		}
		timeout(time.Millisecond)
		time.Sleep(5 * time.Millisecond)
		s.sessions.Sweep()
		timeout(time.Minute)
		_, err := people.commit(ctx, imp)
		wantCode(t, err, connect.CodeNotFound)
		if got := names(t, b, id); !slices.Equal(got, kept) {
			t.Errorf("names = %v", got)
		}
	})

	t.Run("a disconnect keeps nothing", func(t *testing.T) {
		imp := begin(t)
		if _, err := people.rows(ctx, imp, "Donald"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.db.Disconnect(ctx, dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(id)}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := names(t, b, b.connect(t, saved("notes")).GetId()); !slices.Equal(got, kept) {
			t.Errorf("names = %v", got)
		}
	})
}

func TestSchemaChanges(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	conn, schema := proto.String(id), proto.String("main")
	columns := func(t *testing.T, table string) []string {
		t.Helper()
		resp, err := b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String(table)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(resp.GetRelation().GetColumns()))
		for i, c := range resp.GetRelation().GetColumns() {
			out[i] = c.GetName()
		}
		return out
	}
	alter := func(table string, validateOnly bool, changes ...*dbselectv1.TableChange) (*dbselectv1.AlterTableResponse, error) {
		return b.db.AlterTable(ctx, dbselectv1.AlterTableRequest_builder{
			ConnectionId: conn, Schema: schema, Name: proto.String(table), Changes: changes, ValidateOnly: proto.Bool(validateOnly),
		}.Build())
	}
	rename := dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("score"), NewName: proto.String("points")}.Build()}.Build()
	want := []string{`ALTER TABLE "main"."people" ADD COLUMN "nick" TEXT;`, `ALTER TABLE "main"."people" RENAME COLUMN "score" TO "points";`}

	planned, err := alter("people", true, add("nick", "TEXT"), rename)
	if err != nil || !slices.Equal(planned.GetStatements(), want) {
		t.Fatalf("validate only = %v, %v", planned, err)
	}
	if got := columns(t, "people"); !slices.Equal(got, []string{"id", "name", "score"}) {
		t.Fatalf("validate only changed the table: %v", got)
	}
	applied, err := alter("people", false, add("nick", "TEXT"), rename)
	if err != nil || !slices.Equal(applied.GetStatements(), want) {
		t.Fatalf("alter = %v, %v", applied, err)
	}
	if got := columns(t, "people"); !slices.Equal(got, []string{"id", "name", "points", "nick"}) {
		t.Errorf("columns = %v", got)
	}

	// SQLite takes a schema change back whole: nothing of a refused one stays applied.
	_, err = alter("people", false, add("kept", "TEXT"), dbselectv1.TableChange_builder{DropColumn: proto.String("no_such_column")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if refused := queryError(t, err); refused.GetCode() != "SQLITE_ERROR" || refused.GetApplied() != 0 {
		t.Errorf("refused = %v", refused)
	}
	if got := columns(t, "people"); !slices.Equal(got, []string{"id", "name", "points", "nick"}) {
		t.Errorf("a refused change kept a column: %v", got)
	}

	// A column's type makes the table again, its foreign keys off around the transaction.
	retype := dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("points"), DataType: proto.String("REAL")}.Build()}.Build()
	planned, err = alter("people", true, retype)
	if stmts := planned.GetStatements(); err != nil || len(stmts) < 2 || stmts[0] != "PRAGMA foreign_keys = OFF;" || stmts[len(stmts)-1] != "PRAGMA foreign_keys = ON;" || !slices.Contains(stmts, `DROP TABLE "people";`) {
		t.Fatalf("a rebuild planned = %v, %v", planned, err)
	}
	if _, err := alter("people", false, retype); err != nil {
		t.Fatal(err)
	}
	relation, err := b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("people")}.Build())
	if err != nil || relation.GetRelation().GetColumns()[2].GetDataType() != "REAL" {
		t.Errorf("after the rebuild: %v, %v", relation, err)
	}

	invalid := map[string]func() error{
		"no changes": func() error {
			_, err := alter("people", false)
			return err
		},
		"a column without a type": func() error {
			_, err := alter("people", true, add("x", ""))
			return err
		},
		"a table without a name": func() error {
			_, err := b.db.CreateTable(ctx, dbselectv1.CreateTableRequest_builder{ConnectionId: conn, Schema: schema, Table: dbselectv1.TableSpec_builder{Columns: []*dbselectv1.ColumnSpec{add("x", "TEXT").GetAddColumn()}}.Build()}.Build())
			return err
		},
		"a table without a column": func() error {
			_, err := b.db.CreateTable(ctx, dbselectv1.CreateTableRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("empty")}.Build())
			return err
		},
	}
	for name, call := range invalid {
		t.Run(name, func(t *testing.T) {
			wantCode(t, call(), connect.CodeInvalidArgument)
		})
	}
	_, err = alter("people", true, dbselectv1.TableChange_builder{RenameTable: proto.String("x")}.Build())
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.db.AlterTable(ctx, dbselectv1.AlterTableRequest_builder{ConnectionId: conn, Schema: proto.String("other"), Name: proto.String("people"), Changes: []*dbselectv1.TableChange{rename}}.Build())
	wantCode(t, err, connect.CodeNotFound)

	// What the declaration does not grant is refused before it is planned: SQLite keeps no comment, and has no
	// sequence to read.
	_, err = alter("people", true, dbselectv1.TableChange_builder{SetComment: proto.String("who")}.Build())
	wantCode(t, err, connect.CodeUnimplemented)
	_, err = b.db.GetSequence(ctx, dbselectv1.GetSequenceRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("people")}.Build())
	wantCode(t, err, connect.CodeUnimplemented)
	_, err = alter("people", true, dbselectv1.TableChange_builder{AddTrigger: proto.String("DROP TABLE people")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	trigger := "CREATE TRIGGER people_named AFTER INSERT ON people BEGIN SELECT 1; END"
	if _, err := alter("people", false, dbselectv1.TableChange_builder{AddTrigger: proto.String(trigger)}.Build()); err != nil {
		t.Fatal(err)
	}
	described, err := b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("people")}.Build())
	if err != nil || len(described.GetRelation().GetTriggers()) != 1 || described.GetRelation().GetTriggers()[0].GetDefinition() != trigger {
		t.Errorf("triggers = %v, %v", described.GetRelation().GetTriggers(), err)
	}

	create := dbselectv1.CreateTableRequest_builder{
		ConnectionId: conn, Schema: schema, Name: proto.String("made"),
		Table: dbselectv1.TableSpec_builder{
			Columns: []*dbselectv1.ColumnSpec{
				dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("INTEGER")}.Build(),
				add("label", "TEXT").GetAddColumn(),
			},
			PrimaryKey: []string{"id"},
		}.Build(),
		ValidateOnly: proto.Bool(true),
	}
	shown, err := b.db.CreateTable(ctx, create.Build())
	if err != nil || len(shown.GetStatements()) != 1 || !strings.HasPrefix(shown.GetStatements()[0], `CREATE TABLE "main"."made" (`) {
		t.Fatalf("create, validate only = %v, %v", shown, err)
	}
	_, err = b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("made")}.Build())
	wantCode(t, err, connect.CodeNotFound)
	create.ValidateOnly = nil
	if _, err := b.db.CreateTable(ctx, create.Build()); err != nil {
		t.Fatal(err)
	}
	if got := columns(t, "made"); !slices.Equal(got, []string{"id", "label"}) {
		t.Errorf("made = %v", got)
	}
	dropped, err := b.db.DropTable(ctx, dbselectv1.DropTableRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("made")}.Build())
	if err != nil || !slices.Equal(dropped.GetStatements(), []string{`DROP TABLE "main"."made";`}) {
		t.Fatalf("drop = %v, %v", dropped, err)
	}
	_, err = b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("made")}.Build())
	wantCode(t, err, connect.CodeNotFound)
	_, err = b.db.DropTable(ctx, dbselectv1.DropTableRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("made")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestAssessSchemaChanges(t *testing.T) {
	_, b, id := seeded(t)
	assess := func(changes ...*dbselectv1.TableChange) (*dbselectv1.AssessSchemaChangesResponse, error) {
		return b.db.AssessSchemaChanges(t.Context(), dbselectv1.AssessSchemaChangesRequest_builder{
			Target: dbselectv1.SchemaRef_builder{ConnectionId: proto.String(id), Schema: proto.String("main")}.Build(),
			Changes: []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{
				AlterTable: dbselectv1.TableChanges_builder{Name: proto.String("people"), Changes: changes}.Build(),
			}.Build()},
		}.Build())
	}
	resp, err := assess(add("nick", "TEXT"))
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.GetTables()) != 1 || resp.GetTables()[0].GetName() != "people" || len(resp.GetTables()[0].GetChanges()) != 1 {
		t.Fatalf("assessed %v", resp)
	}
	if got := resp.GetTables()[0].GetChanges()[0]; got.GetWork() != dbselectv1.TableWork_TABLE_WORK_NONE {
		t.Errorf("a column added = %v", got)
	}
	r, err := b.db.GetRelation(t.Context(), dbselectv1.GetRelationRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people")}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := len(r.GetRelation().GetColumns()); got != 3 {
		t.Errorf("assessing changed the table: %d columns", got)
	}
}

func TestReadOnlyRefusesWrites(t *testing.T) {
	s, writer, writable := seeded(t)
	b := s.browser(t)
	id := b.connect(t, saved("notes-locked")).GetId()
	conn, schema, name := proto.String(id), proto.String("main"), proto.String("people")
	commit := func(req dbselectv1.CommitChangesRequest_builder) func(ctx context.Context) error {
		req.ConnectionId, req.Schema, req.Name = conn, schema, name
		return func(ctx context.Context) error {
			_, err := b.db.CommitChanges(ctx, req.Build())
			return err
		}
	}
	writes := map[string]func(ctx context.Context) error{
		"an update": commit(dbselectv1.CommitChangesRequest_builder{Updates: []*dbselectv1.RowUpdate{
			dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{set("name", "no")}}.Build(),
		}}),
		"an insert": commit(dbselectv1.CommitChangesRequest_builder{Inserts: []*dbselectv1.NewRow{
			dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{set("name", "no")}}.Build(),
		}}),
		"a delete": commit(dbselectv1.CommitChangesRequest_builder{Deletes: []*dbselectv1.RowKey{key("1")}}),
		"a schema change": func(ctx context.Context) error {
			_, err := b.db.AlterTable(ctx, dbselectv1.AlterTableRequest_builder{ConnectionId: conn, Schema: schema, Name: name, Changes: []*dbselectv1.TableChange{
				dbselectv1.TableChange_builder{DropColumn: proto.String("score")}.Build(),
			}}.Build())
			return err
		},
		"an import": func(ctx context.Context) error {
			people := importing{b: b, conn: conn}
			imp, err := people.begin(ctx, "name")
			if err == nil {
				_, err = people.rows(ctx, imp, "no")
			}
			return err
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			err := write(t.Context())
			wantCode(t, err, connect.CodeInvalidArgument)
			if got := queryError(t, err).GetCode(); got != "SQLITE_READONLY" {
				t.Errorf("database code = %q", got)
			}
		})
	}
	got, err := b.execute(t.Context(), query(id, "DELETE FROM people"))
	if err != nil || got.kinds() != "started failed finished" || got[1].GetFailed().GetError().GetCode() != "SQLITE_READONLY" {
		t.Errorf("a DELETE statement: %v: %v", err, got)
	}
	if got, want := names(t, b, id), names(t, writer, writable); len(got) != 5 || !slices.Equal(got, want) {
		t.Errorf("read-only rows = %v, writable rows = %v", got, want)
	}
}

func TestExecuteQuery(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()

	got, err := b.execute(ctx, query(id, "SELECT name FROM people ORDER BY id LIMIT 2;\nUPDATE people SET score = score + 1 WHERE id = 1;\nSELECT nope FROM people;\nSELECT 1"))
	if err != nil {
		t.Fatal(err)
	}
	if got.kinds() != "started columns rows done started done started failed finished" {
		t.Fatalf("events = %s", got.kinds())
	}
	if rows := got[2].GetRows().GetRows(); len(rows) != 2 || rows[1].GetCells()[0].GetText() != "Grace" {
		t.Errorf("rows = %v", rows)
	}
	if tag := got[3].GetDone().GetCommandTag(); tag != "SELECT 2" {
		t.Errorf("select tag = %q", tag)
	}
	if done := got[5].GetDone(); done.GetCommandTag() != "UPDATE 1" || done.GetRowsAffected() != 1 {
		t.Errorf("update done = %v", done)
	}
	if failed := got[7].GetFailed(); failed.GetIndex() != 2 || failed.GetError().GetCode() != "SQLITE_ERROR" || !strings.Contains(failed.GetError().GetMessage(), "nope") {
		t.Errorf("failed = %v", failed)
	}
	if finished := got[8].GetFinished(); finished.GetCancelled() {
		t.Errorf("finished = %v", finished)
	}

	capped := dbselectv1.ExecuteQueryRequest_builder{ConnectionId: proto.String(id), ConsoleId: proto.String("tab"), Sql: proto.String("SELECT * FROM people"), MaxRows: proto.Uint32(2)}.Build()
	got, err = b.execute(ctx, capped)
	if err != nil || got.kinds() != "started columns rows done finished" {
		t.Fatalf("capped: %v: %v", err, got)
	}
	if done := got[3].GetDone(); !done.GetTruncated() || !done.GetRowCountCapped() || done.GetRowCount() != 2 || done.GetCommandTag() != "" || len(got[2].GetRows().GetRows()) != 2 {
		t.Errorf("capped done = %v", done)
	}
	capped.SetCountAll(true)
	got, err = b.execute(ctx, capped)
	if err != nil || got.kinds() != "started columns rows done finished" {
		t.Fatalf("counted: %v: %v", err, got)
	}
	if done := got[3].GetDone(); !done.GetTruncated() || done.GetRowCountCapped() || done.GetRowCount() != 5 || done.GetCommandTag() != "SELECT 5" || len(got[2].GetRows().GetRows()) != 2 {
		t.Errorf("counted done = %v", done)
	}

	atCursor := query(id, "SELECT 1;\nSELECT name FROM people WHERE id = 2;\nSELECT 3")
	atCursor.SetCursor(12)
	got, err = b.execute(ctx, atCursor)
	if err != nil || got.kinds() != "started columns rows done finished" {
		t.Fatalf("at the cursor: %v: %v", err, got)
	}
	if started := got[0].GetStarted(); started.GetIndex() != 0 || started.GetOffset() != 10 || started.GetLength() != 36 {
		t.Errorf("at the cursor started = %v", started)
	}
	if rows := got[2].GetRows().GetRows(); len(rows) != 1 || rows[0].GetCells()[0].GetText() != "Grace" {
		t.Errorf("at the cursor rows = %v", rows)
	}

	_, err = b.execute(ctx, query(id, "-- nothing"))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = b.execute(ctx, query("nope", "SELECT 1"))
	wantCode(t, err, connect.CodeUnauthenticated)
}

func TestCancelQuery(t *testing.T) {
	_, b, id := seeded(t)
	cancel := func(queryID string) error {
		_, err := b.db.CancelQuery(t.Context(), dbselectv1.CancelQueryRequest_builder{ConnectionId: proto.String(id), QueryId: proto.String(queryID)}.Build())
		return err
	}
	wantCode(t, cancel("nothing"), connect.CodeNotFound)

	stream, err := b.db.ExecuteQuery(t.Context(), dbselectv1.ExecuteQueryRequest_builder{
		ConnectionId: proto.String(id),
		ConsoleId:    proto.String("tab"),
		QueryId:      proto.String("q1"),
		Sql:          proto.String("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT COUNT(*) FROM n; SELECT 1"),
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if first, err := stream.Receive(); err != nil || !first.HasStarted() {
		t.Fatalf("first event = %v, %v", first, err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := cancel("q1"); err != nil {
		t.Fatal(err)
	}
	done := make(chan events, 1)
	go func() {
		var rest events
		for {
			event, err := stream.Receive()
			if err != nil {
				done <- rest
				return
			}
			rest = append(rest, event)
		}
	}()
	select {
	case rest := <-done:
		if rest.kinds() != "failed finished" || !rest[1].GetFinished().GetCancelled() {
			t.Errorf("after the cancel: %s: %v", rest.kinds(), rest)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the query did not stop")
	}
	wantCode(t, cancel("q1"), connect.CodeNotFound)
}

// A query tab's console holds its transaction between runs, for its own runs alone, until a commit, a rollback,
// its tab closing, or the connection closing ends it.
func TestConsoles(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	conn := proto.String(id)
	on := func(t *testing.T, console, sql string) dbselectv1.TransactionState {
		t.Helper()
		got, err := b.execute(ctx, dbselectv1.ExecuteQueryRequest_builder{ConnectionId: conn, ConsoleId: proto.String(console), Sql: proto.String(sql)}.Build())
		if err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("%s: %v: %v", sql, err, got)
		}
		return got[len(got)-1].GetFinished().GetTransaction()
	}
	listed := func(t *testing.T) map[string]dbselectv1.TransactionState {
		t.Helper()
		resp, err := b.db.ListConsoles(ctx, dbselectv1.ListConsolesRequest_builder{ConnectionId: conn}.Build())
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[string]dbselectv1.TransactionState)
		for _, c := range resp.GetConsoles() {
			out[c.GetId()] = c.GetTransaction()
		}
		return out
	}
	end := func(t *testing.T, console string, commit bool) dbselectv1.TransactionState {
		t.Helper()
		if commit {
			resp, err := b.db.CommitTransaction(ctx, dbselectv1.CommitTransactionRequest_builder{ConnectionId: conn, ConsoleId: proto.String(console)}.Build())
			if err != nil {
				t.Fatal(err)
			}
			return resp.GetTransaction()
		}
		resp, err := b.db.RollbackTransaction(ctx, dbselectv1.RollbackTransactionRequest_builder{ConnectionId: conn, ConsoleId: proto.String(console)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetTransaction()
	}
	const (
		none = dbselectv1.TransactionState_TRANSACTION_STATE_NONE
		open = dbselectv1.TransactionState_TRANSACTION_STATE_OPEN
	)
	begun := func(t *testing.T, console string) {
		t.Helper()
		if tx := on(t, console, "BEGIN"); tx != open {
			t.Fatalf("after BEGIN: %s", tx)
		}
		on(t, console, "INSERT INTO people (name) VALUES ('Barbara')")
		if got := listed(t)[console]; got != open {
			t.Errorf("listed as %s", got)
		}
		if got := names(t, b, id); len(got) != 5 {
			t.Errorf("browsing sees the uncommitted row: %v", got)
		}
	}

	t.Run("commit", func(t *testing.T) {
		begun(t, "a")
		if tx := end(t, "a", true); tx != none {
			t.Errorf("after the commit: %s", tx)
		}
		if got := names(t, b, id); len(got) != 6 {
			t.Errorf("after the commit: %v", got)
		}
		on(t, "a", "DELETE FROM people WHERE name = 'Barbara'")
	})

	t.Run("rollback", func(t *testing.T) {
		begun(t, "a")
		if tx := end(t, "a", false); tx != none {
			t.Errorf("after the rollback: %s", tx)
		}
		if got := names(t, b, id); len(got) != 5 {
			t.Errorf("after the rollback: %v", got)
		}
	})

	t.Run("closing the tab", func(t *testing.T) {
		begun(t, "a")
		if _, err := b.db.CloseConsole(ctx, dbselectv1.CloseConsoleRequest_builder{ConnectionId: conn, ConsoleId: proto.String("a")}.Build()); err != nil {
			t.Fatal(err)
		}
		if _, ok := listed(t)["a"]; ok {
			t.Error("the closed console is listed")
		}
		if got := names(t, b, id); len(got) != 5 {
			t.Errorf("after the close: %v", got)
		}
		if _, err := b.db.CloseConsole(ctx, dbselectv1.CloseConsoleRequest_builder{ConnectionId: conn, ConsoleId: proto.String("a")}.Build()); err != nil {
			t.Errorf("closing it again: %v", err)
		}
	})

	t.Run("a tab that never ran", func(t *testing.T) {
		if tx := end(t, "never", true); tx != none {
			t.Errorf("commit: %s", tx)
		}
		if _, ok := listed(t)["never"]; ok {
			t.Error("a commit opened a console")
		}
		_, err := b.execute(ctx, dbselectv1.ExecuteQueryRequest_builder{ConnectionId: conn, Sql: proto.String("SELECT 1")}.Build())
		wantCode(t, err, connect.CodeInvalidArgument)
	})

	t.Run("disconnecting", func(t *testing.T) {
		begun(t, "b")
		if _, err := b.db.Disconnect(ctx, dbselectv1.DisconnectRequest_builder{ConnectionId: conn}.Build()); err != nil {
			t.Fatal(err)
		}
		again := b.connect(t, saved("notes")).GetId()
		if got := names(t, b, again); len(got) != 5 {
			t.Errorf("after the disconnect: %v", got)
		}
	})
}

func TestExplainAndCascade(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	got, err := b.execute(ctx, dbselectv1.ExecuteQueryRequest_builder{ConnectionId: proto.String(id), ConsoleId: proto.String("tab"), Sql: proto.String("SELECT name FROM people WHERE score > 5"), Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN.Enum()}.Build())
	if err != nil || got.kinds() != "started done finished" {
		t.Fatalf("events = %s: %v", got.kinds(), err)
	}
	if root := got[1].GetDone().GetPlan().GetRoot(); root.GetOperation() != "SELECT" || root.GetChildren()[0].GetRelation() != "people" {
		t.Errorf("plan = %v", root)
	}

	if got, err := b.execute(ctx, query(id, "CREATE TABLE pets (id INTEGER PRIMARY KEY, owner_id INTEGER REFERENCES people (id)); INSERT INTO pets (owner_id) VALUES (1), (1), (2)")); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("pets: %v: %v", err, got)
	}
	conn, schema, name := proto.String(id), proto.String("main"), proto.String("people")
	preview, err := b.db.PreviewDelete(ctx, dbselectv1.PreviewDeleteRequest_builder{ConnectionId: conn, Schema: schema, Name: name, Keys: []*dbselectv1.RowKey{key("1")}}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.GetDependents(); preview.GetTotalRows() != 3 || len(d) != 2 || d[1].GetName() != "pets" || d[1].GetRowCount() != 2 {
		t.Errorf("preview = %v", preview)
	}
	commit, err := b.db.CommitChanges(ctx, dbselectv1.CommitChangesRequest_builder{ConnectionId: conn, Schema: schema, Name: name, Deletes: []*dbselectv1.RowKey{key("1")}, Cascade: proto.Bool(true)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if commit.GetRowsAffected() != 3 || len(commit.GetStatements()) != 2 {
		t.Errorf("commit = %v", commit)
	}
	if got := names(t, b, id); slices.Contains(got, "Ada") || len(got) != 4 {
		t.Errorf("people after the cascade: %v", got)
	}
}

func TestUnsupported(t *testing.T) {
	_, b, id := seeded(t)
	conn := proto.String(id)
	calls := map[string]func(ctx context.Context) error{
		"ListDatabases": func(ctx context.Context) error {
			_, err := b.db.ListDatabases(ctx, dbselectv1.ListDatabasesRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"Connect to another database": func(ctx context.Context) error {
			_, err := b.db.Connect(ctx, dbselectv1.ConnectRequest_builder{Clone: dbselectv1.CloneSource_builder{ConnectionId: conn, Database: proto.String("other")}.Build()}.Build())
			return err
		},
		"ListActivity": func(ctx context.Context) error {
			_, err := b.db.ListActivity(ctx, dbselectv1.ListActivityRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"CancelBackend": func(ctx context.Context) error {
			_, err := b.db.CancelBackend(ctx, dbselectv1.CancelBackendRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"ListServerJobs": func(ctx context.Context) error {
			_, err := b.db.ListServerJobs(ctx, dbselectv1.ListServerJobsRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"ListServerJobRuns": func(ctx context.Context) error {
			_, err := b.db.ListServerJobRuns(ctx, dbselectv1.ListServerJobRunsRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"RunServerJob": func(ctx context.Context) error {
			_, err := b.db.RunServerJob(ctx, dbselectv1.RunServerJobRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"SetServerJobEnabled": func(ctx context.Context) error {
			_, err := b.db.SetServerJobEnabled(ctx, dbselectv1.SetServerJobEnabledRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"CancelBackend cancelling a statement": func(ctx context.Context) error {
			_, err := b.db.CancelBackend(ctx, dbselectv1.CancelBackendRequest_builder{ConnectionId: conn, Pid: proto.Int64(1)}.Build())
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			wantCode(t, call(t.Context()), connect.CodeUnimplemented)
		})
	}
	if got := names(t, b, id); len(got) != 5 {
		t.Errorf("rows after the refusals: %v", got)
	}
}

// fixedColumns is SQLite without its rebuild: an engine whose tables take what ALTER TABLE does, and whose
// columns' types, keys, foreign keys, and checks are fixed.
type fixedColumns struct{ engine.Driver }

func (f fixedColumns) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := f.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return fixedDB{db, db.(engine.TableAlterer)}, nil
}

// fixedDB embeds the interfaces, so the alterers' markers are not its own.
type fixedDB struct {
	engine.DB
	engine.TableAlterer
}

// The server refuses a change the engine lacks the capability for, whatever a client offers.
func TestAlterRefused(t *testing.T) {
	s := startWith(t, sqliteConfig(newFile(t)), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: fixedColumns{sqlite.Driver{}}})
	b := s.browser(t)
	id := b.connect(t, saved("notes")).GetId()
	if got, err := b.execute(t.Context(), query(id, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seeding: %v: %v", err, got)
	}
	changes := map[string]*dbselectv1.TableChange{
		"changing a column's type": dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("score"), DataType: proto.String("TEXT")}.Build()}.Build(),
		"adding a key":             dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"score"}}.Build()}.Build(),
		"adding a check":           dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: proto.String("score > 0")}.Build()}.Build(),
		"dropping a foreign key":   dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("x"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum()}.Build()}.Build(),
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			_, err := b.db.AlterTable(t.Context(), dbselectv1.AlterTableRequest_builder{
				ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people"), Changes: []*dbselectv1.TableChange{change},
			}.Build())
			wantCode(t, err, connect.CodeUnimplemented)
		})
	}
}

// add is a change that adds a nullable column.
func add(name, dataType string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: proto.String(name), DataType: proto.String(dataType), Nullable: proto.Bool(true)}.Build()}.Build()
}

// An engine with the core alone browses and runs SQL, and answers every capability's RPC unimplemented.
func TestCoreAlone(t *testing.T) {
	s := startWith(t, sqliteConfig(newFile(t)), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}})
	b := s.browser(t)
	c := b.connect(t, saved("notes"))
	if len(c.GetCapabilities()) != 0 {
		t.Errorf("capabilities = %v", c.GetCapabilities())
	}
	id := c.GetId()
	ctx := t.Context()
	if got, err := b.execute(ctx, query(id, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seeding: %v: %v", err, got)
	}
	conn, schema, name, console := proto.String(id), proto.String("main"), proto.String("people"), proto.String("tab")
	calls := map[string]func(ctx context.Context) error{
		"CommitChanges": func(ctx context.Context) error {
			_, err := b.db.CommitChanges(ctx, dbselectv1.CommitChangesRequest_builder{ConnectionId: conn, Schema: schema, Name: name, Deletes: []*dbselectv1.RowKey{key("1")}}.Build())
			return err
		},
		"BeginImport": func(ctx context.Context) error {
			_, err := b.db.BeginImport(ctx, dbselectv1.BeginImportRequest_builder{ConnectionId: conn, Schema: schema, Name: name, Columns: []string{"name"}}.Build())
			return err
		},
		"CreateTable": func(ctx context.Context) error {
			_, err := b.db.CreateTable(ctx, dbselectv1.CreateTableRequest_builder{ConnectionId: conn, Schema: schema, Name: proto.String("fresh"), Table: dbselectv1.TableSpec_builder{Columns: []*dbselectv1.ColumnSpec{add("x", "TEXT").GetAddColumn()}}.Build()}.Build())
			return err
		},
		"AlterTable": func(ctx context.Context) error {
			_, err := b.db.AlterTable(ctx, dbselectv1.AlterTableRequest_builder{ConnectionId: conn, Schema: schema, Name: name, Changes: []*dbselectv1.TableChange{add("note", "TEXT")}}.Build())
			return err
		},
		"DropTable": func(ctx context.Context) error {
			_, err := b.db.DropTable(ctx, dbselectv1.DropTableRequest_builder{ConnectionId: conn, Schema: schema, Name: name}.Build())
			return err
		},
		"CommitTransaction": func(ctx context.Context) error {
			_, err := b.db.CommitTransaction(ctx, dbselectv1.CommitTransactionRequest_builder{ConnectionId: conn, ConsoleId: console}.Build())
			return err
		},
		"RollbackTransaction": func(ctx context.Context) error {
			_, err := b.db.RollbackTransaction(ctx, dbselectv1.RollbackTransactionRequest_builder{ConnectionId: conn, ConsoleId: console}.Build())
			return err
		},
		"ExportSchemaDocument": func(ctx context.Context) error {
			_, err := b.document(ctx, dbselectv1.ExportSchemaDocumentRequest_builder{ConnectionId: conn, Path: proto.String(filepath.Join(t.TempDir(), "schema.html"))}.Build(), nil)
			return err
		},
		"RunIndexReport": func(ctx context.Context) error {
			_, err := b.indexReport(ctx, dbselectv1.RunIndexReportRequest_builder{ConnectionId: conn, Schemas: []string{"main"}}.Build())
			return err
		},
		"SuggestIndexes": func(ctx context.Context) error {
			_, _, err := b.suggestIndexes(ctx, dbselectv1.SuggestIndexesRequest_builder{ConnectionId: conn, Statement: proto.String("SELECT 1")}.Build())
			return err
		},
		"MeasureQueries": func(ctx context.Context) error {
			_, err := b.db.MeasureQueries(ctx, dbselectv1.MeasureQueriesRequest_builder{ConnectionId: conn}.Build())
			return err
		},
		"GenerateReadOnlyLoginScript": func(ctx context.Context) error {
			_, err := b.db.GenerateReadOnlyLoginScript(ctx, dbselectv1.GenerateReadOnlyLoginScriptRequest_builder{ConnectionId: conn, Username: proto.String("ai"), Password: proto.String("p")}.Build())
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			wantCode(t, call(t.Context()), connect.CodeUnimplemented)
		})
	}
	if got := names(t, b, id); len(got) != 5 {
		t.Errorf("rows after the refusals: %v", got)
	}
	// An engine that edits no row writes none of a table's.
	r, err := b.db.GetRelation(ctx, dbselectv1.GetRelationRequest_builder{ConnectionId: conn, Schema: schema, Name: name}.Build())
	if err != nil || r.GetRelation().GetRowEdits() != dbselectv1.RowEdits_ROW_EDITS_NONE {
		t.Errorf("row edits %v, %v", r.GetRelation().GetRowEdits(), err)
	}
	_, err = b.db.Connect(ctx, dbselectv1.ConnectRequest_builder{SavedName: proto.String("notes"), ReadOnly: proto.Bool(true)}.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
	resp, err := b.db.ListConsoles(ctx, dbselectv1.ListConsolesRequest_builder{ConnectionId: conn}.Build())
	if err != nil || len(resp.GetConsoles()) != 1 || resp.GetConsoles()[0].GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
		t.Errorf("consoles = %v, %v", resp, err)
	}
}

// optioned is SQLite declaring create options, which its PlanCreate does not read: what the service holds a new
// table to before planning it.
type optioned struct {
	engine.Driver
	options []*dbselectv1.CreateOption
}

func (o optioned) Traits() []engine.Traits {
	traits := o.Driver.Traits()
	for i := range traits {
		traits[i].CreateOptions = o.options
	}
	return traits
}

func TestCreateOptions(t *testing.T) {
	storedAs := dbselectv1.CreateOption_builder{
		Id:    proto.String("stored_as"),
		Label: proto.String("Stored as"),
		Choice: dbselectv1.ChoiceOption_builder{Choices: []*dbselectv1.Choice{
			dbselectv1.Choice_builder{Id: proto.String("heap"), Label: proto.String("Heap")}.Build(),
			dbselectv1.Choice_builder{Id: proto.String("keyed"), Label: proto.String("Keyed"), KeyRequired: proto.Bool(true)}.Build(),
		}}.Build(),
	}.Build()
	declared := engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: optioned{Driver: sqlite.Driver{}, options: []*dbselectv1.CreateOption{storedAs}}}
	keyed := []*dbselectv1.CreateOptionValue{dbselectv1.CreateOptionValue_builder{OptionId: proto.String("stored_as"), Choice: proto.String("keyed")}.Build()}
	create := func(b *browser, conn string, key []string, options []*dbselectv1.CreateOptionValue) error {
		_, err := b.db.CreateTable(t.Context(), dbselectv1.CreateTableRequest_builder{
			ConnectionId: proto.String(conn),
			Schema:       proto.String("main"),
			Name:         proto.String("made"),
			Table: dbselectv1.TableSpec_builder{
				Columns:    []*dbselectv1.ColumnSpec{dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("INTEGER")}.Build()},
				PrimaryKey: key,
				Options:    options,
			}.Build(),
			ValidateOnly: proto.Bool(true),
		}.Build())
		return err
	}
	tests := map[string]struct {
		drivers engine.Drivers
		key     []string
		options []*dbselectv1.CreateOptionValue
		wantErr string
	}{
		"an option of an engine that declares none": {drivers: drivers.All(nil), options: keyed, wantErr: `take no option "stored_as"`},
		"the default choice":                        {drivers: declared},
		"a choice that needs a key, with one":       {drivers: declared, key: []string{"id"}, options: keyed},
		"a choice that needs a key, without one":    {drivers: declared, options: keyed, wantErr: "Stored as Keyed needs a primary key"},
		"a choice the engine does not declare":      {drivers: declared, options: []*dbselectv1.CreateOptionValue{dbselectv1.CreateOptionValue_builder{OptionId: proto.String("stored_as"), Choice: proto.String("orc")}.Build()}, wantErr: `"orc" is not a choice`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := startWith(t, sqliteConfig(newFile(t)), tt.drivers)
			b := s.browser(t)
			err := create(b, b.connect(t, saved("notes")).GetId(), tt.key, tt.options)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantCode(t, err, connect.CodeInvalidArgument)
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
	resp, err := startWith(t, sqliteConfig(newFile(t)), declared).browser(t).db.ListEngines(t.Context(), &dbselectv1.ListEnginesRequest{})
	if err != nil || len(resp.GetEngines()) != 1 || !proto.Equal(resp.GetEngines()[0].GetCreateOptions()[0], storedAs) {
		t.Errorf("engines = %v, %v", resp, err)
	}
}

// untransacted is SQLite whose databases edit rows and hold no transaction, as an engine without them does.
type untransacted struct{ engine.Driver }

func (u untransacted) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := u.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return untransactedDB{DB: db, Editor: db.(engine.Editor)}, nil
}

type untransactedDB struct {
	engine.DB
	engine.Editor
}

// An engine without transactions commits one change a request, so a refusal leaves no change of the request applied.
func TestCommitOneChangeWithoutTransactions(t *testing.T) {
	s := startWith(t, sqliteConfig(newFile(t)), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: untransacted{sqlite.Driver{}}})
	b := s.browser(t)
	c := b.connect(t, saved("notes"))
	if !slices.Contains(c.GetCapabilities(), dbselectv1.Capability_CAPABILITY_EDIT) || slices.Contains(c.GetCapabilities(), dbselectv1.Capability_CAPABILITY_TRANSACTIONS) {
		t.Fatalf("capabilities = %v", c.GetCapabilities())
	}
	id := c.GetId()
	ctx := t.Context()
	if got, err := b.execute(ctx, query(id, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seeding: %v: %v", err, got)
	}
	before := names(t, b, id)
	two := dbselectv1.CommitChangesRequest_builder{
		ConnectionId: proto.String(id),
		Schema:       proto.String("main"),
		Name:         proto.String("people"),
		Deletes:      []*dbselectv1.RowKey{key("4")},
		Updates:      []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{set("name", "Ada L.")}}.Build()},
	}
	_, err := b.db.CommitChanges(ctx, two.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "SQLite applies one change a request: it holds no transaction for more") {
		t.Errorf("err = %v", err)
	}
	if got := names(t, b, id); !slices.Equal(got, before) {
		t.Errorf("a refused commit changed rows: %v", got)
	}

	two.ValidateOnly = proto.Bool(true)
	if planned, err := b.db.CommitChanges(ctx, two.Build()); err != nil || len(planned.GetStatements()) != 2 {
		t.Fatalf("validate only = %v, %v", planned, err)
	}

	one := two
	one.ValidateOnly = nil
	one.Updates = nil
	if committed, err := b.db.CommitChanges(ctx, one.Build()); err != nil || committed.GetRowsAffected() != 1 {
		t.Fatalf("one change = %v, %v", committed, err)
	}
	if got := names(t, b, id); slices.Contains(got, "Linus") || len(got) != len(before)-1 {
		t.Errorf("after one change: %v", got)
	}
}

func TestConnectionsBelongToTheirSession(t *testing.T) {
	s, owner, id := seeded(t)
	stranger := s.browser(t)
	stranger.connect(t, saved("notes"))
	catalog := dbselectv1.GetCatalogRequest_builder{ConnectionId: proto.String(id)}.Build()
	_, err := stranger.db.GetCatalog(t.Context(), catalog)
	wantCode(t, err, connect.CodeUnauthenticated)
	if _, err := stranger.db.Disconnect(t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(id)}.Build()); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.db.GetCatalog(t.Context(), catalog); err != nil {
		t.Errorf("another session's Disconnect closed it: %v", err)
	}
}

func TestDisconnect(t *testing.T) {
	_, b, id := seeded(t)
	other := b.connect(t, saved("notes-locked")).GetId()
	if _, err := b.db.Disconnect(t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(id)}.Build()); err != nil {
		t.Fatal(err)
	}
	state, err := b.db.GetSession(t.Context(), &dbselectv1.GetSessionRequest{})
	if err != nil || len(state.GetConnections()) != 1 || state.GetConnections()[0].GetId() != other {
		t.Errorf("session = %v, %v", state, err)
	}
	_, err = b.db.GetCatalog(t.Context(), dbselectv1.GetCatalogRequest_builder{ConnectionId: proto.String(id)}.Build())
	wantCode(t, err, connect.CodeUnauthenticated)
	if _, err := b.db.Disconnect(t.Context(), dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(id)}.Build()); err != nil {
		t.Errorf("a second Disconnect: %v", err)
	}
}

func TestLicense(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	resp, err := b.licenses.GetLicense(t.Context(), &dbselectv1.GetLicenseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if status := resp.GetStatus(); status.GetState() != dbselectv1.LicenseState_LICENSE_STATE_UNCHOSEN || status.HasLicense() || status.HasTrialStartTime() {
		t.Errorf("a config with no license = %v", status)
	}

	choose := func(free dbselectv1.FreeLicense) (*dbselectv1.LicenseStatus, error) {
		resp, err := b.licenses.ChooseFreeLicense(t.Context(), dbselectv1.ChooseFreeLicenseRequest_builder{License: free.Enum()}.Build())
		return resp.GetStatus(), err
	}
	_, err = choose(dbselectv1.FreeLicense_FREE_LICENSE_UNSPECIFIED)
	wantCode(t, err, connect.CodeInvalidArgument)
	status, err := choose(dbselectv1.FreeLicense_FREE_LICENSE_NONCOMMERCIAL)
	if err != nil {
		t.Fatal(err)
	}
	if status.GetState() != dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL || s.store.Config().License.Free != config.Noncommercial {
		t.Errorf("Noncommercial = %v, saved %+v", status, s.store.Config().License)
	}
	status, err = choose(dbselectv1.FreeLicense_FREE_LICENSE_FREE_TRIAL)
	if err != nil {
		t.Fatal(err)
	}
	today := config.DayOf(time.Now())
	if status.GetState() != dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL || !status.GetTrialStartTime().AsTime().Equal(today.Time()) {
		t.Errorf("the Free Trial = %v", status)
	}
	if saved := s.store.Config().License; saved.Free != config.FreeTrial || saved.TrialStart != today {
		t.Errorf("saved %+v", saved)
	}
	resp, err = b.licenses.GetLicense(t.Context(), &dbselectv1.GetLicenseRequest{})
	if err != nil || resp.GetStatus().GetState() != dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL {
		t.Errorf("GetLicense after the Free Trial = %v, %v", resp, err)
	}

	_, err = b.licenses.ActivateLicense(t.Context(), dbselectv1.ActivateLicenseRequest_builder{Key: proto.String("DBSELECT-1.bm9wZQ.bm9wZQ")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
}
