package report

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/report/v1/reportv1connect"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	firstPass   = 30 * time.Second
	everyPass   = time.Hour
	sendTimeout = 15 * time.Second
)

// backoff is the wait after each failure in a row, the last repeated.
var backoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// Backoff is the wait after a failure that follows failures others in a row: 1 m, 5 m, 30 m, 2 h, then 6 h.
func Backoff(failures int) time.Duration {
	return backoff[min(failures, len(backoff)-1)]
}

var (
	errOtherHost  = errors.New("dbSelect reaches its site alone")
	errRedirect   = errors.New("the site answered with a redirect, which dbSelect does not follow")
	errNotConnect = errors.New("the site's answer was not its API's")
)

// Sender sends the outbox to the site, oldest first, one at a time, on one goroutine: a pass 30 seconds after
// start, at once on Wake, hourly, and on Retry. A failure stops the pass and waits, longer each time in a row.
type Sender struct {
	r      *Reports
	client reportv1connect.ReportServiceClient
	key    func() string
	wakes  chan struct{}
	retry  chan struct{}

	mu       sync.Mutex
	failures int
	err      string
	next     time.Time
	waiting  bool
}

// NewSender sends r's outbox to site, an http or https URL, adding key's license key to a support message. An
// empty site sends nothing.
func NewSender(r *Reports, site string, key func() string) *Sender {
	s := &Sender{r: r, key: key, wakes: make(chan struct{}, 1), retry: make(chan struct{}, 1)}
	if u, err := url.Parse(site); err == nil && site != "" {
		client := SiteClient(u, userAgent(r.build, r.platform), "application/proto", "application/json")
		s.client = reportv1connect.NewReportServiceClient(connect.NewClient(connecthttp.NewTransport(client, site)))
	}
	r.mu.Lock()
	r.wake = s.Wake
	r.mu.Unlock()
	return s
}

// Sends reports a build with a site to send to.
func (s *Sender) Sends() bool {
	return s.client != nil
}

// SiteClient reaches site's host alone, through HTTPS_PROXY where one is set, as agent, follows no redirect, and
// refuses an answer whose content type is not one of media: the reports' and the update check's one way out.
func SiteClient(site *url.URL, agent string, media ...string) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyFromEnvironment
	return &http.Client{
		Transport: &guard{next: transport, scheme: site.Scheme, host: site.Host, agent: agent, media: media},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errRedirect
		},
	}
}

type guard struct {
	next   http.RoundTripper
	scheme string
	host   string
	agent  string
	media  []string
}

func (g *guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != g.scheme || req.URL.Host != g.host {
		return nil, errOtherHost
	}
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", g.agent)
	resp, err := g.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_ = resp.Body.Close()
		return nil, errRedirect
	}
	if media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); !slices.Contains(g.media, media) {
		_ = resp.Body.Close()
		return nil, errNotConnect
	}
	return resp, nil
}

// Wake asks for a pass now, unless a failure's wait is still running.
func (s *Sender) Wake() {
	select {
	case s.wakes <- struct{}{}:
	default:
	}
}

// Retry asks for a pass now, the failures' wait forgotten: Try again now.
func (s *Sender) Retry() {
	select {
	case s.retry <- struct{}{}:
	default:
	}
}

// Status is why the last pass stopped, while items wait, and when the next one runs.
func (s *Sender) Status() (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err, s.next
}

// Run sends until ctx ends. Nothing else waits on it.
func (s *Sender) Run(ctx context.Context) {
	if s.client == nil {
		return
	}
	s.schedule(firstPass, false)
	timer := time.NewTimer(firstPass)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wakes:
			s.mu.Lock()
			waiting := s.waiting
			s.mu.Unlock()
			if waiting {
				continue
			}
		case <-s.retry:
			s.mu.Lock()
			s.failures, s.waiting = 0, false
			s.mu.Unlock()
		case <-timer.C:
		}
		wait := s.pass(ctx)
		timer.Reset(wait)
	}
}

// schedule records when the next pass runs.
func (s *Sender) schedule(wait time.Duration, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = s.r.now().Add(wait)
	s.waiting = failed
}

