package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	releasev1 "github.com/MicahParks/dbselect/gen/dbselect/release/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func manifest(releases ...string) *releasev1.Manifest {
	m := &releasev1.Manifest{}
	for i := 0; i < len(releases); i += 2 {
		m.SetReleases(append(m.GetReleases(), releasev1.Release_builder{
			Version:     proto.String(releases[i]),
			ReleaseTime: timestamppb.New(at(releases[i+1])),
		}.Build()))
	}
	return m
}

func sign(t *testing.T, key ed25519.PrivateKey, m *releasev1.Manifest) []byte {
	t.Helper()
	payload, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "DBSELECT-RELEASE-1."
	signature := ed25519.Sign(key, append([]byte(prefix), payload...))
	return []byte(prefix + base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(signature))
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func TestPick(t *testing.T) {
	list := manifest(
		"1.2.0", "2027-03-02T10:00:00Z",
		"1.1.0", "2027-01-12T10:00:00Z",
		"1.0.0", "2026-12-08T10:00:00Z",
		"0.9.0", "2026-11-01T10:00:00Z",
	)
	every := func(time.Time) bool { return true }
	until := func(end string) func(time.Time) bool {
		return func(released time.Time) bool { return config.DayOf(released).Time().Before(at(end)) }
	}
	tests := map[string]struct {
		manifest     *releasev1.Manifest
		version      string
		covers       func(time.Time) bool
		wantOffered  string
		wantRenewal  string
		wantBringing []string
	}{
		"the newest for a free license":           {manifest: list, version: "1.0.0", covers: every, wantOffered: "1.2.0", wantBringing: []string{"1.2.0", "1.1.0"}},
		"nothing newer":                           {manifest: list, version: "1.2.0", covers: every},
		"a build newer than the list":             {manifest: list, version: "1.3.0", covers: every},
		"a build with no version":                 {manifest: list, version: "", covers: every},
		"a key: its last covered, and a renewal":  {manifest: list, version: "1.0.0", covers: until("2027-02-01T00:00:00Z"), wantOffered: "1.1.0", wantRenewal: "1.2.0", wantBringing: []string{"1.1.0"}},
		"a key's end on a release's day":          {manifest: list, version: "1.0.0", covers: until("2027-03-02T00:00:00Z"), wantOffered: "1.1.0", wantRenewal: "1.2.0", wantBringing: []string{"1.1.0"}},
		"a key that covers nothing newer":         {manifest: list, version: "1.0.0", covers: until("2026-12-20T00:00:00Z")},
		"an earlier build is offered the covered": {manifest: list, version: "0.9.0", covers: until("2027-01-01T00:00:00Z"), wantOffered: "1.0.0", wantRenewal: "1.2.0", wantBringing: []string{"1.0.0"}},
		"no list":       {manifest: nil, version: "1.0.0", covers: every},
		"an empty list": {manifest: manifest(), version: "1.0.0", covers: every},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			offered, renewal := pick(tt.manifest, tt.version, tt.covers)
			if offered.GetVersion() != tt.wantOffered || renewal.GetVersion() != tt.wantRenewal {
				t.Fatalf("offered %q, renewal %q; want %q, %q", offered.GetVersion(), renewal.GetVersion(), tt.wantOffered, tt.wantRenewal)
			}
			var got []string
			for _, r := range bringing(tt.manifest, tt.version, offered) {
				got = append(got, r.GetVersion())
			}
			if !slices.Equal(got, tt.wantBringing) {
				t.Fatalf("bringing %q, want %q", got, tt.wantBringing)
			}
		})
	}
}

