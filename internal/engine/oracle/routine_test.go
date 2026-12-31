package oracle

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestRoutineIDs(t *testing.T) {
	for id, tt := range map[string]struct {
		name, pkg string
		objects   []string
	}{
		"ADD_IT":        {name: "ADD_IT", objects: []string{"ADD_IT"}},
		"a/b":           {name: "a/b", objects: []string{"a/b", "a"}},
		"TOOLS/PUT/3":   {name: "PUT", pkg: "TOOLS", objects: []string{"TOOLS/PUT/3", "TOOLS", "TOOLS/PUT"}},
		"to/ols/p/ut/3": {name: "p/ut", pkg: "to/ols", objects: []string{"to/ols/p/ut/3", "to", "to/ols", "to/ols/p", "to/ols/p/ut"}},
	} {
		t.Run(id, func(t *testing.T) {
			r := dbselectv1.RoutineDetails_builder{Id: proto.String(id), Name: proto.String(tt.name)}.Build()
			if got := packageOf(r); got != tt.pkg {
				t.Errorf("its package is %q", got)
			}
			if got := objectsOf(id); !slices.Equal(got, tt.objects) {
				t.Errorf("its objects are %q", got)
			}
		})
	}
}

func TestReadable(t *testing.T) {
	for name, tt := range map[string]struct {
		source, statement, unreadable string
		// was is where the dictionary's source has the word "here", and is where the statement has it.
		was, is [2]int
	}{
		"as written": {
			source:    "PROCEDURE p IS here",
			statement: "CREATE OR REPLACE PROCEDURE p IS here",
			was:       [2]int{1, 16}, is: [2]int{1, 34},
		},
		"blanks for the schema": {
			source:    "PACKAGE BODY         \"P q\" AS here",
			statement: "CREATE OR REPLACE PACKAGE BODY \"P q\" AS here",
			was:       [2]int{1, 31}, is: [2]int{1, 41},
		},
		"a name on another line": {
			source:    "FUNCTION\n     f RETURN here",
			statement: "CREATE OR REPLACE FUNCTION\n     f RETURN here",
			was:       [2]int{2, 15}, is: [2]int{2, 15},
		},
		"a later line": {
			source:    "PROCEDURE      p IS\n  here",
			statement: "CREATE OR REPLACE PROCEDURE p IS\n  here",
			was:       [2]int{2, 3}, is: [2]int{2, 3},
		},
		"wrapped": {source: "PROCEDURE p wrapped \na000000\n1", unreadable: "wrapped"},
		"none":    {unreadable: "no source"},
	} {
		t.Run(name, func(t *testing.T) {
			d, unreadable := readable(tt.source)
			if d.statement != tt.statement || (unreadable == "") != (tt.unreadable == "") || !strings.Contains(unreadable, tt.unreadable) {
				t.Fatalf("%q, %q", d.statement, unreadable)
			}
			if tt.was == [2]int{} {
				return
			}
			line, column := d.at(tt.was[0], tt.was[1])
			if [2]int{line, column} != tt.is || !strings.HasPrefix(strings.Split(d.statement, "\n")[line-1][column-1:], "here") {
				t.Errorf("line %d, column %d", line, column)
			}
		})
	}
}
