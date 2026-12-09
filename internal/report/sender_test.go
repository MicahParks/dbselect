package report

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/types/known/durationpb"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/report/v1/reportv1connect"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// standIn is the site's report API, answering as answer says and keeping what it was sent.
type standIn struct {
	mu      sync.Mutex
	answer  error
	crashes []*reportv1.CreateCrashReportRequest
	usage   []*reportv1.CreateUsageReportRequest
	support []*reportv1.CreateSupportMessageRequest
	agents  []string
	url     string
}

func (s *standIn) CreateCrashReport(_ context.Context, req *reportv1.CreateCrashReportRequest) (*reportv1.CreateCrashReportResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.crashes = append(s.crashes, req)
	if s.answer != nil {
		return nil, s.answer
	}
	resp := &reportv1.CreateCrashReportResponse{}
	resp.SetName("crashReports/" + req.GetCrashReportId())
	return resp, nil
}

func (s *standIn) CreateUsageReport(_ context.Context, req *reportv1.CreateUsageReportRequest) (*reportv1.CreateUsageReportResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage = append(s.usage, req)
	return &reportv1.CreateUsageReportResponse{}, s.answer
}

func (s *standIn) CreateSupportMessage(_ context.Context, req *reportv1.CreateSupportMessageRequest) (*reportv1.CreateSupportMessageResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.support = append(s.support, req)
	if s.answer != nil {
		return nil, s.answer
	}
	resp := &reportv1.CreateSupportMessageResponse{}
	resp.SetIdentified(req.GetLicenseKey() == "DBSELECT-1.key")
	return resp, nil
}

func (s *standIn) received() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.crashes) + len(s.usage) + len(s.support)
}

func (s *standIn) set(answer error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = answer
}

// site serves a stand-in at /api, the path a site URL names, its handler wrapped by wrap where one is given.
func standInSite(t *testing.T, wrap func(http.Handler) http.Handler) *standIn {
	t.Helper()
	s := &standIn{}
	server := connect.NewServer()
	reportv1connect.RegisterReportServiceHandler(server, s)
	api := http.NewServeMux()
	connecthttp.Mount(api, server)
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.agents = append(s.agents, r.UserAgent())
		s.mu.Unlock()
		http.StripPrefix("/api", api).ServeHTTP(w, r)
	})
	if wrap != nil {
		h = wrap(h)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	s.url = ts.URL + "/api"
	return s
}

func sender(t *testing.T, r *Reports, s *standIn, key string) *Sender {
	t.Helper()
	return NewSender(r, s.url, func() string { return key })
}

func states(items []*dbselectv1.OutboxItem) string {
	var out []string
	for _, item := range items {
		out = append(out, kindOf(item)+":"+strings.TrimPrefix(item.GetState().String(), "OUTBOX_STATE_"))
	}
	return strings.Join(out, " ")
}

func recoverOnce(r *Reports) {
	defer func() { r.Recovered(recover(), "/x") }()
	panic("boom")
}

