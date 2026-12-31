package oracle

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestJudge(t *testing.T) {
	const (
		unknown = dbselectv1.TableWork_TABLE_WORK_UNSPECIFIED
		none    = dbselectv1.TableWork_TABLE_WORK_NONE
	)
	table := func(major int, kind, sort string) assessing {
		return assessing{schema: "S", name: "T", leads: map[string]bool{"CODE": true}, rel: `"S"."T"`, kind: kind, sort: sort, major: major, columns: map[string]impactColumn{
			"EMAIL": {dataType: "VARCHAR2", unit: "B", characters: 50, length: 50, nullable: true},
			"NAME":  {dataType: "VARCHAR2", unit: "C", characters: 50, length: 200, nullable: true},
			"CODE":  {dataType: "CHAR", unit: "B", characters: 10, length: 10, nullable: true},
			"PRICE": {dataType: "NUMBER", precision: 10, scale: 2, nullable: true},
			"AT":    {dataType: "TIMESTAMP(6)", scale: 6, nullable: true},
			"MADE":  {dataType: "NUMBER", precision: 10, special: true},
		}}
	}
	heap := table(23, "TABLE", "heap")
	column := et.AddColumn("X", "NUMBER", "", true)
	for name, c := range map[string]struct {
		on       assessing
		change   *dbselectv1.TableChange
		work     dbselectv1.TableWork
		blocking dbselectv1.Blocking
	}{
		"a column":                            {on: heap, change: column, work: none, blocking: blocksNothing},
		"a column on an older server":         {on: table(12, "TABLE", "heap"), change: column, work: unknown},
		"a column of another sort of table":   {on: table(23, "TABLE", "partitioned"), change: column, work: unknown},
		"a column with a constant":            {on: heap, change: et.AddColumn("X", "NUMBER", "0", false), work: none, blocking: blocksNothing},
		"a column with a new value for each":  {on: heap, change: et.AddColumn("X", "RAW(16)", "SYS_GUID()", true), work: rewrites, blocking: blocksAll},
		"a column with another function":      {on: heap, change: et.AddColumn("X", "NUMBER", "dbms_random.value", true), work: unknown},
		"a column NOT NULL without a default": {on: heap, change: et.AddColumn("X", "NUMBER", "", false), work: unknown},
		"a CLOB with a default":               {on: heap, change: et.AddColumn("X", "CLOB", "'x'", true), work: rewrites, blocking: blocksAll},
		"a wider VARCHAR2":                    {on: heap, change: et.Retype("EMAIL", "VARCHAR2(60)"), work: none, blocking: blocksNothing},
		"a narrower VARCHAR2":                 {on: heap, change: et.Retype("EMAIL", "VARCHAR2(20)"), work: scans, blocking: blocksAll},
		"a VARCHAR2 counted otherwise":        {on: heap, change: et.Retype("NAME", "VARCHAR2(60)"), work: unknown},
		"a wider VARCHAR2 in characters":      {on: heap, change: et.Retype("NAME", "VARCHAR2(60 CHAR)"), work: none, blocking: blocksNothing},
		"a wider CHAR":                        {on: heap, change: et.Retype("CODE", "CHAR(20)"), work: rewrites, blocking: blocksAll},
		"a wider NUMBER":                      {on: heap, change: et.Retype("PRICE", "NUMBER(12, 2)"), work: none, blocking: blocksNothing},
		"a NUMBER with fewer digits before":   {on: heap, change: et.Retype("PRICE", "NUMBER(10, 4)"), work: unknown},
		"a TIMESTAMP with fewer":              {on: heap, change: et.Retype("AT", "TIMESTAMP(3)"), work: unknown},
		"another type":                        {on: heap, change: et.Retype("EMAIL", "NUMBER"), work: unknown},
		"an identity's type":                  {on: heap, change: et.Retype("MADE", "NUMBER(12)"), work: unknown},
		"NOT NULL":                            {on: heap, change: et.SetNullable("EMAIL", false), work: scans, blocking: blocksAll},
		"a check":                             {on: heap, change: et.AddCheck("C", "PRICE > 0"), work: scans, blocking: blocksAll},
		"a foreign key":                       {on: heap, change: et.AddForeignKey("F", "EMAIL", "S", "P", "ID"), work: scans, blocking: blocksAll},
		"a key":                               {on: heap, change: et.AddKey(uniqueKey, "U", "EMAIL"), work: indexes, blocking: blocksAll},
		"a key an index may serve":            {on: heap, change: et.AddKey(uniqueKey, "U", "CODE", "EMAIL"), work: unknown},
		"an index":                            {on: heap, change: et.AddIndex("I", false, "EMAIL"), work: indexes, blocking: blocksWrites},
	} {
		t.Run(name, func(t *testing.T) {
			got := c.on.judge(c.change)
			if got.GetWork() != c.work || got.GetBlocking() != c.blocking {
				t.Errorf("%v and %v, not %v and %v: %s", got.GetWork(), got.GetBlocking(), c.work, c.blocking, got.GetReason())
			}
			if c.work != none && got.GetReason() == "" {
				t.Error("it gives no reason")
			}
		})
	}
}
