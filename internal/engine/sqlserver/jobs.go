package sqlserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-sql/sqlexp"
	mssql "github.com/microsoft/go-mssqldb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const agentName = "SQL Server Agent"

// agentSQL is the server's clock, what the login may see of the Agent, and the Agent's own sessions: it holds
// several while it runs, on every platform, where sys.dm_server_services reads Stopped on Linux before 2022 of a
// server that runs. VIEW SERVER PERFORMANCE STATE is 2022's, and unknown is NULL before it.
const agentSQL = `
SELECT CAST(SERVERPROPERTY('EngineEdition') AS INT), CURRENT_TIMEZONE(), SYSDATETIME(), SYSUTCDATETIME(),
       SUSER_SNAME(), COALESCE(IS_SRVROLEMEMBER('sysadmin'), 0),
       CASE WHEN HAS_PERMS_BY_NAME(NULL, NULL, 'VIEW SERVER PERFORMANCE STATE') = 1
              OR HAS_PERMS_BY_NAME(NULL, NULL, 'VIEW SERVER STATE') = 1 THEN 1 ELSE 0 END,
       (SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE program_name LIKE 'SQLAgent%')`

// agentRolesSQL is the login's place in msdb's three concentric Agent roles.
const agentRolesSQL = `
EXEC msdb.sys.sp_executesql N'SELECT COALESCE(HAS_PERMS_BY_NAME(N''dbo.sp_help_job'', N''OBJECT'', N''EXECUTE''), 0),
       COALESCE(IS_MEMBER(N''SQLAgentReaderRole''), 0), COALESCE(IS_MEMBER(N''SQLAgentOperatorRole''), 0)'`

// jobsSQL lists the jobs through msdb's own procedures, which each Agent role may run and which show a login the
// jobs it may see: none of the roles may read the tables under them. Each job's steps and schedules follow a
// result of its id alone.
const jobsSQL = `
SET NOCOUNT ON;
EXEC msdb.dbo.sp_help_job;
EXEC msdb.dbo.sp_help_jobactivity;
DECLARE @id UNIQUEIDENTIFIER;
DECLARE jobs CURSOR LOCAL STATIC READ_ONLY FOR SELECT job_id FROM msdb.dbo.sysjobs_view;
OPEN jobs;
FETCH NEXT FROM jobs INTO @id;
WHILE @@FETCH_STATUS = 0
BEGIN
    SELECT CAST(@id AS NVARCHAR(36)) AS listed_job;
    EXEC msdb.dbo.sp_help_jobstep @job_id = @id;
    EXEC msdb.dbo.sp_help_jobschedule @job_id = @id;
    FETCH NEXT FROM jobs INTO @id;
END`

// agent is SQL Server Agent as the login sees it.
type agent struct {
	clock, utc time.Time
	zone       string
	login      string
	// absent is an edition with no Agent.
	absent bool
	runs   bool
	// unseen is an Agent this login may not see running or stopped.
	unseen bool
	// lists, seesAll, and operates are what the login may do: list jobs, see every one, and change every one.
	lists, seesAll, operates bool
}

func (d *DB) agent(ctx context.Context) (agent, error) {
	var a agent
	var edition, sessions int
	var sysadmin, seesSessions bool
	err := d.row(ctx, agentSQL).Scan(&edition, &a.zone, &a.clock, &a.utc, &a.login, &sysadmin, &seesSessions, &sessions)
	if err != nil {
		return agent{}, fmt.Errorf("failed to read SQL Server Agent's state: %w", err)
	}
	// Express, Azure SQL Database, and Synapse.
	a.absent = slices.Contains([]int{4, 5, 6, 11}, edition)
	if a.absent {
		return a, nil
	}
	// A managed instance's Agent always runs.
	a.runs = edition == 8 || sessions > 0
	a.unseen = !a.runs && !seesSessions
	err = d.row(ctx, agentRolesSQL).Scan(&a.lists, &a.seesAll, &a.operates)
	// 916 is a login msdb does not let in.
	var refused mssql.Error
	if err != nil && (!errors.As(err, &refused) || refused.Number != 916) {
		return agent{}, fmt.Errorf("failed to read the login's roles in msdb: %w", err)
	}
	a.lists, a.seesAll, a.operates = a.lists || sysadmin, a.seesAll || sysadmin, a.operates || sysadmin
	return a, nil
}

