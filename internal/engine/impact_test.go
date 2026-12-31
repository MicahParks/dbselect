package engine

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestConstant(t *testing.T) {
	for name, c := range map[string]struct {
		expression string
		want       bool
	}{
		"a number":                {expression: "5", want: true},
		"a negative decimal":      {expression: "-1.5", want: true},
		"a string":                {expression: "'it''s'", want: true},
		"NULL":                    {expression: "null", want: true},
		"TRUE":                    {expression: "TRUE", want: true},
		"empty":                   {expression: ""},
		"a function":              {expression: "random()"},
		"a function's name":       {expression: "current_timestamp"},
		"two strings":             {expression: "'a' || 'b'"},
		"a string and a function": {expression: "'a' || random() || 'b'"},
		"an open string":          {expression: "'a"},
		"arithmetic":              {expression: "1 + 1"},
		"two statements":          {expression: "1; DROP TABLE t"},
		"a subquery":              {expression: "(SELECT 1)"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Constant(c.expression); got != c.want {
				t.Errorf("Constant(%q) is %v", c.expression, got)
			}
		})
	}
}

func TestWorst(t *testing.T) {
	const (
		none, writes, all    = dbselectv1.Blocking_BLOCKING_NONE, dbselectv1.Blocking_BLOCKING_WRITES, dbselectv1.Blocking_BLOCKING_READS_AND_WRITES
		scan, index, rewrite = dbselectv1.TableWork_TABLE_WORK_SCAN, dbselectv1.TableWork_TABLE_WORK_INDEX, dbselectv1.TableWork_TABLE_WORK_REWRITE
	)
	for name, c := range map[string]struct {
		steps []*dbselectv1.ChangeImpact
		want  string
	}{
		"the most work":           {steps: []*dbselectv1.ChangeImpact{Known(all, scan, "", "scan"), Known(writes, rewrite, "", "rewrite")}, want: "rewrite"},
		"the most blocking":       {steps: []*dbselectv1.ChangeImpact{Known(none, index, "", "online"), Known(writes, index, "", "plain")}, want: "plain"},
		"not known before all":    {steps: []*dbselectv1.ChangeImpact{Known(all, rewrite, "", "rewrite"), NotKnown("why")}, want: "why"},
		"not known before little": {steps: []*dbselectv1.ChangeImpact{NotKnown("why"), Instant(all, "")}, want: "why"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Worst(c.steps...).GetReason(); got != c.want {
				t.Errorf("the worst is %q, want %q", got, c.want)
			}
		})
	}
}

func TestHarmless(t *testing.T) {
	const none, all = dbselectv1.Blocking_BLOCKING_NONE, dbselectv1.Blocking_BLOCKING_READS_AND_WRITES
	for name, c := range map[string]struct {
		impact *dbselectv1.ChangeImpact
		want   bool
	}{
		"the catalog alone":     {impact: Instant(all, ""), want: true},
		"a rewrite":             {impact: Known(none, dbselectv1.TableWork_TABLE_WORK_REWRITE, "", "")},
		"not known is not safe": {impact: NotKnown("why")},
		"nothing set":           {impact: &dbselectv1.ChangeImpact{}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Harmless(c.impact); got != c.want {
				t.Errorf("harmless is %v", got)
			}
		})
	}
}

func TestHold(t *testing.T) {
	const (
		writes, all = dbselectv1.Blocking_BLOCKING_WRITES, dbselectv1.Blocking_BLOCKING_READS_AND_WRITES
		index, scan = dbselectv1.TableWork_TABLE_WORK_INDEX, dbselectv1.TableWork_TABLE_WORK_SCAN
	)
	made := func(change string, i *dbselectv1.ChangeImpact) *dbselectv1.ChangeImpact {
		i.SetChange(change)
		return i
	}
	for name, c := range map[string]struct {
		changes []*dbselectv1.ChangeImpact
		kept    string
		want    []dbselectv1.Blocking
		locks   []string
	}{
		"an index after an instant change": {
			changes: []*dbselectv1.ChangeImpact{made("add column x", Instant(all, "X")), made("add index", Known(writes, index, "S", ""))},
			want:    []dbselectv1.Blocking{all, all}, locks: []string{"X", "X"},
		},
		"an instant change after an index": {
			changes: []*dbselectv1.ChangeImpact{Known(writes, index, "S", ""), Instant(all, "X")},
			want:    []dbselectv1.Blocking{writes, all}, locks: []string{"S", "X"},
		},
		"two indexes": {
			changes: []*dbselectv1.ChangeImpact{Known(writes, index, "S", ""), Known(writes, index, "S", "")},
			want:    []dbselectv1.Blocking{writes, writes}, locks: []string{"S", "S"},
		},
		"two indexes that each end with a stronger lock": {
			changes: []*dbselectv1.ChangeImpact{Known(writes, index, "S", ""), Known(writes, index, "S", "")}, kept: "M",
			want: []dbselectv1.Blocking{writes, all}, locks: []string{"S", "M"},
		},
		"not known between": {
			changes: []*dbselectv1.ChangeImpact{Known(all, scan, "X", ""), NotKnown("why"), Known(writes, index, "S", "")},
			want:    []dbselectv1.Blocking{all, 0, all}, locks: []string{"X", "", "X"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			hold(c.changes, c.kept)
			for i, change := range c.changes {
				if change.GetBlocking() != c.want[i] || change.GetLock() != c.locks[i] {
					t.Errorf("change %d blocks %v under %q, want %v under %q", i, change.GetBlocking(), change.GetLock(), c.want[i], c.locks[i])
				}
			}
		})
	}
}
