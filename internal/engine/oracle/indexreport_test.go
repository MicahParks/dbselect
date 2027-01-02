package oracle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// packs are the names of what Oracle's Diagnostics and Tuning Packs license, or how they begin, from its licensing
// guide: reading one is using the pack, which the database neither refuses nor asks about.
var packs = []string{
	"V$ACTIVE_SESSION_HISTORY", "X$ASH", "DBA_HIST_", "CDB_HIST_", "AWR_", "DBA_ADDM_", "DBA_ADVISOR_", "USER_ADVISOR_", "USER_ADDM_",
	"DBA_STREAMS_TP_", "V$SQL_MONITOR", "V$SQL_PLAN_MONITOR", "V$ASH_", "V$WORKLOAD_REPLAY", "DBA_WORKLOAD_", "MGMT$",
	"DBMS_ADDM", "DBMS_ADVISOR", "DBMS_AUTO_SQLTUNE", "DBMS_PERF", "DBMS_SQLTUNE", "DBMS_SQL_MONITOR", "DBMS_UMF",
	"DBMS_WORKLOAD_REPOSITORY", "DBMS_WORKLOAD_REPLAY", "DBMS_WORKLOAD_CAPTURE", "DBMS_AUTO_INDEX", "DBMS_AWRHUB",
}

// namesPack is the first of a pack's names in the text, as V$, GV$, or V_$ alike.
func namesPack(text string) string {
	text = strings.ReplaceAll(strings.ToUpper(text), "V_$", "V$")
	for _, p := range packs {
		if strings.Contains(text, p) {
			return p
		}
	}
	return ""
}

// No statement the app sends Oracle names what a paid pack licenses.
func TestIndexReportReadsNoPack(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if p := namesPack(string(text)); p != "" {
			t.Errorf("%s names %s, which a paid pack licenses", name, p)
		}
		read++
	}
	if read == 0 {
		t.Error("no file was read")
	}
	for _, text := range []string{"SELECT * FROM gv$active_session_history", "sys.v_$sql_monitor", "dba_hist_snapshot"} {
		if namesPack(text) == "" {
			t.Errorf("%s is not caught", text)
		}
	}
}

// TestReadsCounters knows the report's own statements among the server's.
func TestReadsCounters(t *testing.T) {
	for query, own := range map[string]bool{indexUseSQL: true, statementsSQL: true, statementTextsSQL: true, "SELECT total FROM orders": false} {
		if readsCounters(query) != own {
			t.Errorf("the report's own is %v: %s", !own, query)
		}
	}
}
