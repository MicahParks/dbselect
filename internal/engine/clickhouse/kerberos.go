package clickhouse

import (
	"net/http"

	"github.com/MicahParks/dbselect/internal/kerberos"
)

// signIn has the driver's HTTP transport sign each request with SPNEGO and check the server's reply to it.
// ClickHouse maps the principal to its user, so the user the driver would send, its default one, is dropped.
func signIn(initiator *kerberos.Initiator, spn string) func(*http.Transport) (http.RoundTripper, error) {
	return func(t *http.Transport) (http.RoundTripper, error) {
		return withoutUser{base: &kerberos.HTTP{Base: t, Initiator: initiator, SPN: spn}}, nil
	}
}

// withoutUser drops the driver's sign-in by user, which ClickHouse refuses beside an Authorization header.
type withoutUser struct {
	base http.RoundTripper
}

func (w withoutUser) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.User = nil
	for _, h := range []string{"X-ClickHouse-User", "X-ClickHouse-Key", "X-ClickHouse-SSL-Certificate-Auth"} {
		req.Header.Del(h)
	}
	return w.base.RoundTrip(req)
}
