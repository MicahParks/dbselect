package report

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	maxItem      = 64 << 10
	maxOutbox    = 200
	maxOutboxLen = 4 << 20
	maxSupport   = 50
	maxSent      = 100
	sentDays     = 30
	usageDays    = 31
	itemSuffix   = ".json"
)

// The kinds an outbox file's name carries.
const (
	kindCrash   = "crash"
	kindUsage   = "usage"
	kindSupport = "support"
)

var (
	// ErrTooLarge is an item past 64 KiB once its log lines and stacks are cut.
	ErrTooLarge = errors.New("the message is too long to send: shorten it")
	errNoFolder = errors.New("the config file has no directory to keep reports in")
	// ErrSupportFull is a 51st support message waiting to be sent.
	ErrSupportFull = errors.New("50 messages are already waiting to be sent: delete one in Settings, Privacy, or wait until dbselect.app can be reached")
)

func kindOf(item *dbselectv1.OutboxItem) string {
	switch item.WhichRequest() {
	case dbselectv1.OutboxItem_Crash_case:
		return kindCrash
	case dbselectv1.OutboxItem_Usage_case:
		return kindUsage
	case dbselectv1.OutboxItem_Support_case:
		return kindSupport
	}
	return ""
}

// kindOfName is an outbox file's kind, the word after its time.
func kindOfName(name string) string {
	rest := name[min(len(name), len(timeName)+1):]
	kind, _, _ := strings.Cut(rest, "-")
	return kind
}

