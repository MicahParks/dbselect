package engine

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// TestCompareSnapshotHolds has a file supply SQL that would run more than its place says. Each change that carries
// it is left to be made by hand; the same change of honest SQL is applied.
func TestCompareSnapshotHolds(t *testing.T) {
	target := &SchemaSnapshot{Schema: "b", Relations: []*dbselectv1.RelationDetails{tableOf("b", "t", columnOf("id", "integer", false, ""))}}
	table := func(change func(*snapshot.Relation)) *snapshot.File {
		r := snapshot.Relation{Name: "t", Kind: "table", Columns: []snapshot.Column{{Name: "id", Type: "integer"}}}
		change(&r)
		return &snapshot.File{Engine: "postgresql", Schema: "a", Tables: []snapshot.Relation{r}}
	}
	column := func(dataType, value string) *snapshot.File {
		return table(func(r *snapshot.Relation) {
			r.Columns = append(r.Columns, snapshot.Column{Name: "c", Type: dataType, Nullable: true, Default: snapshot.Text(value)})
		})
	}
	constraint := func(c snapshot.Constraint) *snapshot.File {
		return table(func(r *snapshot.Relation) { c.Name = "x"; r.Constraints = append(r.Constraints, c) })
	}
	check := func(text string) *snapshot.File {
		return constraint(snapshot.Constraint{Kind: "check", Check: snapshot.Text(text)})
	}
	trigger := func(text string) *snapshot.File {
		return table(func(r *snapshot.Relation) {
			r.Triggers = []snapshot.Trigger{{Name: "x", Definition: snapshot.Text(text)}}
		})
	}
	view := func(query string) *snapshot.File {
		f := table(func(*snapshot.Relation) {})
		f.Views = []snapshot.Relation{{Name: "v", Kind: "view", Query: snapshot.Text(query)}}
		return f
	}
	made := func(dataType, value string) *snapshot.File {
		f := table(func(*snapshot.Relation) {})
		f.Tables = append(f.Tables, snapshot.Relation{Name: "made", Kind: "table", Columns: []snapshot.Column{{Name: "c", Type: dataType, Default: snapshot.Text(value)}}})
		return f
	}
	for name, tt := range map[string]struct {
		file   *snapshot.File
		syntax sqlsplit.Syntax
		// reason is part of why the change is made by hand; empty, it is applied.
		reason string
	}{
		"a type":                               {file: column("timestamp(3) with time zone", "")},
		"a type of a schema":                   {file: column(`a."my type"[]`, "")},
		"a type of labels":                     {file: column("enum('a','b;c')", ""), syntax: sqlsplit.MySQL},
		"a type and a statement":               {file: column("integer; DROP TABLE t", ""), reason: "the type of c is not one"},
		"a type and a column":                  {file: column("integer, DROP COLUMN id", ""), reason: "the type of c is not one"},
		"a type and a clause":                  {file: column("integer DEFAULT pg_sleep(9)", ""), reason: "the type of c is not one"},
		"a type and a comment":                 {file: column("integer --", ""), reason: "the type of c is not one"},
		"a type and a comment in a hash":       {file: column("int #", ""), syntax: sqlsplit.MySQL, reason: "the type of c is not one"},
		"a type and a call":                    {file: column("numeric(pg_sleep(9))", ""), reason: "the type of c is not one"},
		"a type and a word, T-SQL":             {file: column("int DROP TABLE t", ""), syntax: sqlsplit.TSQL, reason: "the type of c is not one"},
		"a type, T-SQL":                        {file: column("[dbo].[my type]", ""), syntax: sqlsplit.TSQL},
		"a type with a length, T-SQL":          {file: column("nvarchar(max)", ""), syntax: sqlsplit.TSQL},
		"a default":                            {file: column("text", "lower('it''s; --'::text)")},
		"a default the app cannot read":        {file: column("integer", "nextval('a.s'::regclass)")},
		"a default and a statement":            {file: column("integer", "0; DROP TABLE t"), reason: "the default of c is not one expression"},
		"a default and a column":               {file: column("integer", "0, DROP COLUMN id"), reason: "the default of c is not one expression"},
		"a default and a constraint":           {file: column("integer", "0 REFERENCES p (id)"), reason: "the default of c is not one expression"},
		"a default that closes":                {file: column("integer", "0) , (1"), reason: "the default of c is not one expression"},
		"a default that never closes":          {file: column("integer", "(0"), reason: "the default of c is not one expression"},
		"a default of an open quote":           {file: column("text", "'x"), reason: "the default of c is not one expression"},
		"a default and a comment":              {file: column("integer", "0 /* */"), reason: "the default of c is not one expression"},
		"a default, T-SQL":                     {file: column("int", "((0))"), syntax: sqlsplit.TSQL},
		"a default and a statement, T-SQL":     {file: column("int", "0 DROP TABLE t"), syntax: sqlsplit.TSQL, reason: "the default of c is not one expression"},
		"a default in parentheses, T-SQL":      {file: column("int", "(0) DROP TABLE t"), syntax: sqlsplit.TSQL, reason: "the default of c is not one expression"},
		"two in parentheses, T-SQL":            {file: column("int", "(0) EXEC xp_cmdshell (1)"), syntax: sqlsplit.TSQL, reason: "the default of c is not one expression"},
		"a check":                              {file: check("id > 0 AND id <> 5")},
		"a check that closes":                  {file: check("id > 0); DROP TABLE t; --"), reason: "its condition is not one expression"},
		"a check that closes and opens":        {file: check("id > 0) , ADD CHECK (id < 9"), reason: "its condition is not one expression"},
		"a check in a comment":                 {file: check("id > 0 --"), reason: "its condition is not one expression"},
		"a foreign key":                        {file: constraint(snapshot.Constraint{Kind: "foreign_key", Columns: []string{"id"}, References: &snapshot.Reference{Schema: "a", Table: "p", Columns: []string{"id"}}, OnDelete: "SET NULL"})},
		"a foreign key's action":               {file: constraint(snapshot.Constraint{Kind: "foreign_key", Columns: []string{"id"}, References: &snapshot.Reference{Schema: "a", Table: "p", Columns: []string{"id"}}, OnDelete: "CASCADE; DROP TABLE t"}), reason: "is not what a foreign key does"},
		"a trigger":                            {file: trigger("CREATE OR REPLACE TRIGGER x BEFORE INSERT ON a.t FOR EACH ROW EXECUTE FUNCTION a.f()")},
		"two statements for a trigger":         {file: trigger("CREATE TRIGGER x BEFORE INSERT ON a.t FOR EACH ROW EXECUTE FUNCTION a.f(); DROP TABLE a.t"), reason: "it holds 2 statements"},
		"another statement for a trigger":      {file: trigger("DROP TABLE a.t"), reason: "does not create one"},
		"a table named trigger":                {file: trigger("CREATE TABLE trigger (id int)"), reason: "does not create one"},
		"a view":                               {file: view("WITH x AS (SELECT 1) SELECT * FROM x;")},
		"two statements for a view":            {file: view("SELECT 1; DROP TABLE a.t"), reason: "it holds 2 statements"},
		"another statement for a view":         {file: view("DROP TABLE a.t"), reason: "not one query"},
		"two batches for a view":               {file: view("SELECT 1\nGO\nDROP TABLE t"), syntax: sqlsplit.TSQL, reason: "it holds 2 statements"},
		"a statement after a carriage return":  {file: view("SELECT 1 AS a --\r; DROP TABLE a.t"), reason: "a comment in it may hold code"},
		"a line that ends in a return":         {file: view("SELECT 1 AS a --\r\n, 2 AS b")},
		"a statement in a version's comment":   {file: view("SELECT 1 AS a /*! ; DROP TABLE t */"), syntax: sqlsplit.MySQL, reason: "a comment in it may hold code"},
		"a statement after a longer string":    {file: view("SELECT E'a'\n'b\\'' AS a; DROP TABLE a.t; --'"), reason: "it holds 2 statements"},
		"a statement after a longer name":      {file: view("SELECT 1 AS €$$; DROP TABLE a.t; SELECT 1 AS €$$"), reason: "part of a name"},
		"a command of psql's in a view":        {file: view(`SELECT 1 AS a \! touch x`), reason: "a command of the database's own client"},
		"a command of psql's in a default":     {file: column("text", `'x' \! touch x`), reason: "a command of the database's own client"},
		"a command of psql's in a check":       {file: check(`id > 0 \! touch x`), reason: "a command of the database's own client"},
		"a command of psql's in a type":        {file: column(`integer \! touch x`, ""), reason: "the type of c is not one"},
		"a command of psql's in a trigger":     {file: trigger(`CREATE TRIGGER x BEFORE INSERT ON a.t FOR EACH ROW EXECUTE FUNCTION a.f() \! touch x`), reason: "a command of the database's own client"},
		"a command of mysql's in a view":       {file: view(`SELECT 1 AS a \! touch x`), syntax: sqlsplit.MySQL, reason: "a command of the database's own client"},
		"a comment mysql does not see":         {file: view("SELECT 1 AS a --\x01 \\! touch x"), syntax: sqlsplit.MySQL, reason: "a comment in it may hold code"},
		"a command in a comment":               {file: view("SELECT 1 AS a -- \\! touch x"), syntax: sqlsplit.MySQL},
		"a batch's end after a return alone":   {file: view("SELECT 1 AS a\rGO\rDROP TABLE t"), syntax: sqlsplit.TSQL, reason: "a carriage return alone"},
		"lines of Windows'":                    {file: view("SELECT 1 AS a\r\nWHERE 1 = 1\r\n"), syntax: sqlsplit.TSQL},
		"a hint of words":                      {file: view("SELECT /*+ MAX_EXECUTION_TIME(9) SET_VAR(optimizer_switch='mrr=off') NO_ICP(`t`) */ 1 AS a"), syntax: sqlsplit.MySQL},
		"a hint that opens a string":           {file: view("SELECT /*+ ' */ ' \\! touch x ' AS a"), syntax: sqlsplit.MySQL, reason: "a comment in it may hold code"},
		"a hint mysql sends":                   {file: view("SELECT 1 AS a /*+ \\! touch x */"), syntax: sqlsplit.MySQL, reason: "a comment in it may hold code"},
		"a number and a letter before dollars": {file: view("SELECT 1a$$ \\! touch x $$"), reason: "right after a name or a number"},
		"a backslash in a string":              {file: view(`SELECT '\! x' AS a, E'\\', "\q", $$ \! $$`)},
		"MySQL's NULL":                         {file: view(`SELECT \N AS a, '\\' AS b`), syntax: sqlsplit.MySQL},
		"a statement after a trigger's END":    {file: trigger("CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT 1 AS begin; END; DROP TABLE t; SELECT 1 AS end"), syntax: sqlsplit.SQLite, reason: "it holds 3 statements"},
		"a trigger of two statements":          {file: trigger("CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT CASE WHEN 1 THEN 2 END; SELECT 3; END;"), syntax: sqlsplit.SQLite},
		"a new table":                          {file: made("integer", "1")},
		"a new table's type and a statement":   {file: made("integer); DROP TABLE t; --", ""), reason: "the type of c is not one"},
		"a new table's default and a statment": {file: made("integer", "1); DROP TABLE t; --"), reason: "the default of c is not one expression"},
	} {
		t.Run(name, func(t *testing.T) {
			if tt.syntax == (sqlsplit.Syntax{}) {
				tt.syntax = sqlsplit.PostgreSQL
			}
			ds, absent, _ := CompareSnapshot(tt.file, target, testComparison, SnapshotWords{Syntax: tt.syntax}, fileWords)
			if len(ds) != 1 || len(absent) != 0 {
				t.Fatalf("got %q, absent %v", ids(ds), absent)
			}
			if ds[0].HasChange() != (tt.reason == "") || !strings.Contains(ds[0].GetReason(), tt.reason) {
				t.Errorf("applied %v, reason %q, want %q", ds[0].HasChange(), ds[0].GetReason(), tt.reason)
			}
		})
	}
}

