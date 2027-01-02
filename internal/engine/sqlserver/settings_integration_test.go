package sqlserver

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestIndexSettings: an index that a change makes again, asked to or not, is filled, compressed, locked, stored, and
// turned off as it was.
func TestIndexSettings(t *testing.T) { eachOwned(t, testIndexSettings) }

func testIndexSettings(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	et.Exec(t, db, "CREATE PARTITION FUNCTION settled_f (int) AS RANGE LEFT FOR VALUES (10, 20)", "CREATE PARTITION SCHEME settled_s AS PARTITION settled_f ALL TO ([PRIMARY])",
		"CREATE SCHEMA settled")
	setup := []string{"DROP VIEW IF EXISTS settled.v", "DROP TABLE IF EXISTS settled.t",
		`CREATE TABLE settled.t (id int NOT NULL CONSTRAINT t_pk PRIMARY KEY WITH (FILLFACTOR = 60, DATA_COMPRESSION = ROW), a int NOT NULL, b int NOT NULL, c int NOT NULL,
			CONSTRAINT t_u UNIQUE (b, c) WITH (FILLFACTOR = 65, IGNORE_DUP_KEY = OFF, PAD_INDEX = ON))`,
		`CREATE INDEX t_parts ON settled.t (a, b) WITH (DATA_COMPRESSION = PAGE ON PARTITIONS (1, 3), DATA_COMPRESSION = ROW ON PARTITIONS (2), OPTIMIZE_FOR_SEQUENTIAL_KEY = ON, STATISTICS_NORECOMPUTE = ON) ON settled_s (a)`,
		"CREATE INDEX t_off ON settled.t (b) WITH (FILLFACTOR = 70, PAD_INDEX = ON, ALLOW_ROW_LOCKS = OFF, ALLOW_PAGE_LOCKS = OFF)", "ALTER INDEX t_off ON settled.t DISABLE",
		"CREATE INDEX t_plain ON settled.t (c)",
		"CREATE VIEW settled.v WITH SCHEMABINDING AS SELECT id, a, b FROM settled.t",
		"CREATE UNIQUE CLUSTERED INDEX v_id ON settled.v (id) WITH (FILLFACTOR = 50, PAD_INDEX = ON, DATA_COMPRESSION = PAGE)",
		"CREATE INDEX v_a ON settled.v (a) WITH (FILLFACTOR = 55, ALLOW_PAGE_LOCKS = OFF, DATA_COMPRESSION = ROW)",
		"CREATE INDEX v_off ON settled.v (b) WITH (FILLFACTOR = 45, ALLOW_ROW_LOCKS = OFF)", "ALTER INDEX v_off ON settled.v DISABLE"}
	for _, of := range []struct{ relation, name, kind string }{{"t", "t_pk", "CONSTRAINT"}, {"t", "t_u", "CONSTRAINT"}, {"t", "t_parts", "INDEX"}, {"t", "t_off", "INDEX"}, {"t", "t_plain", "INDEX"}, {"v", "v_id", "INDEX"}, {"v", "v_off", "INDEX"}} {
		kind := map[string]string{"t": "TABLE", "v": "VIEW"}[of.relation]
		setup = append(setup, "EXEC sys.sp_addextendedproperty 'MS_Description', 'it''s "+of.name+"', 'SCHEMA', 'settled', '"+kind+"', '"+of.relation+"', '"+of.kind+"', '"+of.name+"'")
	}
	et.Exec(t, db, setup...)
	const settingsNow = `SELECT STRING_AGG(CONCAT(OBJECT_NAME(i.object_id), ' ', i.name, ' fill ', i.fill_factor, ' pad ', i.is_padded, ' rows ', i.allow_row_locks, ' pages ', i.allow_page_locks,
		' last ', i.optimize_for_sequential_key, ' off ', i.is_disabled, ' said ', e.said, ' on ', s.name, ' ', p.list, ' ', c.list), CHAR(10)) WITHIN GROUP (ORDER BY OBJECT_NAME(i.object_id), i.name)
		FROM sys.indexes i JOIN sys.data_spaces s ON s.data_space_id = i.data_space_id
		OUTER APPLY (SELECT STRING_AGG(p.data_compression_desc COLLATE DATABASE_DEFAULT, ',') WITHIN GROUP (ORDER BY p.partition_number) AS list FROM sys.partitions p WHERE p.object_id = i.object_id AND p.index_id = i.index_id) p
		OUTER APPLY (SELECT STRING_AGG(COL_NAME(c.object_id, c.column_id), ',') WITHIN GROUP (ORDER BY c.key_ordinal) AS list FROM sys.index_columns c WHERE c.object_id = i.object_id AND c.index_id = i.index_id AND c.key_ordinal > 0) c
		OUTER APPLY (SELECT CONVERT(varchar(50), e.value) AS said FROM sys.extended_properties e WHERE e.class = 7 AND e.major_id = i.object_id AND e.minor_id = i.index_id
			OR e.class = 1 AND e.minor_id = 0 AND e.major_id = OBJECT_ID('settled.' + i.name)) e
		WHERE OBJECT_SCHEMA_NAME(i.object_id) = 'settled'`
	settings := func() []string {
		t.Helper()
		var out string
		if err := db.db.QueryRowContext(t.Context(), settingsNow).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return strings.Split(out, "\n")
	}
	before := settings()
	if len(before) != 8 {
		t.Fatalf("the indexes are\n%s", strings.Join(before, "\n"))
	}
	with := func(moved map[string]string) []string {
		out := make([]string, len(before))
		for i, line := range before {
			for from, to := range moved {
				if strings.HasPrefix(line, from+" ") {
					line = line[:strings.LastIndex(line, " ")+1] + to
				}
			}
			out[i] = line
		}
		return out
	}
	query := func(query string, head *dbselectv1.ViewHead) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{SetViewQuery: proto.String(query), ViewHead: head}.Build()
	}
	index := func(name string, columns ...string) []*dbselectv1.TableChange {
		return []*dbselectv1.TableChange{
			dbselectv1.TableChange_builder{DropIndex: proto.String(name)}.Build(),
			dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: proto.String(name), Columns: columns}.Build()}.Build(),
		}
	}
	key := func(name string, kind dbselectv1.ConstraintKind, columns ...string) []*dbselectv1.TableChange {
		return []*dbselectv1.TableChange{
			dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String(name), Kind: kind.Enum()}.Build()}.Build(),
			dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Name: proto.String(name), Kind: kind.Enum(), Columns: columns}.Build()}.Build(),
		}
	}
	keys := append(key("t_pk", dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, "id", "a"), key("t_u", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "c", "b")...)
	for name, c := range map[string]struct {
		relation string
		changes  []*dbselectv1.TableChange
		moved    map[string]string
	}{
		"a view's query":              {relation: "v", changes: []*dbselectv1.TableChange{query("SELECT id, a, b FROM settled.t WHERE id > 0", nil)}},
		"a view's query and its head": {relation: "v", changes: []*dbselectv1.TableChange{query("SELECT id, a, b FROM settled.t WHERE id > 1", dbselectv1.ViewHead_builder{Options: proto.String("SCHEMABINDING")}.Build())}},
		"a table's indexes":           {relation: "t", changes: append(index("t_parts", "b"), index("t_off", "c", "a")...), moved: map[string]string{"t t_parts": "b", "t t_off": "c,a"}},
		"a table's keys":              {relation: "t", changes: keys, moved: map[string]string{"t t_pk": "id,a", "t t_u": "c,b"}},
	} {
		for way, plan := range map[string]func() ([]engine.Statement, error){
			"the Structure tab": func() ([]engine.Statement, error) {
				return engine.PlanAlterAround(t.Context(), db, "settled", c.relation, c.changes, nil)
			},
			"a compare": func() ([]engine.Statement, error) {
				return engine.PlanSchema(t.Context(), db, "settled", []*dbselectv1.SchemaChange{
					dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: proto.String(c.relation), Changes: c.changes}.Build()}.Build(),
				})
			},
		} {
			t.Run(name+" by "+way, func(t *testing.T) {
				et.Exec(t, db, setup...)
				stmts, err := plan()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.ApplyDDL(t.Context(), stmts); err != nil {
					t.Fatalf("%v:\n%s", err, strings.Join(engine.Displays(stmts), "\n"))
				}
				et.SameLines(t, "the indexes", settings(), with(c.moved))
			})
		}
	}
}
