package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

func TestWithKerberos(t *testing.T) {
	tests := map[string]struct {
		host    string
		port    uint32
		service string
		want    string
	}{
		"derived from the host and the port": {host: "db.example.com", port: 1500, want: "MSSQLSvc/db.example.com:1500"},
		"the default port":                   {host: "db.example.com", want: "MSSQLSvc/db.example.com:1433"},
		"an IPv6 host":                       {host: "::1", want: "MSSQLSvc/::1:1433"},
		"named in its place":                 {host: "10.0.0.5", service: "MSSQLSvc/db.example.com:1433", want: "MSSQLSvc/db.example.com:1433"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			k := kerberos.Params{Principal: "alice@EXAMPLE.COM", KDC: "kdc.example.com", Credentials: kerberos.Password, ServicePrincipal: tt.service}
			cfg, err := config(engine.Params{Host: tt.host, Port: tt.port, Password: "secret"})
			if err != nil {
				t.Fatal(err)
			}
			s, err := withKerberos(&cfg, k, "secret")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ServerSPN != tt.want {
				t.Errorf("spn = %s, want %s", cfg.ServerSPN, tt.want)
			}
			if cfg.User != "" || cfg.Password != "" || cfg.Parameters["authenticator"] != authenticator {
				t.Errorf("user %q, password %q, authenticator %q", cfg.User, cfg.Password, cfg.Parameters["authenticator"])
			}
			if _, err := provide(cfg); err != nil {
				t.Errorf("provide: %v", err)
			}
			s.close()
			if _, err := provide(cfg); err == nil {
				t.Error("a closed sign-in still provided")
			}
		})
	}
}