// TestCompareSnapshotUnread has a file say what it did not read: none of it is a difference, and what the target has
// of it is named.
func TestCompareSnapshotUnread(t *testing.T) {
	trigger := func(name, text string) *dbselectv1.Trigger {
		return dbselectv1.Trigger_builder{Name: new(name), Enabled: new(true), Definition: new(text)}.Build()
	}
	withTrigger := tableOf("b", "t", columnOf("id", "integer", false, ""))
	withTrigger.SetTriggers([]*dbselectv1.Trigger{trigger("x", "CREATE TRIGGER x")})
	view := dbselectv1.RelationDetails_builder{Schema: new("b"), Name: new("v"), Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), ViewQuery: new("SELECT 1")}.Build()
	target := &SchemaSnapshot{Schema: "b", Relations: []*dbselectv1.RelationDetails{
		withTrigger, view, tableOf("b", "secret", columnOf("id", "integer", false, "")), tableOf("b", "extra", columnOf("id", "integer", false, "")),
	}}
	file := &snapshot.File{
		Schema: "a",
		Tables: []snapshot.Relation{{Name: "t", Kind: "table", Columns: []snapshot.Column{{Name: "id", Type: "integer"}}, Triggers: []snapshot.Trigger{{Name: "x"}}}},
		Views:  []snapshot.Relation{{Name: "v", Kind: "view"}},
		Unread: []snapshot.Gap{
			{Kind: "table", Name: "secret"}, {Kind: "table", Name: "gone"}, {Kind: "trigger", Name: "t.x", Part: "definition"}, {Kind: "view", Name: "v", Part: "query"},
			{Kind: "function", Name: "f()", Part: "source"}, {Kind: "routines of", Name: "extra"},
		},
	}
	ds, absent, _ := CompareSnapshot(file, target, testComparison, SnapshotWords{Syntax: sqlsplit.PostgreSQL}, fileWords)
	if got, want := ids(ds), []string{"table:extra drop"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	var names []string
	for _, a := range absent {
		names = append(names, a.GetName())
	}
	if want := []string{"table secret", "trigger t.x's definition", "view v's query"}; !slices.Equal(names, want) {
		t.Errorf("absent %q, want %q", names, want)
	}
	if target.Relations[0].GetTriggers()[0].GetDefinition() == "" || view.GetViewQuery() == "" {
		t.Error("the target was changed")
	}
}

func TestSnapshotHead(t *testing.T) {
	for name, tt := range map[string]struct {
		file, target string
		numbers      int
		want         bool
	}{
		"one major version":              {"17.2 (Debian 17.2-1)", "17.9", 1, false},
		"two":                            {"14.9", "17.2", 1, true},
		"MySQL's second number is major": {"8.0.40", "8.4.3", 2, true},
		"MySQL's third is not":           {"8.4.1", "8.4.3", 2, false},
		"versions that write alike":      {"3.45.0", "4.0.0", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			head := SnapshotHead(&snapshot.File{ServerVersion: tt.file}, "TestSQL", tt.target, SnapshotWords{Major: tt.numbers})
			if head.GetOtherVersion() != tt.want {
				t.Errorf("another major version is %v, want %v", head.GetOtherVersion(), tt.want)
			}
		})
	}
}
