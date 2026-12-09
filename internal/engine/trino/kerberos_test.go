package trino

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/kerberos"
)

func TestServicePrincipal(t *testing.T) {
	tests := map[string]struct {
		named string
		want  string
	}{
		"derived from the host as typed": {want: "trino/coordinator.example.com"},
		"named":                          {named: "HTTP/trino-lb.example.com", want: "HTTP/trino-lb.example.com"},
		"named with its realm":           {named: "trino/trino-lb.example.com@EXAMPLE.COM", want: "trino/trino-lb.example.com"},
		"as service@host":                {named: "trino@trino-lb.example.com", want: "trino/trino-lb.example.com"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := servicePrincipal(kerberos.Params{ServicePrincipal: tt.named}, "Coordinator.Example.com"); got != tt.want {
				t.Errorf("servicePrincipal = %q, want %q", got, tt.want)
			}
		})
	}
}