func (a agent) scheduler() *dbselectv1.JobScheduler {
	s := dbselectv1.JobScheduler_builder{Name: proto.String(agentName)}.Build()
	switch {
	case a.absent:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_MISSING)
		s.SetReason("This edition of SQL Server has no Agent, so it runs no scheduled jobs.")
		return s
	case a.runs:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING)
	case a.unseen:
		s.SetReason("This login may not see whether SQL Server Agent is running, which takes VIEW SERVER STATE.")
	default:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("No job below runs until it is started, from the server's services: dbSelect cannot start it.")
	}
	switch {
	case a.seesAll:
		return s
	case a.lists:
		s.SetHidden("This login sees only the jobs it owns. The server may run others.")
	default:
		s.SetHidden("This login may see no job: it is in none of msdb's roles SQLAgentUserRole, SQLAgentReaderRole, and SQLAgentOperatorRole.")
	}
	login := quote(a.login)
	s.SetGrant("USE msdb;\nIF USER_ID(" + nLiteral(a.login) + ") IS NULL CREATE USER " + login + " FOR LOGIN " + login +
		";\nALTER ROLE SQLAgentReaderRole ADD MEMBER " + login + ";")
	return s
}

func (a agent) time(date, clock int) *dbselectv1.ServerTime {
	return engine.ServerTime(agentTime(date, clock), a.zone, time.Time{})
}

// agentTime is a time as msdb keeps it, YYYYMMDD and HHMMSS: zero where the date is.
func agentTime(date, clock int) time.Time {
	if date == 0 {
		return time.Time{}
	}
	return time.Date(date/10000, time.Month(date/100%100), date%100, clock/10000, clock/100%100, clock%100, 0, time.UTC)
}

// agentDuration is a run's length as msdb keeps it, HHMMSS, its hours past 99 where it ran so long.
func agentDuration(n int) *durationpb.Duration {
	return durationpb.New(time.Duration(n/10000)*time.Hour + time.Duration(n/100%100)*time.Minute + time.Duration(n%100)*time.Second)
}

// Jobs lists the Agent's jobs this login may see.
func (d *DB) Jobs(ctx context.Context) (engine.Jobs, error) {
	a, err := d.agent(ctx)
	if err != nil {
		return engine.Jobs{}, err
	}
	out := engine.Jobs{Scheduler: a.scheduler(), ReadTime: engine.ServerTime(a.clock, a.zone, a.utc)}
	if a.absent || !a.lists {
		return out, nil
	}
	sets, err := d.recordSets(ctx, jobsSQL)
	if err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read SQL Server Agent's jobs: %w", err)
	}
	if len(sets) < 2 {
		return engine.Jobs{}, errors.New("msdb's procedures listed no jobs")
	}
	activity := make(map[string]record)
	for _, r := range sets[1] {
		activity[r.id("job_id")] = r
	}
	byID := make(map[string]*dbselectv1.ServerJob)
	var failed []*dbselectv1.ServerJob
	for _, r := range sets[0] {
		job := a.job(r, activity[r.id("job_id")])
		byID[job.GetKey().GetId()] = job
		out.Jobs = append(out.Jobs, job)
		if job.GetLastRun().GetOutcome() == dbselectv1.JobOutcome_JOB_OUTCOME_FAILED {
			failed = append(failed, job)
		}
	}
	for i := 2; i+2 < len(sets); i += 3 {
		// A job made since the first result is in no earlier one.
		job := byID[sets[i][0].id("listed_job")]
		if job == nil {
			continue
		}
		for _, r := range sets[i+1] {
			job.SetSteps(append(job.GetSteps(), stepOf(r)))
		}
		for _, r := range sets[i+2] {
			job.SetSchedules(append(job.GetSchedules(), dbselectv1.ServerJobSchedule_builder{
				Text:     proto.String(scheduleText(r)),
				Name:     proto.String(r.text("schedule_name")),
				Disabled: proto.Bool(r.number("enabled") == 0),
			}.Build()))
		}
	}
	if err := d.lastErrors(ctx, a, failed); err != nil {
		return engine.Jobs{}, err
	}
	return out, nil
}

