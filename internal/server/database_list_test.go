package server

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// databaseLists names each list with its databases, in the file's order.
func (b *browser) databaseLists(t *testing.T) string {
	t.Helper()
	resp, err := b.lists.ListDatabaseLists(t.Context(), &dbselectv1.ListDatabaseListsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range resp.GetDatabaseLists() {
		var databases []string
		for _, d := range l.GetDatabases() {
			databases = append(databases, strings.TrimSuffix(d.GetConnection()+"/"+d.GetDatabase(), "/"))
		}
		out = append(out, l.GetName()+": "+strings.Join(databases, " "))
	}
	return strings.Join(out, "; ")
}

func databaseList(name string, databases ...string) *dbselectv1.DatabaseList {
	b := dbselectv1.DatabaseList_builder{Name: proto.String(name)}
	for _, d := range databases {
		connection, database, _ := strings.Cut(d, "/")
		b.Databases = append(b.Databases, dbselectv1.ListedDatabase_builder{Connection: proto.String(connection), Database: proto.String(database)}.Build())
	}
	return b.Build()
}

func (b *browser) createDatabaseList(t *testing.T, list *dbselectv1.DatabaseList) (*dbselectv1.DatabaseList, error) {
	t.Helper()
	resp, err := b.lists.CreateDatabaseList(t.Context(), dbselectv1.CreateDatabaseListRequest_builder{DatabaseList: list}.Build())
	return resp.GetDatabaseList(), err
}

// TestDatabaseLists makes, changes, and deletes lists of databases through DatabaseListService, and follows a
// connection's rename and delete.
func TestDatabaseLists(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	update := func(l *dbselectv1.DatabaseList) error {
		_, err := b.lists.UpdateDatabaseList(t.Context(), dbselectv1.UpdateDatabaseListRequest_builder{DatabaseList: l}.Build())
		return err
	}
	remove := func(id string) error {
		_, err := b.lists.DeleteDatabaseList(t.Context(), dbselectv1.DeleteDatabaseListRequest_builder{Id: proto.String(id)}.Build())
		return err
	}
	tenants, err := b.createDatabaseList(t, databaseList("Tenants", "notes", "notes/b", "notes-locked"))
	if err != nil || tenants.GetId() == "" {
		t.Fatalf("create = %v, %v", tenants, err)
	}
	ghost := databaseList("Ghost", "notes")
	ghost.SetId("missing")
	refused := map[string]struct {
		call func() error
		want connect.Code
	}{
		"no name":                              {call: func() error { _, err := b.createDatabaseList(t, databaseList(" ", "notes")); return err }, want: connect.CodeInvalidArgument},
		"no database":                          {call: func() error { _, err := b.createDatabaseList(t, databaseList("Empty")); return err }, want: connect.CodeInvalidArgument},
		"an update of an id that is not saved": {call: func() error { return update(ghost) }, want: connect.CodeNotFound},
		"a delete of an id that is not saved":  {call: func() error { return remove("missing") }, want: connect.CodeNotFound},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) { wantCode(t, tt.call(), tt.want) })
	}
	tenants.SetName("Customers")
	if err := update(tenants); err != nil {
		t.Fatal(err)
	}
	if got := b.databaseLists(t); got != "Customers: notes notes/b notes-locked" {
		t.Fatalf("lists = %s", got)
	}

	renamed := savedFile("journal", s.store.Config().Connections[0].File)
	if _, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: renamed}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := b.databaseLists(t); got != "Customers: journal journal/b notes-locked" {
		t.Errorf("after a connection's rename: %s", got)
	}
	if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("journal")}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := b.databaseLists(t); got != "Customers: journal journal/b notes-locked" {
		t.Errorf("after a connection's delete: %s", got)
	}
	if err := remove(tenants.GetId()); err != nil {
		t.Fatal(err)
	}
	if got := b.databaseLists(t); got != "" || strings.Contains(s.file(t), "databaseLists") {
		t.Errorf("after the delete: %s, and the file:\n%s", got, s.file(t))
	}
}

// TestDatabaseListsTransfer exports the lists with the databases of the connections carried alone, and imports them
// where their connections are saved.
func TestDatabaseListsTransfer(t *testing.T) {
	source := start(t, sqliteConfig(newFile(t))).browser(t)
	for _, l := range []*dbselectv1.DatabaseList{databaseList("Tenants", "notes", "notes-locked", "deleted"), databaseList("Locked", "notes-locked")} {
		if _, err := source.createDatabaseList(t, l); err != nil {
			t.Fatal(err)
		}
	}
	export := func(req *dbselectv1.ExportConfigRequest) string {
		t.Helper()
		resp, err := source.configs.ExportConfig(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetJson()
	}
	if plain := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}}.Build()); strings.Contains(plain, "databaseLists") {
		t.Errorf("an export without the lists:\n%s", plain)
	}
	part := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}, DatabaseLists: proto.Bool(true)}.Build())
	if !strings.Contains(part, `"name": "Tenants"`) || strings.Contains(strings.ToLower(part), "locked") || strings.Contains(part, "deleted") {
		t.Errorf("an export of one connection's:\n%s", part)
	}
	whole := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes", "notes-locked"}, DatabaseLists: proto.Bool(true)}.Build())

	target := start(t, sqliteConfig(newFile(t)))
	b := target.browser(t)
	if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("notes-locked")}.Build()); err != nil {
		t.Fatal(err)
	}
	preview, err := b.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(whole)}.Build())
	if err != nil || preview.GetDatabaseListCount() != 2 {
		t.Fatalf("preview = %v, %v", preview, err)
	}
	if _, err := b.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Connections: []string{"notes"}}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := b.databaseLists(t); got != "" {
		t.Errorf("lists that were not chosen were imported: %s", got)
	}
	for range 2 {
		if _, err := b.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), DatabaseLists: proto.Bool(true)}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.databaseLists(t); got != "Tenants: notes" {
		t.Errorf("lists after importing twice: %s", got)
	}
}
