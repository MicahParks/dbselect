package enginetest

import (
	"database/sql"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// ImpactCase is a schema change whose rule a suite holds to what it measures as the server makes the change.
type ImpactCase struct {
	Table string
	// Change nil is the table's drop.
	Change *dbselectv1.TableChange
	// Unknown is a change no rule covers, which must say so.
	Unknown bool
	// Gentle is a change whose gentler way has statements, which the suite runs as they are.
	Gentle bool
	// Setup runs before the change is judged, and Undo after it is made.
	Setup, Undo []string
}

// Measured is what a server did as it made a change.
type Measured struct {
	Blocking dbselectv1.Blocking
	Work     dbselectv1.TableWork
}

// CheckImpact holds a rule's impact to what was measured.
func CheckImpact(t *testing.T, c ImpactCase, impact *dbselectv1.ChangeImpact, got Measured) {
	t.Helper()
	// A scan is measured the same whether it checks the rows or builds an index of them.
	work := impact.GetWork()
	if work == dbselectv1.TableWork_TABLE_WORK_INDEX {
		work = dbselectv1.TableWork_TABLE_WORK_SCAN
	}
	switch {
	case c.Unknown:
		if impact.GetBlocking() != dbselectv1.Blocking_BLOCKING_UNSPECIFIED || impact.GetWork() != dbselectv1.TableWork_TABLE_WORK_UNSPECIFIED || impact.GetReason() == "" {
			t.Errorf("a change no rule covers is %v", impact)
		}
		t.Logf("not known, measured %v %v", got.Blocking, got.Work)
		return
	case impact.GetBlocking() != got.Blocking || work != got.Work:
		t.Errorf("the rule says %v %v, and the server did %v %v", impact.GetBlocking(), impact.GetWork(), got.Blocking, got.Work)
	case impact.GetReason() == "":
		t.Error("the impact has no reason")
	}
	if gentle := len(impact.GetGentler().GetStatements()) > 0; gentle != c.Gentle {
		t.Errorf("a gentler way with statements: %v, want %v", gentle, c.Gentle)
	}
}

// The changes a suite's cases are made of.

func AddColumn(name, dataType, value string, nullable bool) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{
		Name: new(name), DataType: new(dataType), DefaultValue: new(value), Nullable: new(nullable),
	}.Build()}.Build()
}

func Retype(column, dataType string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(column), DataType: new(dataType)}.Build()}.Build()
}

func SetNullable(column string, nullable bool) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(column), Nullable: new(nullable)}.Build()}.Build()
}

func SetDefault(column, value string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(column), DefaultValue: new(value)}.Build()}.Build()
}

func AddKey(kind dbselectv1.ConstraintKind, name string, columns ...string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: kind.Enum(), Name: new(name), Columns: columns}.Build()}.Build()
}

func AddCheck(name, condition string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{
		Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Name: new(name), Check: new(condition),
	}.Build()}.Build()
}

func AddForeignKey(name, column, schema, table, referenced string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{
		Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Name: new(name), Columns: []string{column},
		ReferencedSchema: new(schema), ReferencedTable: new(table), ReferencedColumns: []string{referenced},
	}.Build()}.Build()
}

func DropConstraint(kind dbselectv1.ConstraintKind, name string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Kind: kind.Enum(), Name: new(name)}.Build()}.Build()
}

func AddIndex(name string, unique bool, columns ...string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new(name), Unique: new(unique), Columns: columns}.Build()}.Build()
}

func rename(name, to string) *dbselectv1.RenameObject {
	return dbselectv1.RenameObject_builder{Name: new(name), NewName: new(to)}.Build()
}

func RenameIndex(name, to string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{RenameIndex: rename(name, to)}.Build()
}

func RenameConstraint(name, to string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{RenameConstraint: rename(name, to)}.Build()
}

func RenameColumn(name, to string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: new(name), NewName: new(to)}.Build()}.Build()
}

func ColumnComment(name, comment string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: new(name), Comment: new(comment)}.Build()}.Build()
}

func ReplaceTrigger(name, definition string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: new(name), Definition: new(definition)}.Build()}.Build()
}

// Plan is a case's statements: its change's, or the table's drop's.
func Plan(t *testing.T, db engine.SchemaComparer, schema string, c ImpactCase) []engine.Statement {
	t.Helper()
	var stmts []engine.Statement
	var err error
	if c.Change == nil {
		stmts, err = db.PlanDrop(schema, c.Table)
	} else {
		stmts, err = db.PlanAlter(t.Context(), schema, c.Table, []*dbselectv1.TableChange{c.Change})
	}
	if err != nil {
		t.Fatal(err)
	}
	return stmts
}

// Judge is the rule's impact of one change, held to the engine's declaration of the capability.
func Judge(t *testing.T, db engine.DB, schema, table string, change *dbselectv1.TableChange) *dbselectv1.TableImpact {
	t.Helper()
	assessor, ok := db.(engine.ImpactAssessor)
	if !ok {
		t.Fatal("the engine assesses no schema change")
	}
	impact, err := assessor.Assess(t.Context(), schema, table, []*dbselectv1.TableChange{change})
	if err != nil {
		t.Fatal(err)
	}
	if len(impact.GetChanges()) != 1 {
		t.Fatalf("%d impacts of one change", len(impact.GetChanges()))
	}
	return impact
}

// During runs statement and counts the times another session runs the other, a write or a read, while it does, leaving
// out its first and last moments: every change locks the table for an instant at either end.
func During(t *testing.T, db *sql.DB, statement, other string, args ...any) (int, time.Duration) {
	t.Helper()
	done := make(chan error, 1)
	begun := time.Now()
	go func() {
		_, err := db.ExecContext(t.Context(), statement)
		done <- err
	}()
	var ends []time.Time
	for {
		if _, err := db.ExecContext(t.Context(), other, args...); err != nil {
			t.Fatal(err)
		}
		ends = append(ends, time.Now())
		// A pause leaves the server's processors to the statement.
		time.Sleep(time.Millisecond)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
			took := time.Since(begun)
			through := 0
			for _, end := range ends[:len(ends)-1] {
				if end.Sub(begun) > took/4 && end.Sub(begun) < took*3/4 {
					through++
				}
			}
			return through, took
		default:
		}
	}
}
