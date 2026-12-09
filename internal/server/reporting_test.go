package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/proto"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/report/v1/reportv1connect"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/secret"
	"github.com/MicahParks/dbselect/internal/service"
)

// standIn is the site's report API, answering every call with answer, nil for OK.
type standIn struct {
	reportv1connect.UnimplementedReportServiceHandler
	mu       sync.Mutex
	answer   error
	crashes  []*reportv1.CreateCrashReportRequest
	messages []*reportv1.CreateSupportMessageRequest
}

func (s *standIn) CreateCrashReport(_ context.Context, req *reportv1.CreateCrashReportRequest) (*reportv1.CreateCrashReportResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.crashes = append(s.crashes, req)
	return &reportv1.CreateCrashReportResponse{}, s.answer
}

func (s *standIn) CreateSupportMessage(_ context.Context, req *reportv1.CreateSupportMessageRequest) (*reportv1.CreateSupportMessageResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, req)
	return &reportv1.CreateSupportMessageResponse{}, s.answer
}

func (s *standIn) received() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.crashes) + len(s.messages)
}

func reportSite(t *testing.T) (*standIn, string) {
	t.Helper()
	stand := &standIn{}
	rpc := connect.NewServer()
	reportv1connect.RegisterReportServiceHandler(rpc, stand)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpc)
	ts := httptest.NewServer(http.StripPrefix("/api", mux))
	t.Cleanup(ts.Close)
	return stand, ts.URL + "/api"
}

func startReporting(t *testing.T, site string) (*testServer, *browser) {
	t.Helper()
	s := serve(t, sqliteConfig(newFile(t)), drivers.All(nil), secret.File(filepath.Join(t.TempDir(), "keyring.json")), site)
	return s, s.browser(t)
}

