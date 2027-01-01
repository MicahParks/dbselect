package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteSweepsLeftovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	files := map[string]struct {
		age   time.Duration
		stays bool
	}{
		".config-123.json":   {age: 2 * time.Hour},
		".config-456.json":   {age: time.Minute, stays: true},
		".config-mine.json":  {age: 48 * time.Hour, stays: true},
		"config.backup.json": {age: 48 * time.Hour, stays: true},
	}
	for name, f := range files {
		at := time.Now().Add(-f.age)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := New(path, Default()).Update(func(c *Config) error { c.PoolSize = 3; return nil }); err != nil {
		t.Fatal(err)
	}
	for name, f := range files {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != f.stays {
			t.Errorf("%s: %v, and it should stay: %v", name, err, f.stays)
		}
	}
}
