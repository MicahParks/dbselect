package changelog

import (
	"os"
	"strings"
	"testing"

	releasev1 "github.com/MicahParks/dbselect/gen/dbselect/release/v1"
)

func TestRepository(t *testing.T) {
	b, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := entries[len(entries)-1].Version; got != "1.0.0" {
		t.Errorf("the oldest entry is %s, not 1.0.0", got)
	}
}

const valid = `# Changelog

Any preamble, with a [link](https://dbselect.app/releases).

## 1.2.0 - 2026-12-20

Faster results and a new export.

### Security

- A fix.

### New

- Export all rows to a file from PostgreSQL® or ` + "`PostgreSQL`" + `, as CSV, JSON, or
  ` + "`INSERT`" + ` statements, PostgreSQL included.

- A blank line between notes.
- A third.

### Fixed

- A ` + "`<tag>`" + ` & more.

## 1.1.0 - 2026-12-20

Same day.

## 1.0.0 - 2026-12-09

The first release.
`

func TestParse(t *testing.T) {
	entries, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("%d entries, want 3", len(entries))
	}
	e := entries[0]
	if e.Version != "1.2.0" || e.Day != "2026-12-20" || e.Summary != "Faster results and a new export." {
		t.Errorf("entry %+v", e)
	}
	want := []struct {
		kind releasev1.NoteKind
		text string
	}{
		{releasev1.NoteKind_NOTE_KIND_SECURITY, "A fix."},
		{releasev1.NoteKind_NOTE_KIND_NEW, "Export all rows to a file from PostgreSQL® or `PostgreSQL`, as CSV, JSON, or `INSERT` statements, PostgreSQL included."},
		{releasev1.NoteKind_NOTE_KIND_NEW, "A blank line between notes."},
		{releasev1.NoteKind_NOTE_KIND_NEW, "A third."},
		{releasev1.NoteKind_NOTE_KIND_FIXED, "A `<tag>` & more."},
	}
	if len(e.Notes) != len(want) {
		t.Fatalf("%d notes, want %d", len(e.Notes), len(want))
	}
	for i, w := range want {
		if n := e.Notes[i]; n.GetKind() != w.kind || n.GetText() != w.text {
			t.Errorf("note %d is %v %q, want %v %q", i, n.GetKind(), n.GetText(), w.kind, w.text)
		}
	}
	if len(entries[2].Notes) != 0 || entries[2].Summary != "The first release." {
		t.Errorf("entry %+v", entries[2])
	}
}

