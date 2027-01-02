// Package update is the update check: once a UTC day, while the customer allows it, the list of released versions
// is downloaded from the site, verified, and kept, and the release it offers this install is answered from it.
package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	releasev1 "github.com/MicahParks/dbselect/gen/dbselect/release/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/license"
	"github.com/MicahParks/dbselect/internal/release"
	"github.com/MicahParks/dbselect/internal/report"
)

const (
	firstPass    = 30 * time.Second
	everyPass    = time.Hour
	fetchTimeout = 30 * time.Second
	// maxManifest is the most of the site's answer read: the list grows by a few hundred bytes a release.
	maxManifest = 1 << 20
	// agent is the User-Agent, which names no version: the check tells the site nothing about the install.
	agent = "dbSelect"
)

var errTooLarge = errors.New("the list of versions is larger than dbSelect reads")

// Checker downloads the list of versions on one goroutine: a pass 30 seconds after start, hourly, and at once on
// Wake, each checking when the check is on and the list kept is not today's. A failure keeps the list there was and
// waits, longer each time in a row.
type Checker struct {
	path      string
	url       string
	client    *http.Client
	key       ed25519.PublicKey
	reporting func() config.Reporting
	covers    func(time.Time) bool
	version   string
	method    dbselectv1.UpdateMethod
	now       func() time.Time
	l         *slog.Logger
	wakes     chan struct{}

	mu       sync.Mutex
	manifest *releasev1.Manifest
	checked  time.Time
	pending  bool
	failures int
	next     time.Time
}

// Options are what a Checker is made of.
type Options struct {
	// Dir is the folder the list is kept in, empty to keep nothing.
	Dir string
	// Site is the build's site URL, empty in a build that checks nothing.
	Site string
	// Key is the key the list is signed with, nil in a build that checks nothing.
	Key ed25519.PublicKey
	// Reporting is the customer's answer, read at each pass.
	Reporting func() config.Reporting
	// Covers reports that the license held covers a release made at a time.
	Covers func(time.Time) bool
	// Version is this build's semver, empty in a build that carries none, which is offered nothing.
	Version string
	Method  dbselectv1.UpdateMethod
	Now     func() time.Time
}

// Open is the update check of store's config file: the list kept in updates/ beside the file, fetched from site and
// checked against the key this build carries, for this build's version and the install's method.
func Open(store *config.Store, site string, covers func(time.Time) bool, l *slog.Logger) (*Checker, error) {
	key, err := release.PublicKey()
	if err != nil {
		return nil, err
	}
	dir := ""
	if path := store.Path(); path != "" {
		dir = filepath.Join(filepath.Dir(path), "updates")
	}
	return NewChecker(Options{
		Dir:       dir,
		Site:      site,
		Key:       key,
		Reporting: func() config.Reporting { return store.Config().Reporting },
		Covers:    covers,
		Version:   license.Version(),
		Method:    Method(),
		Now:       time.Now,
	}, l), nil
}

// NewChecker reads the list kept in o.Dir, deleting it while the check is off.
func NewChecker(o Options, l *slog.Logger) *Checker {
	c := &Checker{
		key:       o.Key,
		reporting: o.Reporting,
		covers:    o.Covers,
		version:   o.Version,
		method:    o.Method,
		now:       o.Now,
		l:         l,
		wakes:     make(chan struct{}, 1),
	}
	if o.Dir != "" {
		c.path = filepath.Join(o.Dir, "manifest")
	}
	if u, err := url.Parse(o.Site); err == nil && o.Site != "" {
		c.url = strings.TrimSuffix(o.Site, "/") + "/releases"
		c.client = report.SiteClient(u, agent, "text/plain")
	}
	if c.reporting().ChecksUpdates() {
		c.read()
	} else {
		c.forget()
	}
	return c
}

// Checks reports a build that checks: one with a site URL, a key, and a folder.
func (c *Checker) Checks() bool {
	return c.client != nil && c.key != nil && c.path != ""
}

// Wake asks for a pass now, unless a failure's wait is still running.
func (c *Checker) Wake() {
	select {
	case c.wakes <- struct{}{}:
	default:
	}
}

// Apply follows the customer's answer: the check off deletes the list kept; on and due, a pass is asked for now.
func (c *Checker) Apply() {
	if !c.reporting().ChecksUpdates() {
		c.forget()
		return
	}
	if !c.Checks() {
		return
	}
	c.mu.Lock()
	due := c.dueLocked()
	c.pending = due
	c.mu.Unlock()
	if due {
		c.Wake()
	}
}

// forget deletes the list kept, as the check off leaves none.
func (c *Checker) forget() {
	c.mu.Lock()
	c.manifest, c.checked, c.pending = nil, time.Time{}, false
	c.mu.Unlock()
	if c.path == "" {
		return
	}
	if err := os.Remove(c.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.l.WarnContext(context.Background(), "the list of versions kept was not deleted",
			"error", err,
		)
	}
}

// dueLocked reports that a check may run now: none today, and no failure's wait running. A check in the future was
// made while the clock was wrong.
func (c *Checker) dueLocked() bool {
	now := c.now()
	return config.DayOf(c.checked) != config.DayOf(now) && !now.Before(c.next)
}

