// Package changelog reads CHANGELOG.md, the release notes of every version, into the release manifest's notes and the
// Flatpak's AppStream releases.
//
// The file is `# Changelog`, any preamble, then one entry a release, the newest first:
//
//	## 1.0.1 - 2026-12-11
//
//	One paragraph: the release in a sentence.
//
//	### Fixed
//
//	- A note, plain text with `code` spans,
//	  wrapped onto lines indented two spaces.
//
// The sections are Security, New, Improved, and Fixed, in that order, each optional and none empty.
package changelog

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
	"google.golang.org/protobuf/proto"

	releasev1 "github.com/MicahParks/dbselect/gen/dbselect/release/v1"
)

// Entry is one release's notes.
type Entry struct {
	Version string
	// Day is the release's UTC day, YYYY-MM-DD.
	Day     string
	Summary string
	Notes   []*releasev1.Note
}

var (
	heading = regexp.MustCompile(`^## (\S+) - (\d{4}-\d{2}-\d{2})$`)
	kinds   = []struct {
		title string
		kind  releasev1.NoteKind
	}{
		{"Security", releasev1.NoteKind_NOTE_KIND_SECURITY},
		{"New", releasev1.NoteKind_NOTE_KIND_NEW},
		{"Improved", releasev1.NoteKind_NOTE_KIND_IMPROVED},
		{"Fixed", releasev1.NoteKind_NOTE_KIND_FIXED},
	}
)

// Parse reads a changelog's entries, the newest first.
func Parse(b []byte) ([]Entry, error) {
	p := parser{lines: strings.Split(string(b), "\n")}
	if err := p.parse(); err != nil {
		return nil, err
	}
	return p.entries, nil
}

type parser struct {
	lines   []string
	n       int
	entries []Entry
}

func (p *parser) fail(format string, a ...any) error {
	return fmt.Errorf("CHANGELOG.md line %d: %s", p.n, fmt.Sprintf(format, a...))
}

func (p *parser) next() (string, bool) {
	if p.n >= len(p.lines) {
		return "", false
	}
	line := strings.TrimRight(p.lines[p.n], " \t\r")
	p.n++
	return line, true
}

func (p *parser) peek() (string, bool) {
	if p.n >= len(p.lines) {
		return "", false
	}
	return strings.TrimRight(p.lines[p.n], " \t\r"), true
}

func (p *parser) parse() error {
	if line, _ := p.next(); line != "# Changelog" {
		return p.fail("the file starts with # Changelog")
	}
	for {
		line, ok := p.peek()
		if !ok {
			break
		}
		if strings.HasPrefix(line, "## ") {
			if err := p.entry(); err != nil {
				return err
			}
			continue
		}
		p.n++
		if strings.HasPrefix(line, "#") {
			return p.fail("a heading before the first entry")
		}
	}
	if len(p.entries) == 0 {
		return errors.New("CHANGELOG.md has no entry")
	}
	return nil
}

func (p *parser) entry() error {
	line, _ := p.next()
	m := heading.FindStringSubmatch(line)
	if m == nil {
		return p.fail("an entry's heading is ## <version> - <YYYY-MM-DD>")
	}
	e := Entry{Version: m[1], Day: m[2]}
	if semver.Canonical("v"+e.Version) != "v"+e.Version {
		return p.fail("%s is not a version", e.Version)
	}
	if _, err := time.Parse(time.DateOnly, e.Day); err != nil {
		return p.fail("%s is not a day", e.Day)
	}
	if n := len(p.entries); n > 0 {
		prev := p.entries[n-1]
		if semver.Compare("v"+e.Version, "v"+prev.Version) >= 0 {
			return p.fail("%s is not older than %s above it", e.Version, prev.Version)
		}
		if e.Day > prev.Day {
			return p.fail("%s is dated after %s above it", e.Version, prev.Version)
		}
	}
	summary, err := p.paragraph()
	if err != nil {
		return err
	}
	if summary == "" {
		return p.fail("%s has no summary", e.Version)
	}
	// The update dialog and the site draw a note's code spans, and a summary as it is written.
	if strings.Contains(summary, "`") {
		return p.fail("%s has a code span in its summary", e.Version)
	}
	e.Summary = summary
	last := -1
	for {
		line, ok := p.peek()
		if !ok || strings.HasPrefix(line, "## ") {
			break
		}
		p.n++
		if line == "" {
			continue
		}
		title, ok := strings.CutPrefix(line, "### ")
		if !ok {
			return p.fail("%s has a second paragraph: its notes go in a list under a ### section", e.Version)
		}
		i := kindIndex(title)
		if i < 0 {
			return p.fail("### %s is not Security, New, Improved, or Fixed", title)
		}
		if i <= last {
			return p.fail("### %s comes before ### %s, or is there twice", title, kinds[last].title)
		}
		last = i
		notes, err := p.list(kinds[i].kind)
		if err != nil {
			return err
		}
		if len(notes) == 0 {
			return p.fail("### %s has no notes", title)
		}
		e.Notes = append(e.Notes, notes...)
	}
	if err := marked(e); err != nil {
		return p.fail("%s: %v", e.Version, err)
	}
	p.entries = append(p.entries, e)
	return nil
}