// validID is a file name the outbox could hold, and nothing that leaves the folder.
func validID(id string) bool {
	return strings.HasSuffix(id, itemSuffix) && !strings.ContainsAny(id, `/\`) && !strings.HasPrefix(id, ".") && !timeOf(id).IsZero()
}

// queue writes item to the outbox, named for its time, kind, and a UUIDv7, then holds the outbox to its caps.
// r.mu is held.
func (r *Reports) queue(item *dbselectv1.OutboxItem) (*dbselectv1.OutboxItem, error) {
	if r.dir == "" {
		return nil, errNoFolder
	}
	now := r.now()
	item.SetId(now.UTC().Format(timeName) + "-" + kindOf(item) + "-" + uuid.Must(uuid.NewV7()).String() + itemSuffix)
	item.SetState(dbselectv1.OutboxState_OUTBOX_STATE_QUEUED)
	item.SetCreateTime(timestamppb.New(now))
	if err := fit(item); err != nil {
		return nil, err
	}
	if err := writeMessage(r.path("outbox", item.GetId()), item); err != nil {
		return nil, err
	}
	r.capOutbox()
	return item, nil
}

// fit cuts an item to 64 KiB: its own log lines oldest first, then a crash's within it, then that crash's stack.
func fit(item *dbselectv1.OutboxItem) error {
	size := func() int {
		data, _ := marshal.Marshal(item)
		return len(data)
	}
	for size() > maxItem {
		crash := item.GetCrash().GetCrashReport()
		if s := item.GetSupport().GetSupportMessage(); s != nil {
			if lines := s.GetLogLines(); len(lines) > 0 {
				s.SetLogLines(lines[1:])
				continue
			}
			crash = s.GetCrashReport()
		}
		switch {
		case len(crash.GetLogLines()) > 0:
			crash.SetLogLines(crash.GetLogLines()[1:])
		case len(crash.GetStack()) > 1024:
			crash.SetStack(crash.GetStack()[:len(crash.GetStack())/2])
		default:
			return ErrTooLarge
		}
	}
	return nil
}

// queued is the outbox, oldest first. r.mu is held.
func (r *Reports) queued() []*dbselectv1.OutboxItem {
	return r.items("outbox")
}

// sent is what went and what the site refused, newest first. r.mu is held.
func (r *Reports) sent() []*dbselectv1.OutboxItem {
	items := r.items("sent")
	slices.Reverse(items)
	return items
}

func (r *Reports) items(dir string) []*dbselectv1.OutboxItem {
	var out []*dbselectv1.OutboxItem
	for _, name := range names(r.path(dir), itemSuffix) {
		item := &dbselectv1.OutboxItem{}
		if err := readMessage(r.path(dir, name), item); err != nil {
			r.l.WarnContext(context.Background(), "a report file does not read: it is skipped",
				"kind", kindOfName(name),
				"error", err,
			)
			continue
		}
		item.SetId(name)
		out = append(out, item)
	}
	return out
}

// Items are the outbox, oldest first, then what went and what was refused, newest first.
func (r *Reports) Items() []*dbselectv1.OutboxItem {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append(r.queued(), r.sent()...)
}

// Queue puts a support message in the outbox: never dropped, and refused as the 51st waiting.
func (r *Reports) Queue(item *dbselectv1.OutboxItem) (*dbselectv1.OutboxItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.supportRoom(); err != nil {
		return nil, err
	}
	queued, err := r.queue(item)
	if err != nil {
		return nil, err
	}
	r.wake()
	return queued, nil
}

// supportRoom refuses a 51st support message waiting. r.mu is held.
func (r *Reports) supportRoom() error {
	waiting := 0
	for _, name := range names(r.path("outbox"), itemSuffix) {
		if kindOfName(name) == kindSupport {
			waiting++
		}
	}
	if waiting >= maxSupport {
		return ErrSupportFull
	}
	return nil
}

// SupportRoom refuses a support message that could not wait: the 51st.
func (r *Reports) SupportRoom() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.supportRoom()
}

// Delete deletes an item waiting to be sent.
func (r *Reports) Delete(id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := os.Remove(r.path("outbox", id)); errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	return nil
}

// drop deletes every waiting item of kind: a switch turned off. r.mu is held.
func (r *Reports) drop(kind string) {
	for _, name := range names(r.path("outbox"), itemSuffix) {
		if kindOfName(name) == kind {
			_ = os.Remove(r.path("outbox", name))
		}
	}
}

// settle moves a sent or refused item to sent/. r.mu is held.
func (r *Reports) settle(item *dbselectv1.OutboxItem) {
	id := item.GetId()
	item.SetSendTime(timestamppb.New(r.now()))
	if err := writeMessage(r.path("sent", id), item); err != nil {
		r.l.WarnContext(context.Background(), "a sent report could not be kept",
			"error", err,
		)
	}
	_ = os.Remove(r.path("outbox", id))
	r.pruneSent()
}

// capOutbox holds the outbox to 200 items and 4 MiB, dropping the oldest usage first, then the oldest crashes;
// a support message is never dropped. r.mu is held.
func (r *Reports) capOutbox() {
	type file struct {
		name string
		size int64
	}
	var files []file
	var total int64
	for _, name := range names(r.path("outbox"), itemSuffix) {
		info, err := os.Stat(r.path("outbox", name))
		if err != nil {
			continue
		}
		files = append(files, file{name, info.Size()})
		total += info.Size()
	}
	for _, kind := range []string{kindUsage, kindCrash} {
		for _, f := range slices.Clone(files) {
			if len(files) <= maxOutbox && total <= maxOutboxLen {
				return
			}
			if kindOfName(f.name) != kind {
				continue
			}
			if os.Remove(r.path("outbox", f.name)) == nil {
				files = slices.DeleteFunc(files, func(g file) bool { return g.name == f.name })
				total -= f.size
			}
		}
	}
}

// expire drops usage waiting past 31 days and crashes past 90. r.mu is held.
func (r *Reports) expire() {
	now := r.now()
	for _, name := range names(r.path("outbox"), itemSuffix) {
		days := 0
		switch kindOfName(name) {
		case kindUsage:
			days = usageDays
		case kindCrash:
			days = crashDays
		default:
			continue
		}
		if timeOf(name).Before(now.AddDate(0, 0, -days)) {
			_ = os.Remove(r.path("outbox", name))
		}
	}
}

// pruneSent keeps what went in the last 30 days, at most 100. r.mu is held.
func (r *Reports) pruneSent() {
	files := names(r.path("sent"), itemSuffix)
	cutoff := r.now().AddDate(0, 0, -sentDays)
	for i, name := range files {
		info, err := os.Stat(r.path("sent", name))
		if err == nil && (len(files)-i > maxSent || info.ModTime().Before(cutoff)) {
			_ = os.Remove(r.path("sent", name))
		}
	}
}

// prune holds the folder to every cap and retention. r.mu is held.
func (r *Reports) prune() {
	if r.dir == "" {
		return
	}
	r.expire()
	r.capOutbox()
	r.pruneSent()
	r.pruneCrashes()
}

// Apply follows the reporting screen's answer: Crash reports answered off deletes the crashes waiting to be sent.
func (r *Reports) Apply() {
	if reporting := r.reporting(); reporting.Answered() && !reporting.CrashReports {
		r.mu.Lock()
		r.drop(kindCrash)
		r.mu.Unlock()
	}
}
