package elasticsearch

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// maxErrorBody bounds what is read of a refusal: its JSON is short, a proxy's page may not be.
const maxErrorBody = 1 << 20

// client is one cluster's REST API, dialing through the tunnel where there is one. It holds no session: each request
// carries the sign-in.
type client struct {
	http *http.Client
	base string
	auth string
}

func newClient(t target, tunnel *sshtunnel.Tunnel) *client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if tunnel != nil {
				return tunnel.DialContext(ctx, network, addr)
			}
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
		TLSClientConfig:   t.tls,
		ForceAttemptHTTP2: true,
	}
	scheme := "http"
	if t.tls != nil {
		scheme = "https"
	}
	return &client{
		http: &http.Client{Transport: transport},
		base: scheme + "://" + t.addr(),
		auth: t.authorization(),
	}
}

func (c *client) close() {
	c.http.CloseIdleConnections()
}

// httpError is the server's refusal: its status, and the error's type and reason as Elasticsearch and OpenSearch
// write them.
type httpError struct {
	status  int
	kind    string
	message string
	// detail is OpenSearch's SQL plugin's reason, where its details are the message.
	detail string
}

func (e *httpError) Error() string {
	if e.kind == "" {
		return fmt.Sprintf("%d: %s", e.status, e.message)
	}
	return fmt.Sprintf("%d %s: %s", e.status, e.kind, e.message)
}

// refusedByCaller is a refusal the caller can act on: their request or their sign-in, not the server failing.
func (e *httpError) refusedByCaller() bool {
	return e.status >= 400 && e.status < 500 && e.status != http.StatusTooManyRequests
}

// errorOf reads a refusal's body: {"error": {"type", "reason", "root_cause", "caused_by"}} or {"error": "text"},
// and the SQL plugin's {"error": {"type", "reason", "details"}}.
func errorOf(status int, body []byte) *httpError {
	e := &httpError{status: status}
	var wrapped struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &wrapped); err != nil || len(wrapped.Error) == 0 {
		e.message = strings.TrimSpace(string(body))
		if e.message == "" {
			e.message = http.StatusText(status)
		}
		return e
	}
	var text string
	if json.Unmarshal(wrapped.Error, &text) == nil {
		e.message = text
		return e
	}
	var cause struct {
		Type      string `json:"type"`
		Reason    string `json:"reason"`
		Details   string `json:"details"`
		RootCause []struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
		} `json:"root_cause"`
		CausedBy *struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
		} `json:"caused_by"`
	}
	_ = json.Unmarshal(wrapped.Error, &cause)
	e.kind, e.message = cause.Type, cause.Reason
	switch {
	case cause.Details != "":
		e.message, e.detail = cause.Details, cause.Reason
	case e.message == "" && len(cause.RootCause) > 0:
		e.kind, e.message = cause.RootCause[0].Type, cause.RootCause[0].Reason
	case e.message == "" && cause.CausedBy != nil:
		e.kind, e.message = cause.CausedBy.Type, cause.CausedBy.Reason
	}
	if e.message == "" {
		e.message = http.StatusText(status)
	}
	return e
}

// request is one call of the REST API.
type request struct {
	method string
	path   string
	body   any
	// opaqueID tags the server's task with the run it belongs to (X-Opaque-Id), which the activity view reads.
	opaqueID string
}

// do sends r and decodes a successful answer into out, when out is not nil. It returns the answer's headers.
func (c *client) do(ctx context.Context, r request, out any) (http.Header, error) {
	var body io.Reader
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.base+r.path, body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSettings, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.auth != "" {
		req.Header.Set("Authorization", c.auth)
	}
	if r.opaqueID != "" {
		req.Header.Set("X-Opaque-Id", r.opaqueID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return resp.Header, errorOf(resp.StatusCode, b)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.Header, nil
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return resp.Header, fmt.Errorf("failed to read the answer to %s %s: %w", r.method, r.path, err)
	}
	return resp.Header, nil
}

// apiKey is the header's value for an API key: its encoded form as given, or an id and a key joined by a colon,
// which Kibana shows apart, encoded.
func apiKey(key string) string {
	key = strings.TrimSpace(key)
	if id, secret, ok := strings.Cut(key, ":"); ok && id != "" && secret != "" {
		if _, err := base64.StdEncoding.DecodeString(key); err != nil {
			key = base64.StdEncoding.EncodeToString([]byte(key))
		}
	}
	return "ApiKey " + key
}

var errNotSearch = errors.New("the server is neither Elasticsearch nor OpenSearch")
