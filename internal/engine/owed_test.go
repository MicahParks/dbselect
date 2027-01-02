package engine

import (
	"errors"
	"slices"
	"testing"
)

func TestLeftOut(t *testing.T) {
	cut, back := errors.New("ORA-00028"), errors.New("refused")
	key := Owed{What: "the key K of T", Back: []string{"ADD K"}, Next: []string{"ADD K"}}
	foreign := Owed{What: "the foreign key F of C", Back: []string{"ADD F"}, Next: []string{"ADD F2"}}
	for name, c := range map[string]struct {
		left LeftOut
		want string
	}{
		"what is gone": {LeftOut{Owed: []Owed{key, foreign}, Err: cut, Back: back},
			"The change was cut short (ORA-00028), and the database is now without the key K of T and the foreign key F of C, which could not be put back (refused). Run this to make it again:\n" +
				"ADD K;\nADD F;\n-- or, where that is refused since the new one's key or types are there:\nADD F2;\n"},
		"what may be gone": {LeftOut{Owed: []Owed{key}, Unsure: true, Err: cut, Back: back},
			"The change was cut short (ORA-00028), and the database could not be asked what it has (refused). It may be without the key K of T. Look, and run what is missing:\nADD K;\n"},
	} {
		if got := c.left.Error(); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

// TestApart: once a foreign key has gone, what follows runs to its return, and the plan says so before it runs.
func TestApart(t *testing.T) {
	const drop, other, add = 2, 1, 3
	stmts := []Statement{{SQL: "check", Change: drop, Checks: true}, {SQL: "drop", Change: drop}, {SQL: "change", Change: other}, {SQL: "add", Change: add}, {SQL: "after", Change: other + 9}}
	apart(stmts, drop, add, Owed{What: "the foreign key F of C", Back: []string{"ADD F"}})
	for i, want := range []struct {
		uncut, follows bool
		owed           int
	}{{}, {true, false, 1}, {true, true, 1}, {true, true, 1}, {}} {
		if st := stmts[i]; st.Uncut != want.uncut || st.Follows != want.follows || len(st.Owed) != want.owed {
			t.Errorf("%s: %+v, want %+v", st.SQL, st, want)
		}
	}
	want := []string{"The foreign key F of C goes before the change and comes back after it, in statements of their own. If the connection is lost between them, this makes it again: ADD F;"}
	if got := Cautions(stmts); !slices.Equal(got, want) {
		t.Errorf("it says %q", got)
	}
}
