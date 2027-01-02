package engine

import (
	"slices"
	"strings"
	"unicode"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// unit is the steps planned together: a table's of one group, or one change.
type unit struct {
	steps []step
	phase int
	// makes is the object it makes, changes, or drops, and routine one that makes or changes a routine.
	makes   string
	routine bool
	drops   bool
	// needs are the words of the text the database resolves as the unit runs, or resolved as it made what the unit
	// drops, and names those of all of a routine's text.
	needs, names wordSet
}

// wordSet is text by its words, in lower case.
type wordSet struct {
	text  string
	words map[string]bool
}

func inName(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_$#@", r)
}

func wordsIn(texts ...string) wordSet {
	w := wordSet{text: strings.ToLower(strings.Join(texts, "\n")), words: map[string]bool{}}
	for word := range strings.FieldsFuncSeq(w.text, func(r rune) bool { return !inName(r) }) {
		w.words[word] = true
	}
	return w
}

// has reports a name among the words, whatever its case.
func (w wordSet) has(name string) bool {
	name = strings.ToLower(name)
	if strings.ContainsFunc(name, func(r rune) bool { return !inName(r) }) {
		return strings.Contains(w.text, name)
	}
	return w.words[name]
}

// changeText is the SQL of a table's change that may call a routine.
func changeText(c *dbselectv1.TableChange) string {
	return strings.Join([]string{
		c.GetAddColumn().GetDataType(), c.GetAddColumn().GetDefaultValue(), c.GetAlterColumn().GetDataType(), c.GetAlterColumn().GetDefaultValue(),
		c.GetAddConstraint().GetCheck(), c.GetSetViewQuery(), c.GetAddTrigger(), c.GetReplaceTrigger().GetDefinition(),
	}, "\n")
}

func (p *routinePlans) units(steps []step) []*unit {
	resolved := func(source string) string {
		if p.words.Resolves == nil {
			return ""
		}
		return p.words.Resolves(source)
	}
	var out []*unit
	groups := map[string]*unit{}
	for _, s := range steps {
		if s.alter != nil {
			group := groupOf(s, false)
			if u := groups[group]; u != nil {
				u.steps = append(u.steps, s)
				continue
			}
		}
		u := &unit{steps: []step{s}, phase: s.phase}
		out = append(out, u)
		switch c := s.change; {
		case s.alter != nil:
			u.makes = s.table
			groups[groupOf(s, false)] = u
		case c.HasCreateTable():
			u.makes = c.GetCreateTable().GetName()
			var texts []string
			for _, column := range c.GetCreateTable().GetTable().GetColumns() {
				texts = append(texts, column.GetDataType(), column.GetDefaultValue())
			}
			u.needs = wordsIn(texts...)
		case c.HasCreateView():
			u.makes, u.needs = c.GetCreateView().GetName(), wordsIn(c.GetCreateView().GetQuery())
		case c.HasDropTable():
			u.makes, u.drops = c.GetDropTable(), true
		case c.HasDropView():
			u.makes, u.drops = c.GetDropView(), true
		case c.HasDropRoutine():
			u.routine, u.drops = true, true
			if was, err := p.was(c.GetDropRoutine()); err == nil {
				u.makes, u.needs = was.GetName(), wordsIn(resolved(was.GetSource()))
			}
		case changedRoutine(c) != nil:
			change := changedRoutine(c)
			u.routine, u.makes = true, change.GetName()
			u.needs, u.names = wordsIn(resolved(change.GetSource())), wordsIn(change.GetSource(), change.GetBody())
		}
	}
	for _, u := range out {
		if u.steps[0].alter == nil {
			continue
		}
		var texts []string
		for _, s := range u.steps {
			texts = append(texts, changeText(s.alter), changeText(s.added))
		}
		u.needs = wordsIn(texts...)
	}
	return out
}

// follows reports whether a must run after b, and whether it is better so: a's body names b, which is not looked for
// until a is called, or a is dropped and b may call it. first is that b is before a in the order of their phases.
func follows(a, b *unit, first bool) (must, better bool) {
	builds := func(u *unit) bool { return u.phase >= phaseCreateTables && u.phase <= phaseKeys }
	switch {
	case !a.routine && !b.routine:
		switch {
		case a.steps[0].alone && b.steps[0].alone:
			return first, false
		case builds(a) && builds(b):
			// A table is made or changed whatever became of another, but for the foreign keys, which come later.
			return a.makes == b.makes && first, false
		case a.phase == phaseViews && b.phase == phaseViews:
			return a.needs.has(b.makes) && (first || !b.needs.has(a.makes)), false
		}
		return first, false
	case a.routine && b.routine && a.drops && b.drops:
		return b.needs.has(a.makes), false
	case a.routine && a.drops:
		// It goes once nothing calls it, but before what it could not be made without, or what one that calls it could
		// not be.
		return b.routine, !b.routine && b.phase < phaseDropSequences && !a.needs.has(b.makes)
	case b.routine && b.drops:
		return !a.routine && (a.phase >= phaseDropSequences || a.phase != phaseCreateTables && b.needs.has(a.makes)), false
	case a.routine:
		if b.phase < phaseCreateTables {
			return true, false
		}
		made := !b.drops && b.phase < phaseTriggers && b.makes != a.makes
		return made && a.needs.has(b.makes), made && a.names.has(b.makes)
	}
	return a.phase >= phaseTriggers || a.needs.has(b.makes), false
}

// byNeed puts steps, in the order of their phases, into one where each routine is made before what calls it and after
// what it cannot be made without: a table whose row it takes, a view it reads. What a routine's body names comes before
// it too, where nothing keeps it from it: early are the places of the routines made sooner.
func (p *routinePlans) byNeed(steps []step) (out []step, early map[int]bool) {
	units := p.units(steps)
	type wait struct{ must, better int }
	waits := make([]wait, len(units))
	type edge struct {
		unit         int
		must, better bool
	}
	next := make([][]edge, len(units))
	for i, a := range units {
		for j, b := range units {
			if i == j {
				continue
			}
			must, better := follows(a, b, j < i)
			if !must && !better {
				continue
			}
			next[j] = append(next[j], edge{unit: i, must: must, better: better})
			if must {
				waits[i].must++
			}
			if better {
				waits[i].better++
			}
		}
	}
	early = map[int]bool{}
	placed := make([]bool, len(units))
	pick := func(ready func(w wait) bool) int {
		for i := range units {
			if !placed[i] && ready(waits[i]) {
				return i
			}
		}
		return -1
	}
	for range units {
		i := pick(func(w wait) bool { return w.must == 0 && w.better == 0 })
		if i < 0 {
			i = pick(func(w wait) bool { return w.must == 0 })
		}
		if i < 0 {
			// Each of two needs the other first: the database says what it lacks.
			i = slices.Index(placed, false)
		}
		if units[i].routine && !units[i].drops && waits[i].better > 0 {
			early[units[i].steps[0].place] = true
		}
		placed[i] = true
		out = append(out, units[i].steps...)
		for _, e := range next[i] {
			if e.must {
				waits[e.unit].must--
			}
			if e.better {
				waits[e.unit].better--
			}
		}
	}
	return out, early
}
