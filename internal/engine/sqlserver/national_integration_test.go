package sqlserver

import (
	"encoding/hex"
	"strings"
	"testing"
	"unicode/utf16"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// brokenTexts end lines in a backslash, which SQL Server leaves out of a literal, and the line break with it.
var brokenTexts = []string{
	"a\\\nb", "a\\\r\nb", "a\\\rb", "a\\\r\r\nb", "\\\n", "\\\\\n\\\n", "it's\\\n'", "日本\\\n", "a\\\nGO\n$(b)\\\r\n:r x", strings.Repeat("é", 4100) + "\\\nb",
}

func bytesOf(text string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(text)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return strings.ToUpper(hex.EncodeToString(b))
}

// TestTextWhole runs what the app writes for a customer to run, and what it sends with a text in the statement, and looks
// at what SQL Server stored.
func TestTextWhole(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		enginetest.Exec(t, db, "CREATE TABLE whole (id INT NOT NULL PRIMARY KEY, v NVARCHAR(MAX), w NVARCHAR(50))", "INSERT INTO whole (id) VALUES (1)")
		stored := func() string {
			return one(t, db, "SELECT CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), v), 2) FROM whole WHERE id = 1")
		}
		for _, sent := range brokenTexts {
			for name, literal := range map[string]string{"a script": text(sent), "a statement": nLiteral(sent)} {
				if got := one(t, db, "SELECT CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), "+literal+"), 2)"); got != bytesOf(sent) {
					t.Errorf("%s makes %.80s of %.40q, not %.80s", name, got, sent, bytesOf(sent))
				}
			}
			stmts, err := db.Plan(t.Context(), "dbo", "whole", engine.Changes{Updates: []*dbselectv1.RowUpdate{
				dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{change("v", cell(sent))}}.Build(),
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Apply(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			if got := stored(); got != bytesOf(sent) {
				t.Errorf("an edit stored %.80s for %.40q", got, sent)
			}
			enginetest.Exec(t, db, "UPDATE whole SET v = NULL")
			if _, err := db.db.ExecContext(t.Context(), engine.Displays(stmts)[0]); err != nil {
				t.Fatal(err)
			}
			if got := stored(); got != bytesOf(sent) {
				t.Errorf("the statement shown for an edit stored %.80s for %.40q", got, sent)
			}
		}

		// A default and a check are kept as SQL Server writes them, and read again for each row.
		for _, sent := range brokenTexts[:len(brokenTexts)-1] {
			literal := keptLiteral(sent)
			enginetest.Exec(t, db, "DROP TABLE IF EXISTS kept")
			if _, err := db.db.ExecContext(t.Context(), "CREATE TABLE kept (id INT, v NVARCHAR(50) DEFAULT "+literal+", CHECK (v = "+literal+"))"); err != nil {
				t.Fatal(err)
			}
			enginetest.Exec(t, db, "INSERT INTO kept (id) VALUES (1)")
			if got := one(t, db, "SELECT CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), v), 2) FROM kept"); got != bytesOf(sent) {
				t.Errorf("a default makes %s of %q", got, sent)
			}
			// Its type changes, and the default comes back from what the catalog says.
			if sent != brokenTexts[0] {
				continue
			}
			enginetest.Exec(t, db, "DELETE FROM kept", "ALTER TABLE kept DROP CONSTRAINT "+one(t, db, "SELECT name FROM sys.check_constraints WHERE parent_object_id = OBJECT_ID('kept')"))
			if _, err := alter(t.Context(), db, "kept", dbselectv1.TableChange_builder{
				AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("v"), DataType: proto.String("nvarchar(60)")}.Build()}.Build()); err != nil {
				t.Fatal(err)
			}
			enginetest.Exec(t, db, "INSERT INTO kept (id) VALUES (1)")
			if got := one(t, db, "SELECT v FROM kept"); got != sent {
				t.Errorf("after the column's type changed its default is %q", got)
			}
		}
		said := "a\\\n日\\\r\nb"
		if _, err := alter(t.Context(), db, "whole",
			dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: proto.String("w"), Comment: proto.String(said)}.Build()}.Build(),
		); err != nil {
			t.Fatal(err)
		}
		if got := engine.ColumnOf(relation(t, db, "whole"), "w").GetComment(); got != said {
			t.Errorf("the comment is %q", got)
		}
	})
}

func relation(t *testing.T, db *DB, name string) *dbselectv1.RelationDetails {
	t.Helper()
	r, err := db.Relation(t.Context(), "dbo", name)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
