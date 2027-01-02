package sqlserver

import "testing"

func TestOnTable(t *testing.T) {
	for name, tc := range map[string]struct{ definition, want string }{
		"bare":           {"CREATE TRIGGER g ON t AFTER INSERT AS SELECT 1 FROM a JOIN b ON a.x = b.x", "CREATE TRIGGER g ON [s].t AFTER INSERT AS SELECT 1 FROM a JOIN b ON a.x = b.x"},
		"quoted":         {"create or alter trigger [ON] -- ON x\non [t] AFTER INSERT AS RETURN", "create or alter trigger [ON] -- ON x\non [s].[t] AFTER INSERT AS RETURN"},
		"named":          {"CREATE TRIGGER g ON a.t AFTER INSERT AS SELECT 1 FROM a JOIN b ON a.x = b.x", "CREATE TRIGGER g ON a.t AFTER INSERT AS SELECT 1 FROM a JOIN b ON a.x = b.x"},
		"the database's": {"CREATE TRIGGER g ON DATABASE FOR DROP_TABLE AS RETURN", "CREATE TRIGGER g ON DATABASE FOR DROP_TABLE AS RETURN"},
		"the server's":   {"CREATE TRIGGER g ON ALL SERVER FOR LOGON AS RETURN", "CREATE TRIGGER g ON ALL SERVER FOR LOGON AS RETURN"},
		"cut short":      {"CREATE TRIGGER g ON", "CREATE TRIGGER g ON"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := onTable(tc.definition, "s"); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}