// registered are the registered marks a page's prose carries ® on at its first mention, and Redis at every use.
var registered = []string{"PostgreSQL", "MariaDB", "Oracle", "ClickHouse", "Redis", "Valkey", "MongoDB", "Linux"}

// marked refuses an entry whose first mention of a registered mark, outside code, lacks ®, or a Redis that does:
// an entry is shown in the order it is written, and every page that shows notes begins an entry.
func marked(e Entry) error {
	texts := []string{e.Summary}
	for _, n := range e.Notes {
		texts = append(texts, n.GetText())
	}
	var prose []string
	for _, text := range texts {
		for i, part := range strings.Split(text, "`") {
			if i%2 == 0 {
				prose = append(prose, part)
			}
		}
	}
	all := strings.Join(prose, " ")
	for _, mark := range registered {
		uses := regexp.MustCompile(`\b`+mark+`\b`).FindAllStringIndex(all, -1)
		if mark != "Redis" && len(uses) > 1 {
			uses = uses[:1]
		}
		for _, use := range uses {
			if !strings.HasPrefix(all[use[1]:], "®") {
				if mark == "Redis" {
					return errors.New("every Redis is Redis®")
				}
				return fmt.Errorf("its first %s is %s®", mark, mark)
			}
		}
	}
	return nil
}

func kindIndex(title string) int {
	for i, k := range kinds {
		if k.title == title {
			return i
		}
	}
	return -1
}

// paragraph reads the lines up to a blank line or a heading, after any blank lines, joined by spaces.
func (p *parser) paragraph() (string, error) {
	var words []string
	for {
		line, ok := p.peek()
		if !ok || strings.HasPrefix(line, "#") {
			break
		}
		if line == "" {
			if len(words) > 0 {
				break
			}
			p.n++
			continue
		}
		p.n++
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, " ") {
			return "", p.fail("a note before its ### section")
		}
		words = append(words, line)
	}
	text := strings.Join(words, " ")
	if err := plain(text); err != nil {
		return "", p.fail("%v", err)
	}
	return text, nil
}

