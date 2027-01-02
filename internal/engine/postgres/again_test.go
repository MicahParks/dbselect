package postgres

import (
	"strings"
	"testing"
)

func TestTriggerStatement(t *testing.T) {
	for name, tt := range map[string]struct {
		definition, want string
		eachRow          bool
	}{
		"as the catalog writes it":      {`CREATE TRIGGER trg AFTER INSERT ON s.t FOR EACH ROW EXECUTE FUNCTION f()`, "trg", true},
		"capitals":                      {`create or replace constraint trigger Trg after insert on t for row execute function f()`, "trg", true},
		"quotes":                        {`CREATE TRIGGER "The ""trigger""" AFTER INSERT ON t EXECUTE FUNCTION f()`, `The "trigger"`, false},
		"a comment before it":           {"CREATE /* TRIGGER a */ TRIGGER -- b\n c AFTER INSERT ON t FOR EACH STATEMENT EXECUTE FUNCTION f()", "c", false},
		"a letter PostgreSQL folds not": {`CREATE TRIGGER ÉTÉ AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()`, "ÉtÉ", true},
		"an escaped name":               {`CREATE TRIGGER U&"\0061" AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()`, "", true},
		"ROW of a condition":            {`CREATE TRIGGER trg AFTER UPDATE ON t WHEN (ROW (1) IS NOT NULL) EXECUTE FUNCTION f()`, "trg", false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := triggerName(tt.definition); got != tt.want {
				t.Errorf("name %q, want %q", got, tt.want)
			}
			if got := eachRow(tt.definition); got != tt.eachRow {
				t.Errorf("for each row %v, want %v", got, tt.eachRow)
			}
		})
	}
}

// TestInPartitionsQuotes names a partition as a block's quotes are, which would end the block there.
func TestInPartitionsQuotes(t *testing.T) {
	sql := inPartitions(`"s"."i"`, "CLUSTER ON", []string{`"s"."$again$; DROP TABLE kept; $aagain$"`})
	quotes, _, _ := strings.Cut(strings.TrimPrefix(sql, "DO "), "\n")
	if n := strings.Count(sql, quotes); n != 2 || !strings.HasSuffix(sql, quotes) {
		t.Errorf("%s is in the statement %d times:\n%s", quotes, n, sql)
	}
}
