package dumpfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A partition takes a line, and has all of its parent's columns: a small dump could take all of the memory there is.
func TestColumnsOfOthers(t *testing.T) {
	var wide strings.Builder
	for i := range 4990 {
		fmt.Fprintf(&wide, ", c%d int", i)
	}
	dump := func(t *testing.T, tables int, each string) *Dump {
		t.Helper()
		var b strings.Builder
		b.WriteString("-- PostgreSQL database dump\n\nCREATE TABLE public.p (id int PRIMARY KEY" + wide.String() + ") PARTITION BY RANGE (id);\n")
		for i := range tables {
			fmt.Fprintf(&b, each+";\n", i)
		}
		path := filepath.Join(t.TempDir(), "x.sql")
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		return d
	}
	for name, each := range map[string]string{
		"partitions":  "CREATE TABLE public.t%d PARTITION OF public.p DEFAULT",
		"inheritance": "CREATE TABLE public.t%d (own int) INHERITS (public.p)",
	} {
		t.Run(name, func(t *testing.T) {
			d := dump(t, 300, each)
			if err := d.Listed(t.Context()); err != nil || len(d.Tables()) != 301 || len(d.Tables()[300].Columns) < 4991 {
				t.Errorf("%d tables: %v", len(d.Tables()), err)
			}
			d = dump(t, 1000, each)
			if err := d.Listed(t.Context()); err != nil {
				t.Fatal(err)
			}
			if s := d.Status(); s.Err == nil || !strings.Contains(s.Err.Error(), "columns from other tables") {
				t.Errorf("a thousand of them: %v", s.Err)
			}
		})
	}
}
