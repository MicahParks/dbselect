package engine

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Texts are a migration's two files. Each begins with a comment that says what it cannot do.
func (m *Migration) Texts(title MigrationTitle) (up, down string) {
	source, target := title.Source, title.Target
	notCompared := slices.Concat(source.Snapshot.LeavesOut, m.Up.words.NotCompared)
	for _, side := range []MigrationSide{source, target} {
		for _, g := range side.Snapshot.Unread {
			what := g.Kind + " " + g.Name
			if g.Part != "" {
				what += "'s " + g.Part
			}
			if what += ", which was not read"; !slices.Contains(notCompared, what) {
				notCompared = append(notCompared, what)
			}
		}
	}
	head := func(way, from, to, other string) []string {
		lines := []string{
			fmt.Sprintf("Migration %s of the schema %s, for %s %s.", way, target.Snapshot.Schema, title.Engine, target.Snapshot.ServerVersion),
			fmt.Sprintf("Written by dbSelect %s on %s. Read it before you run it.", title.Version, title.Written.UTC().Format("2006-01-02 15:04 UTC")),
			"From: " + from,
			"To: " + to,
		}
		if other != "" {
			lines = append(lines, "Its other half: "+other)
		}
		if was := source.Snapshot.ServerVersion; was != target.Snapshot.ServerVersion {
			lines = append(lines, fmt.Sprintf("The source ran on %s %s: what one version takes, or writes its own way, another may not.", title.Engine, was))
		}
		return lines
	}
	side := func(s MigrationSide) string {
		return fmt.Sprintf("%s, as it was on %s", s.Name, s.Snapshot.Taken.UTC().Format("2006-01-02 15:04 UTC"))
	}
	up = m.Up.text(head("up", side(target), side(source), title.DownName), notCompared)
	down = m.Down.text(head("down", "what the up leaves", side(target), title.UpName), notCompared)
	return up, down
}

// gapHeads are the kinds of a file's gaps in the order it says them, each under its line.
var gapHeads = []struct {
	kind dbselectv1.MigrationGapKind
	head string
}{
	{gapNotRestored, "It brings back structure, never rows:"},
	{gapLost, "It removes for good:"},
	{gapRefused, "The database may refuse:"},
	{gapNotKept, "It does not keep:"},
	{gapByHand, "It leaves these to you, to make by hand:"},
	{gapNotChosen, "It leaves these out, as they were not chosen:"},
}

func (f *MigrationFile) text(head, notCompared []string) string {
	var b strings.Builder
	say := func(indent, text string) {
		for _, line := range commentLines(text) {
			b.WriteString(strings.TrimRight("-- "+indent+line, " ") + "\n")
		}
	}
	for _, line := range head {
		say("", line)
	}
	for _, text := range slices.Concat(f.words.Runs, f.why) {
		for _, line := range proseLines(text) {
			say("", line)
		}
	}
	for _, section := range gapHeads {
		first := true
		for _, g := range f.Gaps {
			if g.Kind != section.kind {
				continue
			}
			if first {
				say("", "")
				say("", section.head)
				first = false
			}
			for i, line := range proseLines(g.Text) {
				if i == 0 {
					say("  * ", line)
				} else {
					say("    ", line)
				}
			}
			for _, side := range []struct{ name, text string }{{"source", g.Source}, {"target", g.Target}} {
				if strings.TrimSpace(side.text) == "" {
					continue
				}
				say("    ", side.name+":")
				say("      ", side.text)
			}
		}
	}
	if len(notCompared) > 0 {
		say("", "")
		for _, line := range proseLines("Not compared, so not in this file: " + strings.Join(notCompared, "; ") + ".") {
			say("", line)
		}
	}
	b.WriteString("\n")
	if len(f.Statements) == 0 {
		say("", "There is nothing for this file to run.")
		return b.String()
	}
	write := func(sql string) {
		if f.words.Statement != nil {
			b.WriteString(f.words.Statement(sql))
		} else {
			b.WriteString(Terminated(sql))
		}
	}
	before, within, after := f.words.Before, f.Statements, f.words.After
	if f.words.Frame != nil {
		before, within, after = f.words.Frame(f.Statements)
	}
	for _, line := range slices.Concat(before, f.opens) {
		b.WriteString(line + "\n")
	}
	for _, st := range within {
		b.WriteString("\n")
		write(st.SQL)
	}
	if len(after) > 0 {
		b.WriteString("\n")
	}
	for _, line := range after {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// Terminated is a statement and its semicolon, on a line of its own where the last line may be a comment.
func Terminated(sql string) string {
	sql = strings.TrimSpace(sql)
	last := sql[strings.LastIndexByte(sql, '\n')+1:]
	switch {
	case strings.Contains(last, "--") || strings.Contains(last, "#"):
		return sql + "\n;\n"
	case strings.HasSuffix(sql, ";"):
		return sql + "\n"
	}
	return sql + ";\n"
}

const proseWidth = 100

// proseLines are commentLines of the app's own sentences, broken between words to be read in an editor.
func proseLines(text string) []string {
	var lines []string
	for _, line := range commentLines(text) {
		for len(line) > proseWidth {
			cut := strings.LastIndexByte(line[:proseWidth], ' ')
			if cut <= 0 {
				break
			}
			lines, line = append(lines, line[:cut]), line[cut+1:]
		}
		lines = append(lines, line)
	}
	return lines
}

// commentLines are the lines of text that is not the app's, none of which can end the comment it stands in: no other
// character that any client takes for a line's end is left in one.
func commentLines(text string) []string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n", "\v", "\n", "\f", "\n").Replace(text)
	lines := strings.Split(strings.Trim(text, "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(strings.Map(func(r rune) rune {
			if r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
				return ' '
			}
			return r
		}, line), unicode.IsSpace)
	}
	return lines
}
