package mysql

import (
	"net/url"
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestAloneHeard(t *testing.T) {
	for name, s := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s.ends(t)
			raw := os.Getenv(s.env)
			if raw == "" {
				t.Skip(s.env + " is not set")
			}
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			settings := u.Query()
			settings.Set("tls", "disabled")
			u.RawQuery = settings.Encode()
			enginetest.AloneHeard(t, enginetest.AloneDDL(Driver{}, u.String(), schema, "CREATE TABLE %s (id INT PRIMARY KEY)", func(name string) string { return name }))
		})
	}
}
