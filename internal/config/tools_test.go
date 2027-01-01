package config

import (
	"maps"
	"strings"
	"testing"
)

func TestToolSettings(t *testing.T) {
	cases := map[string]struct {
		json    string
		wantErr string
	}{
		"tool paths and the dump folder by full paths": {json: `{"toolPaths":{"pg_dump":"/opt/pg/bin/pg_dump","gbak":"/opt/firebird/bin/gbak"},"mcpDumpFolder":"/home/me/dumps"}`},
		"no folder is the tool refused":                {json: `{"mcpDumpFolder":""}`},
		"a tool dbSelect does not run":                 {json: `{"toolPaths":{"rm":"/bin/rm"}}`, wantErr: `toolPaths names "rm"`},
		"a tool path not a full one":                   {json: `{"toolPaths":{"pg_dump":"bin/pg_dump"}}`, wantErr: "toolPaths pg_dump is \"bin/pg_dump\", which is not a full path"},
		"a dump folder not a full one":                 {json: `{"mcpDumpFolder":"dumps"}`, wantErr: `mcpDumpFolder "dumps" is not a full path`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parse([]byte(tc.json))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("parse refused it: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("parse = %v, want an error holding %q.", err, tc.wantErr)
			}
		})
	}
}

func TestToolSettingsCarried(t *testing.T) {
	from := Default()
	from.ToolPaths = map[string]string{"pg_dump": "/opt/pg18/bin/pg_dump"}
	from.MCPDumpFolder = "/home/me/dumps"
	data, err := from.Export(t.Context(), Export{Settings: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := ParseImport(data, "")
	if err != nil {
		t.Fatal(err)
	}
	onto := Default()
	onto.ToolPaths = map[string]string{"gbak": "/opt/firebird/bin/gbak", "pg_dump": "/usr/bin/pg_dump"}
	kept := onto.ToolPaths
	if err := imported.ApplySettings(&onto); err != nil || onto.MCPDumpFolder != "" || !maps.Equal(onto.ToolPaths, kept) {
		t.Fatalf("The settings alone brought %q and %v, %v.", onto.MCPDumpFolder, onto.ToolPaths, err)
	}
	if err := imported.ApplyGuarded(&onto); err != nil {
		t.Fatal(err)
	}
	if onto.MCPDumpFolder != "/home/me/dumps" || onto.ToolPaths["pg_dump"] != "/opt/pg18/bin/pg_dump" || onto.ToolPaths["gbak"] != "/opt/firebird/bin/gbak" {
		t.Errorf("Imported %q and %v, want the file's folder and its tool path beside the config's.", onto.MCPDumpFolder, onto.ToolPaths)
	}
	if kept["pg_dump"] != "/usr/bin/pg_dump" {
		t.Error("The import changed the config's own map, which the Store shares.")
	}
	if out, err := sparse(Default()); err != nil || strings.Contains(string(out), "toolPaths") {
		t.Errorf("The default config writes its tool paths: %s %v", out, err)
	}
}
