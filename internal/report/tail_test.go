package report

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestTail(t *testing.T) {
	tests := map[string]struct {
		log  func(*slog.Logger)
		want string
		not  []string
	}{
		"a connection's name, host, and user are their keys alone": {
			log: func(l *slog.Logger) {
				l.Info("connected", "name", "prod-billing", "engine", "ENGINE_POSTGRESQL", "host", "db.acme.internal", "username", "ada", "readOnly", true)
			},
			want: "INFO connected name=… engine=ENGINE_POSTGRESQL host=… username=… readOnly=true",
			not:  []string{"prod-billing", "acme", "ada"},
		},
		"the licensee is its key alone": {
			log: func(l *slog.Logger) {
				l.Info("licensed", "licensee", "Acme Inc", "kind", "KIND_ORGANIZATION", "seats", 10)
			},
			want: "INFO licensed licensee=… kind=KIND_ORGANIZATION seats=10",
			not:  []string{"Acme"},
		},
		"an error is its Go type alone": {
			log: func(l *slog.Logger) {
				l.Error("query failed", "error", &pgconn.PgError{Message: "duplicate key value (card)=(4111 1111)"}, "rows", 3)
			},
			want: "ERROR query failed error=*pgconn.PgError rows=3",
			not:  []string{"4111", "duplicate"},
		},
		"an error under any key": {
			log:  func(l *slog.Logger) { l.Warn("the keyring did not answer", "cause", errors.New("item prod")) },
			want: "WARN the keyring did not answer cause=*errors.errorString",
			not:  []string{"prod"},
		},
		"a path is its key alone": {
			log: func(l *slog.Logger) {
				l.Warn("config file stores secrets", "path", "/home/ada/.config/dbselect/config.json")
			},
			want: "WARN config file stores secrets path=…",
			not:  []string{"ada"},
		},
		"a spelled key that holds a string with a space is quoted": {
			log: func(l *slog.Logger) {
				l.Info("MCP tool called", "tool", "list tables", "duration", 12*time.Millisecond, "failed", false)
			},
			want: `INFO MCP tool called tool="list tables" duration=12ms failed=false`,
		},
		"a spelled key holding a value it never spells is its key alone": {
			log:  func(l *slog.Logger) { l.Info("odd", "engine", []string{"x"}) },
			want: "INFO odd engine=…",
		},
		"a group's keys": {
			log:  func(l *slog.Logger) { l.Info("grouped", slog.Group("db", "engine", "mysql", "host", "h1")) },
			want: "INFO grouped db.engine=… db.host=…",
			not:  []string{"h1"},
		},
		"attributes given ahead and a group": {
			log: func(l *slog.Logger) {
				l.With("engine", "sqlite", "file", "/data/secret.db").WithGroup("call").Info("ran", "rows", 2, "sql", "SELECT 1")
			},
			want: "INFO ran engine=sqlite file=… call.rows=… call.sql=…",
			not:  []string{"secret.db", "SELECT"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var passed strings.Builder
			tail := Tail(slog.NewTextHandler(&passed, nil))
			tt.log(slog.New(tail))
			lines := tail.Lines()
			if len(lines) != 1 {
				t.Fatalf("lines = %q", lines)
			}
			line := lines[0]
			if _, err := time.Parse(time.RFC3339, strings.Fields(line)[0]); err != nil || !strings.HasSuffix(line, tt.want) {
				t.Fatalf("line = %q, want it to end %q", line, tt.want)
			}
			for _, not := range tt.not {
				if strings.Contains(line, not) {
					t.Errorf("the scrubbed line holds %q: %s", not, line)
				}
				if !strings.Contains(passed.String(), not) {
					t.Errorf("standard error lost %q: %s", not, passed.String())
				}
			}
		})
	}

	t.Run("100 lines of 500 bytes at most in memory, and the file holds them", func(t *testing.T) {
		dir := t.TempDir()
		tail := Tail(slog.DiscardHandler)
		l := slog.New(tail)
		l.Info("before the file")
		if err := tail.keep(filepath.Join(dir, "current.txt"), filepath.Join(dir, "previous.txt")); err != nil {
			t.Fatal(err)
		}
		for range 150 {
			l.Info(strings.Repeat("é", 400))
		}
		lines := tail.Lines()
		if len(lines) != maxLines || len(lines[0]) > maxLine || !strings.HasSuffix(lines[0], "é") {
			t.Fatalf("%d lines, the first %d bytes", len(lines), len(lines[0]))
		}
		data, err := os.ReadFile(filepath.Join(dir, "current.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(data), "\n"); got != 151 || !strings.Contains(string(data), "before the file") {
			t.Fatalf("the file holds %d lines", got)
		}
		if info, _ := os.Stat(filepath.Join(dir, "current.txt")); info.Mode().Perm() != 0o600 {
			t.Fatalf("the log's mode is %v", info.Mode().Perm())
		}
	})

	t.Run("the file keeps its newer half at 256 KiB", func(t *testing.T) {
		dir := t.TempDir()
		tail := Tail(slog.DiscardHandler)
		if err := tail.keep(filepath.Join(dir, "current.txt"), filepath.Join(dir, "previous.txt")); err != nil {
			t.Fatal(err)
		}
		l := slog.New(tail)
		for i := range 1000 {
			l.Info(strings.Repeat("x", 450), "count", i)
		}
		info, err := os.Stat(filepath.Join(dir, "current.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > maxLog {
			t.Fatalf("the log is %d bytes", info.Size())
		}
		if lines := lastLines(filepath.Join(dir, "current.txt")); !strings.HasSuffix(lines[len(lines)-1], "count=999") {
			t.Fatalf("the last line is %q", lines[len(lines)-1])
		}
	})

	t.Run("the file is cut where it is, its folder closed to a new one", func(t *testing.T) {
		dir := t.TempDir()
		tail := Tail(slog.DiscardHandler)
		if err := tail.keep(filepath.Join(dir, "current.txt"), filepath.Join(dir, "previous.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		l := slog.New(tail)
		for range 1000 {
			l.Info(strings.Repeat("x", 450))
		}
		info, err := os.Stat(filepath.Join(dir, "current.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > maxLog {
			t.Fatalf("the log is %d bytes", info.Size())
		}
	})
}
