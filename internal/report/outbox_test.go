package report

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func supportItem(t *testing.T, r *Reports) *dbselectv1.OutboxItem {
	t.Helper()
	req := &dbselectv1.SendSupportMessageRequest{}
	req.SetType(reportv1.SupportType_SUPPORT_TYPE_BUG)
	req.SetTitle("The grid")
	req.SetText("It scrolls.")
	item, err := r.Support(req, false)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func crashItem(stack string, lines []string) *dbselectv1.OutboxItem {
	report := &reportv1.CrashReport{}
	report.SetKind(reportv1.CrashKind_CRASH_KIND_RECOVERED)
	report.SetStack(stack)
	report.SetLogLines(lines)
	req := &reportv1.CreateCrashReportRequest{}
	req.SetCrashReport(report)
	req.SetCrashReportId("01900000-0000-7000-8000-000000000000")
	item := &dbselectv1.OutboxItem{}
	item.SetCrash(req)
	return item
}

func usageItem() *dbselectv1.OutboxItem {
	report := &reportv1.UsageReport{}
	report.SetInstallId("d0c3c3f2-8d4e-4f0a-9f31-3a2b1c0d9e8f")
	req := &reportv1.CreateUsageReportRequest{}
	req.SetUsageReport(report)
	item := &dbselectv1.OutboxItem{}
	item.SetUsage(req)
	return item
}

func queue(t *testing.T, r *Reports, item *dbselectv1.OutboxItem) *dbselectv1.OutboxItem {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	queued, err := r.queue(item)
	if err != nil {
		t.Fatal(err)
	}
	return queued
}

func kinds(items []*dbselectv1.OutboxItem) map[string]int {
	out := map[string]int{}
	for _, item := range items {
		out[kindOf(item)]++
	}
	return out
}

func TestOutbox(t *testing.T) {
	t.Run("an item is a file of its owner's alone, named for its time and kind", func(t *testing.T) {
		r, _ := folder(t, answered)
		item := queue(t, r, crashItem("goroutine 1 [running]:\n", nil))
		if !regexp.MustCompile(`^20261126T140307Z-crash-[0-9a-f-]{36}\.json$`).MatchString(item.GetId()) {
			t.Fatalf("id = %q", item.GetId())
		}
		info, err := os.Stat(r.path("outbox", item.GetId()))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("the item's mode is %v", info.Mode().Perm())
		}
		for _, dir := range []string{"", "outbox", "sent", "crashes", "usage", "log"} {
			if info, err := os.Stat(r.path(dir)); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("%q: %v %v", dir, info.Mode().Perm(), err)
			}
		}
		read := r.Items()
		if len(read) != 1 || read[0].GetState() != dbselectv1.OutboxState_OUTBOX_STATE_QUEUED || read[0].GetCrash().GetCrashReport().GetStack() == "" {
			t.Fatalf("items = %v", read)
		}
	})

	t.Run("the outbox lists oldest first and what went newest first", func(t *testing.T) {
		r, c := folder(t, answered)
		var ids []string
		for range 3 {
			ids = append(ids, queue(t, r, usageItem()).GetId())
			c.add(time.Second)
		}
		r.mu.Lock()
		first := r.queued()[0]
		first.SetState(dbselectv1.OutboxState_OUTBOX_STATE_SENT)
		r.settle(first)
		second := r.queued()[0]
		second.SetState(dbselectv1.OutboxState_OUTBOX_STATE_SENT)
		r.settle(second)
		r.mu.Unlock()
		var got []string
		for _, item := range r.Items() {
			got = append(got, item.GetId())
		}
		if want := []string{ids[2], ids[1], ids[0]}; strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("order = %v, want %v", got, want)
		}
	})

	t.Run("200 items at most: usage goes first, then crashes, never a support message", func(t *testing.T) {
		r, _ := folder(t, answered)
		extra := supportItem(t, r)
		for range 50 {
			queue(t, r, supportItem(t, r))
		}
		for range 100 {
			queue(t, r, crashItem("x", nil))
		}
		for range 100 {
			queue(t, r, usageItem())
		}
		if got := kinds(r.Items()); got[kindSupport] != 50 || got[kindCrash] != 100 || got[kindUsage] != 50 {
			t.Fatalf("kinds = %v", got)
		}
		for range 60 {
			queue(t, r, crashItem("x", nil))
		}
		if got := kinds(r.Items()); got[kindSupport] != 50 || got[kindCrash] != 150 || got[kindUsage] != 0 {
			t.Fatalf("kinds = %v", got)
		}
		if _, err := r.Queue(extra); !errors.Is(err, ErrSupportFull) {
			t.Fatalf("the 51st support message: %v", err)
		}
	})

	t.Run("several past the cap: the oldest go", func(t *testing.T) {
		r, c := folder(t, answered)
		for range maxOutbox + 4 {
			name := c.now().UTC().Format(timeName) + "-crash-x.json"
			if err := writeMessage(r.path("outbox", name), crashItem("x", nil)); err != nil {
				t.Fatal(err)
			}
			c.add(time.Second)
		}
		want := files(t, r.path("outbox"))[4:]
		r.mu.Lock()
		r.prune()
		r.mu.Unlock()
		if got := files(t, r.path("outbox")); !slices.Equal(got, want) {
			t.Fatalf("%d are left, from %s, want the newest %d, from %s", len(got), got[0], len(want), want[0])
		}
	})

	t.Run("4 MiB at most", func(t *testing.T) {
		r, _ := folder(t, answered)
		big := strings.Repeat("x", 40<<10)
		for range 120 {
			queue(t, r, crashItem(big, nil))
		}
		var total int64
		for _, name := range files(t, r.path("outbox")) {
			info, _ := os.Stat(r.path("outbox", name))
			total += info.Size()
		}
		if total > maxOutboxLen || total < maxOutboxLen-(64<<10) {
			t.Fatalf("the outbox holds %d bytes", total)
		}
	})

	t.Run("usage waits 31 days, a crash 90, and what went is kept 30", func(t *testing.T) {
		r, c := folder(t, answered)
		queue(t, r, usageItem())
		queue(t, r, crashItem("x", nil))
		queue(t, r, supportItem(t, r))
		sent := queue(t, r, supportItem(t, r))
		r.mu.Lock()
		sent.SetState(dbselectv1.OutboxState_OUTBOX_STATE_SENT)
		r.settle(sent)
		r.mu.Unlock()
		prune := func() map[string]int {
			r.mu.Lock()
			r.prune()
			r.mu.Unlock()
			return kinds(r.Items())
		}
		if got := prune(); got[kindUsage] != 1 || got[kindCrash] != 1 || got[kindSupport] != 2 {
			t.Fatalf("at once: %v", got)
		}
		past := day0.Add(-31 * 24 * time.Hour)
		if err := os.Chtimes(r.path("sent", sent.GetId()), past, past); err != nil {
			t.Fatal(err)
		}
		if got := prune(); got[kindSupport] != 1 {
			t.Fatalf("what went 31 days ago: %v", got)
		}
		c.add(31*24*time.Hour + time.Second)
		if got := prune(); got[kindUsage] != 0 || got[kindCrash] != 1 || got[kindSupport] != 1 {
			t.Fatalf("after 31 days: %v", got)
		}
		c.add(59 * 24 * time.Hour)
		if got := prune(); got[kindCrash] != 0 || got[kindSupport] != 1 {
			t.Fatalf("after 90 days: %v", got)
		}
	})

	t.Run("an item is cut to 64 KiB: its log lines first, then its stack", func(t *testing.T) {
		r, _ := folder(t, answered)
		lines := make([]string, maxLines)
		for i := range lines {
			lines[i] = strings.Repeat("l", maxLine)
		}
		item := queue(t, r, crashItem(strings.Repeat("s", maxStack), lines))
		info, err := os.Stat(r.path("outbox", item.GetId()))
		if err != nil {
			t.Fatal(err)
		}
		report := item.GetCrash().GetCrashReport()
		if info.Size() > maxItem || len(report.GetStack()) != maxStack || len(report.GetLogLines()) == 0 || len(report.GetLogLines()) == maxLines {
			t.Fatalf("size %d, stack %d, %d lines", info.Size(), len(report.GetStack()), len(report.GetLogLines()))
		}
	})

	t.Run("Delete takes an item waiting and nothing outside the outbox", func(t *testing.T) {
		r, _ := folder(t, answered)
		item := queue(t, r, usageItem())
		for _, id := range []string{"../../config.json", "../outbox/" + item.GetId(), "", ".write-1"} {
			if err := r.Delete(id); !errors.Is(err, ErrNotFound) {
				t.Errorf("Delete(%q) = %v", id, err)
			}
		}
		if err := r.Delete(item.GetId()); err != nil {
			t.Fatal(err)
		}
		if err := r.Delete(item.GetId()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a second Delete: %v", err)
		}
	})
}

