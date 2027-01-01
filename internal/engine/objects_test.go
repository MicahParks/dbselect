package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestTriggerStatement(t *testing.T) {
	tests := map[string]struct {
		text   string
		syntax sqlsplit.Syntax
		ok     bool
	}{
		"plain":       {text: "CREATE TRIGGER t AFTER INSERT ON x FOR EACH ROW EXECUTE FUNCTION f()", syntax: sqlsplit.PostgreSQL, ok: true},
		"definer":     {text: "CREATE DEFINER = `a`@`%` TRIGGER t AFTER INSERT ON x FOR EACH ROW BEGIN SET @a = 1; SET @b = 2; END", syntax: sqlsplit.MySQL, ok: true},
		"or alter":    {text: "CREATE OR ALTER TRIGGER t ON x AFTER INSERT AS SELECT 1; SELECT 2", syntax: sqlsplit.TSQL, ok: true},
		"plsql":       {text: "CREATE OR REPLACE EDITIONABLE TRIGGER t BEFORE INSERT ON x FOR EACH ROW BEGIN NULL; END;", syntax: sqlsplit.Oracle, ok: true},
		"two":         {text: "CREATE TRIGGER t AFTER INSERT ON x FOR EACH ROW EXECUTE FUNCTION f(); DROP TABLE x", syntax: sqlsplit.PostgreSQL},
		"not trigger": {text: "DROP TABLE x", syntax: sqlsplit.PostgreSQL},
		"named":       {text: "CREATE TABLE \"TRIGGER\" (a int)", syntax: sqlsplit.PostgreSQL},
		"empty":       {text: " ", syntax: sqlsplit.PostgreSQL},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := TriggerStatement(tc.text, tc.syntax)
			if (err == nil) != tc.ok {
				t.Errorf("TriggerStatement: %v", err)
			}
		})
	}
}

func TestSequenceClauses(t *testing.T) {
	tests := map[string]struct {
		change dbselectv1.SequenceChange_builder
		want   []string
		err    string
	}{
		"every field": {
			change: dbselectv1.SequenceChange_builder{
				Increment: proto.String(" -2 "), MinValue: proto.String("-100"), MaxValue: proto.String("10"),
				Cache: proto.String("20"), Cycle: proto.Bool(true), RestartWith: proto.String("5"),
			},
			want: []string{"INCREMENT BY -2", "MINVALUE -100", "MAXVALUE 10", "CACHE 20", "CYCLE", "RESTART WITH 5"},
		},
		"defaults": {
			change: dbselectv1.SequenceChange_builder{MinValue: proto.String(""), MaxValue: proto.String(""), Cache: proto.String("1"), Cycle: proto.Bool(false)},
			want:   []string{"NO MINVALUE", "NO MAXVALUE", "NO CACHE", "NO CYCLE"},
		},
		"wide":    {change: dbselectv1.SequenceChange_builder{MaxValue: proto.String("9999999999999999999999999999")}, want: []string{"MAXVALUE 9999999999999999999999999999"}},
		"zero":    {change: dbselectv1.SequenceChange_builder{Increment: proto.String("0")}, err: "zero"},
		"spliced": {change: dbselectv1.SequenceChange_builder{RestartWith: proto.String("1; DROP TABLE x")}, err: "whole number"},
		"nothing": {err: "nothing"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := SequenceClauses(tc.change.Build(), SequenceWordsSQL)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("SequenceClauses = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// TestAltererObjects plans each object change through the hooks, and refuses one whose hook is nil.
func TestAltererObjects(t *testing.T) {
	a := Alterer{
		Dialect: Dialect{Quote: func(parts ...string) string { return `"` + strings.Join(parts, `"."`) + `"` }},
		Rel:     `"s"."t"`,
		Table:   "t",
		Syntax:  sqlsplit.PostgreSQL,
		Comment: func(column, comment string) ([]string, error) {
			return []string{"COMMENT " + column + "=" + comment}, nil
		},
		ViewQuery:     func(query string, _ *dbselectv1.ViewHead) ([]string, error) { return []string{"VIEW " + query}, nil },
		DropTrigger:   func(name string) string { return "DROP " + name },
		EnableTrigger: func(name string, on bool) string { return "ENABLE " + name },
	}
	trigger := "CREATE TRIGGER g AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()"
	stmts, err := a.Plan([]*dbselectv1.TableChange{
		dbselectv1.TableChange_builder{SetComment: proto.String("c")}.Build(),
		dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: proto.String("x"), Comment: proto.String("")}.Build()}.Build(),
		dbselectv1.TableChange_builder{SetViewQuery: proto.String(" SELECT 1 ")}.Build(),
		dbselectv1.TableChange_builder{AddTrigger: proto.String(trigger)}.Build(),
		dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: proto.String("g"), Definition: proto.String(trigger)}.Build()}.Build(),
		dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: proto.String("g"), Enabled: proto.Bool(false)}.Build()}.Build(),
		dbselectv1.TableChange_builder{DropTrigger: proto.String("g")}.Build(),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"COMMENT =c", "COMMENT x=", "VIEW SELECT 1", trigger, "DROP g", trigger, "ENABLE g", "DROP g"}
	if got := Displays(stmts); len(got) != len(want) {
		t.Fatalf("planned %q", got)
	}
	for i, st := range stmts {
		if st.SQL != want[i] {
			t.Errorf("statement %d = %q, want %q", i, st.SQL, want[i])
		}
	}
	for name, change := range map[string]*dbselectv1.TableChange{
		"comment": dbselectv1.TableChange_builder{SetComment: proto.String("c")}.Build(),
		"view":    dbselectv1.TableChange_builder{SetViewQuery: proto.String("SELECT 1")}.Build(),
		"trigger": dbselectv1.TableChange_builder{DropTrigger: proto.String("g")}.Build(),
		"enable":  dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: proto.String("g")}.Build()}.Build(),
	} {
		if _, err := (Alterer{Rel: "t"}).Plan([]*dbselectv1.TableChange{change}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s with no hook: %v", name, err)
		}
	}
}

// TestDDL ends a statement's display in one semicolon.
func TestDDL(t *testing.T) {
	tests := map[string]struct{ sql, display string }{
		"statement": {sql: "DROP TABLE t", display: "DROP TABLE t;"},
		"block":     {sql: "BEGIN\n  NULL;\nEND;", display: "BEGIN\n  NULL;\nEND;"},
		"trigger":   {sql: "CREATE TRIGGER g AFTER INSERT ON t BEGIN SELECT 1; END", display: "CREATE TRIGGER g AFTER INSERT ON t BEGIN SELECT 1; END;"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if st := DDL(tc.sql); st.SQL != tc.sql || st.Display != tc.display {
				t.Errorf("DDL(%q) = %q, displayed %q", tc.sql, st.SQL, st.Display)
			}
		})
	}
}
