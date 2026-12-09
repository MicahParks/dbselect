package report

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	licensev1 "github.com/MicahParks/dbselect/gen/dbselect/license/v1"
	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	installIDFile = "install-id"
	dayFile       = time.DateOnly
	flushEvery    = time.Minute
)

// ErrAnalyticsOff is a request for the install ID while usage analytics are off.
var ErrAnalyticsOff = errors.New("usage analytics are off: there is no install ID")

// procedures are the RPCs a successful call of counts as a feature's use.
var procedures = map[string]reportv1.Feature{
	dbselectv1connect.DbSelectServiceConnectProcedure:            reportv1.Feature_FEATURE_CONNECTIONS_OPENED,
	dbselectv1connect.DbSelectServiceExecuteQueryProcedure:       reportv1.Feature_FEATURE_QUERIES_RUN,
	dbselectv1connect.DbSelectServiceGetRelationProcedure:        reportv1.Feature_FEATURE_TABLES_OPENED,
	dbselectv1connect.DbSelectServiceCommitChangesProcedure:      reportv1.Feature_FEATURE_CHANGES_COMMITTED,
	dbselectv1connect.DbSelectServiceCommitImportProcedure:       reportv1.Feature_FEATURE_IMPORTS,
	dbselectv1connect.DbSelectServiceAlterTableProcedure:         reportv1.Feature_FEATURE_SCHEMA_CHANGES,
	dbselectv1connect.DbSelectServiceCreateTableProcedure:        reportv1.Feature_FEATURE_SCHEMA_CHANGES,
	dbselectv1connect.DbSelectServiceDropTableProcedure:          reportv1.Feature_FEATURE_SCHEMA_CHANGES,
	dbselectv1connect.DbSelectServiceAlterSequenceProcedure:      reportv1.Feature_FEATURE_SCHEMA_CHANGES,
	dbselectv1connect.DbSelectServiceGetSchemaDiagramProcedure:   reportv1.Feature_FEATURE_ER_DIAGRAMS,
	dbselectv1connect.ChartServiceCreateChartProcedure:           reportv1.Feature_FEATURE_CHARTS_SAVED,
	dbselectv1connect.ChartServiceUpdateChartProcedure:           reportv1.Feature_FEATURE_CHARTS_SAVED,
	dbselectv1connect.DashboardServiceGetDashboardProcedure:      reportv1.Feature_FEATURE_DASHBOARDS_OPENED,
	dbselectv1connect.SavedQueryServiceCreateSavedQueryProcedure: reportv1.Feature_FEATURE_SAVED_QUERIES,
}

// Usage counts what the app does, a UTC day at a time, once the reporting screen was answered with Usage analytics
// on: in memory, kept in the day's file at most once a minute, and a finished day queued as one usage report.
type Usage struct {
	r       *Reports
	license func() *dbselectv1.LicenseStatus

	mu      sync.Mutex
	day     config.Day
	counts  map[reportv1.Feature]int64
	engines map[string]bool
	dirty   bool
}

// NewUsage counts into r's folder, each day's report naming the license license answers. It takes up today's
// counts from an earlier run, queues the finished days, and counts this start.
func NewUsage(r *Reports, license func() *dbselectv1.LicenseStatus) *Usage {
	u := &Usage{r: r, license: license}
	u.mu.Lock()
	u.begin(config.DayOf(r.now()))
	u.mu.Unlock()
	u.Apply()
	u.Count(reportv1.Feature_FEATURE_APP_STARTS)
	return u
}

