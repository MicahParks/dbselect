package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

// shopBackup is a SQL Server 2022's compressed backup of a small database.
const shopBackup = "testdata/shop.bak"

func openShop(t *testing.T) *backupDB {
	t.Helper()
	db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: proto.String(shopBackup)}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*backupDB)
}

func askedOf(t *testing.T, db engine.DB, sql string) ([]string, error) {
	t.Helper()
	c, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var rows []*dbselectv1.Row
	err = c.Execute(t.Context(), engine.ExecParams{QueryID: "q", SQL: sql, MaxRows: 1000}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			return errors.New(e.GetFailed().GetError().GetMessage())
		}
		rows = append(rows, e.GetRows().GetRows()...)
		return nil
	})
	return cellsOf(rows), err
}

func TestBackupCatalog(t *testing.T) {
	db := openShop(t)
	schemas, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range schemas {
		for _, r := range s.GetRelations() {
			got = append(got, s.GetName()+"."+r.GetName())
		}
		for _, r := range s.GetRoutines() {
			got = append(got, s.GetName()+"."+r.GetName()+"()")
		}
	}
	want := []string{
		"dbo.empty_table", "dbo.files", "dbo.history", "dbo.sessions", "sales.customers", "sales.order_lines", "sales.orders", "sales.open_orders",
		"sales.close_order()", "sales.no_deletes()", "sales.spent()",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the catalog is %q, not %q", got, want)
	}
	for name, test := range map[string]struct {
		schema, name string
		kind         engine.DumpObject
		want         string
	}{
		"table":     {"dbo", "empty_table", engine.DumpRelation, "[id] int IDENTITY(5,10) NOT NULL"},
		"view":      {"sales", "open_orders", engine.DumpRelation, "CREATE VIEW sales.open_orders AS SELECT id, customer_id, total FROM sales.orders WHERE state = 'open'"},
		"procedure": {"sales", "close_order", engine.DumpRoutine, "CREATE PROCEDURE sales.close_order @id int"},
	} {
		t.Run(name, func(t *testing.T) {
			text, _, err := db.DumpDefinition(test.schema, test.kind, test.name)
			if err != nil || !strings.Contains(text, test.want) {
				t.Errorf("got %q, %v", text, err)
			}
		})
	}
}

func TestBackupRows(t *testing.T) {
	db := openShop(t)
	for name, test := range map[string]struct {
		p    engine.RowsParams
		want []string
	}{
		"in place": {
			engine.RowsParams{Schema: "sales", Name: "customers", Limit: 2},
			[]string{"1|Zoë Ångström|c1@example.com|2025-01-01 07:00:00|12.34|1", "2|李 小龍|c2@example.com|2025-01-01 14:00:00|24.68|1"},
		},
		"further on": {
			engine.RowsParams{Schema: "sales", Name: "order_lines", Limit: 1, Offset: 2399},
			[]string{"1200|2|Product 1|2|7.00|14.00"},
		},
		"sorted": {
			engine.RowsParams{Schema: "sales", Name: "customers", Limit: 1, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("credit"), Descending: proto.Bool(true)}.Build()}},
			[]string{"200|Customer 200|c200@example.com|2025-02-28 08:00:00|2468.00|0"},
		},
		"of every type": {
			engine.RowsParams{Schema: "dbo", Name: "files", Limit: 1},
			[]string{`6F9619FF-8B86-D011-B42D-00C04FC964FF|logo.png|\x89504e470d0a1a0a|2025-03-04 05:06:07.891 +02:00|<tags><tag n="1">logo</tag></tags>`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows, _, err := db.Rows(t.Context(), test.p)
			if err != nil {
				t.Fatal(err)
			}
			if got := cellsOf(rows.GetRows()); !slices.Equal(got, test.want) {
				t.Errorf("got %q, not %q", got, test.want)
			}
		})
	}
	if n, err := db.Count(t.Context(), "sales", "orders", nil, ""); err != nil || n != 1200 {
		t.Errorf("counted %d, %v", n, err)
	}
}

