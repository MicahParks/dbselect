package server

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
)

func TestRoutes(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	emptyGet := "?" + url.Values{"connect": {"v1"}, "encoding": {"json"}, "message": {"{}"}}.Encode()
	tests := map[string]struct {
		method      string
		path        string
		body        string
		contentType string
		wantStatus  int
		wantCache   string
		wantBody    string
		wantNotBody string
	}{
		"the root":                {method: http.MethodGet, path: "/", wantStatus: http.StatusOK, wantCache: "no-cache", wantBody: indexHTML},
		"a client route":          {method: http.MethodGet, path: "/connect", wantStatus: http.StatusOK, wantCache: "no-cache", wantBody: indexHTML},
		"a nested client route":   {method: http.MethodGet, path: "/c/abc/table/main/people", wantStatus: http.StatusOK, wantCache: "no-cache", wantBody: indexHTML},
		"index.html itself":       {method: http.MethodGet, path: "/index.html", wantStatus: http.StatusOK, wantCache: "no-cache", wantBody: indexHTML},
		"a hashed asset":          {method: http.MethodGet, path: "/assets/app-abc123.js", wantStatus: http.StatusOK, wantCache: "public, max-age=31536000, immutable", wantBody: assetJS},
		"a file beside the index": {method: http.MethodGet, path: "/favicon.svg", wantStatus: http.StatusOK, wantBody: faviconSVG},
		"a missing asset":         {method: http.MethodGet, path: "/assets/gone.js", wantStatus: http.StatusOK, wantCache: "no-cache", wantBody: indexHTML},
		"an RPC posted":           {method: http.MethodPost, path: "/" + dbselectv1connect.DbSelectServiceName + "/GetSession", body: "{}", wantStatus: http.StatusOK, wantCache: "no-store"},
		"an RPC as a GET":         {method: http.MethodGet, path: "/" + dbselectv1connect.DbSelectServiceName + "/ListEngines" + emptyGet, wantStatus: http.StatusOK, wantCache: "no-store"},
		"a license RPC":           {method: http.MethodGet, path: "/" + dbselectv1connect.LicenseServiceName + "/GetLicense" + emptyGet, wantStatus: http.StatusOK, wantCache: "no-store"},
		"a config RPC":            {method: http.MethodGet, path: "/" + dbselectv1connect.ConfigServiceName + "/GetSettings" + emptyGet, wantStatus: http.StatusOK, wantCache: "no-store"},
		"a dashboard RPC":         {method: http.MethodGet, path: "/" + dbselectv1connect.DashboardServiceName + "/ListDashboards" + emptyGet, wantStatus: http.StatusOK, wantCache: "no-store"},
		"a config RPC that names something is not a GET": {method: http.MethodGet, path: "/" + dbselectv1connect.ConfigServiceName + "/GetSavedConnection" + emptyGet, wantStatus: http.StatusMethodNotAllowed, wantCache: "no-store"},
		"an unknown method": {method: http.MethodGet, path: "/" + dbselectv1connect.DbSelectServiceName + "/Nope", wantStatus: http.StatusNotFound, wantCache: "no-store", wantNotBody: indexHTML},
		// A page of another site can post these content types with no preflight, so none may reach a handler.
		"an RPC posted as a form": {method: http.MethodPost, path: "/" + dbselectv1connect.ConfigServiceName + "/UpdateSettings", body: "{}", contentType: "application/x-www-form-urlencoded", wantStatus: http.StatusUnsupportedMediaType, wantCache: "no-store"},
		"an RPC posted as text":   {method: http.MethodPost, path: "/" + dbselectv1connect.ConfigServiceName + "/UpdateSettings", body: "{}", contentType: "text/plain", wantStatus: http.StatusUnsupportedMediaType, wantCache: "no-store"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tt.method, s.url+tt.path, strings.NewReader(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			if tt.body != "" {
				req.Header.Set("Content-Type", cmp.Or(tt.contentType, "application/json"))
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
			if got := resp.Header.Get("Cache-Control"); got != tt.wantCache {
				t.Errorf("Cache-Control = %q, want %q", got, tt.wantCache)
			}
			if tt.wantBody != "" && string(body) != tt.wantBody {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
			if tt.wantNotBody != "" && strings.Contains(string(body), tt.wantNotBody) {
				t.Errorf("body = %q", body)
			}
		})
	}
}

func TestSPAWithoutABuild(t *testing.T) {
	rec := httptest.NewRecorder()
	spaHandler(fstest.MapFS{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/connect", nil))
	if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "just build") {
		t.Errorf("%d: %s", rec.Code, rec.Body)
	}
}

func TestSession(t *testing.T) {
	file := newFile(t)
	s := start(t, sqliteConfig(file))
	b := s.browser(t)

	state, err := b.db.GetSession(t.Context(), &dbselectv1.GetSessionRequest{})
	if err != nil || len(state.GetConnections()) != 0 {
		t.Fatalf("session = %v, %v", state, err)
	}
	if _, err := b.configs.ListSavedConnections(t.Context(), &dbselectv1.ListSavedConnectionsRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.configs.GetSettings(t.Context(), &dbselectv1.GetSettingsRequest{}); err != nil {
		t.Fatal(err)
	}
	if set := b.cookies.take(); len(set) != 0 || s.sessions.Len() != 0 {
		t.Fatalf("reads set %q and made %d sessions", set, s.sessions.Len())
	}

	_, err = b.db.Connect(t.Context(), byFile(file+".typo"))
	wantCode(t, err, connect.CodeInvalidArgument)
	if set := b.cookies.take(); len(set) != 0 || s.sessions.Len() != 0 {
		t.Fatalf("a failed Connect set %q and left %d sessions", set, s.sessions.Len())
	}

	connected := b.connect(t, saved("notes"))
	set := b.cookies.take()
	if len(set) != 1 {
		t.Fatalf("Connect set %q", set)
	}
	cookie, err := http.ParseSetCookie(set[0])
	if err != nil {
		t.Fatal(err)
	}
	if cookie.Name != "dbselect_app_session" || len(cookie.Value) != 64 || !cookie.HttpOnly || cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Errorf("cookie = %+v", cookie)
	}
	b.connect(t, byFile(file))
	if set := b.cookies.take(); len(set) != 0 || s.sessions.Len() != 1 {
		t.Errorf("a second Connect set %q; %d sessions", set, s.sessions.Len())
	}
	state, err = b.db.GetSession(t.Context(), &dbselectv1.GetSessionRequest{})
	if err != nil || len(state.GetConnections()) != 2 || state.GetConnections()[0].GetId() != connected.GetId() {
		t.Errorf("session = %v, %v", state, err)
	}

	stranger := s.browser(t)
	_, err = stranger.db.GetCatalog(t.Context(), dbselectv1.GetCatalogRequest_builder{ConnectionId: proto.String(connected.GetId())}.Build())
	wantCode(t, err, connect.CodeUnauthenticated)
}

func TestIdleSessionExpires(t *testing.T) {
	file := newFile(t)
	cfg := sqliteConfig(file)
	cfg.SessionIdleTimeout = config.Duration(100 * time.Millisecond)
	s := start(t, cfg)
	b := s.browser(t)
	id := b.connect(t, saved("notes")).GetId()
	catalog := dbselectv1.GetCatalogRequest_builder{ConnectionId: proto.String(id)}.Build()
	if _, err := b.db.GetCatalog(t.Context(), catalog); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	_, err := b.db.GetCatalog(t.Context(), catalog)
	wantCode(t, err, connect.CodeUnauthenticated)
	if got := s.sessions.Len(); got != 0 {
		t.Errorf("%d sessions after expiry", got)
	}
}

// A screen polls the chart and dashboard lists for what an AI client made. That is not use: the session still
// expires.
func TestPollingDoesNotHoldASession(t *testing.T) {
	polls := map[string]func(t *testing.T, b *browser) error{
		"ListCharts": func(t *testing.T, b *browser) error {
			_, err := b.charts.ListCharts(t.Context(), &dbselectv1.ListChartsRequest{})
			return err
		},
		"ListDashboards": func(t *testing.T, b *browser) error {
			_, err := b.dashboards.ListDashboards(t.Context(), &dbselectv1.ListDashboardsRequest{})
			return err
		},
		"WatchApprovals": func(t *testing.T, b *browser) error {
			ctx, cancel := context.WithCancel(t.Context())
			stream, err := b.approvals.WatchApprovals(ctx, &dbselectv1.WatchApprovalsRequest{})
			if err != nil {
				cancel()
				return err
			}
			t.Cleanup(func() {
				cancel()
				_ = stream.Close()
			})
			_, err = stream.Receive()
			return err
		},
	}
	for name, poll := range polls {
		t.Run(name, func(t *testing.T) {
			cfg := sqliteConfig(newFile(t))
			cfg.SessionIdleTimeout = config.Duration(300 * time.Millisecond)
			s := start(t, cfg)
			b := s.browser(t)
			id := b.connect(t, saved("notes")).GetId()
			for range 10 {
				time.Sleep(50 * time.Millisecond)
				if err := poll(t, b); err != nil {
					t.Fatal(err)
				}
			}
			_, err := b.db.GetCatalog(t.Context(), dbselectv1.GetCatalogRequest_builder{ConnectionId: proto.String(id)}.Build())
			wantCode(t, err, connect.CodeUnauthenticated)
			if got := s.sessions.Len(); got != 0 {
				t.Errorf("%d sessions after expiry", got)
			}
		})
	}
}

func TestHostMustBeThisMachine(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	rpc := "/" + dbselectv1connect.DbSelectServiceName + "/GetSession"
	tests := map[string]struct {
		host       string
		origin     string
		path       string
		wantStatus int
	}{
		"its own address":                   {path: rpc, wantStatus: http.StatusOK},
		"localhost":                         {host: "localhost:7432", path: rpc, wantStatus: http.StatusOK},
		"localhost with no port":            {host: "localhost", path: rpc, wantStatus: http.StatusOK},
		"IPv6 loopback":                     {host: "[::1]:7432", path: rpc, wantStatus: http.StatusOK},
		"a page's own domain":               {host: "evil.example:7432", path: rpc, wantStatus: http.StatusForbidden},
		"a domain that starts as localhost": {host: "localhost.evil.example", path: rpc, wantStatus: http.StatusForbidden},
		"another address of this machine":   {host: "192.168.1.5:7432", path: rpc, wantStatus: http.StatusForbidden},
		"the SPA under another name":        {host: "evil.example", path: "/connect", wantStatus: http.StatusForbidden},
		"its own page":                      {host: "localhost:7432", origin: "http://localhost:7432", path: rpc, wantStatus: http.StatusOK},
		"the dev server's page":             {host: "localhost:7432", origin: "http://localhost:5179", path: rpc, wantStatus: http.StatusOK},
		"a page of another site":            {host: "localhost:7432", origin: "https://evil.example", path: rpc, wantStatus: http.StatusForbidden},
		"a page with no origin of its own":  {host: "localhost:7432", origin: "null", path: rpc, wantStatus: http.StatusForbidden},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.url+tt.path, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			if tt.host != "" {
				req.Host = tt.host
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				body, _ := io.ReadAll(resp.Body)
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
		})
	}
}