// lastErrors gives each failed job its last run as the history keeps it: only the failed step's row holds the error.
func (d *DB) lastErrors(ctx context.Context, a agent, failed []*dbselectv1.ServerJob) error {
	if len(failed) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("SET NOCOUNT ON;\n")
	for _, job := range failed {
		date, _, _ := strings.Cut(job.GetLastRun().GetStartTime().GetClock(), "T")
		b.WriteString("EXEC msdb.dbo.sp_help_jobhistory @job_id = " + engine.Literal(job.GetKey().GetId()) +
			", @start_run_date = " + strings.ReplaceAll(date, "-", "") + ", @mode = 'FULL';\n")
	}
	sets, err := d.recordSets(ctx, b.String())
	if err != nil {
		return fmt.Errorf("failed to read the failed jobs' errors: %w", err)
	}
	for i, job := range failed[:min(len(failed), len(sets))] {
		for _, run := range a.history(sets[i]) {
			if run.GetOutcome() == dbselectv1.JobOutcome_JOB_OUTCOME_FAILED && run.GetStartTime().GetClock() == job.GetLastRun().GetStartTime().GetClock() {
				// A row has room for the error alone, and the history keeps who the step ran as.
				if who, message, ok := strings.Cut(run.GetMessage(), ". "); ok && strings.HasPrefix(who, "Executed as user: ") {
					run.SetMessage(message)
				}
				job.SetLastRun(run)
				break
			}
		}
	}
	return nil
}

// job is sp_help_job's row of a job, with sp_help_jobactivity's, which the Agent's present session has.
func (a agent) job(r, activity record) *dbselectv1.ServerJob {
	job := dbselectv1.ServerJob_builder{
		Key:         dbselectv1.ServerJobKey_builder{Id: proto.String(r.id("job_id")), Name: proto.String(r.text("name"))}.Build(),
		Owner:       proto.String(r.text("owner")),
		Description: proto.String(r.text("description")),
		Enabled:     proto.Bool(r.number("enabled") == 1),
		// 0 is not known, 4 idle, 5 suspended; the rest are parts of a run.
		Running:    proto.Bool(slices.Contains([]int{1, 2, 3, 7}, r.number("current_execution_status"))),
		CreateTime: engine.ServerTime(r.time("date_created"), a.zone, time.Time{}),
		UpdateTime: engine.ServerTime(r.time("date_modified"), a.zone, time.Time{}),
	}.Build()
	if job.GetEnabled() && a.runs {
		job.SetNextRunTime(a.time(r.number("next_run_date"), r.number("next_run_time")))
	}
	if !a.operates && job.GetOwner() != a.login {
		job.SetRefusal("Only its owner, " + job.GetOwner() + ", a member of SQLAgentOperatorRole, or a sysadmin may change it.")
	}
	started, stopped := activity.time("start_execution_date"), activity.time("stop_execution_date")
	last := a.time(r.number("last_run_date"), r.number("last_run_time"))
	switch {
	case job.GetRunning():
		job.SetLastRun(dbselectv1.ServerJobRun_builder{
			StartTime: engine.ServerTime(started, a.zone, time.Time{}),
			Outcome:   dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING.Enum(),
		}.Build())
	case last != nil:
		run := dbselectv1.ServerJobRun_builder{StartTime: last, Outcome: outcome(r.number("last_run_outcome")).Enum()}.Build()
		if !started.IsZero() && !stopped.IsZero() {
			run.SetRunDuration(durationpb.New(stopped.Sub(started).Truncate(time.Second)))
			run.SetMessage(activity.text("message"))
		}
		job.SetLastRun(run)
	}
	return job
}

func stepOf(r record) *dbselectv1.ServerJobStep {
	kind := r.text("subsystem")
	if kind == "TSQL" {
		kind = "T-SQL"
	}
	return dbselectv1.ServerJobStep_builder{
		Number:   proto.Uint32(uint32(r.number("step_id"))),
		Name:     proto.String(r.text("step_name")),
		Kind:     proto.String(kind),
		Command:  proto.String(r.text("command")),
		Database: proto.String(r.text("database_name")),
	}.Build()
}

// outcome is msdb's run_status: a step to be tried again has failed.
func outcome(status int) dbselectv1.JobOutcome {
	switch status {
	case 0, 2:
		return dbselectv1.JobOutcome_JOB_OUTCOME_FAILED
	case 1:
		return dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED
	case 3:
		return dbselectv1.JobOutcome_JOB_OUTCOME_STOPPED
	case 4:
		return dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING
	}
	return dbselectv1.JobOutcome_JOB_OUTCOME_UNSPECIFIED
}

