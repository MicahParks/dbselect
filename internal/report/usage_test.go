package report

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	licensev1 "github.com/MicahParks/dbselect/gen/dbselect/license/v1"
	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
)

func organizationLicense() *dbselectv1.LicenseStatus {
	return dbselectv1.LicenseStatus_builder{
		State:   dbselectv1.LicenseState_LICENSE_STATE_KEY.Enum(),
		License: licensev1.License_builder{Kind: licensev1.Kind_KIND_ORGANIZATION.Enum()}.Build(),
	}.Build()
}

func flush(u *Usage) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.flush()
}

func usageReports(r *Reports) []*reportv1.UsageReport {
	var out []*reportv1.UsageReport
	for _, item := range r.Items() {
		if item.HasUsage() {
			out = append(out, item.GetUsage().GetUsageReport())
		}
	}
	return out
}

func count(report *reportv1.UsageReport, feature reportv1.Feature) int64 {
	for _, c := range report.GetFeatures() {
		if c.GetFeature() == feature {
			return c.GetCount()
		}
	}
	return 0
}

func TestUsage(t *testing.T) {
	t.Run("nothing is counted while the screen is unanswered", func(t *testing.T) {
		r, _ := folder(t, config.Reporting{})
		u := NewUsage(r, organizationLicense)
		u.Count(reportv1.Feature_FEATURE_QUERIES_RUN)
		u.Engine("postgresql")
		flush(u)
		if got := files(t, r.path("usage")); len(got) != 0 || u.InstallID() != "" {
			t.Fatalf("usage files %v, install ID %q", got, u.InstallID())
		}
	})

	t.Run("a day's counts go as one report once the UTC day is over", func(t *testing.T) {
		r, c := folder(t, answered)
		u := NewUsage(r, organizationLicense)
		id := u.InstallID()
		if parsed, err := uuid.Parse(id); err != nil || parsed.Version() != 4 {
			t.Fatalf("install ID %q: %v", id, err)
		}
		for range 3 {
			u.Count(reportv1.Feature_FEATURE_QUERIES_RUN)
		}
		u.Engine("sqlite")
		u.Engine("postgresql")
		u.Engine("sqlite")
		flush(u)
		if len(files(t, r.path("usage"))) != 1 || len(usageReports(r)) != 0 {
			t.Fatal("today's counts are not kept in its file alone")
		}
		c.add(10 * time.Hour)
		u.Count(reportv1.Feature_FEATURE_EXPORTS)
		reports := usageReports(r)
		if len(reports) != 1 {
			t.Fatalf("%d usage reports", len(reports))
		}
		report := reports[0]
		if report.GetInstallId() != id || !report.GetDayStartTime().AsTime().Equal(day0.Truncate(24*time.Hour)) || report.GetLicense() != reportv1.LicenseKind_LICENSE_KIND_ORGANIZATION {
			t.Fatalf("report = %v", report)
		}
		if strings.Join(report.GetEngines(), ",") != "postgresql,sqlite" || count(report, reportv1.Feature_FEATURE_QUERIES_RUN) != 3 || count(report, reportv1.Feature_FEATURE_APP_STARTS) != 1 || count(report, reportv1.Feature_FEATURE_EXPORTS) != 0 {
			t.Fatalf("report = %v", report)
		}
		for _, f := range report.GetFeatures() {
			if f.GetCount() == 0 {
				t.Fatalf("an unused feature was sent: %v", f)
			}
		}
	})

	t.Run("a past day's file is queued at start, and today's taken up", func(t *testing.T) {
		r, c := folder(t, answered)
		u := NewUsage(r, organizationLicense)
		u.Count(reportv1.Feature_FEATURE_CHARTS_DRAWN)
		flush(u)
		c.add(24 * time.Hour)
		next := NewUsage(r, organizationLicense)
		if reports := usageReports(r); len(reports) != 1 || count(reports[0], reportv1.Feature_FEATURE_CHARTS_DRAWN) != 1 {
			t.Fatalf("reports = %v", reports)
		}
		flush(next)
		later := NewUsage(r, organizationLicense)
		flush(later)
		c.add(24 * time.Hour)
		later.Count(reportv1.Feature_FEATURE_EXPORTS)
		if reports := usageReports(r); len(reports) != 2 || count(reports[1], reportv1.Feature_FEATURE_APP_STARTS) != 2 {
			t.Fatalf("two starts in a day were not one day's: %v", reports)
		}
	})

	t.Run("a day found before the screen is answered goes once analytics are on", func(t *testing.T) {
		r, _ := folder(t, config.Reporting{})
		yesterday := &reportv1.UsageReport{}
		feature := &reportv1.FeatureCount{}
		feature.SetFeature(reportv1.Feature_FEATURE_QUERIES_RUN)
		feature.SetCount(7)
		yesterday.SetFeatures([]*reportv1.FeatureCount{feature})
		if err := writeMessage(r.path("usage", "2026-11-25.json"), yesterday); err != nil {
			t.Fatal(err)
		}
		u := NewUsage(r, organizationLicense)
		if len(usageReports(r)) != 0 {
			t.Fatal("an unanswered screen queued usage")
		}
		answer(t, r, answered)
		u.Apply()
		if reports := usageReports(r); len(reports) != 1 || count(reports[0], reportv1.Feature_FEATURE_QUERIES_RUN) != 7 || reports[0].GetInstallId() == "" {
			t.Fatalf("reports = %v", reports)
		}
	})

	t.Run("analytics off deletes the ID, the counts, and the usage waiting", func(t *testing.T) {
		r, c := folder(t, answered)
		u := NewUsage(r, organizationLicense)
		u.Count(reportv1.Feature_FEATURE_QUERIES_RUN)
		flush(u)
		c.add(24 * time.Hour)
		u.Count(reportv1.Feature_FEATURE_QUERIES_RUN)
		flush(u)
		if len(usageReports(r)) != 1 || len(files(t, r.path("usage"))) != 1 {
			t.Fatal("the test's day did not queue")
		}
		answer(t, r, config.Reporting{CrashReports: true, Chosen: answered.Chosen})
		u.Apply()
		if _, err := os.Stat(r.path("usage", installIDFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the install ID outlived analytics")
		}
		if len(usageReports(r)) != 0 || len(files(t, r.path("usage"))) != 0 || u.InstallID() != "" {
			t.Fatal("usage outlived analytics")
		}
		u.Count(reportv1.Feature_FEATURE_QUERIES_RUN)
		flush(u)
		if len(files(t, r.path("usage"))) != 0 {
			t.Fatal("analytics off still counted")
		}
		if err := u.ResetInstallID(); !errors.Is(err, ErrAnalyticsOff) {
			t.Fatalf("reset with analytics off: %v", err)
		}
		answer(t, r, answered)
		u.Apply()
		if u.InstallID() == "" {
			t.Fatal("analytics on again made no ID")
		}
	})

	t.Run("Reset makes a new ID", func(t *testing.T) {
		r, _ := folder(t, answered)
		u := NewUsage(r, organizationLicense)
		before := u.InstallID()
		if err := u.ResetInstallID(); err != nil {
			t.Fatal(err)
		}
		if after := u.InstallID(); after == "" || after == before {
			t.Fatalf("before %q, after %q", before, after)
		}
	})

	t.Run("a call that succeeds counts its feature, a failure nothing", func(t *testing.T) {
		r, c := folder(t, answered)
		u := NewUsage(r, organizationLicense)
		connected := dbselectv1.ConnectResponse_builder{Connection: dbselectv1.Connection_builder{
			Engine:  dbselectv1.Engine_ENGINE_MYSQL.Enum(),
			SshHost: proto.String("bastion"),
		}.Build()}.Build()
		unsaved := dbselectv1.CreateChartResponse_builder{Chart: dbselectv1.Chart_builder{Saved: proto.Bool(false)}.Build()}.Build()
		saved := dbselectv1.CreateChartResponse_builder{Chart: dbselectv1.Chart_builder{Saved: proto.Bool(true)}.Build()}.Build()
		calls := []struct {
			procedure string
			sent      any
			err       error
		}{
			{procedure: dbselectv1connect.DbSelectServiceConnectProcedure, sent: connected},
			{procedure: dbselectv1connect.DbSelectServiceExecuteQueryProcedure},
			{procedure: dbselectv1connect.DbSelectServiceExecuteQueryProcedure, err: connect.NewError(connect.CodeInvalidArgument, "no")},
			{procedure: dbselectv1connect.ChartServiceCreateChartProcedure, sent: unsaved},
			{procedure: dbselectv1connect.ChartServiceCreateChartProcedure, sent: saved},
			{procedure: dbselectv1connect.DbSelectServiceGetRowsProcedure},
		}
		for _, call := range calls {
			handler := u.Intercept(func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
				if call.sent != nil {
					if err := stream.Send(call.sent); err != nil {
						return err
					}
				}
				return call.err
			})
			if err := handler(t.Context(), connect.Spec{Procedure: call.procedure}, discardStream{}); !errors.Is(err, call.err) {
				t.Fatal(err)
			}
		}
		flush(u)
		c.add(24 * time.Hour)
		u.Count(reportv1.Feature_FEATURE_EXPORTS)
		reports := usageReports(r)
		if len(reports) != 1 {
			t.Fatalf("%d reports", len(reports))
		}
		want := map[reportv1.Feature]int64{
			reportv1.Feature_FEATURE_APP_STARTS:         1,
			reportv1.Feature_FEATURE_CONNECTIONS_OPENED: 1,
			reportv1.Feature_FEATURE_SSH_TUNNELS:        1,
			reportv1.Feature_FEATURE_QUERIES_RUN:        1,
			reportv1.Feature_FEATURE_CHARTS_SAVED:       1,
		}
		if len(reports[0].GetFeatures()) != len(want) || strings.Join(reports[0].GetEngines(), ",") != "mysql" {
			t.Fatalf("report = %v", reports[0])
		}
		for feature, n := range want {
			if got := count(reports[0], feature); got != n {
				t.Errorf("%v = %d, want %d", feature, got, n)
			}
		}
	})
}

type discardStream struct{}

func (discardStream) Receive(any) error  { return nil }
func (discardStream) SendHeaders() error { return nil }
func (discardStream) Send(any) error     { return nil }
