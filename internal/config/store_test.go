package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStoreUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dbselect", "config.json")
	store := New(path, Default())
	notes := Connection{Name: "notes", Engine: "sqlite", File: "/data/notes.db"}

	cfg, err := store.Update(func(c *Config) error {
		c.Connections = append(c.Connections, notes)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Connections) != 1 || len(store.Config().Connections) != 1 {
		t.Fatalf("config = %+v", cfg)
	}
	const onlyNotes = `{
  "connections": [
    {
      "name": "notes",
      "engine": "sqlite",
      "file": "/data/notes.db"
    }
  ]
}
`
	if got := readFile(t, path); got != onlyNotes {
		t.Fatalf("the file holds more than what differs from the defaults:\n%s", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the file's mode is %v", info.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".config-*")); len(left) != 0 {
		t.Errorf("temporary files were left: %v", left)
	}

	t.Run("a change made by hand is kept", func(t *testing.T) {
		byHand := `{"poolSize": 9, "connections": [{"name": "by-hand", "url": "postgres://h/d?a=1&b=2"}]}`
		if err := os.WriteFile(path, []byte(byHand), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := store.Update(func(c *Config) error {
			c.License = License{Key: "DBSELECT-1.a.b", Free: FreeTrial, TrialStart: DayOf(time.Date(2026, 11, 19, 15, 0, 0, 0, time.UTC))}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.PoolSize != 9 || len(cfg.Connections) != 1 || cfg.Connections[0].Name != "by-hand" {
			t.Errorf("config = %+v", cfg)
		}
		got := readFile(t, path)
		for _, want := range []string{`"poolSize": 9`, `"url": "postgres://h/d?a=1&b=2"`, `"key": "DBSELECT-1.a.b"`, `"free": "free-trial"`, `"trialStart": "2026-11-19"`} {
			if !strings.Contains(got, want) {
				t.Errorf("the file lacks %s:\n%s", want, got)
			}
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("a rewrite left the file readable by others: %v, %v", info.Mode().Perm(), err)
		}
	})

	t.Run("a setting put back to its default leaves the file", func(t *testing.T) {
		if _, err := store.Update(func(c *Config) error {
			c.PoolSize = Default().PoolSize
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, path); strings.Contains(got, "poolSize") {
			t.Errorf("the file still names poolSize:\n%s", got)
		}
	})

	t.Run("a zero that is not the default is written", func(t *testing.T) {
		if _, err := store.Update(func(c *Config) error {
			c.ExactCountThreshold = 0
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, path); !strings.Contains(got, `"exactCountThreshold": 0`) {
			t.Errorf("the file lost the zero:\n%s", got)
		}
	})

	before := readFile(t, path)
	held := store.Config()
	unchanged := func(t *testing.T) {
		t.Helper()
		if got := readFile(t, path); got != before {
			t.Errorf("the file changed:\n%s", got)
		}
		if got := store.Config(); got.License != held.License || len(got.Connections) != len(held.Connections) || got.PoolSize != held.PoolSize {
			t.Errorf("the held config changed: %+v", got)
		}
	}

	t.Run("the change's own error is returned as it is", func(t *testing.T) {
		mine := errors.New("mine")
		if _, err := store.Update(func(*Config) error { return mine }); err != mine {
			t.Fatalf("err = %v", err)
		}
		unchanged(t)
	})

	t.Run("a change the rules refuse is not written", func(t *testing.T) {
		_, err := store.Update(func(c *Config) error {
			c.Connections = append(c.Connections, Connection{Name: "by-hand", URL: "postgres://x/y"})
			return nil
		})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `name "by-hand" is already used`) {
			t.Fatalf("err = %v", err)
		}
		unchanged(t)
	})

	t.Run("a file broken by hand is not overwritten", func(t *testing.T) {
		const broken = `{"poolSize": `
		if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := store.Update(func(c *Config) error {
			c.PoolSize = 2
			return nil
		})
		if err == nil || errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "changed by hand") {
			t.Fatalf("err = %v, want an error that is not the caller's", err)
		}
		if got := readFile(t, path); got != broken {
			t.Errorf("the broken file was overwritten:\n%s", got)
		}
	})

	t.Run("a file that is gone is written again from what is held", func(t *testing.T) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		cfg, err := store.Update(func(c *Config) error {
			c.PoolSize = 3
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.License != held.License || len(cfg.Connections) != 1 || cfg.PoolSize != 3 {
			t.Errorf("config = %+v", cfg)
		}
		if got := readFile(t, path); !strings.Contains(got, `"name": "by-hand"`) {
			t.Errorf("the file lost what was held:\n%s", got)
		}
	})
}

func TestStoreUpdateLeavesTheHeldConfig(t *testing.T) {
	refused := errors.New("refused")
	tests := map[string]struct {
		change func(*Config)
	}{
		"a connection": {
			change: func(c *Config) { c.Connections[0].Name = "changed" },
		},
		"a chart": {
			change: func(c *Config) { c.Charts[0].Title = "changed" },
		},
		"a dashboard": {
			change: func(c *Config) { c.Dashboards[0].Title = "changed" },
		},
		"a saved query": {
			change: func(c *Config) { c.SavedQueries[0].Name = "changed" },
		},
		"a snippet": {
			change: func(c *Config) { c.Snippets[0].Letters = "changed" },
		},
		"a built-in snippet turned off": {
			change: func(c *Config) { c.SnippetsOff[0] = "changed" },
		},
		"a tool path": {
			change: func(c *Config) { c.ToolPaths["sqlite3"] = "/changed" },
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			held := Default()
			held.Connections = []Connection{{Name: "notes", Engine: "sqlite", File: "/data/notes.db"}}
			held.Charts = []Chart{{ID: "c1", Title: "Notes", Connection: "notes", SQL: "SELECT 1", ChartSpec: ChartSpec{Type: ChartBar, X: "a", Y: []string{"b"}}}}
			held.Dashboards = []Dashboard{{ID: "d1", Title: "Notes", Connection: "notes"}}
			held.SavedQueries = []SavedQuery{{ID: "q1", Name: "Notes", SQL: "SELECT 1"}}
			held.Snippets = []Snippet{{ID: "s1", Letters: "big", SQL: "SELECT 1"}}
			held.SnippetsOff = []string{"upd"}
			held.ToolPaths = map[string]string{"sqlite3": "/usr/bin/sqlite3"}
			// No file yet: Update starts from the config the Store holds.
			store := New(filepath.Join(t.TempDir(), "config.json"), held)
			if _, err := store.Update(func(c *Config) error {
				tc.change(c)
				return refused
			}); err != refused {
				t.Fatalf("err = %v", err)
			}
			got := store.Config()
			if got.Connections[0].Name != "notes" || got.Charts[0].Title != "Notes" || got.Dashboards[0].Title != "Notes" || got.SavedQueries[0].Name != "Notes" || got.Snippets[0].Letters != "big" || got.SnippetsOff[0] != "upd" || got.ToolPaths["sqlite3"] != "/usr/bin/sqlite3" {
				t.Errorf("a refused change reached the held config: %+v", got)
			}
		})
	}
}

func TestStoreWritesThroughALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "config.json")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	store, err := Open(link, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(func(c *Config) error {
		c.PoolSize = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced by a file: %v, %v", info.Mode(), err)
	}
	if got := readFile(t, target); !strings.Contains(got, `"poolSize": 2`) {
		t.Errorf("the link's target was not written:\n%s", got)
	}
}

func TestStoreWithoutAPath(t *testing.T) {
	_, err := New("", Default()).Update(func(*Config) error { return nil })
	if err == nil || !strings.Contains(err.Error(), EnvPath) {
		t.Fatalf("err = %v", err)
	}
}

func TestMCPToken(t *testing.T) {
	tests := map[string]struct {
		change    func(c *Config)
		wantToken bool
		wantErr   string
	}{
		"off, no token is made":     {change: func(c *Config) { c.PoolSize = 2 }},
		"turned on, one is made":    {change: func(c *Config) { c.MCPEnabled = true }, wantToken: true},
		"a short one is refused":    {change: func(c *Config) { c.MCPToken = "short" }, wantErr: "mcpToken"},
		"a host beyond loopback":    {change: func(c *Config) { c.MCPListenAddr = "0.0.0.0:7432" }, wantErr: "is not this machine's own"},
		"a listen address's port":   {change: func(c *Config) { c.MCPListenAddr = "localhost" }, wantErr: "not a host and a port"},
		"one written by hand stays": {change: func(c *Config) { c.MCPEnabled, c.MCPToken = true, strings.Repeat("x", 32) }, wantToken: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store := New(filepath.Join(t.TempDir(), "config.json"), Default())
			cfg, err := store.Update(func(c *Config) error {
				tt.change(c)
				return nil
			})
			if tt.wantErr != "" {
				if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want ErrInvalid containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (cfg.MCPToken != "") != tt.wantToken || (tt.wantToken && len(cfg.MCPToken) < minMCPToken) {
				t.Errorf("MCPToken = %q", cfg.MCPToken)
			}
		})
	}
	if first, second := NewMCPToken(), NewMCPToken(); first == second {
		t.Error("two tokens are the same")
	}
}

func TestWatch(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "config.json"), Default())
	var seen []bool
	store.Watch(func(c Config) {
		seen = append(seen, c.MCPEnabled)
		_ = store.Config()
	})
	for _, on := range []bool{true, false} {
		if _, err := store.Update(func(c *Config) error {
			c.MCPEnabled = on
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Update(func(c *Config) error { return errors.New("refused") }); err == nil {
		t.Fatal("a refused change saved")
	}
	if len(seen) != 2 || !seen[0] || seen[1] {
		t.Errorf("seen = %v", seen)
	}
}

func TestRestartRequired(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "config.json"), Default())
	steps := []struct {
		name   string
		change func(c *Config)
		want   bool
	}{
		{"a limit applies as it is saved", func(c *Config) { c.PoolSize = 2 }, false},
		{"so does a timeout", func(c *Config) { c.QueryTimeout = Duration(time.Second) }, false},
		{"the MCP server's address applies as it is saved", func(c *Config) { c.MCPListenAddr = "127.0.0.1:0" }, false},
		{"the sweep interval waits for a restart", func(c *Config) { c.SessionSweepInterval = Duration(time.Hour) }, true},
		{"put back, nothing waits", func(c *Config) { c.SessionSweepInterval = Default().SessionSweepInterval }, false},
	}
	for _, step := range steps {
		if _, err := store.Update(func(c *Config) error {
			step.change(c)
			return nil
		}); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := store.RestartRequired(); got != step.want {
			t.Fatalf("%s: RestartRequired = %t", step.name, got)
		}
	}
	if store.Started().MCPListenAddr != Default().MCPListenAddr {
		t.Errorf("Started changed: %+v", store.Started())
	}
}
