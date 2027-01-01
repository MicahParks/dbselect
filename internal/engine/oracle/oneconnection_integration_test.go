package oracle

import (
	"context"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestOneConnection(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		url := s.url()
		if url == "" {
			t.Skipf("%s is not set", s.env)
		}
		narrow := func(url string) engine.DB {
			t.Helper()
			db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, PoolSize: 1, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			return db
		}
		enginetest.OneConnection(t, enginetest.Narrow{
			DB: narrow(url), Schema: "DBSELECT", Fold: strings.ToUpper,
			Drop: []string{"DROP TABLE one_children PURGE", "DROP TABLE one_parents PURGE"},
		})
		// A login that may not read the counters is told the grant, which names the login.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		plain := narrow(strings.Replace(url, "//dbselect:", "//dbselect_plain:", 1)).(engine.IndexReporter)
		facts, err := plain.IndexFacts(ctx, []string{"DBSELECT"}, func(dbselectv1.IndexReportStep) {})
		if err != nil {
			t.Fatal(err)
		}
		if len(facts.Gaps) == 0 {
			t.Error("the login reads the counters")
		}
		for _, gap := range facts.Gaps {
			if gap.GetStep() == dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE && !strings.Contains(gap.GetRemedy(), "DBSELECT_PLAIN") {
				t.Errorf("the gap does not name the login: %v", gap)
			}
		}
	})
}
