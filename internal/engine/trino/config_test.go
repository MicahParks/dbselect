package trino

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

func TestConfig(t *testing.T) {
	tests := map[string]struct {
		params engine.Params
		server string
	}{
		"HTTP by default":             {params: engine.Params{Host: "h", Username: "u"}, server: "http://u@h:8080"},
		"HTTP named":                  {params: engine.Params{Host: "h", Username: "u", TLSMode: "disable"}, server: "http://u@h:8080"},
		"HTTPS unverified":            {params: engine.Params{Host: "h", Username: "u", TLSMode: "require"}, server: "https://u@h:8443"},
		"HTTPS verified":              {params: engine.Params{Host: "h", Username: "u", TLSMode: "verify"}, server: "https://u@h:8443"},
		"Kerberos under verify":       {params: engine.Params{Host: "h", TLSMode: "verify", Kerberos: &kerberos.Params{}}, server: "https://h:8443"},
		"HTTP on a port given":        {params: engine.Params{Host: "h", Port: 8098, Username: "u"}, server: "http://u@h:8098"},
		"HTTPS on a port given":       {params: engine.Params{Host: "h", Port: 8099, Username: "u", TLSMode: "verify-ca"}, server: "https://u@h:8099"},
		"HTTPS on HTTP's port, given": {params: engine.Params{Host: "h", Port: 8080, Username: "u", TLSMode: "verify"}, server: "https://u@h:8080"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cfg, err := config(tc.params)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ServerURI != tc.server {
				t.Errorf("server %s, want %s", cfg.ServerURI, tc.server)
			}
		})
	}
}