// JobRuns reads a job's history. The Agent keeps 100 runs of a job and 1,000 rows in all unless it is set otherwise.
func (d *DB) JobRuns(ctx context.Context, job *dbselectv1.ServerJobKey, limit int) (engine.JobRuns, error) {
	a, err := d.agent(ctx)
	if err != nil {
		return engine.JobRuns{}, err
	}
	sets, err := d.recordSets(ctx, "SET NOCOUNT ON; EXEC msdb.dbo.sp_help_jobhistory @job_id = @p1, @mode = 'FULL'", job.GetId())
	if err != nil {
		return engine.JobRuns{}, err
	}
	if len(sets) == 0 {
		return engine.JobRuns{}, nil
	}
	return engine.Newest(a.history(sets[0]), limit), nil
}

// history is the runs of sp_help_jobhistory's rows, the newest first. A run's steps are written as each ends and its
// outcome, step 0, last, under the job's start: so steps no outcome follows are of a run still going, or, older
// than another run, of one the Agent did not live to end.
func (a agent) history(rows []record) []*dbselectv1.ServerJobRun {
	var runs []*dbselectv1.ServerJobRun
	var began time.Time
	for _, r := range rows {
		at := agentTime(r.number("run_date"), r.number("run_time"))
		if r.number("step_id") == 0 {
			began = at
			runs = append(runs, dbselectv1.ServerJobRun_builder{
				Id:          proto.String(strconv.Itoa(r.number("instance_id"))),
				StartTime:   engine.ServerTime(at, a.zone, time.Time{}),
				RunDuration: agentDuration(r.number("run_duration")),
				Outcome:     outcome(r.number("run_status")).Enum(),
				Message:     proto.String(r.text("message")),
			}.Build())
			continue
		}
		if len(runs) == 0 || at.Before(began) {
			state := dbselectv1.JobOutcome_JOB_OUTCOME_UNSPECIFIED
			if len(runs) == 0 {
				state = dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING
			}
			// The steps come newest first, so the run began no later than the last of them.
			began = time.Time{}
			runs = append(runs, dbselectv1.ServerJobRun_builder{Id: proto.String("step " + strconv.Itoa(r.number("instance_id"))), Outcome: state.Enum()}.Build())
		}
		run := runs[len(runs)-1]
		if began.IsZero() {
			run.SetStartTime(engine.ServerTime(at, a.zone, time.Time{}))
		}
		step := dbselectv1.ServerJobStepRun_builder{
			Number:      proto.Uint32(uint32(r.number("step_id"))),
			Name:        proto.String(r.text("step_name")),
			Outcome:     outcome(r.number("run_status")).Enum(),
			RunDuration: agentDuration(r.number("run_duration")),
			Message:     proto.String(r.text("message")),
		}.Build()
		run.SetSteps(append([]*dbselectv1.ServerJobStepRun{step}, run.GetSteps()...))
	}
	for _, run := range runs {
		if run.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_FAILED {
			continue
		}
		for _, step := range slices.Backward(run.GetSteps()) {
			if step.GetOutcome() == dbselectv1.JobOutcome_JOB_OUTCOME_FAILED && step.GetMessage() != "" {
				run.SetMessage(step.GetMessage() + "\n" + run.GetMessage())
				break
			}
		}
	}
	return runs
}

// SetJobEnabled gives sp_update_job the job and @enabled alone, all a member of SQLAgentOperatorRole may name.
func (d *DB) SetJobEnabled(ctx context.Context, job *dbselectv1.ServerJobKey, enabled bool) (string, error) {
	return d.said(ctx, "EXEC msdb.dbo.sp_update_job @job_id = @p1, @enabled = @p2", job.GetId(), enabled)
}

// RunJob starts a job, which the Agent refuses while it is stopped.
func (d *DB) RunJob(ctx context.Context, job *dbselectv1.ServerJobKey) (string, error) {
	return d.said(ctx, "EXEC msdb.dbo.sp_start_job @job_id = @p1", job.GetId())
}

