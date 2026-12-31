package datacompare_test

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/parquetfile"
)

// own are columns of an engine's own types, each with values as the engine's SQL says them.
var own = map[dbselectv1.Engine][][]string{
	dbselectv1.Engine_ENGINE_POSTGRESQL: {
		{"numeric", "1", "123456789012345678901234567890.5", "-0.000001", "'NaN'"},
		{"numeric(38,10)", "1234567890123456789012345678.0123456789", "-1"},
		{"integer[]", "'{1,2,NULL}'", "'{}'"},
		{"interval", "'1 day 02:03:04.5'", "'-1 mon'"},
		{"inet", "'10.0.0.1/8'"},
		{"double precision", "'NaN'", "'-Infinity'"},
		{"date", "'infinity'", "'0044-03-15 BC'"},
		{"timestamptz", "'infinity'", "'2026-01-31 10:00:00+05:30'"},
		{"timestamp", "'0044-03-15 01:02:03 BC'", "'294276-12-31 23:59:59.999999'"},
		{"json", `'{"b": 1,  "a": 2}'`},
		{"oid", "4294967295"},
	},
	dbselectv1.Engine_ENGINE_MYSQL: {
		{"int unsigned", "4294967295"},
		{"bigint unsigned", "18446744073709551615"},
		{"decimal(65,30)", "12345678901234567890123456789012345.012345678901234567890123456789"},
		{"decimal(7,2) unsigned", "99999.99"},
		{"time(6)", "'-838:59:59'", "'10:00:00.5'"},
		{"enum('a','b')", "'b'"},
		{"set('a','b')", "'a,b'"},
		{"year", "2026"},
		{"bit(12)", "b'101010101010'"},
		{"tinyint(1)", "2", "0"},
	},
	dbselectv1.Engine_ENGINE_MARIADB: {
		{"bigint unsigned", "18446744073709551615"},
		{"time(6)", "'-838:59:59'"},
		{"enum('a','b')", "'b'"},
		{"inet6", "'::1'"},
	},
	dbselectv1.Engine_ENGINE_SQLITE: {
		{"integer", "1", "'one'", "1.5"},
		{"text", "'x'", "''"},
		{"datetime", "'2026-01-31T10:00:00Z'", "'2026-01-31 10:00:00'"},
		{"decimal(10,2)", "1.25", "3"},
	},
	dbselectv1.Engine_ENGINE_SQLSERVER: {
		{"tinyint", "255"},
		{"money", "-922337203685477.5808"},
		{"smallmoney", "214748.3647"},
		{"decimal(38,20)", "123456789012345678.01234567890123456789"},
		{"datetime2(7)", "'2026-01-31 10:00:00.1234567'"},
		{"datetime2(7)", "'2026-01-31 10:00:00.1234567'", "'9999-12-31 23:59:59.9999999'"},
		{"datetimeoffset(7)", "'2026-01-31 10:00:00.1234567 +00:00'"},
		{"datetime", "'2026-01-31 10:00:00.997'"},
		{"time(7)", "'23:59:59.9999999'"},
		{"smalldatetime", "'2026-01-31 10:00:00'"},
	},
	dbselectv1.Engine_ENGINE_ORACLE: {
		{"NUMBER", "1.5", "12345678901234567890123456789012345678", "0.000001"},
		{"TIMESTAMP(9)", "TIMESTAMP '2026-01-31 10:00:00.123456789'"},
		{"BINARY_DOUBLE", "BINARY_DOUBLE_NAN", "-BINARY_DOUBLE_INFINITY"},
		{"FLOAT", "0.1"},
		{"INTERVAL DAY TO SECOND", "INTERVAL '1 02:03:04.5' DAY TO SECOND"},
	},
}