func TestParseRefuses(t *testing.T) {
	entry := func(body string) string {
		return "# Changelog\n\n## 1.0.0 - 2026-12-09\n\n" + body
	}
	tests := map[string]struct {
		text string
		want string
	}{
		"no title":           {"## 1.0.0 - 2026-12-09\n\nA.\n", "starts with # Changelog"},
		"no entry":           {"# Changelog\n\nA preamble.\n", "no entry"},
		"heading before":     {"# Changelog\n\n### New\n", "a heading before the first entry"},
		"heading's shape":    {"# Changelog\n\n## 1.0.0 (2026-12-09)\n\nA.\n", "## <version> - <YYYY-MM-DD>"},
		"leading v":          {"# Changelog\n\n## v1.0.0 - 2026-12-09\n\nA.\n", "v1.0.0 is not a version"},
		"short version":      {"# Changelog\n\n## 1.0 - 2026-12-09\n\nA.\n", "1.0 is not a version"},
		"no such day":        {"# Changelog\n\n## 1.0.0 - 2026-02-30\n\nA.\n", "2026-02-30 is not a day"},
		"older first":        {"# Changelog\n\n## 1.0.0 - 2026-12-09\n\nA.\n\n## 1.0.1 - 2026-12-09\n\nB.\n", "1.0.1 is not older than 1.0.0"},
		"same version":       {"# Changelog\n\n## 1.0.0 - 2026-12-09\n\nA.\n\n## 1.0.0 - 2026-12-09\n\nB.\n", "1.0.0 is not older than 1.0.0"},
		"dated after":        {"# Changelog\n\n## 1.0.1 - 2026-12-09\n\nA.\n\n## 1.0.0 - 2026-12-10\n\nB.\n", "1.0.0 is dated after 1.0.1"},
		"no summary":         {entry("### Fixed\n\n- A.\n"), "1.0.0 has no summary"},
		"note as summary":    {entry("- A.\n"), "a note before its ### section"},
		"second paragraph":   {entry("A.\n\nB.\n"), "has a second paragraph"},
		"unknown section":    {entry("A.\n\n### Changed\n\n- B.\n"), "### Changed is not"},
		"sections' order":    {entry("A.\n\n### Fixed\n\n- B.\n\n### New\n\n- C.\n"), "### New comes before ### Fixed"},
		"section twice":      {entry("A.\n\n### New\n\n- B.\n\n### New\n\n- C.\n"), "### New comes before ### New"},
		"empty section":      {entry("A.\n\n### New\n\n### Fixed\n\n- B.\n"), "### New has no notes"},
		"nested list":        {entry("A.\n\n### New\n\n- B.\n  - C.\n"), "a nested list"},
		"numbered list":      {entry("A.\n\n### New\n\n- B.\n  1. C.\n"), "a nested list"},
		"not a note":         {entry("A.\n\n### New\n\nB.\n"), "a note starts with -"},
		"star list":          {entry("A.\n\n### New\n\n* B.\n"), "a note starts with -"},
		"emphasis":           {entry("A.\n\n### New\n\n- A **bold** note.\n"), "Markdown outside a code span"},
		"underscore":         {entry("A.\n\n### New\n\n- An _emphasized_ note.\n"), "Markdown outside a code span"},
		"link":               {entry("A.\n\n### New\n\n- A [link](https://dbselect.app).\n"), "Markdown outside a code span"},
		"html":               {entry("A.\n\n### New\n\n- A <b>tag</b>.\n"), "Markdown outside a code span"},
		"escape":             {entry("A.\n\n### New\n\n- An \\* escape.\n"), "Markdown outside a code span"},
		"markdown summary":   {entry("A *b*.\n"), "Markdown outside a code span"},
		"code in a summary":  {entry("A `span`.\n"), "a code span in its summary"},
		"unclosed code":      {entry("A.\n\n### New\n\n- A `span.\n"), "an unclosed code span"},
		"double backticks":   {entry("A.\n\n### New\n\n- A ``span``.\n"), "an empty code span"},
		"heading in section": {entry("A.\n\n### New\n\n- B.\n\n#### C\n"), "has a second paragraph"},
		"a first mark bare":  {entry("On Oracle.\n\n### Fixed\n\n- Oracle® again.\n"), "1.0.0: its first Oracle is Oracle®"},
		"a later Redis bare": {entry("On Redis®.\n\n### Fixed\n\n- Redis again.\n"), "every Redis is Redis®"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tc.text))
			if err == nil {
				t.Fatal("parsed")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q, want %q", err, tc.want)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	entries, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		entries      []Entry
		version, day string
		want         string
	}{
		"the newest":     {entries, "1.2.0", "2026-12-20", ""},
		"not the newest": {entries, "1.1.0", "2026-12-20", "newest entry is not 1.1.0"},
		"no entry":       {entries, "1.3.0", "2026-12-21", "newest entry is not 1.3.0"},
		"another day":    {entries, "1.2.0", "2026-12-21", "dates 1.2.0 2026-12-20, but it is released 2026-12-21"},
		"no entries":     {nil, "1.2.0", "2026-12-20", "newest entry is not 1.2.0"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := Check(tc.entries, tc.version, tc.day)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}

func TestManifest(t *testing.T) {
	entries, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	m := Manifest(entries)
	if len(m.GetReleases()) != 3 {
		t.Fatalf("%d releases", len(m.GetReleases()))
	}
	r := m.GetReleases()[0]
	if r.GetVersion() != "1.2.0" || r.GetSummary() != "Faster results and a new export." || len(r.GetNotes()) != 5 {
		t.Errorf("release %v", r)
	}
	if r.HasReleaseTime() || len(r.GetBuilds()) != 0 {
		t.Errorf("release %v carries more than its notes", r)
	}
}

func TestAppStream(t *testing.T) {
	entries, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	got := AppStream(entries[:1])
	want := `  <releases>
    <release version="1.2.0" date="2026-12-20">
      <description>
        <p>Faster results and a new export.</p>
        <p>Security:</p>
        <ul>
          <li>A fix.</li>
        </ul>
        <p>New:</p>
        <ul>
          <li>Export all rows to a file from PostgreSQL® or <code>PostgreSQL</code>, as CSV, JSON, or <code>INSERT</code> statements, PostgreSQL included.</li>
          <li>A blank line between notes.</li>
          <li>A third.</li>
        </ul>
        <p>Fixed:</p>
        <ul>
          <li>A <code>&lt;tag&gt;</code> &amp; more.</li>
        </ul>
      </description>
    </release>
  </releases>`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestGitHub(t *testing.T) {
	entries, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		version string
		want    string
		wantErr string
	}{
		"every kind": {
			version: "1.2.0",
			want: `Faster results and a new export.

### Security

- A fix.

### New

- Export all rows to a file from PostgreSQL® or ` + "`PostgreSQL`" + `, as CSV, JSON, or ` + "`INSERT`" + ` statements, PostgreSQL included.
- A blank line between notes.
- A third.

### Fixed

- A ` + "`<tag>`" + ` & more.

Download dbSelect 1.2.0 at [dbselect.app](https://dbselect.app/download).
`,
		},
		"a summary alone": {
			version: "1.0.0",
			want: `The first release.

Download dbSelect 1.0.0 at [dbselect.app](https://dbselect.app/download).
`,
		},
		"no entry": {version: "9.9.9", wantErr: "CHANGELOG.md has no entry for 9.9.9"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := GitHub(entries, tt.version)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}
