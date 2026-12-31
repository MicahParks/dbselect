// Package homedir expands a path the customer typed.
package homedir

import (
	"os"
	"path/filepath"
	"strings"
)

// Expand is path with a leading ~/, or Windows' ~\, taken as the home directory, or path itself where there is none.
func Expand(path string) string {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		rest, ok = strings.CutPrefix(path, "~"+string(filepath.Separator))
	}
	if ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return path
}