func choose(t *testing.T, b *browser, crashes, usage bool) *dbselectv1.Reporting {
	t.Helper()
	resp, err := b.reporting.ChooseReporting(t.Context(), dbselectv1.ChooseReportingRequest_builder{CrashReports: proto.Bool(crashes), UsageAnalytics: proto.Bool(usage)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetReporting()
}

func reporting(t *testing.T, b *browser) *dbselectv1.GetReportingResponse {
	t.Helper()
	resp, err := b.reporting.GetReporting(t.Context(), &dbselectv1.GetReportingRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func supportRequest(change func(*dbselectv1.SendSupportMessageRequest)) *dbselectv1.SendSupportMessageRequest {
	req := dbselectv1.SendSupportMessageRequest_builder{
		Type:  reportv1.SupportType_SUPPORT_TYPE_BUG.Enum(),
		Title: proto.String("The grid"),
		Text:  proto.String("It scrolls past the last row."),
	}.Build()
	if change != nil {
		change(req)
	}
	return req
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("it never happened")
}

func TestReporting(t *testing.T) {
	t.Run("unanswered, nothing is chosen or counted", func(t *testing.T) {
		s, b := startReporting(t, "")
		got := reporting(t, b).GetReporting()
		if got.HasChosenTime() || got.GetInstallId() != "" || got.GetSends() || got.GetDir() != filepath.Join(filepath.Dir(s.store.Path()), "reports") {
			t.Fatalf("reporting = %v", got)
		}
	})

	t.Run("Continue saves the answer, makes the install ID, and Settings' switches change it", func(t *testing.T) {
		s, b := startReporting(t, "")
		got := choose(t, b, true, true)
		if !got.GetCrashReports() || !got.GetUsageAnalytics() || !got.HasChosenTime() || got.GetInstallId() == "" {
			t.Fatalf("reporting = %v", got)
		}
		data, err := os.ReadFile(s.store.Path())
		if err != nil || !strings.Contains(string(data), `"usageAnalytics": true`) {
			t.Fatalf("the file: %s %v", data, err)
		}
		id := got.GetInstallId()
		reset, err := b.reporting.ResetInstallId(t.Context(), &dbselectv1.ResetInstallIdRequest{})
		if err != nil || reset.GetReporting().GetInstallId() == id || reset.GetReporting().GetInstallId() == "" {
			t.Fatalf("reset = %v, %v", reset, err)
		}
		if off := choose(t, b, true, false); off.GetInstallId() != "" {
			t.Fatalf("analytics off kept the install ID: %v", off)
		}
		_, err = b.reporting.ResetInstallId(t.Context(), &dbselectv1.ResetInstallIdRequest{})
		wantCode(t, err, connect.CodeFailedPrecondition)
	})

	t.Run("a support message previews, queues, and goes", func(t *testing.T) {
		stand, site := reportSite(t)
		_, b := startReporting(t, site)
		preview, err := b.reporting.SendSupportMessage(t.Context(), supportRequest(func(req *dbselectv1.SendSupportMessageRequest) {
			req.SetTitle("")
			req.SetText("")
			req.SetIncludeBuild(true)
			req.SetIncludePlatform(true)
			req.SetIncludeLog(true)
			req.SetValidateOnly(true)
		}))
		if err != nil {
			t.Fatal(err)
		}
		message := preview.GetItem().GetSupport().GetSupportMessage()
		if !message.HasBuild_() || message.GetPlatform().GetOs() == "" || preview.GetItem().GetKeyed() || len(reporting(t, b).GetItems()) != 0 {
			t.Fatalf("preview = %v", preview)
		}
		_, err = b.reporting.SendSupportMessage(t.Context(), supportRequest(func(req *dbselectv1.SendSupportMessageRequest) { req.SetTitle("") }))
		wantCode(t, err, connect.CodeInvalidArgument)
		sent, err := b.reporting.SendSupportMessage(t.Context(), supportRequest(nil))
		if err != nil {
			t.Fatal(err)
		}
		if sent.GetItem().GetId() == "" || sent.GetItem().GetState() != dbselectv1.OutboxState_OUTBOX_STATE_QUEUED {
			t.Fatalf("item = %v", sent.GetItem())
		}
		waitFor(t, func() bool {
			items := reporting(t, b).GetItems()
			return len(items) == 1 && items[0].GetState() == dbselectv1.OutboxState_OUTBOX_STATE_SENT
		})
		if stand.received() != 1 || stand.messages[0].GetSupportMessage().GetTitle() != "The grid" {
			t.Fatalf("the stand-in received %v", stand.messages)
		}
	})

	t.Run("a refusal is kept in the site's words", func(t *testing.T) {
		stand, site := reportSite(t)
		stand.answer = connect.NewError(connect.CodeFailedPrecondition, "support messages are closed")
		_, b := startReporting(t, site)
		if _, err := b.reporting.SendSupportMessage(t.Context(), supportRequest(nil)); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			items := reporting(t, b).GetItems()
			return len(items) == 1 && items[0].GetState() == dbselectv1.OutboxState_OUTBOX_STATE_REFUSED
		})
		if got := reporting(t, b).GetItems()[0].GetRefusal(); got != "support messages are closed" {
			t.Fatalf("refusal = %q", got)
		}
	})

	t.Run("what waits is deleted, and the site down says why", func(t *testing.T) {
		stand, site := reportSite(t)
		stand.answer = connect.NewError(connect.CodeUnavailable, "down")
		_, b := startReporting(t, site)
		sent, err := b.reporting.SendSupportMessage(t.Context(), supportRequest(nil))
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return reporting(t, b).GetSendError() != "" })
		got := reporting(t, b)
		if !strings.Contains(got.GetSendError(), "down") || !got.HasNextAttemptTime() || got.GetItems()[0].GetState() != dbselectv1.OutboxState_OUTBOX_STATE_QUEUED {
			t.Fatalf("reporting = %v", got)
		}
		stand.mu.Lock()
		stand.answer = nil
		stand.mu.Unlock()
		if _, err := b.reporting.RetryOutbox(t.Context(), &dbselectv1.RetryOutboxRequest{}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			return reporting(t, b).GetItems()[0].GetState() == dbselectv1.OutboxState_OUTBOX_STATE_SENT
		})
		stand.mu.Lock()
		stand.answer = connect.NewError(connect.CodeUnavailable, "down")
		stand.mu.Unlock()
		if _, err := b.reporting.DeleteOutboxItem(t.Context(), dbselectv1.DeleteOutboxItemRequest_builder{Id: proto.String(sent.GetItem().GetId())}.Build()); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("deleting what went: %v", err)
		}
		queued, err := b.reporting.SendSupportMessage(t.Context(), supportRequest(nil))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.reporting.DeleteOutboxItem(t.Context(), dbselectv1.DeleteOutboxItemRequest_builder{Id: proto.String(queued.GetItem().GetId())}.Build()); err != nil {
			t.Fatal(err)
		}
		if items := reporting(t, b).GetItems(); len(items) != 1 || items[0].GetState() != dbselectv1.OutboxState_OUTBOX_STATE_SENT {
			t.Fatalf("items = %v", items)
		}
	})

	t.Run("a window's count is taken, the server's refused", func(t *testing.T) {
		_, b := startReporting(t, "")
		choose(t, b, false, true)
		if _, err := b.reporting.CountUsage(t.Context(), dbselectv1.CountUsageRequest_builder{Feature: reportv1.Feature_FEATURE_CHARTS_DRAWN.Enum()}.Build()); err != nil {
			t.Fatal(err)
		}
		_, err := b.reporting.CountUsage(t.Context(), dbselectv1.CountUsageRequest_builder{Feature: reportv1.Feature_FEATURE_QUERIES_RUN.Enum()}.Build())
		wantCode(t, err, connect.CodeInvalidArgument)
	})
}

