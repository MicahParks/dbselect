package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/report"
	"github.com/MicahParks/dbselect/internal/update"
)

// ReportingService is the window's side of crash reports, usage analytics, the update check's switch, and support
// messages.
type ReportingService struct {
	store   *config.Store
	reports *report.Reports
	usage   *report.Usage
	sender  *report.Sender
	updates *update.Checker
	key     func() string
	l       *slog.Logger
}

var _ dbselectv1connect.ReportingServiceHandler = (*ReportingService)(nil)

// NewReporting serves reports' folder, usage's counts, and sender's state, and tells updates the check's switch.
// key is the license key held, which a support message carries.
func NewReporting(store *config.Store, reports *report.Reports, usage *report.Usage, sender *report.Sender, updates *update.Checker, key func() string, l *slog.Logger) *ReportingService {
	return &ReportingService{store: store, reports: reports, usage: usage, sender: sender, updates: updates, key: key, l: l}
}

// windowFeatures are the uses only the window sees, which CountUsage takes.
var windowFeatures = []reportv1.Feature{reportv1.Feature_FEATURE_CHARTS_DRAWN, reportv1.Feature_FEATURE_EXPORTS}

func (s *ReportingService) GetReporting(_ context.Context, _ *dbselectv1.GetReportingRequest) (*dbselectv1.GetReportingResponse, error) {
	items := s.reports.Items()
	b := dbselectv1.GetReportingResponse_builder{
		Reporting: s.reporting(),
		Items:     items,
		Crashes:   s.reports.Crashes(),
	}
	if len(items) > 0 && items[0].GetState() == dbselectv1.OutboxState_OUTBOX_STATE_QUEUED && s.sender.Sends() {
		sendErr, next := s.sender.Status()
		if sendErr != "" {
			b.SendError = proto.String(sendErr)
		}
		if !next.IsZero() {
			b.NextAttemptTime = timestamppb.New(next)
		}
	}
	return b.Build(), nil
}

func (s *ReportingService) ChooseReporting(ctx context.Context, req *dbselectv1.ChooseReportingRequest) (*dbselectv1.ChooseReportingResponse, error) {
	chosen := config.Reporting{
		CrashReports:   req.GetCrashReports(),
		UsageAnalytics: req.GetUsageAnalytics(),
		UpdateCheck:    req.GetUpdateCheck(),
		Chosen:         config.DayOf(time.Now()),
	}
	if _, err := s.store.Update(func(c *config.Config) error {
		c.Reporting = chosen
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.reports.Apply()
	s.usage.Apply()
	s.sender.Wake()
	s.updates.Apply()
	s.l.InfoContext(ctx, "reporting chosen",
		"crashReports", chosen.CrashReports,
		"usageAnalytics", chosen.UsageAnalytics,
		"updateCheck", chosen.UpdateCheck,
	)
	return dbselectv1.ChooseReportingResponse_builder{Reporting: s.reporting()}.Build(), nil
}

func (s *ReportingService) ResetInstallId(ctx context.Context, _ *dbselectv1.ResetInstallIdRequest) (*dbselectv1.ResetInstallIdResponse, error) {
	if err := s.usage.ResetInstallID(); errors.Is(err, report.ErrAnalyticsOff) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
	} else if err != nil {
		return nil, s.folderError(ctx, err)
	}
	return dbselectv1.ResetInstallIdResponse_builder{Reporting: s.reporting()}.Build(), nil
}

func (s *ReportingService) SendSupportMessage(ctx context.Context, req *dbselectv1.SendSupportMessageRequest) (*dbselectv1.SendSupportMessageResponse, error) {
	item, err := s.reports.Support(req, s.key() != "")
	if err == nil && !req.GetValidateOnly() {
		item, err = s.reports.Queue(item)
	}
	switch {
	case errors.Is(err, report.ErrInvalid), errors.Is(err, report.ErrSupportFull):
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, report.ErrNotFound):
		return nil, connect.NewError(connect.CodeNotFound, "no crash kept on this machine has that ID")
	case err != nil:
		return nil, s.folderError(ctx, err)
	}
	if !req.GetValidateOnly() {
		s.l.InfoContext(ctx, "support message queued",
			"kind", req.GetType().String(),
		)
	}
	return dbselectv1.SendSupportMessageResponse_builder{Item: item}.Build(), nil
}

func (s *ReportingService) DeleteOutboxItem(ctx context.Context, req *dbselectv1.DeleteOutboxItemRequest) (*dbselectv1.DeleteOutboxItemResponse, error) {
	if err := s.reports.Delete(req.GetId()); errors.Is(err, report.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, "nothing waiting to be sent has that ID")
	} else if err != nil {
		return nil, s.folderError(ctx, err)
	}
	return &dbselectv1.DeleteOutboxItemResponse{}, nil
}

func (s *ReportingService) RetryOutbox(_ context.Context, _ *dbselectv1.RetryOutboxRequest) (*dbselectv1.RetryOutboxResponse, error) {
	s.sender.Retry()
	return &dbselectv1.RetryOutboxResponse{}, nil
}

func (s *ReportingService) DismissCrash(ctx context.Context, req *dbselectv1.DismissCrashRequest) (*dbselectv1.DismissCrashResponse, error) {
	if err := s.reports.Dismiss(req.GetId()); errors.Is(err, report.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, "no crash kept on this machine has that ID")
	} else if err != nil {
		return nil, s.folderError(ctx, err)
	}
	return &dbselectv1.DismissCrashResponse{}, nil
}

func (s *ReportingService) CountUsage(_ context.Context, req *dbselectv1.CountUsageRequest) (*dbselectv1.CountUsageResponse, error) {
	feature := req.GetFeature()
	if !slices.Contains(windowFeatures, feature) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the window counts a chart drawn and an export alone: the server counts the rest")
	}
	s.usage.Count(feature)
	return &dbselectv1.CountUsageResponse{}, nil
}

// reporting is the screen's answer, the install ID, and where reports are kept.
func (s *ReportingService) reporting() *dbselectv1.Reporting {
	r := s.store.Config().Reporting
	b := dbselectv1.Reporting_builder{
		CrashReports:   proto.Bool(r.CrashReports),
		UsageAnalytics: proto.Bool(r.UsageAnalytics),
		UpdateCheck:    proto.Bool(r.UpdateCheck),
		InstallId:      proto.String(s.usage.InstallID()),
		Sends:          proto.Bool(s.sender.Sends()),
		Dir:            proto.String(s.reports.Dir()),
	}
	if r.Answered() {
		b.ChosenTime = timestamppb.New(r.Chosen.Time())
	}
	return b.Build()
}

// folderError is a reports folder that could not be written, named for the customer.
func (s *ReportingService) folderError(ctx context.Context, err error) error {
	s.l.ErrorContext(ctx, "the reports folder was not written",
		"error", err,
	)
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the reports folder %s was not written: %v", s.reports.Dir(), err))
}