// Count adds one use of feature to today's counts.
func (u *Usage) Count(feature reportv1.Feature) {
	if !u.r.reporting().CountsUsage() {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.roll()
	u.counts[feature]++
	u.dirty = true
}

// Engine adds an engine, by the name the config file writes, to today's.
func (u *Usage) Engine(name string) {
	if name == "" || !u.r.reporting().CountsUsage() {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.roll()
	if !u.engines[name] {
		u.engines[name] = true
		u.dirty = true
	}
}

// Intercept counts each RPC that succeeds as its feature's use: a connection opened with its engine and SSH
// tunnel, a query run, a table opened, a commit, an import, a schema change, an ER diagram, a chart saved, a
// dashboard opened, a query saved.
func (u *Usage) Intercept(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		feature, ok := procedures[spec.Procedure]
		if !ok {
			return next(ctx, spec, stream)
		}
		watched := &watchedStream{ServerStream: stream}
		if err := next(ctx, spec, watched); err != nil {
			return err
		}
		switch msg := watched.last.(type) {
		case *dbselectv1.ConnectResponse:
			u.Engine(engine.Name(msg.GetConnection().GetEngine()))
			if msg.GetConnection().GetSshHost() != "" {
				u.Count(reportv1.Feature_FEATURE_SSH_TUNNELS)
			}
		case *dbselectv1.CreateChartResponse:
			if !msg.GetChart().GetSaved() {
				return nil
			}
		case *dbselectv1.UpdateChartResponse:
			if !msg.GetChart().GetSaved() {
				return nil
			}
		}
		u.Count(feature)
		return nil
	}
}

// watchedStream keeps the last message a handler sent.
type watchedStream struct {
	connect.ServerStream
	last any
}

func (s *watchedStream) Send(msg any) error {
	s.last = msg
	return s.ServerStream.Send(msg)
}

// Run keeps the counts in the day's file each minute, queues a finished day, and keeps them once more when ctx ends.
func (u *Usage) Run(ctx context.Context) {
	ticker := time.NewTicker(flushEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			u.mu.Lock()
			u.flush()
			u.mu.Unlock()
			return
		case <-ticker.C:
			u.mu.Lock()
			u.roll()
			u.flush()
			u.mu.Unlock()
		}
	}
}

// Apply follows the reporting screen's answer: analytics on makes the install ID and queues each finished day;
// answered off, it deletes the ID, every day's counts, and the usage waiting to be sent.
func (u *Usage) Apply() {
	reporting := u.r.reporting()
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case reporting.CountsUsage():
		if u.installID() == "" {
			_ = u.newInstallID()
		}
		u.queuePast()
	case reporting.Answered():
		_ = os.Remove(u.r.path("usage", installIDFile))
		for _, name := range names(u.r.path("usage"), ".json") {
			_ = os.Remove(u.r.path("usage", name))
		}
		u.counts, u.engines, u.dirty = map[reportv1.Feature]int64{}, map[string]bool{}, false
		u.r.mu.Lock()
		u.r.drop(kindUsage)
		u.r.mu.Unlock()
	}
}

