package mongodb

import (
	"slices"
	"strings"
	"unicode"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var errReach = consoleError("the change would reach more of the text than its stage: make it in the text")

// draft is a pipeline's text as an edit changes it: read again after each step, so a step's places are its own.
type draft struct {
	*pipeline
	// cursor is where the statement is.
	cursor int
	// trailing is a comma after the last stage, which an edit leaves as it was.
	trailing bool
}

func newDraft(text string, cursor int) (*draft, error) {
	pl, refused := readPipeline(text, cursor)
	if refused != nil {
		return nil, consoleError("%s", refused.fault.msg)
	}
	d := &draft{pipeline: pl, cursor: pl.statement.Offset}
	for _, e := range pl.entries {
		if !e.off {
			d.trailing = e.comma >= 0
		}
	}
	return d, nil
}

// put replaces the text from one place to another, and reads it again.
func (d *draft) put(from, to int, text string) error {
	runes := slices.Concat(d.runes[:from], []rune(text), d.runes[to:])
	// Between two steps a comma may be missing or one too many, so the array is not read as a whole.
	fixed, err := d.commas(runes)
	if err != nil {
		return err
	}
	pl, refused := readPipeline(string(fixed), d.cursor)
	if refused != nil {
		return consoleError("the change would leave a pipeline that cannot be read: %s", refused.fault.msg)
	}
	d.pipeline = pl
	return nil
}

// commas leaves one comma between two stages that run, none before the first, and after the last what was there.
func (d *draft) commas(runes []rune) ([]rune, error) {
	type place struct {
		at     int
		insert bool
	}
	var changes []place
	p := &parser{runes: runes, i: d.open}
	ended, commas := -1, []int(nil)
	settle := func(last bool) {
		keep := 1
		if ended < 0 || last && !d.trailing {
			keep = 0
		}
		for i, at := range commas {
			if i >= keep {
				changes = append(changes, place{at: at})
			}
		}
		if len(commas) == 0 && ended >= 0 && !last {
			changes = append(changes, place{at: ended, insert: true})
		}
		commas = nil
	}
	for {
		switch p.peek() {
		case ']':
			settle(true)
			slices.SortFunc(changes, func(a, b place) int { return b.at - a.at })
			out := slices.Clone(runes)
			for _, c := range changes {
				if c.insert {
					out = slices.Insert(out, c.at, ',')
				} else {
					out = slices.Delete(out, c.at, c.at+1)
				}
			}
			return out, nil
		case ',':
			commas = append(commas, p.i)
			p.i++
		case 0:
			return nil, consoleError("the pipeline's [ is not closed")
		default:
			settle(false)
			at := p.i
			if _, err := p.value(); err != nil {
				end, whole := balanced(runes, at)
				if !whole {
					return nil, err
				}
				p.i = end
			}
			ended = p.i
		}
	}
}

// indent is the white space the line of the character at i begins with.
func (d *draft) indent(i int) string {
	start, _ := lineStart(d.runes, i)
	end := start
	for end < len(d.runes) && (d.runes[end] == ' ' || d.runes[end] == '\t') {
		end++
	}
	return string(d.runes[start:end])
}

// stageIndent is what a stage's line begins with: that of the first stage which begins one, else two spaces more
// than the line of the array's bracket.
func (d *draft) stageIndent() string {
	for _, e := range d.entries {
		if start, first := lineStart(d.runes, e.start); first {
			return string(d.runes[start:e.start])
		}
	}
	return d.indent(d.open) + "  "
}

// lineIndent is what a stage's first line begins with once it is put on one of its own: what its last line does, so
// its brackets stand under each other.
func (d *draft) lineIndent(i int) string {
	if e := d.entries[i]; strings.Contains(e.source, "\n") {
		return d.indent(e.to - 1)
	}
	return d.stageIndent()
}

// between is what stands between two stages: a line's end, or a space in a pipeline that has its stages on one line.
func (d *draft) between() string {
	for _, e := range d.entries {
		if _, first := lineStart(d.runes, e.start); first {
			return "\n" + d.stageIndent()
		}
	}
	if len(d.entries) == 0 {
		return "\n" + d.stageIndent()
	}
	return " "
}

// lineOnly reports text whose end a line comment holds, so what follows it must begin a line.
func lineOnly(text string) bool {
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '"', '\'':
			i = skipString(runes, i)
		case '/':
			end, _, comment := commentEnd(runes, i)
			switch {
			case !comment:
				i = skipRegex(runes, i)
			case runes[i+1] == '/' && !strings.Contains(string(runes[end:]), "\n"):
				return true
			default:
				i = end - 1
			}
		}
	}
	return false
}

