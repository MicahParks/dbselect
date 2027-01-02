package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// progressEvery is how often a client that takes progress hears that its call still waits, well within the
	// minute some allow a call that says nothing.
	progressEvery = 10 * time.Second
	// maxClientName is the most of a client's own name the window shows.
	maxClientName = 60
)

// approved puts what a client asks for to the person at the window, and runs it by fn once they approve: the text
// shown, on the connection shown, which db is opened on for u. Nothing begins on the database until then.
func (s *Server) approved(ctx context.Context, req *mcp.CallToolRequest, u use, db engine.DB, entry config.Connection, ask approval.Request, fn func(ctx context.Context, db engine.DB, text string) ([]approval.Outcome, error)) error {
	ctx, cancel := s.inflight.follow(ctx, req)
	defer cancel()
	shown := db.Info()
	ask.Connection, ask.Engine = entry.Name, shown.Engine
	ask.Host, ask.Database, ask.Username = shown.Host, shown.Database, shown.Username
	if shown.File != "" {
		ask.Database = shown.File
	}
	ask.Client = clientName(req)
	unchanged := ask.Unchanged
	ask.Unchanged = func() bool {
		return s.current(entry) && (unchanged == nil || unchanged())
	}
	done := make(chan struct{})
	told := make(chan struct{})
	crash.Go(func() {
		defer close(told)
		s.tellProgress(ctx, req, done)
	})
	granted, err := s.approvals.Ask(ctx, ask)
	close(done)
	<-told
	if err != nil {
		return s.unapproved(entry.Name, err)
	}
	var outcomes []approval.Outcome
	ended := errors.New("dbSelect failed as it ran this")
	asked := ctx
	defer func() { s.approvals.Finish(granted.ID, outcomes, ended, asked.Err() != nil) }()
	ctx, stop := stoppable(ctx, granted.Stopped)
	defer stop()
	// The wait may have outlived the database opened before it, which is closed when idle.
	db, now, err := s.conns.get(ctx, entry.Name, u)
	switch {
	case err != nil:
		ended = err
	case !reflect.DeepEqual(now, entry) || !sameSession(db.Info(), shown):
		ended = approval.ErrChanged
		return s.unapproved(entry.Name, ended)
	default:
		outcomes, ended = fn(ctx, db, granted.Text)
	}
	if ended != nil && errors.Is(context.Cause(ctx), errStopped) {
		ended = errStopped
	}
	return ended
}

// errStopped is an approved write the person stopped as it ran.
var errStopped = errors.New("the person at dbSelect stopped this as it ran. What it had done and committed stays")

// stoppable is ctx, ended with errStopped once stopped is closed.
func stoppable(ctx context.Context, stopped <-chan struct{}) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	crash.Go(func() {
		select {
		case <-stopped:
			cancel(errStopped)
		case <-ctx.Done():
		}
	})
	return ctx, func() { cancel(nil) }
}

// current reports that entry is still the saved connection of its name, and AI clients still reach it.
func (s *Server) current(entry config.Connection) bool {
	cfg := s.store.Config()
	now, ok := cfg.Connection(entry.Name)
	return ok && cfg.MCPEnabled && reflect.DeepEqual(now, entry)
}

// sameSession reports a database signed in to where, and as whom, the person was shown.
func sameSession(now, shown engine.Info) bool {
	return now.Host == shown.Host && now.Port == shown.Port && now.Database == shown.Database && now.Username == shown.Username && now.File == shown.File
}

// unapproved is why nothing ran, in words a model can act on and pass on.
func (s *Server) unapproved(name string, err error) error {
	nothing := fmt.Sprintf("Nothing ran on %q: ", name)
	var refused *approval.RefusedError
	switch {
	case errors.As(err, &refused):
		text := nothing + "the person at dbSelect refused this request, and the same request would only ask them again."
		if refused.Reason != "" {
			text += " They said: " + refused.Reason
		}
		return errors.New(text)
	case errors.Is(err, approval.ErrExpired):
		return fmt.Errorf("%snobody approved or refused the request in dbSelect's window within %s, so it expired. It can be sent again once your user is ready to look at it", nothing, minutes(s.approvals.Expiry()))
	case errors.Is(err, approval.ErrUnseen):
		return fmt.Errorf("%sdbSelect had no window open to approve it in, and the request expired after %s. It can be sent again once your user has opened dbSelect", nothing, minutes(s.approvals.Expiry()))
	case errors.Is(err, approval.ErrClosed):
		return errors.New(nothing + "dbSelect quit while the request waited, and a write on this connection is approved in its window. It can be sent again once your user has opened dbSelect")
	case errors.Is(err, approval.ErrChanged):
		return errors.New(nothing + "its settings in dbSelect changed after the request was shown, so an approval no longer holds. list_connections says what the connection allows now")
	case errors.Is(err, approval.ErrGone):
		return errors.New(nothing + "the call was cancelled before anyone approved the request")
	case errors.Is(err, approval.ErrFull):
		return errors.New(nothing + "too many requests are waiting in dbSelect's window already. This one can be sent again once your user has answered some")
	case errors.Is(err, approval.ErrTooLong):
		return errors.New(nothing + "the SQL is longer than a person can be asked to read at once. Send it in smaller parts, each a request of its own")
	}
	return err
}

// minutes writes a duration of whole minutes in words, and any other as Go does.
func minutes(d time.Duration) string {
	switch {
	case d == time.Minute:
		return "a minute"
	case d > 0 && d%time.Minute == 0:
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}

// tellProgress tells the client, where it asked to hear of progress, that its call waits for a person, until done.
func (s *Server) tellProgress(ctx context.Context, req *mcp.CallToolRequest, done <-chan struct{}) {
	token := req.Params.GetProgressToken()
	if token == nil || req.Session == nil {
		return
	}
	start, total := time.Now(), s.approvals.Expiry()
	ticker := time.NewTicker(progressEvery)
	defer ticker.Stop()
	for {
		waited := time.Since(start)
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Message:       fmt.Sprintf("Waiting for your user to approve or refuse this in dbSelect's window: %s left.", max(total-waited, 0).Round(time.Second)),
			Progress:      waited.Seconds(),
			Total:         total.Seconds(),
		})
		select {
		case <-ticker.C:
		case <-done:
			return
		case <-ctx.Done():
			return
		}
	}
}

// clientHeader carries the name of the bridge's client to the app.
const clientHeader = "Dbselect-Client"

// clientName is what the AI client calls itself: the name it introduced itself by, else its User-Agent's. It is the
// client's word alone, for the window to show as such.
func clientName(req *mcp.CallToolRequest) string {
	if req.Extra == nil {
		return introduced(req)
	}
	agent, _, _ := strings.Cut(req.Extra.Header.Get("User-Agent"), " ")
	return cmp.Or(printable(req.Extra.Header.Get(clientHeader)), introduced(req), printable(agent))
}

// introduced is the name the client of req introduced itself by.
func introduced(req *mcp.CallToolRequest) string {
	info := req.ClientInfo()
	if info == nil {
		return ""
	}
	return cmp.Or(printable(info.Title), printable(info.Name))
}

// printable is a client's name on one line and short, with nothing in it that does not print.
func printable(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, name)), " ")
	if runes := []rune(name); len(runes) > maxClientName {
		name = string(runes[:maxClientName]) + "…"
	}
	return name
}