// pass sends what waits and may go, oldest first, and answers how long until the next.
func (s *Sender) pass(ctx context.Context) time.Duration {
	s.r.mu.Lock()
	s.r.prune()
	items := s.r.queued()
	s.r.mu.Unlock()
	reporting := s.r.reporting()
	for _, item := range items {
		switch {
		case item.HasCrash() && !reporting.SendsCrashes(), item.HasUsage() && !reporting.CountsUsage():
			continue
		}
		wait, err := s.send(ctx, item)
		if ctx.Err() != nil {
			return everyPass
		}
		if err != nil {
			s.fail(err, wait)
			return s.untilNext()
		}
	}
	s.mu.Lock()
	s.failures, s.err = 0, ""
	s.mu.Unlock()
	s.schedule(everyPass, false)
	return everyPass
}

func (s *Sender) untilNext() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(s.next.Sub(s.r.now()), time.Second)
}

// fail stops the pass for err, waiting for wait when the site named it, else the next step of the backoff.
func (s *Sender) fail(err error, wait time.Duration) {
	s.mu.Lock()
	if wait == 0 {
		wait = Backoff(s.failures)
	}
	s.failures++
	s.err = err.Error()
	s.mu.Unlock()
	s.schedule(wait, true)
	s.r.l.WarnContext(context.Background(), "the reports could not reach the site: they wait",
		"wait", wait,
		"error", err,
	)
}

// send sends one item. A refusal settles it as REFUSED in the site's words; a failure that may pass is the error
// that stops the pass, with the wait the site asked for, if any.
func (s *Sender) send(ctx context.Context, item *dbselectv1.OutboxItem) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	var err error
	identified := false
	switch {
	case item.HasCrash():
		_, err = s.client.CreateCrashReport(ctx, item.GetCrash())
	case item.HasUsage():
		_, err = s.client.CreateUsageReport(ctx, item.GetUsage())
	case item.HasSupport():
		req := item.GetSupport()
		key := s.key()
		req.SetLicenseKey(key)
		var resp *reportv1.CreateSupportMessageResponse
		resp, err = s.client.CreateSupportMessage(ctx, req)
		req.ClearLicenseKey()
		item.SetKeyed(key != "")
		identified = resp.GetIdentified()
	default:
		return 0, nil
	}
	state := dbselectv1.OutboxState_OUTBOX_STATE_SENT
	switch code := connect.CodeOf(err); {
	case err == nil, code == connect.CodeAlreadyExists:
	case refused(code) && !errors.Is(err, errNotConnect) && !errors.Is(err, errRedirect) && !errors.Is(err, errOtherHost):
		state = dbselectv1.OutboxState_OUTBOX_STATE_REFUSED
		var cerr *connect.Error
		if errors.As(err, &cerr) {
			item.SetRefusal(cerr.Message())
		}
	case code == connect.CodeResourceExhausted:
		return retryDelay(err), err
	default:
		return 0, err
	}
	item.SetState(state)
	item.SetIdentified(identified)
	s.r.mu.Lock()
	s.r.settle(item)
	s.r.mu.Unlock()
	s.r.l.InfoContext(ctx, "report sent",
		"kind", kindOf(item),
		"state", state.String(),
	)
	return 0, nil
}

// refused is a code the site answers an item it will never take with.
func refused(code connect.Code) bool {
	switch code {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodeOutOfRange, connect.CodePermissionDenied,
		connect.CodeUnauthenticated, connect.CodeNotFound, connect.CodeUnimplemented:
		return true
	}
	return false
}

// retryDelay is the wait a resource_exhausted answer's RetryInfo names, else none.
func retryDelay(err error) time.Duration {
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		return 0
	}
	for _, detail := range cerr.Details() {
		msg, err := connectproto.UnmarshalErrorDetail(detail)
		if err != nil {
			continue
		}
		if info, ok := msg.(*errdetails.RetryInfo); ok && info.GetRetryDelay().AsDuration() > 0 {
			return info.GetRetryDelay().AsDuration()
		}
	}
	return 0
}
