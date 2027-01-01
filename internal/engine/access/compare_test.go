package access

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
)

// TestCompare compares a table of a database with what is no table of a server: a data file, a dump, another of the
// database's own tables, and the same one of another Access database.
func TestCompare(t *testing.T) {
	t.Parallel()
	shop := func(t *testing.T) datacompare.Side {
		db, err := (Driver{}).Open(t.Context(), engine.Params{File: "testdata/shop.accdb"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return datacompare.Side{DB: db.(engine.DataSource), Schema: mainSchema}
	}
	written := func(t *testing.T, name, content string) engine.DB {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return db
	}
	const changed = "1 same, 1 inserts, 1 updates, 1 deletes"
	for name, tt := range map[string]struct {
		source func(t *testing.T) datacompare.Side
		spec   datacompare.Spec
		want   string
	}{
		"a file": {
			source: func(t *testing.T) datacompare.Side {
				return datacompare.Side{DB: written(t, "prices.csv", "SKU,Price\nFERN-1,12.5\nMOSS-3,1\nNEW-1,2.5\n").(engine.DataSource), Schema: "main"}
			},
			spec: datacompare.Spec{Source: "prices", Target: "Products"}, want: changed,
		},
		"a dump": {
			source: func(t *testing.T) datacompare.Side {
				db := written(t, "shop.sql", "-- MySQL dump 10.13  Distrib 8.0.36, for Linux (x86_64)\n--\n-- Host: localhost    Database: shop\n"+
					"-- ------------------------------------------------------\n-- Server version\t8.0.36\n\n"+
					"CREATE TABLE `prices` (\n  `SKU` varchar(12) NOT NULL,\n  `Price` decimal(19,4) DEFAULT NULL,\n  PRIMARY KEY (`SKU`)\n) ENGINE=InnoDB;\n"+
					"INSERT INTO `prices` VALUES ('FERN-1',12.5000),('MOSS-3',1.0000),('NEW-1',2.5000);\n-- Dump completed on 2026-01-02  3:04:05\n")
				return datacompare.Side{DB: db.(engine.SchemaSource).InSchema("shop"), Schema: "shop"}
			},
			spec: datacompare.Spec{Source: "prices", Target: "Products"}, want: changed,
		},
		"another of its tables":   {spec: datacompare.Spec{Source: "Old prices", Target: "Products"}, want: "0 same, 0 inserts, 1 updates, 2 deletes"},
		"another Access database": {source: shop, spec: datacompare.Spec{Source: "Products", Target: "Products"}, want: "3 same, 0 inserts, 0 updates, 0 deletes"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			target := shop(t)
			source := target
			if tt.source != nil {
				source = tt.source(t)
			}
			plan, err := datacompare.NewPlan(t.Context(), source, target, []datacompare.Spec{tt.spec}, true)
			if err != nil {
				t.Fatal(err)
			}
			r, err := plan.Compare(t.Context(), nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			one := r.Tables[0]
			if one.Err != nil || plan.Tables[0].Why != "" {
				t.Fatal(one.Err, plan.Tables[0].Why)
			}
			if got := fmt.Sprintf("%d same, %d inserts, %d updates, %d deletes", one.Same, one.Count(datacompare.Insert), one.Count(datacompare.Update),
				one.Count(datacompare.Delete)); got != tt.want {
				t.Errorf("found %s, want %s", got, tt.want)
			}
			if plan.Tables[0].Target.NoSync == "" {
				t.Error("an Access database could be synced")
			}
		})
	}
}