// InstallID is the install's random ID, empty while analytics are off.
func (u *Usage) InstallID() string {
	if !u.r.reporting().CountsUsage() {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.installID()
}

// ResetInstallID replaces the install ID: the next day's report cannot be tied to the last.
func (u *Usage) ResetInstallID() error {
	if !u.r.reporting().CountsUsage() {
		return ErrAnalyticsOff
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.newInstallID()
}

func (u *Usage) installID() string {
	data, err := os.ReadFile(u.r.path("usage", installIDFile))
	if err != nil {
		return ""
	}
	id, err := uuid.ParseBytes([]byte(strings.TrimSpace(string(data))))
	if err != nil {
		return ""
	}
	return id.String()
}

// newInstallID writes a random UUIDv4, from crypto/rand: nothing of the machine, the account, or the key.
func (u *Usage) newInstallID() error {
	id, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	return Write(u.r.path("usage", installIDFile), []byte(id.String()+"\n"))
}

// begin starts counting day, taking up its counts an earlier run kept. u.mu is held.
func (u *Usage) begin(day config.Day) {
	u.day, u.counts, u.engines, u.dirty = day, map[reportv1.Feature]int64{}, map[string]bool{}, false
	kept := &reportv1.UsageReport{}
	if readMessage(u.r.path("usage", day.String()+".json"), kept) != nil {
		return
	}
	for _, c := range kept.GetFeatures() {
		u.counts[c.GetFeature()] += c.GetCount()
	}
	for _, name := range kept.GetEngines() {
		u.engines[name] = true
	}
}

// roll ends the day counted once the UTC day is over: it is kept and queued, and today begins. u.mu is held.
func (u *Usage) roll() {
	today := config.DayOf(u.r.now())
	if today == u.day {
		return
	}
	u.flush()
	u.begin(today)
	if u.r.reporting().CountsUsage() {
		u.queuePast()
	}
}

// flush keeps the day's counts in its file. u.mu is held.
func (u *Usage) flush() {
	if !u.dirty {
		return
	}
	report := &reportv1.UsageReport{}
	report.SetDayStartTime(timestamppb.New(u.day.Time()))
	report.SetBuild_(u.r.Build())
	report.SetPlatform(u.r.Platform())
	report.SetLicense(licenseKind(u.license()))
	report.SetEngines(slices.Sorted(maps.Keys(u.engines)))
	for _, feature := range slices.Sorted(maps.Keys(u.counts)) {
		if n := u.counts[feature]; n > 0 {
			c := &reportv1.FeatureCount{}
			c.SetFeature(feature)
			c.SetCount(n)
			report.SetFeatures(append(report.GetFeatures(), c))
		}
	}
	if err := writeMessage(u.r.path("usage", u.day.String()+".json"), report); err != nil {
		u.r.l.WarnContext(context.Background(), "the day's usage counts could not be kept",
			"error", err,
		)
		return
	}
	u.dirty = false
}

// queuePast queues each day's file before today as one usage report, under the install ID. u.mu is held.
func (u *Usage) queuePast() {
	id := u.installID()
	if id == "" {
		return
	}
	for _, name := range names(u.r.path("usage"), ".json") {
		day, err := time.Parse(dayFile, strings.TrimSuffix(name, ".json"))
		if err != nil || !day.Before(u.day.Time()) {
			continue
		}
		path := u.r.path("usage", name)
		report := &reportv1.UsageReport{}
		if err := readMessage(path, report); err != nil {
			_ = os.Remove(path)
			continue
		}
		report.SetInstallId(id)
		report.SetDayStartTime(timestamppb.New(day))
		req := &reportv1.CreateUsageReportRequest{}
		req.SetUsageReport(report)
		item := &dbselectv1.OutboxItem{}
		item.SetUsage(req)
		u.r.mu.Lock()
		_, err = u.r.queue(item)
		u.r.mu.Unlock()
		if err != nil {
			u.r.l.WarnContext(context.Background(), "a day's usage could not be queued",
				"error", err,
			)
			continue
		}
		_ = os.Remove(path)
		u.r.wake()
	}
}

// licenseKind is the license as a usage report names it: a revoked key is no license chosen.
func licenseKind(status *dbselectv1.LicenseStatus) reportv1.LicenseKind {
	switch status.GetState() {
	case dbselectv1.LicenseState_LICENSE_STATE_KEY, dbselectv1.LicenseState_LICENSE_STATE_UPDATES_ENDED:
		if status.GetLicense().GetKind() == licensev1.Kind_KIND_ORGANIZATION {
			return reportv1.LicenseKind_LICENSE_KIND_ORGANIZATION
		}
		return reportv1.LicenseKind_LICENSE_KIND_INDIVIDUAL
	case dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL:
		return reportv1.LicenseKind_LICENSE_KIND_NONCOMMERCIAL
	case dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL:
		return reportv1.LicenseKind_LICENSE_KIND_FREE_TRIAL
	case dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL_ENDED:
		return reportv1.LicenseKind_LICENSE_KIND_FREE_TRIAL_ENDED
	}
	return reportv1.LicenseKind_LICENSE_KIND_UNCHOSEN
}
