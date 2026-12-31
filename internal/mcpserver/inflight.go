package mcpserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/config"
)

const (
	// callHeader names a request to inflight. The server sets it on each one, over whatever a client sent.
	callHeader = "Dbselect-Call"
	// maxPeek is the most of a request's body read ahead of the SDK, which refuses a longer one itself.
	maxPeek = mcp.DefaultMaxRequestBodyBytes
	// methodCancelled is a client's notice that it no longer waits for a call.
	methodCancelled = "notifications/cancelled"
	methodCallTool  = "tools/call"
)

// message is what the server reads of a client's message ahead of the SDK: enough to know a call that waits for a
// person, and the call a cancel names. No access is decided by it.
type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Name      string `json:"name"`
		Arguments struct {
			Connection string `json:"connection"`
		} `json:"arguments"`
		RequestID json.RawMessage `json:"requestId"`
	} `json:"params"`
}

// inflight holds the HTTP requests under way, so that a call that waits for a person ends when its client stops
// waiting. The SDK ends a call as its request ends only in the newest protocol; in the others a client either drops
// the request or sends a cancel in a request of its own, which a server without sessions cannot match to the call.
type inflight struct {
	mu    sync.Mutex
	calls map[string]*flight
}

type flight struct {
	ctx    context.Context
	cancel context.CancelFunc
	// ids are the messages' own, and agent the client's User-Agent, which together tell a cancel's call.
	ids   []json.RawMessage
	agent string
}

// peek reads the messages of a request's body, and puts the body back.
func peek(r *http.Request) []message {
	if r.Method != http.MethodPost || r.Body == nil {
		return nil
	}
	read, err := io.ReadAll(io.LimitReader(r.Body, maxPeek+1))
	rest := io.Reader(r.Body)
	if err != nil {
		rest = failing{err}
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(read), rest), r.Body}
	if len(read) > maxPeek {
		return nil
	}
	var one message
	if json.Unmarshal(read, &one) == nil {
		return []message{one}
	}
	var many []message
	_ = json.Unmarshal(read, &many)
	return many
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

// begin notes a request under a name of its own and ends the calls it cancels. end forgets it.
func (f *inflight) begin(r *http.Request, messages []message) (end func()) {
	name := rand.Text()
	r.Header.Set(callHeader, name)
	ctx, cancel := context.WithCancel(r.Context())
	started := &flight{ctx: ctx, cancel: cancel, agent: r.UserAgent()}
	for _, m := range messages {
		if m.Method == methodCallTool && len(m.ID) > 0 {
			started.ids = append(started.ids, m.ID)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range messages {
		if m.Method == methodCancelled {
			f.cancelled(m.Params.RequestID, r.UserAgent())
		}
	}
	if f.calls == nil {
		f.calls = make(map[string]*flight)
	}
	f.calls[name] = started
	return func() {
		cancel()
		f.mu.Lock()
		delete(f.calls, name)
		f.mu.Unlock()
	}
}

// cancelled ends the calls of one agent under a message ID. Two clients of a kind may use the same one, and both end:
// a write refused by mistake is asked for again, and one approved for a client that left would run unheard.
// f.mu must be held.
func (f *inflight) cancelled(id json.RawMessage, agent string) {
	for _, call := range f.calls {
		for _, at := range call.ids {
			if len(id) > 0 && bytes.Equal(at, id) && call.agent == agent {
				call.cancel()
			}
		}
	}
}

// follow is ctx, ended also when the client of req stops waiting for it.
func (f *inflight) follow(ctx context.Context, req *mcp.CallToolRequest) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := func() bool { return false }
	if req.Extra != nil {
		f.mu.Lock()
		call := f.calls[req.Extra.Header.Get(callHeader)]
		f.mu.Unlock()
		if call != nil {
			stop = context.AfterFunc(call.ctx, func() { cancel(approval.ErrGone) })
		}
	}
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

// waits reports a request that holds a call a person must approve, whose answer is sent as a stream: its first bytes
// go out while the call waits, and progress after them, so a client's timer for an answer does not run out.
func waits(cfg config.Config, messages []message) bool {
	for _, m := range messages {
		if m.Method != methodCallTool || m.Params.Name != toolExecute && m.Params.Name != toolDump {
			continue
		}
		if entry, ok := cfg.Connection(m.Params.Arguments.Connection); ok && entry.MCP == config.MCPApproveWrites {
			return true
		}
	}
	return false
}