// read takes the list kept, a file the check wrote: empty is a check that found no release, and one that does not
// verify is none.
func (c *Checker) read() {
	if c.path == "" {
		return
	}
	info, err := os.Stat(c.path)
	if err != nil {
		return
	}
	signed, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var manifest *releasev1.Manifest
	if len(signed) > 0 {
		if manifest, err = release.Verify(c.key, signed); err != nil {
			c.l.WarnContext(context.Background(), "the list of versions kept does not verify: it is checked again",
				"error", err,
			)
			return
		}
	}
	c.mu.Lock()
	c.manifest, c.checked = manifest, info.ModTime()
	c.mu.Unlock()
}

// Run checks until ctx ends. Nothing else waits on it.
func (c *Checker) Run(ctx context.Context) {
	if !c.Checks() {
		return
	}
	timer := time.NewTimer(firstPass)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wakes:
		case <-timer.C:
		}
		timer.Reset(c.pass(ctx))
	}
}

// pass checks when the check is on and due, and answers how long until the next.
func (c *Checker) pass(ctx context.Context) time.Duration {
	c.mu.Lock()
	if wait := c.next.Sub(c.now()); wait > 0 {
		c.pending = false
		c.mu.Unlock()
		return wait
	}
	if !c.reporting().ChecksUpdates() || !c.dueLocked() {
		c.pending = false
		c.mu.Unlock()
		return everyPass
	}
	c.pending = true
	c.mu.Unlock()

	err := c.check(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = false
	if ctx.Err() != nil {
		return everyPass
	}
	if err != nil {
		wait := report.Backoff(c.failures)
		c.failures++
		c.next = c.now().Add(wait)
		c.l.WarnContext(ctx, "the list of versions could not be downloaded: it is tried again",
			"wait", wait,
			"error", err,
		)
		return wait
	}
	c.failures, c.next = 0, time.Time{}
	return everyPass
}

// check downloads the list and keeps it once it verifies. A 404 is the site with no release yet: an empty list.
func (c *Checker) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var signed []byte
	var manifest *releasev1.Manifest
	switch resp.StatusCode {
	case http.StatusOK:
		if signed, err = io.ReadAll(io.LimitReader(resp.Body, maxManifest+1)); err != nil {
			return err
		}
		if len(signed) > maxManifest {
			return errTooLarge
		}
		if manifest, err = release.Verify(c.key, signed); err != nil {
			return err
		}
	case http.StatusNotFound:
	default:
		return fmt.Errorf("the site answered %s", resp.Status)
	}
	if err := report.Write(c.path, signed); err != nil {
		return fmt.Errorf("keep the list of versions: %w", err)
	}
	now := c.now()
	if err := os.Chtimes(c.path, now, now); err != nil {
		return fmt.Errorf("keep the list of versions: %w", err)
	}
	c.mu.Lock()
	c.manifest, c.checked = manifest, now
	c.mu.Unlock()
	c.l.InfoContext(ctx, "update check",
		"releases", len(manifest.GetReleases()),
	)
	return nil
}

// Update is what the list kept offers this install.
func (c *Checker) Update() *dbselectv1.GetUpdateResponse {
	b := dbselectv1.GetUpdateResponse_builder{Method: c.method.Enum()}
	if !c.reporting().ChecksUpdates() {
		return b.Build()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b.Checking = proto.Bool(c.pending)
	if !c.checked.IsZero() {
		b.CheckTime = timestamppb.New(c.checked)
	}
	b.Offered, b.Renewal = pick(c.manifest, c.version, c.covers)
	b.Releases = bringing(c.manifest, c.version, b.Offered)
	return b.Build()
}

// pick is the newest release newer than version that covers takes, and the newest newer than that one it does
// not take, set only beside it: no install is offered a release past its key's update end.
func pick(m *releasev1.Manifest, version string, covers func(time.Time) bool) (offered, renewal *releasev1.Release) {
	if !semver.IsValid("v" + version) {
		return nil, nil
	}
	newer := func(a, b *releasev1.Release) bool {
		return semver.Compare("v"+a.GetVersion(), "v"+b.GetVersion()) > 0
	}
	this := releasev1.Release_builder{Version: proto.String(version)}.Build()
	for _, r := range m.GetReleases() {
		if !newer(r, this) {
			continue
		}
		if covers(r.GetReleaseTime().AsTime()) {
			if offered == nil || newer(r, offered) {
				offered = r
			}
		} else if renewal == nil || newer(r, renewal) {
			renewal = r
		}
	}
	if offered == nil || renewal == nil || !newer(renewal, offered) {
		return offered, nil
	}
	return offered, renewal
}

// bringing is every release newer than version up to and including offered, the newest first: what updating to
// offered brings, for the update dialog's notes.
func bringing(m *releasev1.Manifest, version string, offered *releasev1.Release) []*releasev1.Release {
	if offered == nil {
		return nil
	}
	var releases []*releasev1.Release
	for _, r := range m.GetReleases() {
		v := "v" + r.GetVersion()
		if semver.Compare(v, "v"+version) > 0 && semver.Compare(v, "v"+offered.GetVersion()) <= 0 {
			releases = append(releases, r)
		}
	}
	slices.SortFunc(releases, func(a, b *releasev1.Release) int {
		return semver.Compare("v"+b.GetVersion(), "v"+a.GetVersion())
	})
	return releases
}