// next is where the text goes on after a stage: past its own text, and the comma beside it.
func (d *draft) next(i int) int {
	return max(d.entries[i].end, d.entries[i].comma+1)
}

// gap is what stands between two stages put beside each other, i and then next, -1 for a new one: text, or a line's end
// where a comment of either would else be read as the other's, or take what follows it.
func (d *draft) gap(i, next int, text string) string {
	if strings.Contains(text, "\n") && (i < 0 || !lineOnly(d.slice(i))) {
		return text
	}
	broken := false
	if i >= 0 {
		e := d.entries[i]
		commaInside := e.comma >= 0 && e.comma < e.end
		broken = lineOnly(d.slice(i)) || e.end > e.to && (commaInside || !strings.Contains(text, ","))
	}
	if next >= 0 {
		e := d.entries[next]
		// A stage turned off begins its line.
		broken = broken || e.off || strings.Contains(string(d.runes[e.start:e.from]), "\n")
	}
	if !broken {
		return text
	}
	text = strings.TrimLeft(strings.ReplaceAll(text, ",", ""), " \t\r")
	if !strings.HasPrefix(text, "\n") {
		text = "\n" + d.stageIndent()
	}
	return text
}

func (d *draft) slice(i int) string {
	return string(d.runes[d.entries[i].start:d.entries[i].end])
}

func (d *draft) insert(at int, text string) error {
	sep := d.between()
	if len(d.entries) == 0 {
		// What the brackets hold is white space, or comments that stay before the stage.
		held := strings.TrimRightFunc(string(d.runes[d.open:d.shut]), unicode.IsSpace)
		return d.put(d.open, d.shut, held+sep+text+"\n"+d.indent(d.open))
	}
	if at < len(d.entries) {
		start := d.entries[at].start
		return d.put(start, start, text+","+d.gap(-1, at, sep))
	}
	last := len(d.entries) - 1
	sep = d.gap(last, -1, sep)
	after := d.next(last)
	if d.trailing {
		text += ","
	}
	return d.put(after, after, sep+text)
}

func (d *draft) remove(i int) error {
	e := d.entries[i]
	switch {
	case len(d.entries) == 1:
		return d.put(d.open, d.shut, "")
	case i == 0:
		gap := ""
		if _, starts := lineStart(d.runes, e.start); !starts {
			gap = d.gap(-1, 1, "")
		}
		return d.put(e.start, d.entries[1].start, gap)
	case i+1 < len(d.entries):
		before := d.entries[i-1].end
		return d.put(before, d.entries[i+1].start, d.gap(i-1, i+1, string(d.runes[before:e.start])))
	}
	gap := ""
	if lineOnly(d.slice(i-1)) && !d.lineEnds(e.end) {
		gap = "\n" + d.indent(d.open)
	}
	return d.put(d.entries[i-1].end, e.end, gap)
}

// lineEnds reports that only white space follows on the line of the character at i.
func (d *draft) lineEnds(i int) bool {
	for i < len(d.runes) && d.runes[i] != '\n' {
		if !unicode.IsSpace(d.runes[i]) {
			return false
		}
		i++
	}
	return true
}