func TestMethod(t *testing.T) {
	const (
		opt   = "/opt/dbSelect/resources/dbselect"
		nsis  = `C:\Users\a\AppData\Local\Programs\dbSelect\resources\dbselect.exe`
		scoop = `C:\Users\a\scoop\apps\dbselect`
	)
	files := func(paths ...string) func(string) bool {
		return func(path string) bool { return slices.Contains(paths, path) }
	}
	tests := map[string]struct {
		goos    string
		flatpak bool
		exe     string
		scoop   string
		exists  func(string) bool
		// repository is what each file that exists holds.
		repository string
		want       dbselectv1.UpdateMethod
	}{
		"a Windows install":                  {goos: "windows", exe: nsis, scoop: scoop, exists: files(), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"a Scoop install":                    {goos: "windows", exe: nsis, scoop: scoop, exists: files(scoop), want: dbselectv1.UpdateMethod_UPDATE_METHOD_SCOOP},
		"Windows with no Scoop root":         {goos: "windows", exe: nsis, exists: files(""), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"Scoop's folder on Linux":            {goos: "linux", exe: opt, scoop: "/home/a/scoop/apps/dbselect", exists: files("/home/a/scoop/apps/dbselect"), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"a Flatpak":                          {goos: "linux", flatpak: true, exe: "/app/dbSelect/resources/dbselect", exists: files(), want: dbselectv1.UpdateMethod_UPDATE_METHOD_FLATPAK},
		"a Homebrew cask on Apple silicon":   {goos: "darwin", exe: "/Applications/dbSelect.app/Contents/Resources/dbselect", exists: files("/opt/homebrew/Caskroom/dbselect"), want: dbselectv1.UpdateMethod_UPDATE_METHOD_HOMEBREW},
		"a Homebrew cask on Intel":           {goos: "darwin", exe: "/Applications/dbSelect.app/Contents/Resources/dbselect", exists: files("/usr/local/Caskroom/dbselect"), want: dbselectv1.UpdateMethod_UPDATE_METHOD_HOMEBREW},
		"a disk image":                       {goos: "darwin", exe: "/Applications/dbSelect.app/Contents/Resources/dbselect", exists: files(), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"a .deb with its repository":         {goos: "linux", exe: opt, exists: files("/etc/apt/sources.list.d/dbselect.sources"), want: dbselectv1.UpdateMethod_UPDATE_METHOD_APT},
		"an .rpm with its repository":        {goos: "linux", exe: opt, exists: files("/etc/yum.repos.d/dbselect.repo"), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DNF},
		"a .deb with its repository off":     {goos: "linux", exe: opt, exists: files("/etc/apt/sources.list.d/dbselect.sources"), repository: "Types: deb\nEnabled: no\nURIs: https://dl.dbselect.app/apt\n", want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"a .deb with its repository on":      {goos: "linux", exe: opt, exists: files("/etc/apt/sources.list.d/dbselect.sources"), repository: "Enabled: yes\nTypes: deb\n", want: dbselectv1.UpdateMethod_UPDATE_METHOD_APT},
		"an .rpm with its repository off":    {goos: "linux", exe: opt, exists: files("/etc/yum.repos.d/dbselect.repo"), repository: "[dbselect]\nenabled = 0\ngpgcheck=1\n", want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"an .rpm with its repository on":     {goos: "linux", exe: opt, exists: files("/etc/yum.repos.d/dbselect.repo"), repository: "[dbselect]\nenabled=1\n", want: dbselectv1.UpdateMethod_UPDATE_METHOD_DNF},
		"a package without its repository":   {goos: "linux", exe: opt, exists: files(), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"an AppImage beside a repository":    {goos: "linux", exe: "/tmp/.mount_dbSeleXYZ/resources/dbselect", exists: files("/etc/apt/sources.list.d/dbselect.sources"), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
		"a build run from its source folder": {goos: "linux", exe: "/home/a/dbselect/bin/dbselect", exists: files("/etc/yum.repos.d/dbselect.repo"), want: dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			readFile := func(path string) ([]byte, error) {
				if !tt.exists(path) {
					return nil, os.ErrNotExist
				}
				return []byte(tt.repository), nil
			}
			if got := method(tt.goos, tt.flatpak, tt.exe, tt.scoop, tt.exists, readFile); got != tt.want {
				t.Fatalf("method = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestScoopRoot(t *testing.T) {
	profile := filepath.Join("C:", "Users", "a")
	config := filepath.Join(profile, ".config", "scoop", "config.json")
	xdgConfig := filepath.Join("D:", "config", "scoop", "config.json")
	tests := map[string]struct {
		env   map[string]string
		files map[string]string
		want  string
	}{
		"the SCOOP variable":           {env: map[string]string{"SCOOP": `D:\scoop`, "USERPROFILE": profile}, files: map[string]string{config: `{"root_path":"E:\\scoop"}`}, want: `D:\scoop`},
		"root_path in the config file": {env: map[string]string{"USERPROFILE": profile}, files: map[string]string{config: `{"root_path":"E:\\scoop"}`}, want: `E:\scoop`},
		"XDG_CONFIG_HOME's config":     {env: map[string]string{"USERPROFILE": profile, "XDG_CONFIG_HOME": filepath.Join("D:", "config")}, files: map[string]string{xdgConfig: `{"root_path":"F:\\scoop"}`, config: `{"root_path":"E:\\scoop"}`}, want: `F:\scoop`},
		"a config without root_path":   {env: map[string]string{"USERPROFILE": profile}, files: map[string]string{config: `{"last_update":"2026-12-09"}`}, want: filepath.Join(profile, "scoop")},
		"a config that is not JSON":    {env: map[string]string{"USERPROFILE": profile}, files: map[string]string{config: `{`}, want: filepath.Join(profile, "scoop")},
		"the profile's scoop folder":   {env: map[string]string{"USERPROFILE": profile}, want: filepath.Join(profile, "scoop")},
		"no profile":                   {want: ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			getenv := func(key string) string { return tt.env[key] }
			readFile := func(path string) ([]byte, error) {
				if b, ok := tt.files[path]; ok {
					return []byte(b), nil
				}
				return nil, os.ErrNotExist
			}
			if got := scoopRoot(getenv, readFile); got != tt.want {
				t.Fatalf("scoopRoot = %q, want %q", got, tt.want)
			}
		})
	}
}

// site stands in for the site's /api/releases, answering what answer says and recording each request.
type site struct {
	*httptest.Server

	mu       sync.Mutex
	answer   func(w http.ResponseWriter)
	requests []*http.Request
}

func newSite(t *testing.T, answer func(w http.ResponseWriter)) *site {
	t.Helper()
	s := &site{answer: answer}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r)
		answer := s.answer
		s.mu.Unlock()
		answer(w)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *site) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func serve(signed []byte) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(signed)
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

type fixture struct {
	dir       string
	public    ed25519.PublicKey
	private   ed25519.PrivateKey
	clock     *clock
	reporting config.Reporting
}

func newFixture(t *testing.T) *fixture {
	public, private := newKey(t)
	return &fixture{
		dir:       filepath.Join(t.TempDir(), "updates"),
		public:    public,
		private:   private,
		clock:     &clock{t: at("2026-12-09T09:14:00Z")},
		reporting: config.Reporting{UpdateCheck: true, Chosen: config.DayOf(at("2026-12-08T00:00:00Z"))},
	}
}

func (f *fixture) checker(s *site) *Checker {
	o := Options{
		Dir:       f.dir,
		Key:       f.public,
		Reporting: func() config.Reporting { return f.reporting },
		Covers:    func(time.Time) bool { return true },
		Version:   "1.0.0",
		Method:    dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD,
		Now:       f.clock.now,
	}
	if s != nil {
		o.Site = s.URL + "/api"
	}
	return NewChecker(o, slog.New(slog.DiscardHandler))
}

func (f *fixture) kept(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "manifest"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestChecker(t *testing.T) {
	list := manifest("1.1.0", "2027-01-12T10:00:00Z", "1.0.0", "2026-12-08T10:00:00Z")

	t.Run("a list that verifies is kept, and offers its newest", func(t *testing.T) {
		f := newFixture(t)
		signed := sign(t, f.private, list)
		s := newSite(t, serve(signed))
		c := f.checker(s)
		if wait := c.pass(t.Context()); wait != everyPass {
			t.Fatalf("wait = %v", wait)
		}
		if got := f.kept(t); string(got) != string(signed) {
			t.Fatalf("kept %q", got)
		}
		info, err := os.Stat(filepath.Join(f.dir, "manifest"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 || !info.ModTime().Equal(f.clock.t) {
			t.Fatalf("mode %v, time %v", info.Mode().Perm(), info.ModTime())
		}
		dir, err := os.Stat(f.dir)
		if err != nil {
			t.Fatal(err)
		}
		if dir.Mode().Perm() != 0o700 {
			t.Fatalf("folder mode %v", dir.Mode().Perm())
		}
		u := c.Update()
		if u.GetOffered().GetVersion() != "1.1.0" || !u.GetCheckTime().AsTime().Equal(f.clock.t) || u.GetChecking() {
			t.Fatalf("update %v", u)
		}
	})

	t.Run("the request names nothing of the install", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(sign(t, f.private, list)))
		f.checker(s).pass(t.Context())
		if s.count() != 1 {
			t.Fatalf("%d requests", s.count())
		}
		r := s.requests[0]
		if r.Method != http.MethodGet || r.URL.Path != "/api/releases" || r.URL.RawQuery != "" {
			t.Fatalf("%s %s", r.Method, r.URL)
		}
		if got := r.Header.Get("User-Agent"); got != "dbSelect" {
			t.Fatalf("User-Agent = %q", got)
		}
		for _, h := range []string{"Cookie", "Authorization"} {
			if r.Header.Get(h) != "" {
				t.Fatalf("%s sent", h)
			}
		}
	})

	t.Run("once a UTC day", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(sign(t, f.private, list)))
		c := f.checker(s)
		c.pass(t.Context())
		f.clock.t = at("2026-12-09T23:59:00Z")
		c.pass(t.Context())
		if s.count() != 1 {
			t.Fatalf("%d requests the same day", s.count())
		}
		f.clock.t = at("2026-12-10T00:00:00Z")
		c.pass(t.Context())
		if s.count() != 2 {
			t.Fatalf("%d requests the next day", s.count())
		}
	})

	t.Run("a clock that ran ahead does not hold the next check back", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(sign(t, f.private, list)))
		f.clock.t = at("2031-01-01T00:00:00Z")
		f.checker(s).pass(t.Context())
		f.clock.t = at("2026-12-09T09:14:00Z")
		c := f.checker(s)
		for range 2 {
			c.pass(t.Context())
		}
		if s.count() != 2 || !c.Update().GetCheckTime().AsTime().Equal(f.clock.t) {
			t.Fatalf("%d requests, the last check %v", s.count(), c.Update().GetCheckTime().AsTime())
		}
	})

	t.Run("a list kept is read at start, and today's is not fetched again", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(sign(t, f.private, list)))
		f.checker(s).pass(t.Context())
		c := f.checker(s)
		if u := c.Update(); u.GetOffered().GetVersion() != "1.1.0" || !u.GetCheckTime().AsTime().Equal(f.clock.t) {
			t.Fatalf("update %v", u)
		}
		c.pass(t.Context())
		if s.count() != 1 {
			t.Fatalf("%d requests", s.count())
		}
	})

	t.Run("a list kept that does not verify is none", func(t *testing.T) {
		f := newFixture(t)
		_, other := newKey(t)
		if err := os.MkdirAll(f.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.dir, "manifest"), sign(t, other, list), 0o600); err != nil {
			t.Fatal(err)
		}
		if u := f.checker(nil).Update(); u.HasOffered() || u.HasCheckTime() {
			t.Fatalf("update %v", u)
		}
	})

	t.Run("a list that does not verify is not kept, and the old one stays", func(t *testing.T) {
		f := newFixture(t)
		good := sign(t, f.private, list)
		s := newSite(t, serve(good))
		c := f.checker(s)
		c.pass(t.Context())
		_, other := newKey(t)
		s.mu.Lock()
		s.answer = serve(sign(t, other, manifest("9.0.0", "2027-06-01T00:00:00Z")))
		s.mu.Unlock()
		f.clock.t = f.clock.t.Add(24 * time.Hour)
		if wait := c.pass(t.Context()); wait != time.Minute {
			t.Fatalf("wait = %v", wait)
		}
		if got := f.kept(t); string(got) != string(good) {
			t.Fatalf("kept %q", got)
		}
		if u := c.Update(); u.GetOffered().GetVersion() != "1.1.0" {
			t.Fatalf("update %v", u)
		}
	})

	t.Run("a failure waits longer each time, and a success resets it", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) })
		c := f.checker(s)
		for _, want := range []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute} {
			if wait := c.pass(t.Context()); wait != want {
				t.Fatalf("wait = %v, want %v", wait, want)
			}
			if wait := c.pass(t.Context()); wait != want {
				t.Fatalf("a pass inside the wait = %v, want %v", wait, want)
			}
			f.clock.t = f.clock.t.Add(want)
		}
		if s.count() != 3 {
			t.Fatalf("%d requests", s.count())
		}
		s.mu.Lock()
		s.answer = serve(sign(t, f.private, list))
		s.mu.Unlock()
		if wait := c.pass(t.Context()); wait != everyPass {
			t.Fatalf("wait = %v", wait)
		}
		if c.failures != 0 {
			t.Fatalf("failures = %d", c.failures)
		}
	})

	t.Run("a 404 is a site with no release: an empty list, checked", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, func(w http.ResponseWriter) { http.Error(w, "404 page not found", http.StatusNotFound) })
		c := f.checker(s)
		if wait := c.pass(t.Context()); wait != everyPass {
			t.Fatalf("wait = %v", wait)
		}
		if got := f.kept(t); len(got) != 0 {
			t.Fatalf("kept %q", got)
		}
		if u := f.checker(s).Update(); u.HasOffered() || !u.GetCheckTime().AsTime().Equal(f.clock.t) {
			t.Fatalf("update %v", u)
		}
	})

	t.Run("a redirect is not followed", func(t *testing.T) {
		f := newFixture(t)
		target := newSite(t, serve(sign(t, f.private, list)))
		s := newSite(t, func(w http.ResponseWriter) {
			w.Header().Set("Location", target.URL+"/api/releases")
			w.WriteHeader(http.StatusFound)
		})
		if wait := f.checker(s).pass(t.Context()); wait != time.Minute {
			t.Fatalf("wait = %v", wait)
		}
		if target.count() != 0 {
			t.Fatal("the redirect was followed")
		}
	})

	t.Run("an answer that is not the list is a failure", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(sign(t, f.private, list))
		})
		if wait := f.checker(s).pass(t.Context()); wait != time.Minute {
			t.Fatalf("wait = %v", wait)
		}
	})

	t.Run("a list past its size is not read", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(make([]byte, maxManifest+1)))
		c := f.checker(s)
		if wait := c.pass(t.Context()); wait != time.Minute {
			t.Fatalf("wait = %v", wait)
		}
		if _, err := os.Stat(filepath.Join(f.dir, "manifest")); !os.IsNotExist(err) {
			t.Fatalf("kept: %v", err)
		}
	})

	t.Run("off or unanswered, nothing is fetched or offered", func(t *testing.T) {
		for name, reporting := range map[string]config.Reporting{
			"off":        {CrashReports: true, UsageAnalytics: true, Chosen: config.DayOf(at("2026-12-08T00:00:00Z"))},
			"unanswered": {},
		} {
			t.Run(name, func(t *testing.T) {
				f := newFixture(t)
				f.reporting = reporting
				s := newSite(t, serve(sign(t, f.private, list)))
				c := f.checker(s)
				c.Apply()
				c.pass(t.Context())
				if s.count() != 0 {
					t.Fatalf("%d requests", s.count())
				}
				if u := c.Update(); u.HasOffered() || u.HasCheckTime() || u.GetChecking() {
					t.Fatalf("update %v", u)
				}
			})
		}
	})

	t.Run("turned off, the list kept is deleted; on again, a check is due at once", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(sign(t, f.private, list)))
		c := f.checker(s)
		c.pass(t.Context())
		f.reporting.UpdateCheck = false
		c.Apply()
		if _, err := os.Stat(filepath.Join(f.dir, "manifest")); !os.IsNotExist(err) {
			t.Fatalf("kept: %v", err)
		}
		f.reporting.UpdateCheck = true
		c.Apply()
		if !c.Update().GetChecking() || len(c.wakes) != 1 {
			t.Fatal("no check asked for")
		}
		c.pass(t.Context())
		if s.count() != 2 || c.Update().GetChecking() || c.Update().GetOffered().GetVersion() != "1.1.0" {
			t.Fatalf("%d requests, update %v", s.count(), c.Update())
		}
	})

	t.Run("off at start, the list kept is deleted", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(sign(t, f.private, list)))
		f.checker(s).pass(t.Context())
		f.reporting.UpdateCheck = false
		f.checker(s)
		if _, err := os.Stat(filepath.Join(f.dir, "manifest")); !os.IsNotExist(err) {
			t.Fatalf("kept: %v", err)
		}
	})

	t.Run("a build with no site, key, or folder checks nothing", func(t *testing.T) {
		f := newFixture(t)
		s := newSite(t, serve(sign(t, f.private, list)))
		noKey := f.checker(s)
		noKey.key = nil
		noFolder := newFixture(t)
		noFolder.dir = ""
		for name, c := range map[string]*Checker{"no site": f.checker(nil), "no key": noKey, "no folder": noFolder.checker(s)} {
			if c.Checks() {
				t.Fatalf("%s checks", name)
			}
		}
	})
}
