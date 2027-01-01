package mysql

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
	server := func(mariaDB bool, major, minor, patch int) assessing {
		return assessing{
			mariaDB: mariaDB, major: major, minor: minor, patch: patch, version: "that version", kind: "BASE TABLE", storage: "InnoDB",
			collation: "utf8mb4_bin", schema: "s", name: "t", checksKeys: true,
			columns: map[string]impactColumn{
				"email":     {dataType: "varchar(50)", collation: "utf8mb4_bin", nullable: true, characters: 50, octets: 200},
				"code":      {dataType: "varchar(20)", collation: "utf8mb4_bin", nullable: true, characters: 20, octets: 80},
				"other":     {dataType: "varchar(50)", collation: "latin1_bin", nullable: true, characters: 50, octets: 50},
				"state":     {dataType: "enum('new','paid')", collation: "utf8mb4_bin", nullable: true},
				"generated": {dataType: "int", generated: true},
			},
		}
	}
	mysql, maria := server(false, 8, 4, 0), server(true, 11, 8, 0)
	with := func(a assessing, change func(*assessing)) assessing {
		change(&a)
		return a
	}
	text := et.AddColumn("x", "text", "", true)
	for name, c := range map[string]struct {
		on       assessing
		change   *dbselectv1.TableChange
		work     dbselectv1.TableWork
		blocking dbselectv1.Blocking
	}{
		"a column":                             {on: mysql, change: text, work: none, blocking: blocksNothing},
		"a column after 64":                    {on: with(mysql, func(a *assessing) { a.versions = 64 }), change: text, work: rewrites, blocking: blocksNothing},
		"a column after 64 on MySQL 9":         {on: with(server(false, 9, 1, 0), func(a *assessing) { a.versions = 64 }), change: text, work: unknown},
		"a column after 64 on MySQL 9.7":       {on: with(server(false, 9, 7, 0), func(a *assessing) { a.versions = 254 }), change: text, work: none, blocking: blocksNothing},
		"a column after 255 on MySQL 26":       {on: with(server(false, 26, 10, 0), func(a *assessing) { a.versions = 255 }), change: text, work: rewrites, blocking: blocksNothing},
		"a column on an older MySQL":           {on: server(false, 8, 0, 28), change: text, work: unknown},
		"a column on an older MariaDB":         {on: server(true, 10, 5, 9), change: text, work: unknown},
		"a column of MyISAM's":                 {on: with(mysql, func(a *assessing) { a.storage = "MyISAM" }), change: text, work: unknown},
		"a column of a partitioned table":      {on: with(mysql, func(a *assessing) { a.options = "partitioned" }), change: text, work: unknown},
		"a column of a compressed table":       {on: with(mysql, func(a *assessing) { a.rowFormat = "Compressed" }), change: text, work: unknown},
		"a column beside a full-text index":    {on: with(mysql, func(a *assessing) { a.fulltext = true }), change: text, work: rewrites, blocking: blocksWrites},
		"a column with an attribute":           {on: mysql, change: et.AddColumn("x", "int AUTO_INCREMENT", "", true), work: unknown},
		"a column with an expression":          {on: mysql, change: et.AddColumn("x", "char(36)", "(uuid())", true), work: rewrites, blocking: blocksWrites},
		"a column with a function on MariaDB":  {on: maria, change: et.AddColumn("x", "char(36)", "uuid()", true), work: unknown},
		"widened within a byte's length":       {on: mysql, change: et.Retype("code", "varchar(60)"), work: none, blocking: blocksNothing},
		"widened past it":                      {on: mysql, change: et.Retype("email", "varchar(64)"), work: rewrites, blocking: blocksWrites},
		"widened past it on MariaDB":           {on: maria, change: et.Retype("email", "varchar(64)"), work: rewrites, blocking: blocksNothing},
		"a short one widened past it on both":  {on: mysql, change: et.Retype("code", "varchar(100)"), work: rewrites, blocking: blocksWrites},
		"a short one widened past it, MariaDB": {on: maria, change: et.Retype("code", "varchar(100)"), work: none, blocking: blocksNothing},
		"narrowed on MariaDB 10":               {on: server(true, 10, 11, 0), change: et.Retype("email", "varchar(9)"), work: rewrites, blocking: blocksWrites},
		"narrowed on MariaDB 11.1":             {on: server(true, 11, 1, 0), change: et.Retype("email", "varchar(9)"), work: unknown},
		"narrowed beside a cascade":            {on: with(maria, func(a *assessing) { a.cascades = true }), change: et.Retype("email", "varchar(9)"), work: rewrites, blocking: blocksWrites},
		"widened in another collation":         {on: mysql, change: et.Retype("other", "varchar(60)"), work: none, blocking: blocksNothing},
		"a label appended":                     {on: mysql, change: et.Retype("state", "enum('new','paid','sent')"), work: none, blocking: blocksNothing},
		"a label put first":                    {on: mysql, change: et.Retype("state", "enum('sent','new','paid')"), work: rewrites, blocking: blocksWrites},
		"a generated column's type":            {on: mysql, change: et.Retype("generated", "bigint"), work: unknown},
		"a type of a column not there":         {on: mysql, change: et.Retype("added", "bigint"), work: unknown},
		"NOT NULL":                             {on: mysql, change: et.SetNullable("email", false), work: rewrites, blocking: blocksNothing},
		"a foreign key":                        {on: mysql, change: et.AddForeignKey("fk", "email", "s", "p", "id"), work: rewrites, blocking: blocksWrites},
		"a foreign key left unchecked":         {on: with(mysql, func(a *assessing) { a.checksKeys = false }), change: et.AddForeignKey("fk", "email", "s", "p", "id"), work: unknown},
		"an index":                             {on: mysql, change: et.AddIndex("i", false, "email"), work: indexes, blocking: blocksNothing},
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

func TestNormal(t *testing.T) {
	for text, want := range map[string]string{
		"INT(11)": "int", "integer": "int", "Bigint(20)  unsigned": "bigint unsigned", "numeric": "decimal(10,0)", "DECIMAL (12, 2)": "decimal(12,2)",
		"datetime(0)": "datetime", "datetime(6)": "datetime(6)", "varchar (20)": "varchar(20)",
		"varchar(20) collate utf8mb4_bin": "", "int, drop column x": "", "serial": "", "geometry": "",
	} {
		if got, ok := normal(text); got != want || ok != (want != "") {
			t.Errorf("normal(%q) is %q, %v", text, got, ok)
		}
	}
}
