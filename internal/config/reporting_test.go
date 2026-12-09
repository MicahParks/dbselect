package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReporting(t *testing.T) {
	answered := Reporting{CrashReports: true, UsageAnalytics: true, UpdateCheck: true, Chosen: DayOf(time.Date(2026, 11, 26, 14, 0, 0, 0, time.UTC))}
	parsed := map[string]struct {
		json    string
		want    Reporting
		wantErr string
	}{
		"unanswered by default":          {json: `{}`},
		"answered with all on":           {json: `{"reporting":{"crashReports":true,"usageAnalytics":true,"updateCheck":true,"chosen":"2026-11-26"}}`, want: answered},
		"answered with all off":          {json: `{"reporting":{"crashReports":false,"usageAnalytics":false,"updateCheck":false,"chosen":"2026-11-26"}}`, want: Reporting{Chosen: answered.Chosen}},
		"answered before the check":      {json: `{"reporting":{"crashReports":true,"usageAnalytics":true,"chosen":"2026-11-26"}}`, want: Reporting{CrashReports: true, UsageAnalytics: true, Chosen: answered.Chosen}},
		"a switch on needs its answer":   {json: `{"reporting":{"crashReports":true}}`, wantErr: "reporting.chosen is required"},
		"analytics on needs its answer":  {json: `{"reporting":{"usageAnalytics":true}}`, wantErr: "reporting.chosen is required"},
		"the check on needs its answer":  {json: `{"reporting":{"updateCheck":true}}`, wantErr: "reporting.chosen is required"},
		"a day that is not a day":        {json: `{"reporting":{"chosen":"Nov 26"}}`, wantErr: "is not a day written as 2026-11-19"},
		"a key the reporting lacks":      {json: `{"reporting":{"installId":"x"}}`, wantErr: "unknown field"},
		"the install ID is not the file": {json: `{"installId":"x"}`, wantErr: "unknown field"},
	}
	for name, tt := range parsed {
		t.Run(name, func(t *testing.T) {
			cfg, err := parse([]byte(tt.json))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Reporting != tt.want {
				t.Fatalf("reporting = %+v, want %+v", cfg.Reporting, tt.want)
			}
		})
	}

	t.Run("answered, it is written whole after the license", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		store := New(path, Default())
		if _, err := store.Update(func(c *Config) error {
			c.License.Free = Noncommercial
			c.Reporting = Reporting{UsageAnalytics: true, Chosen: answered.Chosen}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		const want = `{
  "license": {
    "free": "noncommercial"
  },
  "reporting": {
    "crashReports": false,
    "usageAnalytics": true,
    "updateCheck": false,
    "chosen": "2026-11-26"
  }
}
`
		if got := readFile(t, path); got != want {
			t.Fatalf("file:\n%s", got)
		}
	})

	t.Run("no export carries it and no import takes it", func(t *testing.T) {
		cfg := exported(t)
		cfg.Reporting = answered
		data, err := cfg.Export(t.Context(), Export{Connections: []string{"fields"}, LicenseKey: true, Settings: true, Charts: true, SavedQueries: true}, keyring(t))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "reporting") || strings.Contains(string(data), "chosen") {
			t.Fatalf("the export carries the reporting answer:\n%s", data)
		}
		imported, err := ParseImport([]byte(`{"reporting":{"crashReports":true,"usageAnalytics":true,"updateCheck":true,"chosen":"2026-11-26"}}`), "")
		if err != nil {
			t.Fatal(err)
		}
		if imported.HasSettings() {
			t.Error("the reporting answer counts as a setting")
		}
		target := Default()
		if err := imported.ApplySettings(&target); err != nil {
			t.Fatal(err)
		}
		if target.Reporting != (Reporting{}) {
			t.Fatalf("the import answered the screen: %+v", target.Reporting)
		}
	})
}