func TestBackupSQL(t *testing.T) {
	db := openShop(t)
	for name, test := range map[string]struct {
		sql, refused string
		want         []string
	}{
		"any case":         {sql: "SELECT id FROM sales.customers WHERE name = 'ANNA SMITH ' ORDER BY id", want: []string{"3", "4"}},
		"join":             {sql: "SELECT COUNT(*), SUM(l.amount) FROM sales.orders o JOIN sales.order_lines l ON l.order_id = o.id WHERE o.state = 'Open'", want: []string{"600|5250"}},
		"join on any case": {sql: "SELECT COUNT(*) FROM sales.customers a JOIN sales.customers b ON b.name = a.name WHERE a.id < 5", want: []string{"6"}},
		"long":             {sql: "SELECT DISTINCT length(note) FROM sales.orders WHERE id % 50 = 0", want: []string{"11700"}},
		"bytes":            {sql: "SELECT length(body), hex(substr(body, 49999, 2)) FROM files WHERE name = 'BIG.bin'", want: []string{"50000|3839"}},
		"columnstore":      {sql: "SELECT count(*), sum(visits) FROM history", want: []string{"200|60300"}},
		"in memory":        {sql: "SELECT * FROM sessions", refused: "memory-optimized"},
		"write":            {sql: "DELETE FROM sales.customers", refused: "read-only"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := askedOf(t, db, test.sql)
			if test.refused != "" {
				if err == nil || !strings.Contains(err.Error(), test.refused) {
					t.Errorf("not refused for %q: %v, %q", test.refused, err, got)
				}
				return
			}
			if err != nil || !slices.Equal(got, test.want) {
				t.Errorf("got %q, %v, not %q", got, err, test.want)
			}
		})
	}
	_, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "dbo", Name: "sessions", Limit: 1})
	if err == nil || db.Describe(err) == nil || !strings.Contains(err.Error(), "memory-optimized") {
		t.Errorf("a memory-optimized table's rows are not refused by name: %v", err)
	}
}

// A view and a function have no rows here, and one made WITH ENCRYPTION not even its text: each is said to be so.
func TestBackupCodeInSQL(t *testing.T) {
	const noRows, encrypted = "a backup holds its definition and none of its rows", "its definition is encrypted in the backup"
	db := openShop(t)
	for sql, want := range map[string]string{
		"SELECT * FROM sales.open_orders":           "open_orders is a view: " + noRows,
		"SELECT * FROM [Sales].[Open_Orders]":       "open_orders is a view: " + noRows,
		"SELECT (SELECT count(*) FROM open_orders)": "open_orders is a view: " + noRows,
		"SELECT * FROM sales.spent(1)":              "spent is a function: a backup holds its definition, and only a server runs it",
		"SELECT spent(1)":                           "spent is a function: a backup holds its definition, and only a server runs it",
		"SELECT * FROM dbo.open_orders":             "no such table: dbo.open_orders",
		"SELECT * FROM sales.close_order":           "no such table: sales.close_order",
	} {
		_, err := askedOf(t, db, sql)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sql, err)
		}
	}
	for _, m := range db.inner.current.backup.backup.Modules {
		m.Text, m.Unread = "", "it was made WITH ENCRYPTION, so "+encrypted
	}
	for _, sql := range []string{"SELECT * FROM sales.open_orders", "SELECT * FROM sales.spent(1)", "SELECT spent(1)"} {
		if _, err := askedOf(t, db, sql); err == nil || !strings.Contains(err.Error(), encrypted) {
			t.Errorf("%s with its definition encrypted: %v", sql, err)
		}
	}
	_, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "sales", Name: "open_orders", Limit: 1})
	if err == nil || db.Describe(err) == nil || !strings.Contains(err.Error(), encrypted) {
		t.Errorf("an encrypted view's rows: %v", err)
	}
}

