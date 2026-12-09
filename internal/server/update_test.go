package server

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	releasev1 "github.com/MicahParks/dbselect/gen/dbselect/release/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// releaseSite stands in for the site's list of versions, signed with the key of the server it serves.
type releaseSite struct {
	mu     sync.Mutex
	signed []byte
	agents []string
}

func (r *releaseSite) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.agents
}

func startReleaseSite(t *testing.T) (*releaseSite, string) {
	t.Helper()
	r := &releaseSite{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/releases" {
			http.NotFound(w, req)
			return
		}
		r.mu.Lock()
		r.agents = append(r.agents, req.Header.Get("User-Agent"))
		signed := r.signed
		r.mu.Unlock()
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(signed)
	}))
	t.Cleanup(ts.Close)
	return r, ts.URL + "/api"
}

func signReleases(t *testing.T, key ed25519.PrivateKey, versions ...string) []byte {
	t.Helper()
	m := &releasev1.Manifest{}
	for _, v := range versions {
		m.SetReleases(append(m.GetReleases(), releasev1.Release_builder{
			Version:     proto.String(v),
			ReleaseTime: timestamppb.New(time.Date(2027, 1, 12, 10, 0, 0, 0, time.UTC)),
		}.Build()))
	}
	payload, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "DBSELECT-RELEASE-1."
	signature := ed25519.Sign(key, append([]byte(prefix), payload...))
	return []byte(prefix + base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(signature))
}

func getUpdate(t *testing.T, b *browser) *dbselectv1.GetUpdateResponse {
	t.Helper()
	resp, err := b.update.GetUpdate(t.Context(), &dbselectv1.GetUpdateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestUpdate(t *testing.T) {
	stand, site := startReleaseSite(t)
	s, b := startReporting(t, site)
	stand.mu.Lock()
	stand.signed = signReleases(t, s.releaseKey, "1.1.0", "1.0.0")
	stand.mu.Unlock()

	if got := getUpdate(t, b); got.HasOffered() || got.GetChecking() || got.GetMethod() != dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD {
		t.Fatalf("unanswered: %v", got)
	}
	if reporting(t, b).GetReporting().GetUpdateCheck() {
		t.Fatal("the check is on unanswered")
	}

	resp, err := b.reporting.ChooseReporting(t.Context(), dbselectv1.ChooseReportingRequest_builder{UpdateCheck: proto.Bool(true)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if !resp.GetReporting().GetUpdateCheck() || !s.store.Config().Reporting.UpdateCheck {
		t.Fatalf("reporting %v", resp.GetReporting())
	}
	waitFor(t, func() bool { return getUpdate(t, b).GetOffered().GetVersion() == "1.1.0" })
	got := getUpdate(t, b)
	if got.GetChecking() || !got.HasCheckTime() {
		t.Fatalf("update %v", got)
	}
	if agents := stand.requests(); len(agents) != 1 || agents[0] != "dbSelect" {
		t.Fatalf("requests %q", agents)
	}
	kept := filepath.Join(filepath.Dir(s.store.Path()), "updates", "manifest")
	if _, err := os.Stat(kept); err != nil {
		t.Fatal(err)
	}

	t.Run("on again the same day fetches nothing", func(t *testing.T) {
		if _, err := b.reporting.ChooseReporting(t.Context(), dbselectv1.ChooseReportingRequest_builder{CrashReports: proto.Bool(true), UpdateCheck: proto.Bool(true)}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := getUpdate(t, b); got.GetChecking() || got.GetOffered().GetVersion() != "1.1.0" {
			t.Fatalf("update %v", got)
		}
		if n := len(stand.requests()); n != 1 {
			t.Fatalf("%d requests", n)
		}
	})

	t.Run("off deletes the list and offers nothing", func(t *testing.T) {
		choose(t, b, false, false)
		if got := getUpdate(t, b); got.HasOffered() || got.HasCheckTime() {
			t.Fatalf("update %v", got)
		}
		if _, err := os.Stat(kept); !os.IsNotExist(err) {
			t.Fatalf("kept: %v", err)
		}
	})
}
