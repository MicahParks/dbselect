package enginetest

import (
	"errors"
	"slices"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Job is the listed job of a schema and name, or nil.
func Job(jobs engine.Jobs, schema, name string) *dbselectv1.ServerJob {
	i := slices.IndexFunc(jobs.Jobs, func(j *dbselectv1.ServerJob) bool {
		return j.GetKey().GetSchema() == schema && j.GetKey().GetName() == name
	})
	if i < 0 {
		return nil
	}
	return jobs.Jobs[i]
}

// JobWhen lists db's jobs until the one of a schema and name is as wanted, for wait at most: a scheduler writes what
// a run did after it ends.
func JobWhen(t *testing.T, db engine.JobKeeper, schema, name string, wait time.Duration, want func(*dbselectv1.ServerJob) bool) *dbselectv1.ServerJob {
	t.Helper()
	var last *dbselectv1.ServerJob
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		jobs, err := db.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if last = Job(jobs, schema, name); last != nil && want(last) {
			return last
		}
	}
	t.Fatalf("job %s was not as wanted in %s: %v", name, wait, last)
	return nil
}

// JobRefused holds a job a login may not change to the server's refusal of each way to change it, in the server's
// own words.
func JobRefused(t *testing.T, db engine.DB, key *dbselectv1.ServerJobKey) {
	t.Helper()
	refused := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s was not refused", what)
		} else if db.Describe(err).GetMessage() == "" && !errors.Is(err, engine.ErrJobNotFound) {
			t.Errorf("%s: %v, which is not the database's own refusal", what, err)
		}
	}
	for _, enabled := range []bool{false, true} {
		_, err := db.(engine.JobKeeper).SetJobEnabled(t.Context(), key, enabled)
		refused("a change by a login without the right", err)
	}
	if runner, ok := db.(engine.JobRunner); ok {
		_, err := runner.RunJob(t.Context(), key)
		refused("a run by a login without the right", err)
	}
}
