package report

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	maxTitle = 200
	maxText  = 20_000
)

// ErrInvalid marks a support message its own rules refuse; its text says why, for the customer.
var ErrInvalid = errors.New("the message is not valid")

type invalidError string

func (e invalidError) Error() string { return string(e) }

func (invalidError) Is(target error) bool { return target == ErrInvalid }

// Support is the outbox item a bug report or a feature request makes, as it would go, with its key added when it
// is sent; keyed says one is held now. A preview takes an empty title and text, so the form shows what goes before
// anything is typed; every other rule holds.
func (r *Reports) Support(req *dbselectv1.SendSupportMessageRequest, keyed bool) (*dbselectv1.OutboxItem, error) {
	preview := req.GetValidateOnly()
	switch req.GetType() {
	case reportv1.SupportType_SUPPORT_TYPE_BUG, reportv1.SupportType_SUPPORT_TYPE_FEATURE:
	default:
		return nil, invalidError("type must be a bug report or a feature request")
	}
	title, text := strings.TrimSpace(req.GetTitle()), strings.TrimSpace(req.GetText())
	switch n := utf8.RuneCountInString(title); {
	case strings.ContainsAny(title, "\r\n"):
		return nil, invalidError("the title is one line")
	case n == 0 && !preview:
		return nil, invalidError("the title is required")
	case n > maxTitle:
		return nil, invalidError("the title is at most 200 characters")
	}
	switch n := utf8.RuneCountInString(text); {
	case n == 0 && !preview:
		return nil, invalidError("the text is required")
	case n > maxText:
		return nil, invalidError("the text is at most 20,000 characters")
	}
	if !utf8.ValidString(title) || !utf8.ValidString(text) {
		return nil, invalidError("the title and text must be valid UTF-8")
	}
	if err := r.SupportRoom(); err != nil {
		return nil, invalidError(err.Error())
	}
	m := &reportv1.SupportMessage{}
	m.SetType(req.GetType())
	m.SetTitle(title)
	m.SetText(text)
	if req.GetIncludeBuild() {
		m.SetBuild_(r.Build())
	}
	if req.GetIncludePlatform() {
		m.SetPlatform(r.Platform())
	}
	if req.GetIncludeLog() {
		m.SetLogLines(r.Lines())
	}
	if id := req.GetCrashId(); id != "" {
		crash, err := r.Crash(id)
		if err != nil {
			return nil, err
		}
		m.SetCrashReport(crash)
		m.SetCrashReportId(id)
	}
	m.SetCreateTime(timestamppb.New(r.now()))
	create := &reportv1.CreateSupportMessageRequest{}
	create.SetSupportMessage(m)
	create.SetSupportMessageId(uuid.Must(uuid.NewV7()).String())
	item := &dbselectv1.OutboxItem{}
	item.SetSupport(create)
	item.SetKeyed(keyed)
	item.SetState(dbselectv1.OutboxState_OUTBOX_STATE_QUEUED)
	item.SetCreateTime(m.GetCreateTime())
	if err := fit(item); err != nil {
		return nil, invalidError(err.Error())
	}
	return item, nil
}
