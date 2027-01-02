package report

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
)

const (
	maxStack       = 48 << 10
	maxLines       = 100
	maxLine        = 500
	keptCrashes    = 20
	crashDays      = 90
	crashesQueued  = 5
	crashSuffix    = ".json"
	runFile        = "run.txt"
	exitFile       = "exit.json"
	seenFile       = "seen"
	recoveredWords = "dbSelect hit an internal error; a crash report was saved"
)

// header is run.txt's first line, written at start: the run the crash output after it belongs to.
type header struct {
	Version string    `json:"version"`
	Release string    `json:"release,omitempty"`
	Start   time.Time `json:"start"`
	PID     int       `json:"pid"`
}

// exit is exit.json, which the desktop shell writes when the binary exits while it is not quitting.
type exit struct {
	Time   time.Time `json:"time"`
	Code   *int32    `json:"code"`
	Signal *string   `json:"signal"`
}

// begin writes this run's header to run.txt, after which Capture arms the crash output.
func (r *Reports) begin() error {
	h := header{Version: r.build.GetVersion(), Start: r.started.UTC(), PID: os.Getpid()}
	if r.build.HasReleaseTime() {
		h.Release = r.build.GetReleaseTime().AsTime().UTC().Format(time.RFC3339)
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return Write(r.path("crashes", runFile), append(data, '\n'))
}

// Capture has the Go runtime copy a fatal panic's or error's output into run.txt after this run's header, which
// the next start makes a report of.
func (r *Reports) Capture() error {
	if r.dir == "" {
		return nil
	}
	f, err := os.OpenFile(r.path("crashes", runFile), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return debug.SetCrashOutput(f, debug.CrashOptions{})
}

// collect is the last run's crash: run.txt's crash output after its header a FATAL report, else the shell's
// exit.json an EXITED one. A header alone, the machine losing power, is none.
func (r *Reports) collect() *reportv1.CrashReport {
	defer func() { _ = os.Remove(r.path("crashes", exitFile)) }()
	var h header
	var output string
	var crashTime time.Time
	if data, err := os.ReadFile(r.path("crashes", runFile)); err == nil {
		first, rest, _ := bytes.Cut(data, []byte("\n"))
		if json.Unmarshal(first, &h) != nil {
			h = header{}
		}
		output = string(rest)
		if info, err := os.Stat(r.path("crashes", runFile)); err == nil {
			crashTime = info.ModTime()
		}
	}
	report := &reportv1.CrashReport{}
	switch {
	case strings.TrimSpace(output) != "":
		message, stack := fatal(output)
		report.SetKind(reportv1.CrashKind_CRASH_KIND_FATAL)
		report.SetMessage(message)
		report.SetStack(stack)
	default:
		data, err := os.ReadFile(r.path("crashes", exitFile))
		if err != nil {
			return nil
		}
		var e exit
		if err := json.Unmarshal(data, &e); err != nil {
			return nil
		}
		report.SetKind(reportv1.CrashKind_CRASH_KIND_EXITED)
		crashTime = e.Time
		switch {
		case e.Signal != nil:
			report.SetSignal(*e.Signal)
			report.SetMessage("ended by " + *e.Signal)
		case e.Code != nil:
			report.SetExitCode(*e.Code)
			report.SetMessage("exited with code " + strconv.Itoa(int(*e.Code)))
		}
	}
	if crashTime.IsZero() {
		crashTime = r.now()
	}
	build := r.Build()
	if !h.Start.IsZero() {
		released, _ := time.Parse(time.RFC3339, h.Release)
		build = buildOf(h.Version, released)
		if uptime := crashTime.Sub(h.Start); uptime > 0 {
			report.SetUptime(durationpb.New(uptime))
		}
	}
	report.SetBuild_(build)
	report.SetPlatform(r.Platform())
	report.SetCrashTime(timestamppb.New(crashTime))
	report.SetLogLines(lastLines(r.path("log", "previous.txt")))
	return report
}

// fatal is the Go runtime's crash output read: its own line, and the goroutines' stacks without argument words.
func fatal(output string) (message, stack string) {
	head, body, found := strings.Cut(output, "\ngoroutine ")
	if found {
		body = "goroutine " + body
	} else {
		head, body = output, ""
	}
	for line := range strings.Lines(head) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "fatal error: panic while printing panic value"):
			message = "fatal error: panic while printing panic value"
		case strings.HasPrefix(line, "fatal error: "), signalLine(line):
			message = line
		case strings.HasPrefix(line, "panic: "):
			value := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(line, "panic: "), " [recovered, repanicked]"), " [recovered]")
			if strings.HasPrefix(value, "runtime error: ") || slices.Contains(plainErrors, value) {
				message = "panic: " + value
			} else {
				message = "panic: withheld"
			}
		}
	}
	return message, scrubStack(body)
}

