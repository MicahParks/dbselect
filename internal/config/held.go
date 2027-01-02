package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/MicahParks/dbselect/internal/crash"
)

// heldFor bounds how long a save waits for other processes' saves, and starts again because the file changed under it:
// one that holds the lock longer was stopped, or the file system gives no answer.
const heldFor = 5 * time.Second

// errMoved is a file that something else wrote since it was read.
var errMoved = errors.New("the config file changed while it was being saved")

// hold keeps the other processes from saving the config file until release is called, so that none writes over what
// another did. The lock is on an empty file beside it, which stays; the system ends the lock with the process. A folder
// that takes no locks, and a process that keeps the lock, have the save go on without it.
func (s *Store) hold() (release func()) {
	none := func() {}
	// An earlier save's wait goes on: this one would wait behind it.
	if s.waiting.Load() {
		return none
	}
	path := throughLinks(s.path)
	taken := make(chan *os.File, 1)
	crash.Go(func() {
		var file *os.File
		defer func() { taken <- file }()
		file = lockBeside(path)
	})
	late := time.NewTimer(heldFor)
	defer late.Stop()
	select {
	case file := <-taken:
		if file == nil {
			return none
		}
		return func() { _ = file.Close() }
	case <-late.C:
		s.waiting.Store(true)
		crash.Go(func() {
			if file := <-taken; file != nil {
				_ = file.Close()
			}
			s.waiting.Store(false)
		})
		return none
	}
}

// lockBeside opens and locks the lock file of path, behind those that wait for it, and is nil where there is no lock to
// have.
func lockBeside(path string) *os.File {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil
	}
	file, err := os.OpenFile(filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil
	}
	if err := lock(file); err != nil {
		_ = file.Close()
		return nil
	}
	return file
}

// fileAt is what the file at path holds, nil where there is none.
func fileAt(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// unmoved is errMoved where the file at path no longer holds was: an editor and an earlier version take no lock.
func unmoved(path string, was []byte) func() error {
	return func() error {
		if now, err := fileAt(path); err != nil || !bytes.Equal(now, was) || (now == nil) != (was == nil) {
			return errMoved
		}
		return nil
	}
}