// move takes the stage at from out of its place and puts it at to. The stages change places among the gaps between
// them, which stay as they are.
func (d *draft) move(from, to int) error {
	order := make([]int, len(d.entries))
	for i := range order {
		order[i] = i
	}
	order = slices.Insert(slices.Delete(order, from, from+1), to, from)
	var b strings.Builder
	if _, starts := lineStart(d.runes, d.entries[0].start); !starts {
		b.WriteString(d.gap(-1, order[0], ""))
	}
	for slot, i := range order {
		if slot > 0 {
			b.WriteString(d.gap(order[slot-1], i, string(d.runes[d.entries[slot-1].end:d.entries[slot].start])))
		}
		b.WriteString(d.slice(i))
	}
	last := d.entries[len(d.entries)-1].end
	if lineOnly(b.String()) && !d.lineEnds(last) {
		b.WriteString("\n" + d.indent(d.open))
	}
	return d.put(d.entries[0].start, last, b.String())
}

// turnOff comments out the lines of a stage, put on lines of its own first where it shares one.
func (d *draft) turnOff(i int) error {
	e := d.entries[i]
	if e.off {
		return nil
	}
	if e.operator == "" {
		return consoleError("the entry is no stage, so it could not be read back once it is turned off")
	}
	// A comma the stage leaves after the one before it is allowed, and is there when it is turned on again.
	d.trailing = true
	// Its own comma goes with the stage where it is beside it.
	end := e.to
	switch beside := string(d.runes[e.to:max(e.to, e.comma)]); {
	case e.comma < 0:
		end = e.end
	case !strings.Contains(beside, "\n"):
		end = e.comma + 1
	case strings.TrimSpace(beside) != "" && e.end <= e.comma && e.end > e.to:
		return errReach
	}
	if strings.Contains(string(d.runes[e.to:max(end, e.end)]), "\n") {
		return errReach
	}
	if after := end; after < d.shut && !d.alone(after) {
		for after < d.shut && (d.runes[after] == ' ' || d.runes[after] == '\t') {
			after++
		}
		indent := d.indent(d.open)
		if after < d.shut && i+1 < len(d.entries) {
			indent = d.lineIndent(i + 1)
		}
		return d.again(end, after, "\n"+indent, i)
	}
	if end >= d.shut {
		return d.again(end, end, "\n"+d.indent(d.open), i)
	}
	start, first := lineStart(d.runes, e.from)
	if !first {
		indent := d.lineIndent(i)
		// Its own comments go to the new line first.
		stage := e.from
		if _, first := lineStart(d.runes, e.start); !first {
			stage = e.start
		}
		before := stage
		for before > d.open && (d.runes[before-1] == ' ' || d.runes[before-1] == '\t') {
			before--
		}
		return d.again(before, stage, "\n"+indent, i)
	}
	stop := end
	for stop < len(d.runes) && d.runes[stop] != '\n' {
		stop++
	}
	return d.put(start, stop, commentOut(string(d.runes[start:stop])))
}

// again makes room for a stage's lines, and goes on to turn it off.
func (d *draft) again(from, to int, text string, i int) error {
	if err := d.put(from, to, text); err != nil {
		return err
	}
	return d.turnOff(i)
}

// alone reports that nothing but white space and comments follows on the line of the character at i.
func (d *draft) alone(i int) bool {
	for i < len(d.runes) {
		if d.runes[i] == '\n' {
			return true
		}
		if end, _, comment := commentEnd(d.runes, i); comment {
			if strings.Contains(string(d.runes[i:end]), "\n") {
				return false
			}
			i = end
			continue
		}
		if !unicode.IsSpace(d.runes[i]) {
			return false
		}
		i++
	}
	return true
}

// commentOut puts // before each line, after the white space every one of them begins with, so taking the marks away
// gives the lines back.
func commentOut(text string) string {
	lines := strings.Split(text, "\n")
	shared := ""
	for i, line := range lines {
		blank := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		switch {
		case i == 0:
			shared = blank
		case strings.TrimSpace(line) != "":
			for !strings.HasPrefix(blank, shared) {
				shared = shared[:len(shared)-1]
			}
		}
	}
	for i, line := range lines {
		if rest, ok := strings.CutPrefix(line, shared); ok {
			lines[i] = shared + "// " + rest
		} else {
			lines[i] = line + "//"
		}
	}
	return strings.Join(lines, "\n")
}

