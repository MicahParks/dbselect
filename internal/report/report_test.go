package report

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv("DBSELECT_TEST_CRASH_DIR"); dir != "" {
		crashChild(dir, os.Getenv("DBSELECT_TEST_CRASH"))
		return
	}
	os.Exit(m.Run())
}

var (
	day0     = time.Date(2026, 11, 26, 14, 3, 7, 0, time.UTC)
	answered = config.Reporting{CrashReports: true, UsageAnalytics: true, Chosen: config.DayOf(day0)}
)

// clock is the reports' time, moved by the test.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func testPlatform() *reportv1.Platform {
	p := &reportv1.Platform{}
	p.SetOs("linux")
	p.SetArch("amd64")
	p.SetOsVersion("Ubuntu 24.04")
	return p
}

// folder is a reports folder beside a config file of the test's own, answered as reporting says, on a clock the
// test moves.
func folder(t *testing.T, reporting config.Reporting) (*Reports, *clock) {
	t.Helper()
	cfg := config.Default()
	cfg.Reporting = reporting
	store := config.New(filepath.Join(t.TempDir(), "config.json"), cfg)
	c := &clock{t: day0}
	r := reopen(t, store, c)
	return r, c
}

// reopen opens the folder again, as the next start does.
func reopen(t *testing.T, store *config.Store, c *clock) *Reports {
	t.Helper()
	r := newReports(store, nil, slog.New(slog.DiscardHandler), c.now, buildOf("1.0.0", day0.Truncate(24*time.Hour)), testPlatform())
	r.open()
	return r
}

func answer(t *testing.T, r *Reports, reporting config.Reporting) {
	t.Helper()
	if _, err := r.store.Update(func(c *config.Config) error {
		c.Reporting = reporting
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	return names(dir, ".json")
}

// freeText are the string fields of dbselect.report.v1, each reviewed for what it can carry: a new one fails this
// test until it is added here, after asking whether it can carry SQL, a value, or a connection's details.
var freeText = []string{
	"dbselect.report.v1.Build.version",                                  // the build's semver
	"dbselect.report.v1.Platform.os",                                    // GOOS
	"dbselect.report.v1.Platform.arch",                                  // GOARCH
	"dbselect.report.v1.Platform.os_version",                            // the OS's name and version
	"dbselect.report.v1.CrashReport.name",                               // output only
	"dbselect.report.v1.CrashReport.message",                            // the runtime's own line, else withheld
	"dbselect.report.v1.CrashReport.procedure",                          // an RPC's or MCP method's name
	"dbselect.report.v1.CrashReport.stack",                              // frames without their argument words
	"dbselect.report.v1.CrashReport.log_lines",                          // the scrubbed log
	"dbselect.report.v1.CrashReport.signal",                             // a signal's name
	"dbselect.report.v1.UsageReport.install_id",                         // a UUIDv4
	"dbselect.report.v1.UsageReport.engines",                            // the config file's engine names
	"dbselect.report.v1.SupportMessage.name",                            // output only
	"dbselect.report.v1.SupportMessage.title",                           // the customer's, sent by their Send
	"dbselect.report.v1.SupportMessage.text",                            // the customer's, sent by their Send
	"dbselect.report.v1.SupportMessage.log_lines",                       // the scrubbed log, by its switch
	"dbselect.report.v1.SupportMessage.crash_report_id",                 // a UUIDv7
	"dbselect.report.v1.CreateCrashReportRequest.crash_report_id",       // a UUIDv7
	"dbselect.report.v1.CreateCrashReportResponse.name",                 // the site's
	"dbselect.report.v1.CreateSupportMessageRequest.support_message_id", // a UUIDv7
	"dbselect.report.v1.CreateSupportMessageRequest.license_key",        // the key held, whom to answer
	"dbselect.report.v1.CreateSupportMessageResponse.name",              // the site's
}

func TestDescriptors(t *testing.T) {
	var got []string
	file := reportv1.File_dbselect_report_v1_report_service_proto
	var walk func(protoreflect.MessageDescriptors)
	walk = func(messages protoreflect.MessageDescriptors) {
		for i := range messages.Len() {
			m := messages.Get(i)
			for j := range m.Fields().Len() {
				if f := m.Fields().Get(j); f.Kind() == protoreflect.StringKind || f.Kind() == protoreflect.BytesKind {
					got = append(got, string(f.FullName()))
				}
			}
			walk(m.Messages())
		}
	}
	walk(file.Messages())
	slices.Sort(got)
	want := slices.Sorted(slices.Values(freeText))
	for _, name := range got {
		if !slices.Contains(want, name) {
			t.Errorf("%s is a string field no one reviewed: add it to freeText once it is known to carry no SQL, value, or connection's details", name)
		}
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("%s is gone: take it out of freeText", name)
		}
	}
}

func TestCheckSite(t *testing.T) {
	tests := map[string]struct {
		site string
		ok   bool
	}{
		"none":            {site: "", ok: true},
		"the release's":   {site: "https://dbselect.app/api", ok: true},
		"the dev backend": {site: "http://localhost:8082/api", ok: true},
		"no scheme":       {site: "dbselect.app/api"},
		"another scheme":  {site: "ftp://dbselect.app/api"},
		"a query":         {site: "https://dbselect.app/api?x=1"},
		"a user":          {site: "https://me@dbselect.app/api"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if err := CheckSite(tt.site); (err == nil) != tt.ok {
				t.Fatalf("CheckSite(%q) = %v", tt.site, err)
			}
		})
	}
}

func TestNoFolder(t *testing.T) {
	store := config.New("", config.Default())
	r := newReports(store, nil, slog.New(slog.DiscardHandler), time.Now, buildOf("", time.Time{}), testPlatform())
	r.open()
	r.Recovered(errors.New("boom"), "/x")
	if len(r.Crashes()) != 0 || len(r.Items()) != 0 {
		t.Fatal("a folder with no place kept something")
	}
	if _, err := r.Queue(supportItem(t, r)); err == nil {
		t.Fatal("a support message was queued nowhere")
	}
}

func TestFolderThatCannotBeWritten(t *testing.T) {
	tests := map[string]func(t *testing.T, home string){
		"none can be made": func(t *testing.T, home string) { chmod(t, home, 0o500) },
		"the one there": func(t *testing.T, home string) {
			reopen(t, config.New(filepath.Join(home, "config.json"), config.Default()), &clock{t: day0})
			for _, sub := range []string{"outbox", "sent", "crashes", "usage", "log", ""} {
				chmod(t, filepath.Join(home, "reports", sub), 0o500)
			}
		},
	}
	for name, closed := range tests {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			closed(t, home)
			cfg := config.Default()
			cfg.Reporting = config.Reporting{CrashReports: true, UsageAnalytics: true, Chosen: config.DayOf(day0)}
			r := newReports(config.New(filepath.Join(home, "config.json"), cfg), nil, slog.New(slog.DiscardHandler), func() time.Time { return day0 }, buildOf("1.0.0", day0), testPlatform())
			r.open()
			r.Recovered(errors.New("boom"), "/x")
			flush(NewUsage(r, organizationLicense))
			if _, err := r.Queue(supportItem(t, r)); err == nil {
				t.Error("a support message was queued nowhere")
			}
		})
	}
}

func chmod(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}
