package files

import "github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"

var (
	_ filedb.Changing = (*backupTable)(nil)
	_ filedb.Changing = (*csvTable)(nil)
	_ filedb.Changing = (*dumpTable)(nil)
)

// Changed is an error once a file of the backup is no longer the one that was opened.
func (t *backupTable) Changed() error { return t.source.backup.Changed() }

// Changed is an error once the file is no longer the one that was opened.
func (t *csvTable) Changed() error { return t.changed() }