// plainErrors are the runtime's own panics that do not begin "runtime error: ".
var plainErrors = []string{
	"assignment to entry in nil map",
	"close of closed channel",
	"close of nil channel",
	"send on closed channel",
	"makechan: size out of range",
	"runtime: allocation size out of range",
}

// signalLine is the runtime's line for a signal that ended it: "SIGQUIT: quit", "SIGSEGV: segmentation violation".
func signalLine(line string) bool {
	name, _, ok := strings.Cut(line, ": ")
	return ok && strings.HasPrefix(name, "SIG") && strings.ToUpper(name) == name && !strings.Contains(name, " ")
}

// scrubStack drops each frame's argument words, which can hold a value's bytes, and keeps the stack to its cap.
func scrubStack(stack string) string {
	var out strings.Builder
	for line := range strings.Lines(stack) {
		line = strings.TrimRight(line, "\n")
		if line != "" && line[0] != '\t' && line[0] != ' ' && !strings.HasPrefix(line, "goroutine ") && !strings.HasPrefix(line, "created by ") {
			line = dropArguments(line)
		}
		if out.Len()+len(line)+1 > maxStack {
			break
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}

// dropArguments turns "main.(*T).run(0xc000010000, {0x4b2a3c, 0x5})" into "main.(*T).run(...)".
func dropArguments(frame string) string {
	if !strings.HasSuffix(frame, ")") {
		return frame
	}
	depth := 0
	for i := len(frame) - 1; i >= 0; i-- {
		switch frame[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				if i == len(frame)-2 {
					return frame
				}
				return frame[:i] + "(...)"
			}
		}
	}
	return frame
}

// lastLines is a log file's last lines, oldest first.
func lastLines(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var lines []string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		lines = append(lines, clip(scanner.Text()))
		if len(lines) > maxLines {
			lines = lines[1:]
		}
	}
	return lines
}

// Recover answers a handler's panic as internal and keeps a RECOVERED report of it: one call failed, and the app
// runs on.
func (r *Reports) Recover(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) (err error) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				p := crash.Of(v)
				r.l.ErrorContext(ctx, "RPC panicked",
					"method", spec.Procedure,
					"panic", fmt.Sprint(p.Value),
					"stack", string(p.Stack),
				)
				r.Recovered(p, spec.Procedure)
				err = connect.NewError(connect.CodeInternal, recoveredWords)
			}
		}()
		return next(ctx, spec, stream)
	}
}

// Recovered keeps a report of a panic recovered in procedure, an RPC's or an MCP method, or empty where it was on a
// goroutine beside one.
func (r *Reports) Recovered(v any, procedure string) {
	p := crash.Of(v)
	report := &reportv1.CrashReport{}
	report.SetKind(reportv1.CrashKind_CRASH_KIND_RECOVERED)
	report.SetBuild_(r.Build())
	report.SetPlatform(r.Platform())
	now := r.now()
	report.SetCrashTime(timestamppb.New(now))
	report.SetUptime(durationpb.New(now.Sub(r.started)))
	report.SetMessage(panicMessage(p.Value))
	if procedure != "" {
		report.SetProcedure(procedure)
	}
	report.SetStack(scrubStack(string(p.Stack)))
	report.SetLogLines(r.Lines())
	r.mu.Lock()
	queued := r.record(report)
	r.mu.Unlock()
	if queued {
		r.wake()
	}
}

// panicMessage keeps the runtime's own words alone: any other value may quote what a database holds.
func panicMessage(v any) string {
	if err, ok := v.(runtime.Error); ok {
		return "panic: " + err.Error()
	}
	return fmt.Sprintf("withheld (%T)", v)
}