// TestParquet writes a table to a Parquet file, reads the file into a copy of the table, and compares the two.
func TestParquet(t *testing.T) {
	eachServer(t, "parquet", func(t *testing.T, source, target place) {
		var shared []field
		for _, f := range fields {
			// MySQL writes a float of 32 bits as six digits, whoever asks, so no more of one reaches a file.
			if f.kind == "float" && (source.engine == dbselectv1.Engine_ENGINE_MYSQL || source.engine == dbselectv1.Engine_ENGINE_MARIADB) {
				f.values = []string{"0", "0.1", "-3.5", "1.5e30", "3.14159"}
			}
			if source.typed(f.kind) != "" {
				shared = append(shared, f)
			}
		}
		rows := []string{source.create("t", shared)}
		most := 0
		for _, f := range shared {
			most = max(most, len(f.values))
		}
		for id := range most + 1 {
			r := record{}
			for _, f := range shared {
				if r[f.name] = null; id < len(f.values) {
					r[f.name] = f.values[id]
				}
			}
			rows = append(rows, source.insert("t", shared, id, r))
		}
		source.run(t, rows...)
		target.run(t, target.create("t", shared))
		carry(t, source, target, "t", uint64(most)+1)

		columns := own[source.engine]
		if source.engine == dbselectv1.Engine_ENGINE_MARIADB && source.name == "mariadb106" {
			columns = columns[:3]
		}
		for i, column := range columns {
			name := fmt.Sprintf("own%d", i)
			create := func(p place) string {
				return "CREATE TABLE " + p.table(name) + " (id " + p.typed("int") + " NOT NULL PRIMARY KEY, v " + column[0] + ")"
			}
			statements := []string{create(source), "INSERT INTO " + source.table(name) + " VALUES (0, NULL)"}
			for id, value := range column[1:] {
				statements = append(statements, fmt.Sprintf("INSERT INTO %s VALUES (%d, %s)", source.table(name), id+1, value))
			}
			source.run(t, statements...)
			target.run(t, create(target))
			carry(t, source, target, name, uint64(len(column)))
		}
	})
}

// carry takes a table's rows from source to target through a Parquet file, and finds no difference between them.
func carry(t *testing.T, source, target place, name string, rows uint64) {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), name+".parquet"))
	if err != nil {
		t.Fatal(err)
	}
	w := parquetfile.NewWriter(source.db.Info().Engine, file)
	err = engine.Run(t.Context(), source.db, engine.ExecParams{QueryID: "parquet", SQL: "SELECT * FROM " + source.table(name), MaxRows: math.MaxInt, Single: true}, func(event *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case event.HasColumns():
			return w.Columns(event.GetColumns().GetColumns())
		case event.HasRows():
			return w.Rows(event.GetRows().GetRows())
		case event.HasFailed():
			t.Errorf("%s: %v", name, event.GetFailed())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := w.End(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := parquetfile.Open(file.Name())
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer func() { _ = f.Close() }()
	relation, err := target.db.Relation(t.Context(), target.schema, target.fold(name))
	if err != nil {
		t.Fatal(err)
	}
	var names, types []string
	var all []int
	var fit []func(string) string
	for i, c := range f.Columns {
		at := slices.IndexFunc(relation.GetColumns(), func(d *dbselectv1.ColumnDetails) bool { return d.GetName() == c.Name })
		if at < 0 {
			t.Fatalf("%s has no column %s", name, c.Name)
		}
		names, all = append(names, c.Name), append(all, i)
		fit = append(fit, parquetfile.Fit(c, relation.GetColumns()[at], target.db.Info().Engine))
		types = append(types, c.Name+" "+c.Type)
	}
	t.Logf("%s: %s; as text: %v", name, strings.Join(types, ", "), w.Losses().GetAsText())
	db := engine.DB(target.db)
	if locked, ok := db.(lockedCatalog); ok {
		db = locked.DataComparer
	}
	imp, err := db.(engine.Importer).BeginImport(t.Context(), target.schema, target.fold(name), names)
	if err != nil {
		t.Fatal(err)
	}
	defer imp.Rollback()
	if err := f.Read(t.Context(), all, 0, fit, func(rows []*dbselectv1.Row) error { return imp.Insert(t.Context(), rows) }); err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	if err := imp.Commit(t.Context()); err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	r := compare(t, source, target, datacompare.Spec{Source: source.fold(name), Target: target.fold(name)})
	if got := tally(t, r.Tables[0]); got != (counts{3: rows}) {
		t.Errorf("%s: inserts, updates, deletes, and rows alike are %v, want %d alike", name, got, rows)
		for _, kind := range []datacompare.Kind{datacompare.Insert, datacompare.Update} {
			for _, row := range r.Tables[0].Shown(kind) {
				logChanged(t, r.Tables[0], row)
			}
		}
	}
}