func TestBackupExport(t *testing.T) {
	db := openShop(t)
	if e := engine.RowsEngine(db); e != dbselectv1.Engine_ENGINE_SQLSERVER {
		t.Errorf("its rows are written for %s", e)
	}
	for name, p := range map[string]engine.RowsParams{
		"whole":    {Schema: "sales", Name: "orders"},
		"filtered": {Schema: "sales", Name: "orders", Where: "id > 0"},
	} {
		t.Run(name, func(t *testing.T) {
			n := 0
			err := db.ExportRows(t.Context(), "e", p, func(_ []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error {
				n += len(rows)
				return nil
			})
			if err != nil || n != 1200 {
				t.Errorf("%d rows, %v", n, err)
			}
		})
	}
}

func TestBackupSaysWhatItIs(t *testing.T) {
	db := openShop(t)
	<-db.inner.current.backup.settled
	dump := db.Dump()
	if dump.GetMadeBy() != "SQL Server 2022 (16.0.4325)" || dump.GetDatabase() != "bakread_shop" || dump.GetState() != dbselectv1.DumpState_DUMP_STATE_WHOLE || dump.GetBackup().GetSets()[0].GetName() != "Shop, before the move" {
		t.Errorf("got %v", dump)
	}
	for _, table := range dump.GetTables() {
		if table.GetDoubt() != "" {
			t.Errorf("%s is in doubt: %s", table.GetName(), table.GetDoubt())
		}
		if refused := table.GetState() == dbselectv1.DumpTableState_DUMP_TABLE_STATE_REFUSED; refused != (table.GetName() == "sessions") {
			t.Errorf("%s is %v: %s", table.GetName(), table.GetState(), table.GetError())
		}
		if table.GetName() == "files" && (len(table.GetLeftColumns()) != 1 || table.GetLeftColumns()[0].GetName() != "half") {
			t.Errorf("the columns left out of files are %v", table.GetLeftColumns())
		}
	}
}

// Pages that don't fit together are no damage where the table's rows are in doubt, and the doubt is the reason given.
func TestBackupDoubtOfPages(t *testing.T) {
	db := openShop(t)
	s := db.inner.current.backup
	<-s.settled
	table, err := s.table("sales", "orders"), error(&bakfile.DamageError{What: "a value is not where its row says"})
	if got := table.said(err); got != err {
		t.Errorf("without a doubt it is %v", got)
	}
	s.doubts[table] = "The table holds rows of transactions that were rolled back."
	if got, want := table.said(err).Error(), "sales.orders can't be read whole, as a value is not where its row says. The table holds rows of transactions that were rolled back. Restore the backup to read it"; got != want {
		t.Errorf("it is %q", got)
	}
}

// A table of sparse columns may have more of them than SQLite takes: those past its most are said to be left out.
func TestBackupColumnsPastMost(t *testing.T) {
	db := openShop(t)
	<-db.inner.current.backup.settled
	s := db.inner.current.backup
	wide := s.backup.Tables[0]
	for i := len(wide.Columns); i < sqliteColumns+500; i++ {
		c := wide.Columns[0]
		c.Name = fmt.Sprintf("c%d", i)
		wide.Columns = append(wide.Columns, c)
	}
	db.inner.current.backup = newBackupSource(s.backup, s.file)
	<-db.inner.current.backup.settled
	for _, table := range db.Dump().GetTables() {
		if left := table.GetLeftColumns(); table.GetName() == wide.Name && (len(left) == 0 || left[len(left)-1].GetName() != "The last 500 columns") {
			t.Errorf("the columns left out are %v", left)
		}
	}
}

// A backup cut short anywhere is refused, or each of its tables gives the rows it has or an error: never fewer rows.
func TestBackupCutShort(t *testing.T) {
	whole, err := os.ReadFile(shopBackup)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"customers": 200, "orders": 1200, "order_lines": 2400, "files": 2, "empty_table": 0}
	path := filepath.Join(t.TempDir(), "cut.bak")
	opened, refused := 0, 0
	for size := 0; size < len(whole); size += len(whole)/150 + 1 {
		if err := os.WriteFile(path, whole[:size], 0o600); err != nil {
			t.Fatal(err)
		}
		db, ok, err := openBackup(t.Context(), []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}, "")
		if !ok || err != nil {
			refused++
			continue
		}
		opened++
		for _, schema := range []string{"dbo", "sales"} {
			for name, rows := range want {
				if db.(*backupDB).inner.current.backup.table(schema, name) == nil {
					continue
				}
				n := 0
				err := db.(*backupDB).ExportRows(t.Context(), "e", engine.RowsParams{Schema: schema, Name: name}, func(_ []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error {
					n += len(rows)
					return nil
				})
				if err == nil && n != rows {
					t.Errorf("cut to %d bytes, %s has %d rows and no error", size, name, n)
				}
			}
		}
		db.Close()
	}
	t.Logf("%d cuts opened, and %d were refused", opened, refused)
}