// said runs one of msdb's procedures and returns the messages it printed.
func (d *DB) said(ctx context.Context, query string, args ...any) (string, error) {
	messages := &sqlexp.ReturnMessage{}
	rows, err := d.db.QueryContext(ctx, query, append(args, messages)...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var said []string
	var failed error
	for active := true; active; {
		switch m := messages.Message(ctx).(type) {
		case sqlexp.MsgNotice:
			said = append(said, m.Message.String())
		case sqlexp.MsgError:
			failed = errors.Join(failed, m.Error)
		case sqlexp.MsgNext:
			for rows.Next() {
				continue
			}
		case sqlexp.MsgNextResultSet:
			active = rows.NextResultSet()
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if err := cmp.Or(failed, rows.Err()); err != nil {
		return "", err
	}
	return strings.Join(said, "\n"), nil
}

// record is a row of one of msdb's procedures by its columns' names, which stand still from release to release where
// their number and order do not.
type record map[string]any

func (r record) text(name string) string {
	s, _ := r[name].(string)
	return strings.TrimSpace(s)
}

func (r record) number(name string) int {
	switch n := r[name].(type) {
	case int64:
		return int(n)
	case bool:
		if n {
			return 1
		}
	}
	return 0
}

func (r record) time(name string) time.Time {
	t, _ := r[name].(time.Time)
	return t
}

// id is a UNIQUEIDENTIFIER, or its text.
func (r record) id(name string) string {
	b, ok := r[name].([]byte)
	if !ok {
		return r.text(name)
	}
	var id mssql.UniqueIdentifier
	if err := id.Scan(b); err != nil {
		return ""
	}
	return id.String()
}

// recordSets reads every result of a batch.
func (d *DB) recordSets(ctx context.Context, query string, args ...any) ([][]record, error) {
	return again(func() ([][]record, error) { return d.readRecordSets(ctx, query, args) })
}

func (d *DB) readRecordSets(ctx context.Context, query string, args []any) ([][]record, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sets [][]record
	for {
		names, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		var set []record
		for rows.Next() {
			values := make([]any, len(names))
			dest := make([]any, len(names))
			for i := range values {
				dest[i] = &values[i]
			}
			if err := rows.Scan(dest...); err != nil {
				return nil, err
			}
			r := make(record, len(names))
			for i, name := range names {
				r[name] = values[i]
			}
			set = append(set, r)
		}
		if len(names) > 0 {
			sets = append(sets, set)
		}
		if !rows.NextResultSet() {
			return sets, rows.Err()
		}
	}
}

var (
	agentWeekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	agentDays     = append(slices.Clone(agentWeekdays), "day", "weekday", "weekend day")
	agentOrdinals = map[int]string{1: "first", 2: "second", 4: "third", 8: "fourth", 16: "last"}
	agentUnits    = map[int]string{2: "second", 4: "minute", 8: "hour"}
)

// scheduleText is a schedule in words, from the numbers msdb keeps it as.
func scheduleText(r record) string {
	interval, factor := r.number("freq_interval"), r.number("freq_recurrence_factor")
	from, to := agentTime(r.number("active_start_date"), r.number("active_start_time")), agentTime(20000101, r.number("active_end_time"))
	at := " at " + from.Format(time.TimeOnly)
	if unit, ok := agentUnits[r.number("freq_subday_type")]; ok {
		at = fmt.Sprintf(", %s from %s to %s", every(r.number("freq_subday_interval"), unit), from.Format(time.TimeOnly), to.Format(time.TimeOnly))
	}
	var text string
	switch r.number("freq_type") {
	case 1:
		return "Once, on " + from.Format(time.DateOnly) + " at " + from.Format(time.TimeOnly)
	case 4:
		text = every(interval, "day") + at
	case 8:
		var days []string
		for i, day := range agentWeekdays {
			if interval&(1<<i) != 0 {
				days = append(days, day)
			}
		}
		text = every(factor, "week") + " on " + strings.Join(days, ", ") + at
	case 16:
		text = every(factor, "month") + " on day " + strconv.Itoa(interval) + at
	case 32:
		day := "day"
		if interval >= 1 && interval <= len(agentDays) {
			day = agentDays[interval-1]
		}
		text = every(factor, "month") + " on the " + agentOrdinals[r.number("freq_relative_interval")] + " " + day + at
	case 64:
		return "When SQL Server Agent starts"
	case 128:
		return "When the server is idle"
	default:
		return ""
	}
	text = strings.ToUpper(text[:1]) + text[1:]
	if end := agentTime(r.number("active_end_date"), 0); !end.IsZero() && end.Year() < 9999 {
		text += ", until " + end.Format(time.DateOnly)
	}
	return text
}

func every(n int, unit string) string {
	if n <= 1 {
		return "every " + unit
	}
	return fmt.Sprintf("every %d %ss", n, unit)
}