// list reads a section's notes, up to the next heading.
func (p *parser) list(kind releasev1.NoteKind) ([]*releasev1.Note, error) {
	var notes []*releasev1.Note
	var text []string
	flush := func() error {
		if len(text) == 0 {
			return nil
		}
		s := strings.Join(text, " ")
		text = nil
		if err := plain(s); err != nil {
			return p.fail("%v", err)
		}
		notes = append(notes, releasev1.Note_builder{Kind: kind.Enum(), Text: proto.String(s)}.Build())
		return nil
	}
	for {
		line, ok := p.peek()
		if !ok || strings.HasPrefix(line, "#") {
			break
		}
		p.n++
		switch {
		case line == "":
			if err := flush(); err != nil {
				return nil, err
			}
		case strings.HasPrefix(line, "- "):
			if err := flush(); err != nil {
				return nil, err
			}
			text = append(text, strings.TrimSpace(line[2:]))
		case strings.HasPrefix(line, "  ") && len(text) > 0:
			rest := strings.TrimSpace(line)
			if listItem(rest) {
				return nil, p.fail("a nested list")
			}
			text = append(text, rest)
		default:
			return nil, p.fail("a note starts with - and wraps onto lines indented two spaces")
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return notes, nil
}

var numbered = regexp.MustCompile(`^\d+[.)] `)

func listItem(s string) bool {
	return strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") || strings.HasPrefix(s, "+ ") || numbered.MatchString(s)
}

// plain refuses Markdown but code spans, so every surface shows the text as GitHub renders it.
func plain(s string) error {
	for i, part := range strings.Split(s, "`") {
		if i%2 == 1 {
			if part == "" {
				return fmt.Errorf("an empty code span, or one of several backticks, in %q", s)
			}
			continue
		}
		if j := strings.IndexAny(part, "*_[]<\\"); j >= 0 {
			return fmt.Errorf("%q is Markdown outside a code span, in %q: write plain text, code between backticks", part[j], s)
		}
	}
	if strings.Count(s, "`")%2 == 1 {
		return fmt.Errorf("an unclosed code span in %q", s)
	}
	return nil
}

// Check refuses a release whose entry is not the newest, or is dated other than its release's UTC day.
func Check(entries []Entry, version, day string) error {
	if len(entries) == 0 || entries[0].Version != version {
		return fmt.Errorf("CHANGELOG.md's newest entry is not %s: write its notes first", version)
	}
	if entries[0].Day != day {
		return fmt.Errorf("CHANGELOG.md dates %s %s, but it is released %s", version, entries[0].Day, day)
	}
	return nil
}

// Manifest is the entries as releases with their version, summary, and notes alone.
func Manifest(entries []Entry) *releasev1.Manifest {
	releases := make([]*releasev1.Release, 0, len(entries))
	for _, e := range entries {
		releases = append(releases, releasev1.Release_builder{
			Version: proto.String(e.Version),
			Summary: proto.String(e.Summary),
			Notes:   e.Notes,
		}.Build())
	}
	return releasev1.Manifest_builder{Releases: releases}.Build()
}

// AppStream is the entries as a metainfo file's releases element, indented to sit in its component.
func AppStream(entries []Entry) string {
	var b strings.Builder
	b.WriteString("  <releases>\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "    <release version=\"%s\" date=\"%s\">\n", e.Version, e.Day)
		b.WriteString("      <description>\n")
		fmt.Fprintf(&b, "        <p>%s</p>\n", markup(e.Summary))
		for _, k := range kinds {
			var items []string
			for _, n := range e.Notes {
				if n.GetKind() == k.kind {
					items = append(items, markup(n.GetText()))
				}
			}
			if len(items) == 0 {
				continue
			}
			fmt.Fprintf(&b, "        <p>%s:</p>\n", k.title)
			b.WriteString("        <ul>\n")
			for _, item := range items {
				fmt.Fprintf(&b, "          <li>%s</li>\n", item)
			}
			b.WriteString("        </ul>\n")
		}
		b.WriteString("      </description>\n")
		b.WriteString("    </release>\n")
	}
	b.WriteString("  </releases>")
	return b.String()
}

// DownloadURL is where a release's builds are, which its GitHub Release links in place of files of its own.
const DownloadURL = "https://dbselect.app/download"

// GitHub is version's entry as its GitHub Release's Markdown: the summary, each kind's notes, and where to download
// the builds. The notes are plain text and code spans, which Markdown shows as they are.
func GitHub(entries []Entry, version string) (string, error) {
	i := slices.IndexFunc(entries, func(e Entry) bool { return e.Version == version })
	if i < 0 {
		return "", fmt.Errorf("CHANGELOG.md has no entry for %s", version)
	}
	e := entries[i]
	var b strings.Builder
	b.WriteString(e.Summary)
	b.WriteString("\n")
	for _, k := range kinds {
		var items []string
		for _, n := range e.Notes {
			if n.GetKind() == k.kind {
				items = append(items, n.GetText())
			}
		}
		if len(items) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n### %s\n\n", k.title)
		for _, item := range items {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	fmt.Fprintf(&b, "\nDownload dbSelect %s at [dbselect.app](%s).\n", e.Version, DownloadURL)
	return b.String(), nil
}

var escape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

// markup is plain text as AppStream's description markup, a code span its code element.
func markup(s string) string {
	var b strings.Builder
	for i, part := range strings.Split(s, "`") {
		if i%2 == 1 {
			b.WriteString("<code>")
			b.WriteString(escape.Replace(part))
			b.WriteString("</code>")
		} else {
			b.WriteString(escape.Replace(part))
		}
	}
	return b.String()
}
