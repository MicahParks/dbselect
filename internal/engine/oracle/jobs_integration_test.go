package oracle

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const jobOwner = "DBSELECT_JOBS"

func TestJobs(t *testing.T) {
	t.Parallel()
	eachEnd(t, testJobs)
}

func testJobs(t *testing.T, s server) {
	admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")).(*DB)
	drop := []string{"DROP USER dbselect_jobs CASCADE"}
	enginetest.Try(t, admin, drop...)
	t.Cleanup(func() { enginetest.Try(t, admin, drop...) })
	enginetest.Exec(t, admin, "CREATE USER dbselect_jobs IDENTIFIED BY dbselect", "GRANT CREATE SESSION, CREATE JOB TO dbselect_jobs")
	owner := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "dbselect_jobs", "dbselect")).(*DB)
	// A schedule without a minute runs at once where its hour is now.
	hour := time.Now().UTC().Add(12 * time.Hour).Hour()
	nightly := fmt.Sprintf("FREQ=DAILY;BYHOUR=%d", hour)
	made := `BEGIN
  DBMS_SCHEDULER.CREATE_SCHEDULE('NIGHTLY', repeat_interval => '` + nightly + `');
  DBMS_SCHEDULER.CREATE_PROGRAM('SWEEP', 'PLSQL_BLOCK', 'BEGIN NULL; END;', enabled => TRUE);
  DBMS_SCHEDULER.CREATE_JOB('FAILING', 'PLSQL_BLOCK', 'BEGIN RAISE_APPLICATION_ERROR(-20001, ''boom''); END;',
    start_date => TO_TIMESTAMP_TZ('2026-01-01 02:00:00 America/New_York', 'YYYY-MM-DD HH24:MI:SS TZR'), repeat_interval => 'FREQ=DAILY;BYHOUR=2;BYMINUTE=0;BYSECOND=0', enabled => TRUE, comments => 'fails');
  DBMS_SCHEDULER.CREATE_JOB('"slow one"', 'PLSQL_BLOCK', 'BEGIN DBMS_SESSION.SLEEP(6); END;', repeat_interval => 'SYSTIMESTAMP + INTERVAL ''1'' DAY', start_date => TO_TIMESTAMP_TZ('2099-01-01 00:00:00 UTC', 'YYYY-MM-DD HH24:MI:SS TZR'), enabled => TRUE);
  DBMS_SCHEDULER.CREATE_JOB('OFF', 'PLSQL_BLOCK', 'BEGIN NULL; END;', repeat_interval => 'FREQ=HOURLY', enabled => FALSE);
  DBMS_SCHEDULER.CREATE_JOB('ONCE', 'PLSQL_BLOCK', 'BEGIN NULL; END;', start_date => TO_TIMESTAMP_TZ('2099-05-06 07:08:09 +05:30', 'YYYY-MM-DD HH24:MI:SS TZR'), repeat_interval => NULL, enabled => TRUE);
  DBMS_SCHEDULER.CREATE_JOB('NAMED', program_name => 'SWEEP', schedule_name => 'NIGHTLY', enabled => TRUE);
  DBMS_SCHEDULER.CREATE_JOB('AT_ONCE', 'PLSQL_BLOCK', 'BEGIN NULL; END;', repeat_interval => NULL, enabled => FALSE);
END;`
	if _, err := owner.db.ExecContext(t.Context(), made); err != nil {
		t.Fatal(err)
	}
	// The log outlives a dropped job, and an earlier run of this test made jobs of these names.
	for _, name := range []string{"FAILING", `"slow one"`, "OFF"} {
		if _, err := admin.db.ExecContext(t.Context(), "BEGIN DBMS_SCHEDULER.PURGE_LOG(job_name => :1); END;", jobOwner+"."+name); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := admin.Jobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %s %s; the server's clock reads %s %s", s.release, jobs.Scheduler.GetName(), jobs.Scheduler.GetState(), jobs.ReadTime.GetClock(), jobs.ReadTime.GetZone())
	if jobs.Scheduler.GetState() != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING || jobs.Scheduler.GetHidden() != "" {
		t.Errorf("scheduler = %v", jobs.Scheduler)
	}
	if !slices.ContainsFunc(jobs.Jobs, func(j *dbselectv1.ServerJob) bool { return j.GetSystem() }) {
		t.Error("none of Oracle's own jobs is told from the rest")
	}
	schedules := map[string]struct{ text, next, zone string }{
		"FAILING":  {text: "FREQ=DAILY;BYHOUR=2;BYMINUTE=0;BYSECOND=0", next: "T02:00:00", zone: "AMERICA/NEW_YORK"},
		"slow one": {text: "SYSTIMESTAMP + INTERVAL '1' DAY", next: "2099-01-01T00:00:00", zone: "UTC"},
		"OFF":      {text: "FREQ=HOURLY"},
		"ONCE":     {text: "Once, at 2099-05-06 07:08:09 +05:30", next: "2099-05-06T07:08:09", zone: "+05:30"},
		"NAMED":    {text: nightly, next: fmt.Sprintf("T%02d:", hour)},
		"AT_ONCE":  {text: "Once, as soon as it is enabled"},
	}
	for name, want := range schedules {
		job := enginetest.Job(jobs, jobOwner, name)
		if len(job.GetSchedules()) != 1 || job.GetSchedules()[0].GetText() != want.text || job.GetLastRun() != nil || job.GetEnabled() != (want.next != "") || (job.GetNextRunTime() == nil) != (want.next == "") {
			t.Errorf("%s = %v", name, job)
			continue
		}
		next := job.GetNextRunTime()
		if !strings.Contains(next.GetClock(), want.next) || want.zone != "" && !strings.EqualFold(next.GetZone(), want.zone) {
			t.Errorf("%s runs next at %v, want %v", name, next, want)
		}
	}
	if step := enginetest.Job(jobs, jobOwner, "NAMED").GetSteps()[0]; step.GetCommand() != "BEGIN NULL; END;" || step.GetName() != jobOwner+".SWEEP" || step.GetKind() != "PLSQL_BLOCK" {
		t.Errorf("a program's step = %v", step)
	}
	failing, slow, off := enginetest.Job(jobs, jobOwner, "FAILING").GetKey(), enginetest.Job(jobs, jobOwner, "slow one").GetKey(), enginetest.Job(jobs, jobOwner, "OFF").GetKey()

	t.Run("run now", func(t *testing.T) {
		for range 2 {
			if _, err := admin.RunJob(t.Context(), failing); err != nil {
				t.Fatal(err)
			}
			enginetest.JobWhen(t, admin, jobOwner, "FAILING", time.Minute, func(j *dbselectv1.ServerJob) bool { return !j.GetRunning() && j.GetLastRun().GetId() != "" })
		}
		job := enginetest.JobWhen(t, admin, jobOwner, "FAILING", time.Minute, func(j *dbselectv1.ServerJob) bool {
			runs, err := admin.JobRuns(t.Context(), failing, 50)
			return err == nil && len(runs.Runs) == 2 && runs.Runs[0].GetId() == j.GetLastRun().GetId() && !j.GetRunning()
		})
		if last := job.GetLastRun(); last.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_FAILED || !strings.HasPrefix(last.GetMessage(), "ORA-20001: boom") || last.GetStartTime().GetInstant() == nil || !job.GetEnabled() {
			t.Errorf("a failed run = %v", job)
		}
		one, err := admin.JobRuns(t.Context(), failing, 1)
		if err != nil || !one.More || len(one.Runs) != 1 || one.Runs[0].GetId() != job.GetLastRun().GetId() {
			t.Errorf("the newest run alone = %v, %v", one, err)
		}
		// A disabled job runs once and stays disabled.
		if _, err := admin.RunJob(t.Context(), off); err != nil {
			t.Fatal(err)
		}
		ran := enginetest.JobWhen(t, admin, jobOwner, "OFF", time.Minute, func(j *dbselectv1.ServerJob) bool { return j.GetLastRun().GetId() != "" })
		if ran.GetEnabled() || ran.GetLastRun().GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED || ran.GetNextRunTime() != nil {
			t.Errorf("a disabled job that ran = %v", ran)
		}
	})
	t.Run("a job made again under a dropped one's name", func(t *testing.T) {
		again := "BEGIN DBMS_SCHEDULER.DROP_JOB('OFF'); DBMS_SCHEDULER.CREATE_JOB('OFF', 'PLSQL_BLOCK', 'BEGIN NULL; END;', repeat_interval => 'FREQ=HOURLY', enabled => FALSE); END;"
		if _, err := owner.db.ExecContext(t.Context(), again); err != nil {
			t.Fatal(err)
		}
		jobs, err := admin.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if last := enginetest.Job(jobs, jobOwner, "OFF").GetLastRun(); last != nil {
			t.Errorf("a job that never ran is given its namesake's run: %v", last)
		}
	})
	t.Run("running", func(t *testing.T) {
		if _, err := admin.RunJob(t.Context(), slow); err != nil {
			t.Fatal(err)
		}
		job := enginetest.JobWhen(t, admin, jobOwner, "slow one", time.Minute, func(j *dbselectv1.ServerJob) bool { return j.GetRunning() })
		if run := job.GetLastRun(); run.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING || run.GetStartTime() == nil {
			t.Errorf("a running job = %v", job)
		}
		for what, err := range map[string]error{"disable": second(admin.SetJobEnabled(t.Context(), slow, false)), "run": second(admin.RunJob(t.Context(), slow))} {
			if refused := admin.Describe(err); refused.GetCode() != "ORA-27478" {
				t.Errorf("%s of a running job: %v", what, err)
			}
		}
		enginetest.JobWhen(t, admin, jobOwner, "slow one", time.Minute, func(j *dbselectv1.ServerJob) bool { return !j.GetRunning() })
	})
	t.Run("enable and disable", func(t *testing.T) {
		for _, enabled := range []bool{false, true} {
			if _, err := admin.SetJobEnabled(t.Context(), slow, enabled); err != nil {
				t.Fatal(err)
			}
			jobs, err := admin.Jobs(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if job := enginetest.Job(jobs, jobOwner, "slow one"); job.GetEnabled() != enabled || (job.GetNextRunTime() != nil) != enabled || job.GetSchedules()[0].GetText() != schedules["slow one"].text {
				t.Errorf("enabled %v left %v", enabled, job)
			}
		}
	})
	t.Run("logins", func(t *testing.T) {
		// dbselect reads every job by SELECT_CATALOG_ROLE and may change none of another's.
		reader := open(t, s)
		jobs, err := reader.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		job := enginetest.Job(jobs, jobOwner, "FAILING")
		if jobs.Scheduler.GetHidden() != "" || !strings.Contains(job.GetRefusal(), jobOwner) || job.GetLastRun().GetMessage() == "" {
			t.Errorf("a login that reads every job sees %v", job)
		}
		enginetest.JobRefused(t, reader, job.GetKey())
		if _, err := owner.db.ExecContext(t.Context(), "GRANT ALTER ON FAILING TO dbselect"); err != nil {
			t.Fatal(err)
		}
		if jobs, err = reader.Jobs(t.Context()); err != nil || enginetest.Job(jobs, jobOwner, "FAILING").GetRefusal() != "" || enginetest.Job(jobs, jobOwner, "ONCE").GetRefusal() == "" {
			t.Errorf("a login granted ALTER on one job sees %v, %v", jobs.Jobs, err)
		}
		if _, err := reader.SetJobEnabled(t.Context(), job.GetKey(), true); err != nil {
			t.Errorf("a login granted ALTER on the job: %v", err)
		}
		own, err := owner.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if job := enginetest.Job(own, jobOwner, "FAILING"); own.Scheduler.GetHidden() == "" || own.Scheduler.GetGrant() != `GRANT SELECT_CATALOG_ROLE TO "DBSELECT_JOBS";` || job.GetRefusal() != "" || job.GetLastRun().GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_FAILED {
			t.Errorf("the owner sees %v, told %v", job, own.Scheduler)
		}
		if own.Scheduler.GetState() != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_UNSPECIFIED || own.Scheduler.GetReason() == "" {
			t.Errorf("a login that may not read the parameter is told %v", own.Scheduler)
		}
		if _, err := owner.RunJob(t.Context(), off); err != nil {
			t.Errorf("the owner's run: %v", err)
		}
		plain := openAs(t, s, "dbselect_plain", "")
		none, err := plain.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if enginetest.Job(none, jobOwner, "FAILING") != nil || none.Scheduler.GetHidden() == "" {
			t.Errorf("a login without the rights sees %v, told %v", none.Jobs, none.Scheduler)
		}
		enginetest.JobRefused(t, engine.DB(plain), failing)
	})
}

func second(_ string, err error) error { return err }
