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
	// What is a database opens by itself, so the folder says that it passed it over.
	file(t, folder, "shop.ACCDB", "x")
	file(t, folder, "shop.sql", "-- MySQL dump 10.13  Distrib 8.0.36, for Linux (x86_64)\n--\nCREATE TABLE `a` (`id` int);\n")
	file(t, folder, "notes.zip", "no zip file")
	files, unopened := inFolders([]*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &folder}.Build()})
	var passed []string
	for _, f := range unopened {
		passed = append(passed, filepath.Base(f.GetPath())+" "+f.GetReason())
	}
	const why = ", which opens by itself and not with a folder's files"
	if len(files) != 2 {
		t.Errorf("%d files of the folder open", len(files))
	}
	equal(t, "what was passed over", passed, []string{"shop.ACCDB it is an Access database" + why, "shop.sql it is a dump or a backup" + why})
	alone := t.TempDir()
	file(t, alone, "shop.mdb", "x")
	_, err = Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &alone}.Build()}})
	if err == nil || !strings.HasSuffix(err.Error(), "it is a folder with no data file directly in it. shop.mdb in it is an Access database: open it by itself") {
		t.Errorf("a folder of a database: %v", err)
	}
	empty := t.TempDir()
	_, err = Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &empty}.Build()}})
	if err == nil || !strings.HasSuffix(err.Error(), "it is a folder with no data file directly in it") {
		t.Errorf("an empty folder: %v", err)
	}
}