// record keeps a crash in crashes/, and queues it unless Crash reports was answered off, at most five a UTC day.
// It reports whether it queued it. r.mu is held.
func (r *Reports) record(report *reportv1.CrashReport) bool {
	if r.dir == "" {
		return false
	}
	id := uuid.Must(uuid.NewV7()).String()
	crashTime := report.GetCrashTime().AsTime()
	if err := writeMessage(r.path("crashes", crashTime.UTC().Format(timeName)+"-"+id+crashSuffix), report); err != nil {
		r.l.WarnContext(context.Background(), "the crash report could not be kept",
			"error", err,
		)
		return false
	}
	reporting := r.reporting()
	if reporting.Answered() && !reporting.CrashReports {
		return false
	}
	today := config.DayOf(r.now())
	queued := 0
	for _, item := range append(r.queued(), r.sent()...) {
		if item.HasCrash() && config.DayOf(item.GetCreateTime().AsTime()) == today {
			queued++
		}
	}
	if queued >= crashesQueued {
		return false
	}
	req := &reportv1.CreateCrashReportRequest{}
	req.SetCrashReport(report)
	req.SetCrashReportId(id)
	item := &dbselectv1.OutboxItem{}
	item.SetCrash(req)
	if _, err := r.queue(item); err != nil {
		r.l.WarnContext(context.Background(), "the crash report could not be queued",
			"error", err,
		)
		return false
	}
	return true
}

// ErrNotFound is an ID the folder does not hold.
var ErrNotFound = errors.New("no such report")

// Crashes are the crashes kept on this machine, newest first.
func (r *Reports) Crashes() []*dbselectv1.LocalCrash {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := r.seen()
	queued := map[string]bool{}
	for _, item := range append(r.queued(), r.sent()...) {
		if item.HasCrash() {
			queued[item.GetCrash().GetCrashReportId()] = true
		}
	}
	var out []*dbselectv1.LocalCrash
	files := names(r.path("crashes"), crashSuffix)
	slices.Reverse(files)
	for _, name := range files {
		report := &reportv1.CrashReport{}
		if err := readMessage(r.path("crashes", name), report); err != nil {
			continue
		}
		id := crashID(name)
		c := &dbselectv1.LocalCrash{}
		c.SetId(id)
		c.SetReport(report)
		c.SetQueued(queued[id])
		c.SetDismissed(seen[id])
		out = append(out, c)
	}
	return out
}

// Crash is the local crash of id.
func (r *Reports) Crash(id string) (*reportv1.CrashReport, error) {
	for _, c := range r.Crashes() {
		if c.GetId() == id {
			return c.GetReport(), nil
		}
	}
	return nil, ErrNotFound
}

// Dismiss stops the callout of the local crash of id.
func (r *Reports) Dismiss(id string) error {
	if _, err := r.Crash(id); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := r.seen()
	seen[id] = true
	return r.writeSeen(seen)
}

func crashID(name string) string {
	return strings.TrimSuffix(name[min(len(name), len(timeName)+1):], crashSuffix)
}

func (r *Reports) seen() map[string]bool {
	seen := map[string]bool{}
	data, _ := os.ReadFile(r.path("crashes", seenFile))
	for line := range strings.Lines(string(data)) {
		if id := strings.TrimSpace(line); id != "" {
			seen[id] = true
		}
	}
	return seen
}

func (r *Reports) writeSeen(seen map[string]bool) error {
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id+"\n")
	}
	slices.Sort(ids)
	return Write(r.path("crashes", seenFile), []byte(strings.Join(ids, "")))
}

// pruneCrashes keeps the newest twenty crashes of the last ninety days, and the dismissed IDs among them.
func (r *Reports) pruneCrashes() {
	files := names(r.path("crashes"), crashSuffix)
	cutoff := r.now().AddDate(0, 0, -crashDays)
	kept := map[string]bool{}
	for i, name := range files {
		if len(files)-i > keptCrashes || timeOf(name).Before(cutoff) {
			_ = os.Remove(r.path("crashes", name))
			continue
		}
		kept[crashID(name)] = true
	}
	seen := r.seen()
	changed := false
	for id := range seen {
		if !kept[id] {
			delete(seen, id)
			changed = true
		}
	}
	if changed {
		_ = r.writeSeen(seen)
	}
}