// panicking is a DbSelectService whose ListEngines panics, as a handler's bug would.
type panicking struct {
	dbselectv1connect.UnimplementedDbSelectServiceHandler
}

func (panicking) ListEngines(context.Context, *dbselectv1.ListEnginesRequest) (*dbselectv1.ListEnginesResponse, error) {
	countEngine(nil, "postgresql")
	return nil, nil
}

func countEngine(counts map[string]int, name string) {
	counts[name]++
}

func TestRecover(t *testing.T) {
	stand, site := reportSite(t)
	s, _ := startReporting(t, site)
	app := App(s.sessions, Services{
		DbSelect:  panicking{},
		Reporting: service.NewReporting(s.store, s.reports, s.usage, s.sender, s.updates, func() string { return "" }, slog.New(slog.DiscardHandler)),
	}, dist, s.reports.Recover, s.usage.Intercept)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	b := (&testServer{url: ts.URL}).browser(t)

	_, err := b.db.ListEngines(t.Context(), &dbselectv1.ListEnginesRequest{})
	wantCode(t, err, connect.CodeInternal)
	if !strings.Contains(err.Error(), "a crash report was saved") {
		t.Fatalf("err = %v", err)
	}
	crashes := reporting(t, b).GetCrashes()
	if len(crashes) != 1 || crashes[0].GetReport().GetKind() != reportv1.CrashKind_CRASH_KIND_RECOVERED || crashes[0].GetReport().GetProcedure() != dbselectv1connect.DbSelectServiceListEnginesProcedure || !crashes[0].GetQueued() {
		t.Fatalf("crashes = %v", crashes)
	}
	if !strings.Contains(crashes[0].GetReport().GetStack(), "panicking.ListEngines(...)") {
		t.Fatalf("stack:\n%s", crashes[0].GetReport().GetStack())
	}
	if _, err := b.db.ListEngines(t.Context(), &dbselectv1.ListEnginesRequest{}); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("the app did not run on: %v", err)
	}

	choose(t, b, true, false)
	waitFor(t, func() bool { return stand.received() == 2 })
	crashID := crashes[0].GetId()
	if stand.crashes[0].GetCrashReportId() != crashID {
		t.Fatalf("sent %v", stand.crashes[0])
	}

	t.Run("Tell us what happened carries the crash whole", func(t *testing.T) {
		resp, err := b.reporting.SendSupportMessage(t.Context(), supportRequest(func(req *dbselectv1.SendSupportMessageRequest) {
			req.SetCrashId(crashID)
			req.SetValidateOnly(true)
		}))
		if err != nil {
			t.Fatal(err)
		}
		if m := resp.GetItem().GetSupport().GetSupportMessage(); m.GetCrashReportId() != crashID || m.GetCrashReport().GetProcedure() == "" {
			t.Fatalf("message = %v", m)
		}
		_, err = b.reporting.SendSupportMessage(t.Context(), supportRequest(func(req *dbselectv1.SendSupportMessageRequest) { req.SetCrashId("gone") }))
		wantCode(t, err, connect.CodeNotFound)
	})

	t.Run("Dismiss marks it", func(t *testing.T) {
		if _, err := b.reporting.DismissCrash(t.Context(), dbselectv1.DismissCrashRequest_builder{Id: proto.String(crashID)}.Build()); err != nil {
			t.Fatal(err)
		}
		for _, c := range reporting(t, b).GetCrashes() {
			if c.GetId() == crashID && !c.GetDismissed() {
				t.Fatal("the crash is not dismissed")
			}
		}
		_, err := b.reporting.DismissCrash(t.Context(), dbselectv1.DismissCrashRequest_builder{Id: proto.String("gone")}.Build())
		wantCode(t, err, connect.CodeNotFound)
	})
}
