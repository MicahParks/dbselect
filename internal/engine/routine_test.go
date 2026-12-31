package engine

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestParseRoutine(t *testing.T) {
	for name, tt := range map[string]struct {
		source                string
		syntax                sqlsplit.Syntax
		kind, schema, routine string
		write                 func(RoutineSource) string
		want                  string
		refused               bool
	}{
		"postgres": {
			source: "-- adds PROCEDURE\nCREATE OR REPLACE FUNCTION public.\"Add It\"(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$",
			syntax: sqlsplit.PostgreSQL,
			kind:   "FUNCTION", schema: "public", routine: "Add It",
			write: func(p RoutineSource) string { return p.Replacing("public") },
			want:  "-- adds PROCEDURE\nCREATE OR REPLACE FUNCTION public.\"Add It\"(a int) RETURNS int LANGUAGE sql AS $$ SELECT a $$",
		},
		"no replace and no schema": {
			source: "create function add_it(a int) returns int",
			syntax: sqlsplit.PostgreSQL,
			kind:   "FUNCTION", routine: "add_it",
			write: func(p RoutineSource) string { return p.Replacing(`"s"`) },
			want:  `create OR REPLACE function "s".add_it(a int) returns int`,
		},
		"definer": {
			source: "CREATE DEFINER=`procedure`@`%` PROCEDURE `my``p`(IN a INT)\nBEGIN END",
			syntax: sqlsplit.MySQL,
			kind:   "PROCEDURE", routine: "my`p",
			write: func(p RoutineSource) string { return p.Creating("`s`") },
			want:  "CREATE DEFINER=`procedure`@`%` PROCEDURE `s`.`my``p`(IN a INT)\nBEGIN END",
		},
		"another name": {
			source: "CREATE DEFINER=`a`@`%` PROCEDURE `s`.`p`(IN a INT) BEGIN END",
			syntax: sqlsplit.MySQL,
			kind:   "PROCEDURE", schema: "s", routine: "p",
			write: func(p RoutineSource) string { return p.Named("`s`.`copy`") },
			want:  "CREATE DEFINER=`a`@`%` PROCEDURE `s`.`copy`(IN a INT) BEGIN END",
		},
		"t-sql": {
			source: "/* the FUNCTION */ CREATE PROC [dbo].[a]]b] @x int AS SELECT @x",
			syntax: sqlsplit.TSQL,
			kind:   "PROCEDURE", schema: "dbo", routine: "a]b",
			write: func(p RoutineSource) string { return p.Altering("[dbo]") },
			want:  "/* the FUNCTION */ ALTER PROC [dbo].[a]]b] @x int AS SELECT @x",
		},
		"t-sql create or alter": {
			source: "CREATE OR ALTER PROCEDURE p AS SELECT 1",
			syntax: sqlsplit.TSQL,
			kind:   "PROCEDURE", routine: "p",
			write: func(p RoutineSource) string { return p.Altering("[dbo]") },
			want:  "ALTER PROCEDURE [dbo].p AS SELECT 1",
		},
		"package body": {
			source: "CREATE OR REPLACE EDITIONABLE PACKAGE BODY hr.pay AS PROCEDURE a IS BEGIN NULL; END; END;",
			syntax: sqlsplit.Oracle,
			kind:   "PACKAGE BODY", schema: "hr", routine: "pay",
			write: func(p RoutineSource) string { return p.Replacing(`"HR"`) },
			want:  "CREATE OR REPLACE EDITIONABLE PACKAGE BODY hr.pay AS PROCEDURE a IS BEGIN NULL; END; END;",
		},
		"if not exists": {
			source: "CREATE PROCEDURE IF NOT EXISTS p() SELECT 1",
			syntax: sqlsplit.MySQL,
			kind:   "PROCEDURE", routine: "p",
			write: func(p RoutineSource) string { return p.Creating("`s`") },
			want:  "CREATE PROCEDURE `s`.p() SELECT 1",
		},
		"a table":  {source: "CREATE TABLE t (a int)", syntax: sqlsplit.PostgreSQL, refused: true},
		"a drop":   {source: "DROP FUNCTION f; CREATE FUNCTION f() RETURNS int", syntax: sqlsplit.PostgreSQL, refused: true},
		"an alter": {source: "ALTER FUNCTION f() OWNER TO a", syntax: sqlsplit.PostgreSQL, refused: true},
		"no name":  {source: "CREATE FUNCTION (a int)", syntax: sqlsplit.PostgreSQL, refused: true},
		"empty":    {source: " -- nothing", syntax: sqlsplit.PostgreSQL, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := ParseRoutine(tt.source, tt.syntax)
			if tt.refused {
				if err == nil {
					t.Fatalf("taken as %+v", p)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.Kind != tt.kind || p.Schema.Text != tt.schema || p.Name.Text != tt.routine {
				t.Errorf("%s %q.%q", p.Kind, p.Schema.Text, p.Name.Text)
			}
			if got := tt.write(p); got != tt.want {
				t.Errorf("writes %s\nwant   %s", got, tt.want)
			}
		})
	}
}

func TestRoutineArguments(t *testing.T) {
	in, out := dbselectv1.ArgumentMode_ARGUMENT_MODE_IN.Enum(), dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT.Enum()
	routine := dbselectv1.RoutineDetails_builder{Arguments: []*dbselectv1.RoutineArgument{
		dbselectv1.RoutineArgument_builder{Name: proto.String("a"), Mode: in}.Build(),
		dbselectv1.RoutineArgument_builder{Mode: in, HasDefault: proto.Bool(true)}.Build(),
		dbselectv1.RoutineArgument_builder{Name: proto.String("c"), Mode: out}.Build(),
		dbselectv1.RoutineArgument_builder{Name: proto.String("d"), Mode: in, HasDefault: proto.Bool(true), Unfillable: proto.String("a table")}.Build(),
	}}.Build()
	value := func(i uint32) *dbselectv1.ArgumentValue {
		return dbselectv1.ArgumentValue_builder{Index: proto.Uint32(i), Value: dbselectv1.Cell_builder{Text: proto.String("1")}.Build()}.Build()
	}
	for name, tt := range map[string]struct {
		values []*dbselectv1.ArgumentValue
		want   string
	}{
		"the default":       {values: []*dbselectv1.ArgumentValue{value(0)}},
		"both":              {values: []*dbselectv1.ArgumentValue{value(1), value(0)}},
		"nothing":           {want: "a needs a value"},
		"past the end":      {values: []*dbselectv1.ArgumentValue{value(0), value(9)}, want: "no argument 10"},
		"an output's value": {values: []*dbselectv1.ArgumentValue{value(0), value(2)}, want: "c only returns"},
		"twice":             {values: []*dbselectv1.ArgumentValue{value(0), value(0)}, want: "given twice"},
		"a table":           {values: []*dbselectv1.ArgumentValue{value(0), value(3)}, want: "d takes no value here: a table"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := RoutineCall{Routine: routine, Values: tt.values}.Arguments()
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("%v, want %q", err, tt.want)
			}
		})
	}
}