func TestSender(t *testing.T) {
	t.Run("nothing goes while the screen is unanswered", func(t *testing.T) {
		r, _ := folder(t, config.Reporting{})
		stand := standInSite(t, nil)
		s := sender(t, r, stand, "")
		recoverOnce(r)
		s.pass(t.Context())
		if stand.received() != 0 || states(r.Items()) != "crash:QUEUED" {
			t.Fatalf("received %d, items %s", stand.received(), states(r.Items()))
		}
		answer(t, r, config.Reporting{CrashReports: true, Chosen: answered.Chosen})
		s.pass(t.Context())
		if len(stand.crashes) != 1 || states(r.Items()) != "crash:SENT" {
			t.Fatalf("received %d, items %s", stand.received(), states(r.Items()))
		}
	})

	t.Run("a kind goes only with its switch on", func(t *testing.T) {
		r, _ := folder(t, config.Reporting{UsageAnalytics: true, Chosen: answered.Chosen})
		stand := standInSite(t, nil)
		s := sender(t, r, stand, "")
		queue(t, r, crashItem("x", nil))
		queue(t, r, usageItem())
		s.pass(t.Context())
		if len(stand.crashes) != 0 || len(stand.usage) != 1 {
			t.Fatalf("crashes %d, usage %d", len(stand.crashes), len(stand.usage))
		}
	})

	t.Run("a refusal is kept in the site's words and never sent again", func(t *testing.T) {
		r, _ := folder(t, answered)
		stand := standInSite(t, nil)
		stand.set(connect.NewError(connect.CodeInvalidArgument, "the title is required"))
		s := sender(t, r, stand, "")
		queue(t, r, supportItem(t, r))
		queue(t, r, usageItem())
		s.pass(t.Context())
		items := r.Items()
		if states(items) != "usage:REFUSED support:REFUSED" || items[1].GetRefusal() != "the title is required" {
			t.Fatalf("items %s, refusal %q", states(items), items[1].GetRefusal())
		}
		stand.set(nil)
		s.pass(t.Context())
		if stand.received() != 2 {
			t.Fatalf("a refusal was sent again: %d", stand.received())
		}
	})

	t.Run("a failure stops the pass and waits longer each time", func(t *testing.T) {
		r, c := folder(t, answered)
		stand := standInSite(t, nil)
		stand.set(connect.NewError(connect.CodeUnavailable, "down for maintenance"))
		s := sender(t, r, stand, "")
		queue(t, r, crashItem("x", nil))
		queue(t, r, usageItem())
		for i, want := range []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 6 * time.Hour} {
			if wait := s.pass(t.Context()); wait != want {
				t.Fatalf("failure %d waits %v, want %v", i+1, wait, want)
			}
		}
		sendErr, next := s.Status()
		if stand.received() != 6 || !strings.Contains(sendErr, "down for maintenance") || next != c.now().Add(6*time.Hour) {
			t.Fatalf("received %d, error %q, next %v", stand.received(), sendErr, next)
		}
		if states(r.Items()) != "crash:QUEUED usage:QUEUED" {
			t.Fatalf("items %s", states(r.Items()))
		}
		stand.set(nil)
		if wait := s.pass(t.Context()); wait != everyPass || states(r.Items()) != "usage:SENT crash:SENT" {
			t.Fatalf("wait %v, items %s", wait, states(r.Items()))
		}
		if sendErr, _ := s.Status(); sendErr != "" {
			t.Fatalf("the error outlived a success: %q", sendErr)
		}
	})

	t.Run("resource exhausted waits as long as the site asks", func(t *testing.T) {
		r, _ := folder(t, answered)
		stand := standInSite(t, nil)
		info := &errdetails.RetryInfo{RetryDelay: durationpb.New(90 * time.Second)}
		detail, err := connectproto.NewErrorDetail(info)
		if err != nil {
			t.Fatal(err)
		}
		stand.set(connect.NewError(connect.CodeResourceExhausted, "slow down").WithDetail(detail))
		s := sender(t, r, stand, "")
		queue(t, r, usageItem())
		if wait := s.pass(t.Context()); wait != 90*time.Second {
			t.Fatalf("wait = %v", wait)
		}
	})

	t.Run("an answer that is not the site's API waits", func(t *testing.T) {
		r, _ := folder(t, answered)
		stand := standInSite(t, func(http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("<h1>Not found</h1>"))
			})
		})
		s := sender(t, r, stand, "")
		queue(t, r, usageItem())
		if wait := s.pass(t.Context()); wait != time.Minute || states(r.Items()) != "usage:QUEUED" {
			t.Fatalf("wait %v, items %s", wait, states(r.Items()))
		}
	})

	t.Run("a repeat answered as the first goes as sent", func(t *testing.T) {
		r, _ := folder(t, answered)
		stand := standInSite(t, nil)
		s := sender(t, r, stand, "")
		item := queue(t, r, crashItem("x", nil))
		data, err := os.ReadFile(r.path("outbox", item.GetId()))
		if err != nil {
			t.Fatal(err)
		}
		s.pass(t.Context())
		if err := os.WriteFile(r.path("outbox", item.GetId()), data, 0o600); err != nil {
			t.Fatal(err)
		}
		s.pass(t.Context())
		if len(stand.crashes) != 2 || stand.crashes[0].GetCrashReportId() != stand.crashes[1].GetCrashReportId() || states(r.Items()) != "crash:SENT" {
			t.Fatalf("crashes %d, items %s", len(stand.crashes), states(r.Items()))
		}
	})

	t.Run("a redirect is not followed to another host", func(t *testing.T) {
		r, _ := folder(t, answered)
		other := standInSite(t, nil)
		stand := standInSite(t, func(http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.Redirect(w, req, other.url+strings.TrimPrefix(req.URL.Path, "/api"), http.StatusTemporaryRedirect)
			})
		})
		s := sender(t, r, stand, "")
		queue(t, r, usageItem())
		s.pass(t.Context())
		sendErr, _ := s.Status()
		if other.received() != 0 || states(r.Items()) != "usage:QUEUED" || !strings.Contains(sendErr, "redirect") {
			t.Fatalf("the other host received %d, items %s, error %q", other.received(), states(r.Items()), sendErr)
		}
	})

	t.Run("another host is refused", func(t *testing.T) {
		stand := standInSite(t, nil)
		other := standInSite(t, nil)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, other.url+"/dbselect.report.v1.ReportService/CreateUsageReport", nil)
		if err != nil {
			t.Fatal(err)
		}
		client := SiteClient(mustURL(t, stand.url), "dbSelect/test", "application/proto")
		if _, err := client.Do(req); !errors.Is(err, errOtherHost) || other.received() != 0 {
			t.Fatalf("err = %v, received %d", err, other.received())
		}
	})

	t.Run("a support message carries the key held when it is sent, and the file never does", func(t *testing.T) {
		r, _ := folder(t, answered)
		stand := standInSite(t, nil)
		s := sender(t, r, stand, "DBSELECT-1.key")
		queue(t, r, supportItem(t, r))
		queue(t, r, crashItem("x", nil))
		s.pass(t.Context())
		if len(stand.support) != 1 || stand.support[0].GetLicenseKey() != "DBSELECT-1.key" || len(stand.crashes) != 1 {
			t.Fatalf("support %v", stand.support)
		}
		items := r.Items()
		for _, name := range files(t, r.path("sent")) {
			data, _ := os.ReadFile(r.path("sent", name))
			if strings.Contains(string(data), "DBSELECT-1.key") {
				t.Fatalf("%s keeps the key:\n%s", name, data)
			}
		}
		for _, item := range items {
			if item.HasSupport() && (!item.GetKeyed() || !item.GetIdentified()) {
				t.Fatalf("item = %v", item)
			}
		}
	})

	t.Run("the user agent names the build and the machine", func(t *testing.T) {
		r, _ := folder(t, answered)
		stand := standInSite(t, nil)
		s := sender(t, r, stand, "")
		queue(t, r, usageItem())
		s.pass(t.Context())
		if len(stand.agents) != 1 || stand.agents[0] != "dbSelect/1.0.0 (linux; amd64)" {
			t.Fatalf("agents = %q", stand.agents)
		}
	})

	t.Run("Wake waits out a failure, and Retry does not", func(t *testing.T) {
		r, _ := folder(t, answered)
		stand := standInSite(t, nil)
		stand.set(connect.NewError(connect.CodeUnavailable, "down"))
		s := sender(t, r, stand, "")
		queue(t, r, usageItem())
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()
		s.Wake()
		eventually(t, func() bool { return stand.received() == 1 })
		s.Wake()
		time.Sleep(100 * time.Millisecond)
		if stand.received() != 1 {
			t.Fatal("a Wake did not wait out the failure")
		}
		stand.set(nil)
		s.Retry()
		eventually(t, func() bool { return states(r.Items()) == "usage:SENT" })
	})

	t.Run("a build with no site sends nothing and says so", func(t *testing.T) {
		r, _ := folder(t, answered)
		s := NewSender(r, "", func() string { return "" })
		if s.Sends() {
			t.Fatal("a build with no site sends")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		s.Run(ctx)
	})
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("it never happened")
}
