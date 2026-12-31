package sqlserver

import (
	"maps"
	"testing"
)

func TestParameterDefaults(t *testing.T) {
	for name, tt := range map[string]struct {
		definition string
		want       map[string]string
	}{
		"a procedure": {
			definition: "/* CREATE PROC x @no int = 1 */ CREATE PROC [dbo].[a]]b;1] @A int = 5, @b AS varchar(10) = 'it''s, a = b' OUTPUT, @c decimal(10, 2), @d dbo.list READONLY AS SELECT @x = 1",
			want:       map[string]string{"@a": "5", "@b": "'it''s, a = b'"},
		},
		"in parentheses": {
			definition: "create or alter procedure p (@a int = -1 out, -- @z int = 9,\n @b nvarchar(20) = N'x' /* , @y int = 1 */ , @c money = NULL) with recompile as select @a = 2",
			want:       map[string]string{"@a": "-1", "@b": "N'x'", "@c": "NULL"},
		},
		"a function": {
			definition: "CREATE FUNCTION f(@a int=3,@b varbinary(8) = 0xff, @c sysname = [a b]) RETURNS TABLE AS RETURN (SELECT x = @a)",
			want:       map[string]string{"@a": "3", "@b": "0xff", "@c": "[a b]"},
		},
		"no parameters": {definition: "CREATE PROCEDURE p AS DECLARE @a int = 1", want: map[string]string{}},
		"an open end":   {definition: "CREATE PROCEDURE p @a int =", want: map[string]string{}},
		"numbered":      {definition: "CREATE PROCEDURE p;2 @a int = 4 AS SELECT 1", want: map[string]string{"@a": "4"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := parameterDefaults(tt.definition); !maps.Equal(got, tt.want) {
				t.Errorf("%q, want %q", got, tt.want)
			}
		})
	}
}

func TestConstant(t *testing.T) {
	for text, want := range map[string]string{
		"5": "5", "-1.5": "-1.5", "'a'": "'a'", "N'a'": "N'a'", "0xff": "0xff", "null": "null", "$1.5": "$1.5",
		"abc": "N'abc'", "[a ]]b]": "N'a ]b'", `"it's"`: "N'it''s'",
	} {
		if got := constant(text); got != want {
			t.Errorf("%s is %s, want %s", text, got, want)
		}
	}
}
