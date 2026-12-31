package files

import (
	"path/filepath"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestFolder(t *testing.T) {
	folder := t.TempDir()
	file(t, folder, "b.csv", "id\n1\n")
	file(t, folder, "a.JSON", `[{"id":1}]`)
	file(t, folder, "readme.txt", "no table")
	file(t, folder, "~$b.xlsx", "x")
	file(t, folder, ".hidden.csv", "id\n1\n")
	db := open(t, dbselectv1.DataFile_builder{Path: &folder}.Build())
	catalog, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range catalog[0].GetRelations() {
		names = append(names, r.GetName()+" "+filepath.Base(r.GetComment()))
	}
	equal(t, "a folder's tables", names, []string{"a a.JSON", "b b.csv"})
	empty := t.TempDir()
	_, err = Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &empty}.Build()}})
	if err == nil || !strings.HasSuffix(err.Error(), "it is a folder with no data file directly in it") {
		t.Errorf("an empty folder: %v", err)
	}
}
