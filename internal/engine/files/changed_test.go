package files

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
)

// TestBackupWrittenOver reads a backup that the next one is written over meanwhile: every row is of one, or none is.
func TestBackupWrittenOver(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "shop.bak")
	whole, err := os.ReadFile("testdata/shop.bak")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	db, ok, err := openBackup(t.Context(), []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}, "")
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	t.Cleanup(db.Close)
	s, release := db.(*backupDB).open()
	defer release()
	for _, held := range s.tables {
		table := held.(*backupTable)
		if table.Unread != "" || table.Count() < 3 {
			continue
		}
		rows, err := table.Scan(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if !rows.Next(t.Context()) {
			t.Fatal("no row", rows.Err())
		}
		if err := os.WriteFile(path, append(bytes.Clone(whole), 0), 0o600); err != nil {
			t.Fatal(err)
		}
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}
		for rows.Next(t.Context()) {
		}
		if err := rows.Err(); !errors.As(err, new(*bakfile.ChangedError)) {
			t.Errorf("the scan ended with %v", err)
		}
		return
	}
	t.Fatal("no table to read")
}