func TestSupport(t *testing.T) {
	r, _ := folder(t, answered)
	r.Recovered(errors.New("boom"), "/dbselect.v1.DbSelectService/GetRows")
	crashID := r.Crashes()[0].GetId()
	request := func(change func(*dbselectv1.SendSupportMessageRequest)) *dbselectv1.SendSupportMessageRequest {
		req := &dbselectv1.SendSupportMessageRequest{}
		req.SetType(reportv1.SupportType_SUPPORT_TYPE_FEATURE)
		req.SetTitle("Dark charts")
		req.SetText("Please.")
		change(req)
		return req
	}
	tests := map[string]struct {
		change  func(*dbselectv1.SendSupportMessageRequest)
		wantErr string
		check   func(*testing.T, *reportv1.SupportMessage)
	}{
		"the switches off send the words alone": {
			change: func(*dbselectv1.SendSupportMessageRequest) {},
			check: func(t *testing.T, m *reportv1.SupportMessage) {
				if m.HasBuild_() || m.HasPlatform() || len(m.GetLogLines()) != 0 || m.HasCrashReport() || m.GetTitle() != "Dark charts" {
					t.Fatalf("message = %v", m)
				}
			},
		},
		"the switches on send the build, the platform, and the log": {
			change: func(req *dbselectv1.SendSupportMessageRequest) {
				req.SetIncludeBuild(true)
				req.SetIncludePlatform(true)
				req.SetIncludeLog(true)
			},
			check: func(t *testing.T, m *reportv1.SupportMessage) {
				if m.GetBuild_().GetVersion() != "1.0.0" || m.GetPlatform().GetOsVersion() != "Ubuntu 24.04" {
					t.Fatalf("message = %v", m)
				}
			},
		},
		"a crash goes whole inside it": {
			change: func(req *dbselectv1.SendSupportMessageRequest) { req.SetCrashId(crashID) },
			check: func(t *testing.T, m *reportv1.SupportMessage) {
				if m.GetCrashReportId() != crashID || m.GetCrashReport().GetProcedure() != "/dbselect.v1.DbSelectService/GetRows" {
					t.Fatalf("message = %v", m)
				}
			},
		},
		"a preview takes an empty title and text": {
			change: func(req *dbselectv1.SendSupportMessageRequest) {
				req.SetTitle("")
				req.SetText("")
				req.SetValidateOnly(true)
			},
		},
		"a title is required":     {change: func(req *dbselectv1.SendSupportMessageRequest) { req.SetTitle(" ") }, wantErr: "the title is required"},
		"the text is required":    {change: func(req *dbselectv1.SendSupportMessageRequest) { req.SetText("") }, wantErr: "the text is required"},
		"a title is one line":     {change: func(req *dbselectv1.SendSupportMessageRequest) { req.SetTitle("a\nb") }, wantErr: "one line"},
		"a title of 201":          {change: func(req *dbselectv1.SendSupportMessageRequest) { req.SetTitle(strings.Repeat("é", 201)) }, wantErr: "at most 200"},
		"a title of 200 is taken": {change: func(req *dbselectv1.SendSupportMessageRequest) { req.SetTitle(strings.Repeat("é", 200)) }},
		"a text of 20,001": {
			change:  func(req *dbselectv1.SendSupportMessageRequest) { req.SetText(strings.Repeat("x", 20_001)) },
			wantErr: "at most 20,000",
		},
		"a preview holds the lengths": {
			change: func(req *dbselectv1.SendSupportMessageRequest) {
				req.SetTitle(strings.Repeat("x", 201))
				req.SetValidateOnly(true)
			},
			wantErr: "at most 200",
		},
		"a type is required": {change: func(req *dbselectv1.SendSupportMessageRequest) { req.ClearType() }, wantErr: "a bug report or a feature request"},
		"a crash not kept":   {change: func(req *dbselectv1.SendSupportMessageRequest) { req.SetCrashId("gone") }, wantErr: ErrNotFound.Error()},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			item, err := r.Support(request(tt.change), true)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !item.GetKeyed() || item.GetSupport().GetLicenseKey() != "" || item.GetSupport().GetSupportMessageId() == "" {
				t.Fatalf("item = %v", item)
			}
			if tt.check != nil {
				tt.check(t, item.GetSupport().GetSupportMessage())
			}
		})
	}
}
