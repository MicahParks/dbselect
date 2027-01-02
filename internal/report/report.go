// Package report keeps the crash reports, usage counts, and support messages dbSelect sends dbselect.app: the one
// writer of the reports folder beside the config file and the one client of the site.
package report

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/license"
)

// site is the site's API the linker names: `just build` the site's dev backend, a release https://dbselect.app/api.
// Empty, nothing is sent.
var site string

// Site is the site URL this build sends to, empty for none.
func Site() string {
	return site
}

// CheckSite refuses a site URL the sender could not use: an http or https URL with a host and nothing after its
// path.
func CheckSite(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("the site URL %q is not an http or https URL such as https://dbselect.app/api", raw)
	}
	return nil
}

const (
	dirMode  = 0o700
	timeName = "20060102T150405Z"
	// suffix ends the name of every report's file.
	suffix = ".json"
)

// Reports is the reports folder, <the config's directory>/reports: what waits to be sent, what went, the crashes kept
// on this machine, the day's usage counts, and the scrubbed log.
type Reports struct {
	dir      string
	store    *config.Store
	tail     *Tailer
	l        *slog.Logger
	now      func() time.Time
	started  time.Time
	build    *reportv1.Build
	platform *reportv1.Platform

	mu   sync.Mutex
	wake func()
}

// Open is the reports folder beside store's config file: the last run's crash collected into a report, the last
// run's log kept as the previous one, and this run's begun. Capture then arms this run's crash output. A folder that
// can't be written, on a full disk or a read-only one, keeps nothing, and the app works without it.
func Open(store *config.Store, tail *Tailer, l *slog.Logger) (*Reports, error) {
	released, err := license.ReleaseTime()
	if err != nil {
		return nil, err
	}
	r := newReports(store, tail, l, time.Now, buildOf(license.Version(), released), currentPlatform())
	r.open()
	return r, nil
}

func newReports(store *config.Store, tail *Tailer, l *slog.Logger, now func() time.Time, build *reportv1.Build, platform *reportv1.Platform) *Reports {
	dir := ""
	if path := store.Path(); path != "" {
		dir = filepath.Join(filepath.Dir(path), "reports")
	}
	if tail == nil {
		tail = Tail(slog.DiscardHandler)
	}
	return &Reports{dir: dir, store: store, tail: tail, l: l, now: now, started: now(), build: build, platform: platform, wake: func() {}}
}

func buildOf(version string, released time.Time) *reportv1.Build {
	b := &reportv1.Build{}
	b.SetVersion(version)
	if !released.IsZero() {
		b.SetReleaseTime(timestamppb.New(released))
	}
	return b
}

func currentPlatform() *reportv1.Platform {
	p := &reportv1.Platform{}
	p.SetOs(runtime.GOOS)
	p.SetArch(runtime.GOARCH)
	p.SetOsVersion(osVersion())
	return p
}

// Dir is the reports folder, empty when the machine gives the config file no place.
func (r *Reports) Dir() string {
	return r.dir
}

// Build is this build's, as every report carries it.
func (r *Reports) Build() *reportv1.Build {
	return proto.CloneOf(r.build)
}

// Platform is this machine's.
func (r *Reports) Platform() *reportv1.Platform {
	return proto.CloneOf(r.platform)
}

// Lines is the scrubbed log's last lines, oldest first.
func (r *Reports) Lines() []string {
	return r.tail.Lines()
}

func (r *Reports) reporting() config.Reporting {
	return r.store.Config().Reporting
}

// path is a file of the folder, empty when there is no folder, which every read and write then fails on.
func (r *Reports) path(parts ...string) string {
	if r.dir == "" {
		return ""
	}
	return filepath.Join(append([]string{r.dir}, parts...)...)
}

func (r *Reports) open() {
	if r.dir == "" {
		r.l.WarnContext(context.Background(), "the config file has no directory: crash reports, usage counts, and support messages are not kept")
		return
	}
	for _, sub := range []string{"", "outbox", "sent", "crashes", "usage", "log"} {
		if err := os.MkdirAll(r.path(sub), dirMode); err != nil {
			r.l.WarnContext(context.Background(), "the reports folder could not be made: crash reports, usage counts, and support messages are not kept",
				"error", err,
			)
			r.dir = ""
			return
		}
	}
	if err := r.tail.keep(r.path("log", "current.txt"), r.path("log", "previous.txt")); err != nil {
		r.l.WarnContext(context.Background(), "this run's log is not kept",
			"error", err,
		)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if crash := r.collect(); crash != nil {
		r.record(crash)
	}
	if err := r.begin(); err != nil {
		// Left, the last run's crash would be collected again at every start.
		_ = os.Remove(r.path("crashes", runFile))
		r.l.WarnContext(context.Background(), "this run's crash output has no place",
			"error", err,
		)
	}
	r.prune()
}

// Write replaces path in one rename, readable by its owner alone, making its folder, which only its owner opens. An
// empty path, a file of no folder, is refused.
func Write(path string, data []byte) error {
	if path == "" {
		return errNoFolder
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

var marshal = protojson.MarshalOptions{Multiline: true, Indent: "  "}

func writeMessage(path string, m proto.Message) error {
	data, err := marshal.Marshal(m)
	if err != nil {
		return err
	}
	return Write(path, append(data, '\n'))
}

func readMessage(path string, m proto.Message) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(data, m)
}

// names is the folder's reports, oldest first by name, without the temporary files a write leaves while it runs.
func names(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if name := e.Name(); e.Type().IsRegular() && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, suffix) {
			out = append(out, name)
		}
	}
	return out
}

// timeOf is the UTC time a file's name begins with.
func timeOf(name string) time.Time {
	t, _ := time.Parse(timeName, name[:min(len(name), len(timeName))])
	return t
}

func userAgent(b *reportv1.Build, p *reportv1.Platform) string {
	return "dbSelect/" + cmp.Or(b.GetVersion(), "dev") + " (" + p.GetOs() + "; " + p.GetArch() + ")"
}