// turnOn takes the marks from the lines of a stage turned off.
func (d *draft) turnOn(i int) error {
	e := d.entries[i]
	if !e.off {
		return nil
	}
	d.trailing = true
	var b strings.Builder
	at := e.from
	for _, line := range commentedLines(d.runes, e.from) {
		if line.mark >= e.to {
			break
		}
		b.WriteString(string(d.runes[at:line.mark]))
		b.WriteString(string(d.runes[line.from:line.to]))
		at = line.to
	}
	return d.put(e.from, e.to, b.String())
}

func (d *draft) duplicate(i int) error {
	source := d.entries[i].source
	if d.entries[i].off {
		// The marks went after the lines' own indentation.
		source = strings.ReplaceAll(source, "\n", "\n"+d.indent(d.entries[i].from))
	}
	if err := d.insert(i+1, source); err != nil {
		return err
	}
	return d.turnOff(i + 1)
}

// shape is what an edit is held to: each stage's text without its lines' indentation, and whether it is off.
type shape struct {
	source string
	off    bool
}

func shapeOf(source string, off bool) shape {
	lines := strings.Split(source, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return shape{source: strings.Join(lines, "\n"), off: off}
}

func (pl *pipeline) shapes() []shape {
	out := make([]shape, len(pl.entries))
	for i, e := range pl.entries {
		out[i] = shapeOf(e.source, e.off)
	}
	return out
}

// EditPipeline makes the change, reads the text again, and refuses a change that did not leave the stages it should:
// a text is given back as it was asked for, or not at all.
func (*DB) EditPipeline(sql string, cursor int, edit *dbselectv1.PipelineEdit) (string, error) {
	return editPipeline(sql, cursor, edit)
}

func editPipeline(sql string, cursor int, edit *dbselectv1.PipelineEdit) (string, error) {
	d, err := newDraft(sql, cursor)
	if err != nil {
		return "", err
	}
	i, n := int(edit.GetStage()), len(d.entries)
	if faulty := slices.IndexFunc(d.entries, func(e entry) bool { return e.fault != nil }); faulty >= 0 && (!edit.GetRemove() || i != faulty) {
		return "", consoleError("stage %d cannot be read: fix or remove it first", faulty+1)
	}
	if i > n || i == n && !edit.HasInsert() && !edit.GetAllOn() {
		return "", consoleError("the pipeline has no stage %d", i+1)
	}
	before := d.pipeline
	want := before.shapes()
	switch {
	case edit.HasOff():
		if want[i].off = edit.GetOff(); want[i].off {
			err = d.turnOff(i)
		} else {
			err = d.turnOn(i)
		}
	case edit.HasMoveTo():
		to := int(edit.GetMoveTo())
		if to >= n {
			return "", consoleError("the pipeline has no place %d", to+1)
		}
		want = slices.Insert(slices.Delete(want, i, i+1), to, before.shapes()[i])
		err = d.move(i, to)
	case edit.HasInsert():
		text := strings.TrimSpace(edit.GetInsert())
		want = slices.Insert(want, i, shapeOf(text, false))
		err = d.insert(i, text)
	case edit.GetDuplicate():
		want = slices.Insert(want, i+1, shape{source: want[i].source, off: true})
		err = d.duplicate(i)
	case edit.GetRemove():
		want = slices.Delete(want, i, i+1)
		err = d.remove(i)
	case edit.GetAllOn():
		for i := range want {
			want[i].off = false
			if err == nil {
				err = d.turnOn(i)
			}
		}
	default:
		return "", consoleError("the change is not one a pipeline takes")
	}
	if err != nil {
		return "", err
	}
	whole := slices.Equal(d.shapes(), want) &&
		slices.Equal(d.runes[:d.open], before.runes[:before.open]) && slices.Equal(d.runes[d.shut:], before.runes[before.shut:])
	if !whole {
		return "", errReach
	}
	return string(d.runes), nil
}
