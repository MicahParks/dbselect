//go:build unix

package files

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dumpfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestPipe opens pipes no one writes to, which a plain open waits on without end.
func TestPipe(t *testing.T) {
	folder := t.TempDir()
	file(t, folder, "ok.csv", "a\n1\n")
	for _, name := range []string{"x.csv", "x.json", "x.xlsx", "x.dbf", "x.sql", "ok.dbt"} {
		if err := syscall.Mkfifo(filepath.Join(folder, name), 0o600); err != nil {
			t.Skip(err)
		}
	}
	answers := make(chan string)
	go func() {
		defer close(answers)
		for _, name := range []string{"x.csv", "x.json", "x.xlsx", "x.dbf", "x.sql"} {
			path := filepath.Join(folder, name)
			_, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
			if err == nil || !strings.Contains(err.Error(), "not a file") {
				answers <- name + " opened, or said otherwise"
			}
			if dumpfile.Is(path) {
				answers <- name + " is a dump"
			}
		}
		db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &folder}.Build()}})
		if err != nil {
			answers <- "its folder: " + err.Error()
			return
		}
		db.Close()
	}()
	late := time.After(20 * time.Second)
	for {
		select {
		case said, more := <-answers:
			if !more {
				return
			}
			t.Error(said)
		case <-late:
			t.Fatal("waits on a pipe")
		}
	}
}
