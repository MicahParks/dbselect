package engine

import (
	"fmt"
	"slices"
	"strings"
)

// Owed is what a statement takes before it gives it back, or what gives the new one in its place. Cut short, it leaves
// the schema without either.
type Owed struct {
	// What names it: "the foreign key PETS_OWNER of PETS".
	What string
	// There is a query that counts it, and the one in its place.
	There string
	// Back are the statements that make it again as it was, and Next those that make the one in its place, where what it
	// refers to has changed by then.
	Back, Next []string
}

// statements are those that make it again, as a person runs them.
func (o Owed) statements() string {
	var out strings.Builder
	for _, sql := range o.Back {
		out.WriteString(Terminated(sql))
	}
	if len(o.Next) > 0 && !slices.Equal(o.Back, o.Next) {
		out.WriteString("-- or, where that is refused since the new one's key or types are there:\n")
		for _, sql := range o.Next {
			out.WriteString(Terminated(sql))
		}
	}
	return out.String()
}

// LeftOut is a change that was cut short, and could not be put right.
type LeftOut struct {
	// Owed are what the schema lacks, or may lack where it is Unsure.
	Owed   []Owed
	Unsure bool
	// Err ended the change, and Back kept it from being put right.
	Err, Back error
}

func (e *LeftOut) Error() string {
	what := make([]string, len(e.Owed))
	var back strings.Builder
	for i, o := range e.Owed {
		what[i] = o.What
		back.WriteString(o.statements())
	}
	all := inWords(what)
	if e.Unsure {
		return fmt.Sprintf("The change was cut short (%v), and the database could not be asked what it has (%v). It may be without %s. Look, and run what is missing:\n%s", e.Err, e.Back, all, back.String())
	}
	return fmt.Sprintf("The change was cut short (%v), and the database is now without %s, which could not be put back (%v). Run this to make it again:\n%s", e.Err, all, e.Back, back.String())
}

func inWords(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// apart has the statements of out between the one that drops a foreign key, at the place drop, and the one that adds
// its next, at add, run whatever becomes of their context, each with what it owes.
func apart(out []Statement, drop, add int, owed Owed) {
	first := slices.IndexFunc(out, func(st Statement) bool { return st.Change == drop && !st.Checks })
	last := len(out) - 1
	for last >= 0 && out[last].Change != add {
		last--
	}
	if first < 0 {
		return
	}
	for i := first; i <= last; i++ {
		out[i].Uncut, out[i].Follows = true, out[i].Follows || i > first
		out[i].Owed = append(out[i].Owed, owed)
	}
}

// Cautions are what a plan's statements leave the schema without for a while, to be said before they run.
func Cautions(stmts []Statement) []string {
	var out []string
	for _, st := range stmts {
		if !st.Follows {
			continue
		}
		for _, o := range st.Owed {
			say := strings.ToUpper(o.What[:1]) + o.What[1:] + " goes before the change and comes back after it, in statements of their own. If the connection is lost between them, this makes it again: " + strings.Join(o.Back, "; ") + ";"
			if !slices.Contains(out, say) {
				out = append(out, say)
			}
		}
	}
	return out
}
