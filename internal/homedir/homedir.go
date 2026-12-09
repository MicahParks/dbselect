// Package homedir expands a path the customer typed.
package homedir

import (
	"os"
	"path/filepath"
	"strings"
)

// Expand is path with a leading ~/ taken as the home directory, or path itself where there is none.
func Expand(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return path
}
