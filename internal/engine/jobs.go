package engine

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// ErrJobNotFound is a job the server no longer has, or never showed this login.
var ErrJobNotFound = errors.New("the server has no such job, or this login may not see it: refresh the list")

// JobKeeper is an engine whose server runs jobs of its own: CAPABILITY_SERVER_JOBS. The app schedules none, and
// makes, edits, and drops none. A job's command may hold a secret, so nothing here logs one or puts one in an error.
type JobKeeper interface {
	Jobs(ctx context.Context) (Jobs, error)
	// JobRuns reads at most limit of a job's runs, the newest first.
	JobRuns(ctx context.Context, job *dbselectv1.ServerJobKey, limit int) (JobRuns, error)
	// SetJobEnabled turns a job on or off and changes nothing else of it. It returns what the server said.
	SetJobEnabled(ctx context.Context, job *dbselectv1.ServerJobKey, enabled bool) (string, error)
}

// JobRunner is a JobKeeper whose server can run a job outside its schedule: CAPABILITY_RUN_SERVER_JOB.
type JobRunner interface {
	// RunJob asks the server to run job once, and does not wait for its end. It returns what the server said.
	RunJob(ctx context.Context, job *dbselectv1.ServerJobKey) (string, error)
}

// Jobs is what a JobKeeper lists.
type Jobs struct {
	Scheduler *dbselectv1.JobScheduler
	Jobs      []*dbselectv1.ServerJob
	// ReadTime is the server's clock as they were read.
	ReadTime *dbselectv1.ServerTime
}

// JobRuns is a job's history.
type JobRuns struct {
	Runs []*dbselectv1.ServerJobRun
	// More reports runs older than these.
	More bool
	// Note says what the history lacks.
	Note string
}

// Newest cuts runs to limit, which were read one past it.
func Newest(runs []*dbselectv1.ServerJobRun, limit int) JobRuns {
	if len(runs) <= limit {
		return JobRuns{Runs: runs}
	}
	return JobRuns{Runs: runs[:limit], More: true}
}

// ServerTime is a server's clock reading: wall's fields, whatever its location, in the zone the server names. A zero
// instant is a server that tells its clock's reading alone. It is nil for a zero wall.
func ServerTime(wall time.Time, zone string, instant time.Time) *dbselectv1.ServerTime {
	if wall.IsZero() {
		return nil
	}
	t := dbselectv1.ServerTime_builder{Clock: proto.String(wall.Format("2006-01-02T15:04:05")), Zone: proto.String(zone)}.Build()
	if !instant.IsZero() {
		t.SetInstant(timestamppb.New(instant))
	}
	return t
}

// cronField is one of a cron schedule's five, by its bounds and its names' first value.
type cronField struct {
	low, high int
	names     []string
}

var cronFields = [5]cronField{
	{low: 0, high: 59},
	{low: 0, high: 23},
	{low: 1, high: 31},
	{low: 1, high: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{low: 0, high: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

var cronWords = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// cronYears is how far ahead a schedule is looked through: a leap day is at most eight years off.
const cronYears = 9

// NextCron is the first minute after now that a cron schedule names, both the clock readings of the schedule's own
// zone: false where it names none, or is not one the app reads. Cron takes a day either of a schedule's two fields
// names where both are given, and one that both name under bothDays, pg_cron's cron.match_dom_and_dow.
func NextCron(schedule string, now time.Time, bothDays bool) (time.Time, bool) {
	schedule = strings.ToLower(strings.TrimSpace(schedule))
	if s, ok := cronWords[schedule]; ok {
		schedule = s
	}
	words := strings.Fields(schedule)
	if len(words) != len(cronFields) {
		return time.Time{}, false
	}
	var lastDay bool
	if words[2] == "$" {
		lastDay, words[2] = true, "*"
	}
	var in [5][]bool
	for i, word := range words {
		values, ok := cronValues(word, cronFields[i])
		if !ok {
			return time.Time{}, false
		}
		in[i] = values
	}
	// Seven is Sunday too.
	in[4][0] = in[4][0] || in[4][7]
	anyDay, anyWeekday := strings.HasPrefix(words[2], "*") && !lastDay, strings.HasPrefix(words[4], "*")
	names := func(day time.Time) bool {
		inMonth := in[2][day.Day()]
		if lastDay {
			inMonth = day.AddDate(0, 0, 1).Day() == 1
		}
		inWeek := in[4][int(day.Weekday())]
		if anyDay || anyWeekday || bothDays {
			return inMonth && inWeek
		}
		return inMonth || inWeek
	}
	from := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), now.Minute()+1, 0, 0, time.UTC)
	for day := from.Truncate(24 * time.Hour); day.Year() <= from.Year()+cronYears; day = day.AddDate(0, 0, 1) {
		if !in[3][int(day.Month())] || !names(day) {
			continue
		}
		for minute := range 24 * 60 {
			at := day.Add(time.Duration(minute) * time.Minute)
			if !at.Before(from) && in[1][at.Hour()] && in[0][at.Minute()] {
				return at, true
			}
		}
	}
	return time.Time{}, false
}

// cronValues are the values a field's word names, by value: lists, ranges, steps, and names.
func cronValues(word string, f cronField) ([]bool, bool) {
	in := make([]bool, max(f.high+1, 8))
	value := func(s string) (int, bool) {
		if i := slices.Index(f.names, s); i >= 0 {
			return f.low + i, true
		}
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= f.low && n <= f.high
	}
	for part := range strings.SplitSeq(word, ",") {
		span, every, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(every)
			if err != nil || n < 1 {
				return nil, false
			}
			step = min(n, f.high+1)
		}
		first, last := f.low, f.high
		if span != "*" {
			low, high, ranged := strings.Cut(span, "-")
			n, ok := value(low)
			if !ok {
				return nil, false
			}
			first, last = n, n
			if ranged {
				if last, ok = value(high); !ok {
					return nil, false
				}
			} else if stepped {
				last = f.high
			}
		}
		if last < first {
			return nil, false
		}
		for n := first; n <= last; n += step {
			in[n] = true
		}
	}
	return in, true
}
