package config

import (
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// leftoverName is what replaceFile names a temporary file.
var leftoverName = regexp.MustCompile(`^\.config-[0-9]+\.json$`)

// leftoverAfter is when a write's temporary file can no longer be another process's in the middle of writing it.
const leftoverAfter = time.Hour

// sweepLeftovers removes the temporary files of writes that were killed: each is a whole or part copy of the config
// file, with any secret in it.
func sweepLeftovers(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !leftoverName.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > leftoverAfter {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}
