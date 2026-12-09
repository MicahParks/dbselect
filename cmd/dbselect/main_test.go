package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
)

func TestVersionLine(t *testing.T) {
	tests := map[string]struct {
		version  string
		released time.Time
		want     string
	}{
		"release":       {version: "1.0.0", released: time.Date(2026, 11, 26, 22, 30, 0, 0, time.FixedZone("", -5*3600)), want: "dbSelect 1.0.0, released 2026-11-27"},
		"no release":    {version: "1.0.0", want: "dbSelect 1.0.0"},
		"source build":  {want: "dbSelect (no version)"},
		"only released": {released: time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC), want: "dbSelect (no version), released 2026-11-26"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := versionLine(tc.version, tc.released); got != tc.want {
				t.Errorf("versionLine() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBridgeCommand(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(config.EnvPath, "")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(elsewhere, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		flatpakID string
		path      string
		want      []string
	}{
		"this binary": {
			want: []string{program, "mcp"},
		},
		"this binary, told a config file away from the default": {
			path: elsewhere,
			want: []string{program, "mcp", "-config", elsewhere},
		},
		"the Flatpak": {
			flatpakID: "app.dbselect.dbSelect",
			want:      []string{"flatpak", "run", "--command=dbselect", "app.dbselect.dbSelect", "mcp"},
		},
		"the Flatpak, told a config file away from the default": {
			flatpakID: "app.dbselect.dbSelect",
			path:      elsewhere,
			want:      []string{"flatpak", "run", "--command=dbselect", "app.dbselect.dbSelect", "mcp", "-config", elsewhere},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			store, err := config.Open(tc.path, "")
			if err != nil {
				t.Fatal(err)
			}
			if got := bridgeCommand(tc.flatpakID, store); !slices.Equal(got, tc.want) {
				t.Errorf("bridgeCommand() = %q, want %q", got, tc.want)
			}
		})
	}
}
