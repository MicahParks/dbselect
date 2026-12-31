package sqlserver

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// The rows are as sp_help_jobhistory gives them, the newest first.
func TestAgentHistory(t *testing.T) {
	row := func(id, step, status, at int64, message string) record {
		return record{"instance_id": id, "step_id": step, "run_status": status, "run_date": int64(20260304), "run_time": at, "run_duration": int64(130), "step_name": "step", "message": message}
	}
	tests := map[string]struct {
		rows []record
		want string
	}{
		"none": {},
		"a success": {
			rows: []record{row(2, 0, 1, 20000, "The job succeeded."), row(1, 1, 1, 20000, "Done.")},
			want: "02:00:00 SUCCEEDED 1: The job succeeded.",
		},
		"a failure has its step's error first": {
			rows: []record{row(3, 0, 0, 20000, "The job failed."), row(2, 2, 0, 20010, "No such table."), row(1, 1, 1, 20000, "Done.")},
			want: "02:00:00 FAILED 2: No such table.\nThe job failed.",
		},
		"a run still going has no outcome yet": {
			rows: []record{row(3, 1, 1, 30000, "Done."), row(2, 0, 1, 20000, "The job succeeded."), row(1, 1, 1, 20000, "Done.")},
			want: "03:00:00 RUNNING 1: |02:00:00 SUCCEEDED 1: The job succeeded.",
		},
		"a run the Agent did not live to end": {
			rows: []record{row(3, 0, 1, 30000, "The job succeeded."), row(2, 1, 1, 30000, "Done."), row(1, 1, 1, 20000, "Done.")},
			want: "03:00:00 SUCCEEDED 1: The job succeeded.|02:00:00 UNSPECIFIED 1: ",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, run := range (agent{}).history(tt.rows) {
				_, clock, _ := strings.Cut(run.GetStartTime().GetClock(), "T")
				got = append(got, clock+" "+strings.TrimPrefix(run.GetOutcome().String(), "JOB_OUTCOME_")+" "+string(rune('0'+len(run.GetSteps())))+": "+run.GetMessage())
				if run.GetId() == "" {
					t.Error("a run has no id")
				}
			}
			if joined := strings.Join(got, "|"); joined != tt.want {
				t.Errorf("runs = %q, want %q", joined, tt.want)
			}
		})
	}
	if run := (agent{}).history([]record{row(1, 0, 1, 20000, "")})[0]; run.GetRunDuration().GetSeconds() != 90 || run.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED {
		t.Errorf("a run of 00:01:30 = %v", run)
	}
}
