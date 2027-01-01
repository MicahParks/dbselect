package mysql

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const jobSchema = "dbselect_jobs"

// serverOf is the engine under the type its server's own capabilities are on.
func serverOf(t *testing.T, db engine.DB) *DB {
	t.Helper()
	switch d := db.(type) {
	case *MySQL:
		return d.DB
	case *MariaDB:
		return d.DB
	}
	t.Fatalf("opened %T", db)
	return nil
}

func TestJobs(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			testJobs(t, raw, server.want == dbselectv1.Engine_ENGINE_MARIADB)
		})
	}
}

func testJobs(t *testing.T, raw string, mariadb bool) {
	admin := serverOf(t, enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect")))
	drop := []string{"DROP DATABASE IF EXISTS " + jobSchema, "DROP USER IF EXISTS 'dbselect_jobs_owner'@'%'", "DROP USER IF EXISTS 'dbselect_jobs_blind'@'%'"}
	enginetest.Exec(t, admin, drop...)
	t.Cleanup(func() { enginetest.Exec(t, admin, drop...) })
	enginetest.Exec(t, admin,
		"CREATE DATABASE "+jobSchema,
		"CREATE USER 'dbselect_jobs_owner'@'%' IDENTIFIED BY 'dbselect'", "GRANT ALL ON "+jobSchema+".* TO 'dbselect_jobs_owner'@'%'",
		"CREATE USER 'dbselect_jobs_blind'@'%' IDENTIFIED BY 'dbselect'", "GRANT SELECT ON "+jobSchema+".* TO 'dbselect_jobs_blind'@'%'",
		"USE "+jobSchema, "SET time_zone = '+05:30', sql_mode = 'ANSI_QUOTES'",
		"CREATE DEFINER = 'dbselect_jobs_owner'@'%' EVENT failing ON SCHEDULE EVERY 1 SECOND COMMENT 'fails' DO INSERT INTO nowhere VALUES (1)",
		"CREATE EVENT slow ON SCHEDULE EVERY 1 DAY DO DO SLEEP(6)",
		"CREATE EVENT `never ran` ON SCHEDULE EVERY 2 WEEK STARTS '2037-01-02 03:04:05' ENDS '2037-12-31 00:00:00' DO SELECT 1",
		"CREATE EVENT `off` ON SCHEDULE EVERY '1:30' HOUR_MINUTE STARTS '2026-01-01 00:00:00' DISABLE DO SELECT 1",
		"CREATE EVENT once ON SCHEDULE AT '2037-05-06 07:08:09' DO SELECT 1",
	)
	jobs, err := admin.Jobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	runs := jobs.Scheduler.GetState() == dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING
	t.Logf("%s: the event scheduler runs: %v; the server's clock reads %s %s", admin.info.ServerVersion, runs, jobs.ReadTime.GetClock(), jobs.ReadTime.GetZone())
	if !runs && (jobs.Scheduler.GetReason() == "" || !strings.HasPrefix(jobs.Scheduler.GetRemedy(), "SET GLOBAL")) {
		t.Errorf("a stopped scheduler = %v", jobs.Scheduler)
	}
	if jobs.Scheduler.GetHidden() != "" {
		t.Errorf("root is told events are hidden: %q", jobs.Scheduler.GetHidden())
	}

	schedules := map[string]struct {
		text, next string
		enabled    bool
	}{
		"never ran": {text: "EVERY 2 WEEK STARTS '2037-01-02 03:04:05' ENDS '2037-12-31 00:00:00'", next: "2037-01-02T03:04:05", enabled: true},
		"off":       {text: "EVERY '1:30' HOUR_MINUTE STARTS '2026-01-01 00:00:00'"},
		"once":      {text: "AT '2037-05-06 07:08:09'", next: "2037-05-06T07:08:09", enabled: true},
	}
	for name, want := range schedules {
		job := enginetest.Job(jobs, jobSchema, name)
		next := want.next
		if !runs {
			next = ""
		}
		if job.GetSchedules()[0].GetText() != want.text || job.GetNextRunTime().GetClock() != next || job.GetEnabled() != want.enabled || job.GetLastRun() != nil || job.GetCreateTime() == nil {
			t.Errorf("%s = %v", name, job)
		}
		if next != "" && job.GetNextRunTime().GetZone() != "+05:30" {
			t.Errorf("%s runs in the zone %q", name, job.GetNextRunTime().GetZone())
		}
	}

	t.Run("runs", func(t *testing.T) {
		if !runs {
			t.Skip("the event scheduler is off")
		}
		failing := enginetest.JobWhen(t, admin, jobSchema, "failing", 10*time.Second, func(j *dbselectv1.ServerJob) bool {
			return j.GetLastRun() != nil && (mariadb || j.GetLastRun().GetOutcome() == dbselectv1.JobOutcome_JOB_OUTCOME_FAILED)
		})
		last := failing.GetLastRun()
		if last.GetStartTime().GetZone() != "+05:30" || last.GetStartTime().GetInstant() == nil || failing.GetNextRunTime() == nil {
			t.Errorf("an event that ran = %v", failing)
		}
		if mariadb {
			if last.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_UNSPECIFIED {
				t.Errorf("MariaDB does not say how an event went, and it is shown as %v", last)
			}
		} else if !strings.Contains(last.GetMessage(), "nowhere' doesn't exist") {
			t.Errorf("the error = %q", last.GetMessage())
		}
		if !mariadb {
			slow := enginetest.Job(jobs, jobSchema, "slow")
			if slow.GetLastRun() == nil || !slow.GetRunning() {
				slow = enginetest.JobWhen(t, admin, jobSchema, "slow", 5*time.Second, func(j *dbselectv1.ServerJob) bool { return j.GetRunning() })
			}
			if slow.GetLastRun().GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING {
				t.Errorf("an event running = %v", slow)
			}
			enginetest.JobWhen(t, admin, jobSchema, "slow", 10*time.Second, func(j *dbselectv1.ServerJob) bool { return !j.GetRunning() })
		}
		history, err := admin.JobRuns(t.Context(), failing.GetKey(), 2)
		if err != nil || history.Note == "" || mariadb != (len(history.Runs) == 0) {
			t.Fatalf("history = %v, %v", history, err)
		}
		for _, run := range history.Runs {
			if run.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_FAILED || !strings.HasPrefix(run.GetMessage(), "Table ") {
				t.Errorf("run = %v", run)
			}
		}
	})

	t.Run("enable and disable change nothing else", func(t *testing.T) {
		key := enginetest.Job(jobs, jobSchema, "failing").GetKey()
		before := described(t, admin)
		for _, enabled := range []bool{false, true} {
			if _, err := admin.SetJobEnabled(t.Context(), key, enabled); err != nil {
				t.Fatal(err)
			}
			listed, err := admin.Jobs(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if job := enginetest.Job(listed, jobSchema, "failing"); job.GetEnabled() != enabled || job.GetOwner() != "dbselect_jobs_owner@%" {
				t.Errorf("enabled %v left %v", enabled, job)
			}
			if after := described(t, admin); !slices.Equal(after, before) {
				t.Errorf("enabled %v changed\n%q\nto\n%q", enabled, before, after)
			}
		}
		if _, err := admin.SetJobEnabled(t.Context(), dbselectv1.ServerJobKey_builder{Schema: new(jobSchema), Name: new("gone")}.Build(), true); err != engine.ErrJobNotFound {
			t.Errorf("an event that is not there: %v", err)
		}
	})

	t.Run("a disable holds as the event starts", func(t *testing.T) {
		if !runs {
			t.Skip("the event scheduler is off")
		}
		const count = 60
		event := func(i int) string { return "each second " + strconv.Itoa(i) }
		var made, dropped []string
		for i := range count {
			made = append(made, "CREATE EVENT "+quote(jobSchema, event(i))+" ON SCHEDULE EVERY 1 SECOND DO DO 0")
			dropped = append(dropped, "DROP EVENT "+quote(jobSchema, event(i)))
		}
		enginetest.Exec(t, admin, made...)
		defer enginetest.Exec(t, admin, dropped...)
		enginetest.JobWhen(t, admin, jobSchema, event(count-1), 10*time.Second, func(j *dbselectv1.ServerJob) bool { return j.GetLastRun() != nil })
		wide, err := Driver{}.Open(t.Context(), engine.Params{URL: enginetest.As(t, raw, "root", "dbselect"), PoolSize: 20, ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer wide.Close()
		var disables sync.WaitGroup
		ended := make([]string, count)
		for i := range count {
			disables.Go(func() {
				time.Sleep(time.Duration(i) * time.Second / count)
				said, proof, err := serverOf(t, wide).setEventEnabled(t.Context(), dbselectv1.ServerJobKey_builder{Schema: new(jobSchema), Name: new(event(i))}.Build(), false)
				ended[i] = fmt.Sprintf("proof: %s; the customer was told %q", proof, said)
				if err != nil {
					t.Error(err)
				}
				// MySQL shows what its scheduler holds, and MariaDB only that another event ran.
				if said != "" && !mariadb {
					t.Errorf("the disable of %q said %q", event(i), said)
				}
			})
		}
		disables.Wait()
		jobs, err := admin.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for i := range count {
			if enginetest.Job(jobs, jobSchema, event(i)).GetEnabled() {
				t.Errorf("%q was disabled and is enabled; %s", event(i), ended[i])
			}
		}
	})

	t.Run("a login without the rights", func(t *testing.T) {
		raw := strings.TrimSuffix(raw, "/dbselect") + "/" + jobSchema
		blind := serverOf(t, enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "dbselect_jobs_blind", "dbselect")))
		seen, err := blind.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(seen.Jobs) != 0 || seen.Scheduler.GetHidden() == "" || seen.Scheduler.GetGrant() != "GRANT EVENT ON *.* TO `dbselect_jobs_blind`@`%`;" {
			t.Errorf("a login without EVENT sees %d events, told %v", len(seen.Jobs), seen.Scheduler)
		}
		enginetest.Exec(t, admin, strings.TrimSuffix(seen.Scheduler.GetGrant(), ";"))
		// The server applies the grant to the login's next connection, and the list it has until then is still not whole.
		if seen, err = blind.Jobs(t.Context()); err != nil || len(seen.Jobs) != 0 || seen.Scheduler.GetHidden() == "" {
			t.Errorf("connected before the grant it sees %d events, told %v, %v", len(seen.Jobs), seen.Scheduler, err)
		}
		again := serverOf(t, enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "dbselect_jobs_blind", "dbselect")))
		if seen, err = again.Jobs(t.Context()); err != nil || enginetest.Job(seen, jobSchema, "failing") == nil || seen.Scheduler.GetHidden() != "" {
			t.Errorf("after the grant it sees %d events, told %v, %v", len(seen.Jobs), seen.Scheduler, err)
		}
		// ALTER EVENT without a definer would let this login take root's event over.
		owner := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "dbselect_jobs_owner", "dbselect"))
		enginetest.JobRefused(t, owner, enginetest.Job(jobs, jobSchema, "once").GetKey())
		for _, enabled := range []bool{false, true} {
			if _, err := serverOf(t, owner).SetJobEnabled(t.Context(), enginetest.Job(jobs, jobSchema, "failing").GetKey(), enabled); err != nil {
				t.Errorf("enabled %v, an event of the login's own: %v", enabled, err)
			}
		}
		if history, err := serverOf(t, owner).JobRuns(t.Context(), enginetest.Job(jobs, jobSchema, "failing").GetKey(), 5); err != nil || len(history.Runs) != 0 || history.Note == "" {
			t.Errorf("history without the error log = %v, %v", history, err)
		}
		listed, err := serverOf(t, owner).Jobs(t.Context())
		if err != nil || len(listed.Jobs) != 5 {
			t.Errorf("the owner sees %d events, %v", len(listed.Jobs), err)
		}
	})
}

// described is every event as the server describes it, but for its state and when it last ran and was altered.
func described(t *testing.T, db *DB) []string {
	t.Helper()
	return describedIn(t, db, jobSchema)
}

func describedIn(t *testing.T, db *DB, schema string) []string {
	t.Helper()
	rows, err := db.db.QueryContext(t.Context(), `SELECT CONCAT_WS('|', EVENT_NAME, DEFINER, TIME_ZONE, EVENT_DEFINITION, EVENT_TYPE, EXECUTE_AT,
		INTERVAL_VALUE, INTERVAL_FIELD, SQL_MODE, STARTS, ENDS, ON_COMPLETION, CREATED, EVENT_COMMENT, ORIGINATOR, CHARACTER_SET_CLIENT, COLLATION_CONNECTION, DATABASE_COLLATION)
		FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ? ORDER BY EVENT_NAME`, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s sql.NullString
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s.String)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	return out
}
