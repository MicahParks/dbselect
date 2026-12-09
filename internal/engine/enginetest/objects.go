package enginetest

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// Objects is a database for the schema editor's suite: comments, a view's query, triggers, and sequences. Its
// Setup makes, in the default schema, objects_t (id INT PRIMARY KEY, note a text of 40), objects_log (note a
// text of 40), the view objects_v of objects_t's rows, and objects_seq where the engine has sequences.
type Objects struct {
	DB engine.DB
	// Fold names an object its unquoted name makes: Oracle's upper case. Nil keeps the name as written.
	Fold func(string) string
	// Drop drops what the suite made before, each where it may not exist: run and let refuse.
	Drop  []string
	Setup []string
	// ViewQuery is objects_v's new query: objects_t's rows whose id is above 1.
	ViewQuery string
	// Trigger is objects_trg, after an insert on objects_t, writing 'first' to objects_log; Replaced is it again
	// writing 'second'. Insert is an insert of one row into objects_t taking the id from %d.
	Trigger, Replaced string
	Insert            func(id int) string
	// Syntax splits a trigger's statement, as the engine's PlanAlter does.
	Syntax sqlsplit.Syntax
}

// ObjectsSuite sets and drops comments, replaces a view's query, adds, replaces, disables, and drops a trigger,
// and changes a sequence, each where the engine has the capability.
func ObjectsSuite(t *testing.T, o Objects) {
	ctx := t.Context()
	name := func(s string) string {
		if o.Fold == nil {
			return s
		}
		return o.Fold(s)
	}
	schema := o.DB.Info().DefaultSchema
	Try(t, o.DB, o.Drop...)
	t.Cleanup(func() { Try(t, o.DB, o.Drop...) })
	Exec(t, o.DB, o.Setup...)
	alterer, ok := o.DB.(engine.TableAlterer)
	if !ok {
		t.Fatal("the engine alters no table")
	}
	alter := func(t *testing.T, relation string, changes ...*dbselectv1.TableChange) {
		t.Helper()
		stmts, err := alterer.PlanAlter(ctx, schema, name(relation), changes)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := alterer.ApplyDDL(ctx, stmts); err != nil {
			t.Fatalf("%v: %v", engine.Displays(stmts), err)
		}
	}
	relation := func(t *testing.T, relation string) *dbselectv1.RelationDetails {
		t.Helper()
		r, err := o.DB.Relation(ctx, schema, name(relation))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	count := func(t *testing.T, table string) uint64 {
		t.Helper()
		n, err := o.DB.Count(ctx, schema, name(table), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	insert := func(t *testing.T, id int) {
		t.Helper()
		ExecCommitted(t, o.DB, o.Insert(id))
	}

	t.Run("comments", func(t *testing.T) {
		if !engine.Has(o.DB, dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS) {
			t.Skip("the engine sets no comment")
		}
		comment := func(column, text string) *dbselectv1.TableChange {
			if column == "" {
				return dbselectv1.TableChange_builder{SetComment: proto.String(text)}.Build()
			}
			return dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{
				Name: proto.String(name(column)), Comment: proto.String(text),
			}.Build()}.Build()
		}
		column := func(r *dbselectv1.RelationDetails) *dbselectv1.ColumnDetails {
			for _, c := range r.GetColumns() {
				if c.GetName() == name("note") {
					return c
				}
			}
			t.Fatal("objects_t has no note")
			return nil
		}
		was := column(relation(t, "objects_t"))
		alter(t, "objects_t", comment("", "the people's notes"), comment("note", `it's what they said\`))
		r := relation(t, "objects_t")
		if r.GetComment() != "the people's notes" || column(r).GetComment() != `it's what they said\` {
			t.Fatalf("comments %q and %q", r.GetComment(), column(r).GetComment())
		}
		// A comment set by declaring the column again keeps the rest of it.
		if now := column(r); now.GetDataType() != was.GetDataType() || now.GetNullable() != was.GetNullable() || now.GetDefaultValue() != was.GetDefaultValue() {
			t.Fatalf("the column was %v and is %v", was, now)
		}
		alter(t, "objects_t", comment("", ""), comment("note", ""))
		r = relation(t, "objects_t")
		if r.GetComment() != "" || column(r).GetComment() != "" {
			t.Fatalf("comments %q and %q were not dropped", r.GetComment(), column(r).GetComment())
		}
	})

	t.Run("view", func(t *testing.T) {
		if !engine.Has(o.DB, dbselectv1.Capability_CAPABILITY_ALTER_VIEWS) {
			t.Skip("the engine replaces no view")
		}
		insert(t, 1)
		insert(t, 2)
		if q := relation(t, "objects_v").GetViewQuery(); q == "" {
			t.Fatal("the view has no query to change")
		}
		before := count(t, "objects_v")
		alter(t, "objects_v", dbselectv1.TableChange_builder{SetViewQuery: proto.String(o.ViewQuery)}.Build())
		if after := count(t, "objects_v"); after != before-1 {
			t.Fatalf("the view has %d rows, %d before", after, before)
		}
		if q := relation(t, "objects_v").GetViewQuery(); !strings.Contains(q, "1") {
			t.Fatalf("the view's query is %q", q)
		}
	})

	t.Run("triggers", func(t *testing.T) {
		if !engine.Has(o.DB, dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS) {
			t.Skip("the engine changes no trigger")
		}
		trigger := func(t *testing.T) *dbselectv1.Trigger {
			t.Helper()
			triggers := relation(t, "objects_t").GetTriggers()
			i := slices.IndexFunc(triggers, func(tr *dbselectv1.Trigger) bool { return strings.EqualFold(tr.GetName(), "objects_trg") })
			if i < 0 {
				return nil
			}
			return triggers[i]
		}
		if _, err := alterer.PlanAlter(ctx, schema, name("objects_t"), []*dbselectv1.TableChange{
			dbselectv1.TableChange_builder{AddTrigger: proto.String("DROP TABLE objects_t")}.Build(),
		}); err == nil {
			t.Fatal("a statement that makes no trigger was planned as one")
		}
		alter(t, "objects_t", dbselectv1.TableChange_builder{AddTrigger: proto.String(o.Trigger)}.Build())
		logged := count(t, "objects_log")
		insert(t, 10)
		if count(t, "objects_log") != logged+1 {
			t.Fatal("the trigger did not run")
		}
		added := trigger(t)
		if added == nil || !added.GetEnabled() {
			t.Fatalf("the trigger is %v", added)
		}
		// The definition read back is one the editor can replace it with.
		if _, err := engine.TriggerStatement(added.GetDefinition(), o.Syntax); err != nil {
			t.Fatalf("the trigger's definition %q: %v", added.GetDefinition(), err)
		}
		alter(t, "objects_t", dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{
			Name: proto.String(added.GetName()), Definition: proto.String(o.Replaced),
		}.Build()}.Build())
		if replaced := trigger(t); replaced == nil || !strings.Contains(replaced.GetDefinition(), "second") {
			t.Fatalf("the trigger was not replaced: %v", replaced)
		}
		if engine.Has(o.DB, dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS) {
			enable := func(on bool) *dbselectv1.TableChange {
				return dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{
					Name: proto.String(added.GetName()), Enabled: proto.Bool(on),
				}.Build()}.Build()
			}
			alter(t, "objects_t", enable(false))
			if trigger(t).GetEnabled() {
				t.Fatal("the trigger was not disabled")
			}
			logged = count(t, "objects_log")
			insert(t, 11)
			if count(t, "objects_log") != logged {
				t.Fatal("a disabled trigger ran")
			}
			alter(t, "objects_t", enable(true))
			if !trigger(t).GetEnabled() {
				t.Fatal("the trigger was not enabled")
			}
		}
		alter(t, "objects_t", dbselectv1.TableChange_builder{DropTrigger: proto.String(added.GetName())}.Build())
		if trigger(t) != nil {
			t.Fatal("the trigger was not dropped")
		}
	})

	t.Run("sequence", func(t *testing.T) {
		sequences, ok := o.DB.(engine.SequenceAlterer)
		if !ok {
			t.Skip("the engine changes no sequence")
		}
		before, err := sequences.Sequence(ctx, schema, name("objects_seq"))
		if err != nil {
			t.Fatal(err)
		}
		if before.GetIncrement() != "1" || before.GetCycle() || before.GetDefinition() == "" {
			t.Fatalf("the sequence reads %v", before)
		}
		change := dbselectv1.SequenceChange_builder{
			Increment:   proto.String("5"),
			MaxValue:    proto.String("100000"),
			Cache:       proto.String("20"),
			Cycle:       proto.Bool(true),
			RestartWith: proto.String("500"),
		}.Build()
		stmts, err := sequences.PlanSequence(ctx, schema, name("objects_seq"), change)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sequences.ApplyDDL(ctx, stmts); err != nil {
			t.Fatalf("%v: %v", engine.Displays(stmts), err)
		}
		after, err := sequences.Sequence(ctx, schema, name("objects_seq"))
		if err != nil {
			t.Fatal(err)
		}
		if after.GetIncrement() != "5" || after.GetMaxValue() != "100000" || after.GetCache() != "20" || !after.GetCycle() {
			t.Fatalf("the sequence reads %v", after)
		}
		back := dbselectv1.SequenceChange_builder{MaxValue: proto.String(""), Cache: proto.String(""), Cycle: proto.Bool(false)}.Build()
		if stmts, err = sequences.PlanSequence(ctx, schema, name("objects_seq"), back); err != nil {
			t.Fatal(err)
		}
		if _, err := sequences.ApplyDDL(ctx, stmts); err != nil {
			t.Fatalf("%v: %v", engine.Displays(stmts), err)
		}
		if after, err = sequences.Sequence(ctx, schema, name("objects_seq")); err != nil || after.GetCycle() || after.GetMaxValue() == "100000" {
			t.Fatalf("the sequence reads %v: %v", after, err)
		}
		if _, err := sequences.Sequence(ctx, schema, name("objects_none")); err == nil {
			t.Fatal("a sequence that is not there was read")
		}
	})
}

// ExecCommitted runs each statement on a console of db and commits it where the console holds a transaction.
func ExecCommitted(t *testing.T, db engine.DB, statements ...string) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	for _, statement := range statements {
		if refused := refusal(ctx, console, statement); refused != nil {
			t.Fatalf("%s: %v", statement, refused)
		}
	}
	if tx, ok := console.(engine.Transactor); ok && tx.Transaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
}
