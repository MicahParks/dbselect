package clickhouse

import (
	"errors"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

func TestOptions(t *testing.T) {
	tests := map[string]struct {
		params   engine.Params
		addr     string
		protocol clickhouse.Protocol
		tls      bool
		refused  bool
	}{
		"native by default":            {params: engine.Params{Host: "h"}, addr: "h:9000", protocol: clickhouse.Native},
		"native with TLS":              {params: engine.Params{Host: "h", TLSMode: "require"}, addr: "h:9440", protocol: clickhouse.Native, tls: true},
		"native named":                 {params: engine.Params{Host: "h", Protocol: "native", TLSMode: "disable"}, addr: "h:9000", protocol: clickhouse.Native},
		"HTTP":                         {params: engine.Params{Host: "h", Protocol: "http"}, addr: "h:8123", protocol: clickhouse.HTTP},
		"HTTPS":                        {params: engine.Params{Host: "h", Protocol: "http", TLSMode: "verify"}, addr: "h:8443", protocol: clickhouse.HTTP, tls: true},
		"HTTP on a port given":         {params: engine.Params{Host: "h", Port: 80, Protocol: "http"}, addr: "h:80", protocol: clickhouse.HTTP},
		"another protocol":             {params: engine.Params{Host: "h", Protocol: "grpc"}, refused: true},
		"a URL":                        {params: engine.Params{URL: "clickhouse://u:p@h:9001/d"}, addr: "h:9001", protocol: clickhouse.Native},
		"a URL over HTTP":              {params: engine.Params{URL: "clickhouse://u:p@h:8124/d?protocol=http"}, addr: "h:8124", protocol: clickhouse.HTTP},
		"a URL over HTTPS":             {params: engine.Params{URL: "clickhouse://u:p@h:8443/d?protocol=http&secure=true"}, addr: "h:8443", protocol: clickhouse.HTTP, tls: true},
		"a URL in another protocol":    {params: engine.Params{URL: "clickhouse://u:p@h/d?protocol=grpc"}, refused: true},
		"a URL whose scheme is HTTP's": {params: engine.Params{URL: "http://u:p@h:8123/d"}, refused: true},
		"Kerberos over HTTP":           {params: engine.Params{Host: "h", Protocol: "http", Kerberos: &kerberos.Params{}}, addr: "h:8123", protocol: clickhouse.HTTP},
		"Kerberos natively":            {params: engine.Params{Host: "h", Kerberos: &kerberos.Params{}}, refused: true},
		"read-only over HTTP":          {params: engine.Params{Host: "h", Protocol: "http", ReadOnly: true}, addr: "h:8123", protocol: clickhouse.HTTP},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			opts, err := options(tc.params)
			if tc.refused {
				if !errors.Is(err, errSettings) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if opts.Addr[0] != tc.addr || opts.Protocol != tc.protocol || (opts.TLS != nil) != tc.tls {
				t.Errorf("addr %s, protocol %s, TLS %t", opts.Addr[0], opts.Protocol, opts.TLS != nil)
			}
			if tc.params.Kerberos != nil && (opts.Auth.Username != "" || opts.Auth.Password != "") {
				t.Errorf("a Kerberos sign-in sends the user %q", opts.Auth.Username)
			}
			// Each statement sends the settings its login may change: a connection's would reach every one.
			if len(opts.Settings) > 0 {
				t.Errorf("settings = %v", opts.Settings)
			}
		})
	}
}
