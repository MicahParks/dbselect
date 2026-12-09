package kerberos

import (
	"encoding/base64"
	"net/http"
	"strings"
)

// HTTP signs each request with SPNEGO's Negotiate header (RFC 4559), a sign-in of its own, and checks the server's
// AP-REP in its response's WWW-Authenticate. A response without one is refused unless it is an error, whose body
// its client reports.
type HTTP struct {
	Base      http.RoundTripper
	Initiator *Initiator
	// SPN is the server's principal, service/host.
	SPN string
}

func (h *HTTP) RoundTrip(req *http.Request) (*http.Response, error) {
	signIn := h.Initiator.SPNEGO(h.SPN)
	token, err := signIn.Start()
	if err != nil {
		return nil, err
	}
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Negotiate "+base64.StdEncoding.EncodeToString(token))
	resp, err := h.Base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if err := h.check(signIn, resp); err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

func (h *HTTP) check(signIn *SPNEGO, resp *http.Response) error {
	for _, value := range resp.Header.Values("WWW-Authenticate") {
		scheme, reply, _ := strings.Cut(value, " ")
		if !strings.EqualFold(scheme, "Negotiate") || reply == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(reply))
		if err != nil {
			return failed("%s's reply: %w", h.SPN, err)
		}
		return signIn.Step(raw)
	}
	if resp.StatusCode < http.StatusMultipleChoices {
		return failed("%s answered without proving it holds the service's key", h.SPN)
	}
	return nil
}
