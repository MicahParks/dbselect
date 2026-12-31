//go:build !windows

package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// fakeSQLite is a program that answers as the sqlite3 shell: its version, and on its standard output a dump.
func fakeSQLite(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sqlite3")
	script := `#!/bin/sh
if [ "$1" = --version ]; then echo '3.53.4 2026-07-24 (64-bit)'; exit 0; fi
printf 'PRAGMA foreign_keys=OFF;\nBEGIN TRANSACTION;\nCOMMIT;\n'
echo 'dumped' >&2
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDumpDatabase(t *testing.T) {
	folder := t.TempDir()
	cfg := offered(t)
	cfg.MCPDumpFolder = folder
	cfg.ToolPaths = map[string]string{"sqlite3": fakeSQLite(t)}
	session := start(t, cfg).client(t)
	unset := offered(t)
	unset.ToolPaths = cfg.ToolPaths
	noFolder := start(t, unset).client(t)
	taken := filepath.Join(folder, "taken.sql")
	if err := os.WriteFile(taken, []byte("the owner's"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := map[string]struct {
		folderless bool
		args       map[string]any
		// file is the dump's name in the folder where the call succeeds; refused, what its error says otherwise.
		file    string
		refused string
	}{
		"a read-write connection's dump, its extension added": {
			args: map[string]any{"connection": "ledger", "file_name": "ledger-backup"},
			file: "ledger-backup.sql",
		},
		"an extension given is not doubled": {
			args: map[string]any{"connection": "ledger", "file_name": "tables.sql", "tables": []map[string]any{{"schema": "main", "name": "people"}}},
			file: "tables.sql",
		},
		"a read-only connection is refused": {
			args:    map[string]any{"connection": "notes", "file_name": "notes"},
			refused: "read-only for AI clients",
		},
		"a connection not offered is refused": {
			args:    map[string]any{"connection": "private", "file_name": "private"},
			refused: "turned on for AI access",
		},
		"no folder set is refused": {
			folderless: true,
			args:       map[string]any{"connection": "ledger", "file_name": "ledger"},
			refused:    "set no folder",
		},
		"a path is refused": {
			args:    map[string]any{"connection": "ledger", "file_name": "../escaped"},
			refused: "not a file's name alone",
		},
		"a folder in the name is refused": {
			args:    map[string]any{"connection": "ledger", "file_name": "sub/inner"},
			refused: "not a file's name alone",
		},
		"a file there is never overwritten": {
			args:    map[string]any{"connection": "ledger", "file_name": "taken"},
			refused: "already exists",
		},
		"a format the engine lacks": {
			args:    map[string]any{"connection": "ledger", "file_name": "ledger", "format": "custom"},
			refused: `format "custom" is none of SQLite's: sql`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			s := session
			if tc.folderless {
				s = noFolder
			}
			var out dumpDatabaseOut
			text, failed := call(t, s, "dump_database", tc.args, &out)
			if tc.refused != "" {
				if !failed || !strings.Contains(text, tc.refused) {
					t.Fatalf("dump_database = %q (failed %v), want a refusal of %q.", text, failed, tc.refused)
				}
				return
			}
			if failed {
				t.Fatalf("dump_database failed: %s", text)
			}
			want := filepath.Join(folder, tc.file)
			data, err := os.ReadFile(want)
			if err != nil || out.File != want || out.Bytes != uint64(len(data)) || !strings.Contains(string(data), "BEGIN TRANSACTION") {
				t.Errorf("Wrote %s (%v) of %d bytes, reported %+v.", want, err, len(data), out)
			}
			if !strings.Contains(out.Command, "sqlite3") || !strings.Contains(out.Command, ".dump") {
				t.Errorf("The command is %q.", out.Command)
			}
		})
	}
	if data, _ := os.ReadFile(taken); string(data) != "the owner's" {
		t.Errorf("The taken file now holds %q.", data)
	}
	entries, _ := os.ReadDir(folder)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".part") {
			t.Errorf("A dump left %s.", e.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(folder), "escaped.sql")); err == nil {
		t.Error("A dump escaped its folder.")
	}
}

// A dump reads what an AI client may read, and writes a file: a person approves it as they do a write.
func TestApproveADump(t *testing.T) {
	folder := t.TempDir()
	cfg := asking(t)
	cfg.MCPDumpFolder = folder
	cfg.ToolPaths = map[string]string{"sqlite3": fakeSQLite(t)}
	s := start(t, cfg)
	p, session := s.person(t), s.client(t)
	args := map[string]any{"connection": "guarded", "file_name": "people", "tables": []map[string]any{{"schema": "main", "name": "people"}, {"schema": "main", "name": "two\nlines"}}}
	file := filepath.Join(folder, "people.sql")

	refused := begin(t, session, "dump_database", args)
	asked := p.waits(t)
	want := "Dump part of the database to a new file.\nFile on this machine: " + file + "\nContent: structure and data\nFormat: sql\nTable: main.people\nTable: \"main.two\\nlines\""
	if asked.Kind != dbselectv1.ApprovalKind_APPROVAL_KIND_DUMP || asked.Text != want {
		t.Errorf("the window shows %v %q, want %q", asked.Kind, asked.Text, want)
	}
	if err := p.approvals.Refuse(asked.ID, ""); err != nil {
		t.Fatal(err)
	}
	if a := <-refused; !a.failed || !strings.Contains(a.text, "refused this request") {
		t.Errorf("failed = %v: %s", a.failed, a.text)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 0 {
		t.Errorf("a refused dump left %v", entries)
	}

	// Moving the folder after the request was shown would write a file nobody was shown.
	moved := begin(t, session, "dump_database", args)
	asked = p.waits(t)
	_, err := s.store.Update(func(c *config.Config) error {
		c.MCPDumpFolder = t.TempDir()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.approvals.Approve(asked.ID, asked.Text); err == nil {
		t.Error("an approval was taken for another folder")
	}
	if a := <-moved; !a.failed || !strings.Contains(a.text, "Nothing ran") {
		t.Errorf("failed = %v: %s", a.failed, a.text)
	}

	_, err = s.store.Update(func(c *config.Config) error {
		c.MCPDumpFolder = folder
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	approved := begin(t, session, "dump_database", args)
	asked = p.waits(t)
	p.approve(t, asked)
	if a := <-approved; a.failed {
		t.Fatal(a.text)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error(err)
	}
	p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_DONE)
}