// TestBackupSealed opens an encrypted backup with the certificate its layout names, and the connection's password.
func TestBackupSealed(t *testing.T) {
	folder := "../../bakfile/testdata/sealed"
	given := dbselectv1.DataFile_builder{
		Path:   proto.String(folder + ".bak"),
		Backup: dbselectv1.BackupLayout_builder{Certificate: proto.String(folder + ".cer"), PrivateKey: proto.String(folder + ".pvk")}.Build(),
	}.Build()
	db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{given}, Password: "Pass wörd-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, err := askedOf(t, db, "SELECT count(*), max(body) FROM notes"); err != nil || !slices.Equal(got, []string{"500|Note 99"}) {
		t.Errorf("read %q, %v", got, err)
	}
	for password, want := range map[string]string{"": "the private key's password is missing", "Pass word-1": "the password does not open the private key"} {
		t.Run(want, func(t *testing.T) {
			if db, err := (Driver{}).Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{given}, Password: password}); err == nil {
				db.Close()
				t.Error("it opens")
			} else if got := (Driver{}).Describe(err); !strings.Contains(got.GetMessage(), want) {
				t.Errorf("the refusal is %v", got)
			}
		})
	}
	given.ClearBackup()
	if _, err := (Driver{}).Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{given}}); err == nil || (Driver{}).Describe(err).GetCode() != backupKeyCode {
		t.Errorf("without a certificate: %v", err)
	}
}

// TestBackupWritten reads a table as a data compare does: in its key's order, every value as the backup has it.
func TestBackupWritten(t *testing.T) {
	db := openShop(t)
	source := db.InSchema("sales")
	names := source.(engine.WrittenSource).DataTables()
	reader, err := source.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if moves := reader.(engine.WrittenReader).Moves(); moves != "" {
		t.Errorf("a table was written to: %s", moves)
	}
	for _, name := range names {
		table, err := db.DataTable(t.Context(), "sales", name)
		if err != nil {
			t.Fatal(err)
		}
		if table.NoSync == "" {
			t.Errorf("%s can be written", name)
		}
		var columns []string
		for _, c := range table.Columns {
			columns = append(columns, c.Name)
		}
		rows, last := 0, ""
		err = reader.(engine.WrittenReader).ReadWritten(t.Context(), name, "", columns, func(out []byte, values [][]byte) []byte {
			return append(out, values[0]...)
		}, func(r engine.WrittenRow) error {
			rows++
			if key := string(r.Values[0]); key < last {
				t.Fatalf("%s: the key %q comes after %q", name, key, last)
			} else {
				last = key
			}
			return nil
		})
		if err != nil || rows != int(table.Rows) {
			t.Errorf("%s: read %d of %v rows, %v", name, rows, table.Rows, err)
		}
	}
	if len(names) < 2 {
		t.Errorf("the schema's tables are %q", names)
	}
}

func TestBackupDamaged(t *testing.T) {
	whole, err := os.ReadFile(shopBackup)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "damaged.bak")
	for at := 3000; at < len(whole); at += len(whole) / 60 {
		b := bytes.Clone(whole)
		for i := range 16 {
			b[min(at+i, len(b)-1)] ^= 0x5A
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		db, ok, err := openBackup(t.Context(), []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}, "")
		if !ok || err != nil {
			continue
		}
		for _, table := range db.(*backupDB).inner.current.backup.tables {
			table := table.(*backupTable)
			_, _ = table.counted(context.Background())
			_ = db.(*backupDB).ExportRows(t.Context(), "e", engine.RowsParams{Schema: table.schema, Name: table.name}, func([]*dbselectv1.ResultColumn, []*dbselectv1.Row) error { return nil })
		}
		db.Close()
	}
}
