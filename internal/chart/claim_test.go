package chart

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
)

// An AI client may replace its chart while a window holds the one before, whose save must not make it the customer's.
func TestUpdateOfAReplacedStatement(t *testing.T) {
	s, _ := newStore(t)
	first := bars("Scores")
	first.Author = config.AuthorAI
	made, err := s.Create(first, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	shown := made.Chart
	replaced := made.Chart
	replaced.SQL = "DELETE FROM people RETURNING name, score"
	if _, err := s.Update(replaced, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	shown.Title, shown.Author = "Kept", config.AuthorPerson
	if _, err := s.Update(shown, true, nil, ""); !errors.Is(err, ErrChanged) {
		t.Errorf("a save of the statement before: %v", err)
	}
	if now, _ := s.Get(made.ID); now.Author != config.AuthorAI || now.Saved || now.SQL != replaced.SQL {
		t.Errorf("the chart is now %+v", now)
	}
	shown.Author = config.AuthorAI
	if _, err := s.Update(shown, true, nil, ""); !errors.Is(err, ErrChanged) {
		t.Errorf("a save of it as the client's: %v", err)
	}
	shown.SQL = replaced.SQL
	kept, err := s.Update(shown, true, nil, "")
	if err != nil || kept.Author != config.AuthorAI || !kept.Saved {
		t.Errorf("a save of the statement as it is: %+v, %v", kept, err)
	}
}

// A saved chart's statement may change behind a window: by an import, or in its file. What the window then saves over it
// is the statement it holds, by whoever wrote that one.
func TestUpdateOverAnotherStatement(t *testing.T) {
	for name, held := range map[string]config.Author{"an AI client's": config.AuthorAI, "nobody known's": config.AuthorUnknown, "the customer's": config.AuthorPerson} {
		t.Run(name, func(t *testing.T) {
			config, _ := newStore(t)
			inFile, err := config.Create(bars("Scores"), true, nil)
			if err != nil {
				t.Fatal(err)
			}
			filed, _, _ := inFolder(t)
			inFolder, err := filed.Create(bars("Scores"), true, &folder.Place{})
			if err != nil {
				t.Fatal(err)
			}
			for s, made := range map[*Store]Chart{config: inFile, filed: inFolder} {
				revision := ""
				if made.File != nil {
					revision = made.File.Revision
				}
				window := made.Chart
				window.SQL, window.Author = "DELETE FROM people RETURNING name, score", held
				if kept, err := s.Update(window, true, nil, revision); err != nil || kept.Author != held {
					t.Errorf("kept as %+v, %v", kept, err)
				}
				if now, _ := s.Get(made.ID); now.Author != held || now.SQL != window.SQL {
					t.Errorf("the chart is now %+v", now)
				}
			}
		})
	}
}

// A chart of an earlier dbSelect takes what is not known of it into the folder, through an edit there and back out, until
// its customer claims it.
func TestClaimInFolder(t *testing.T) {
	s, file, root := inFolder(t)
	old, err := s.Create(bars("Old"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	byAI := bars("Drawn")
	byAI.Author = config.AuthorAI
	drawn, err := s.Create(byAI, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ids, err := s.folder.MoveIn(folder.Choice{Every: []string{"notes", "ledger"}}); err != nil {
		t.Fatal(err)
	} else {
		old.ID, drawn.ID = ids[old.ID], ids[drawn.ID]
	}
	text := func() string {
		data, err := os.ReadFile(filepath.Join(root, old.ID))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	held, _ := s.Get(old.ID)
	if held.Author != config.AuthorUnknown || !strings.Contains(text(), `"authorUnknown": true`) {
		t.Fatalf("moved in as %+v:\n%s", held, text())
	}
	edit := held.Chart
	edit.Title, edit.Author = "Older", config.AuthorPerson
	held, err = s.Update(edit, true, nil, held.File.Revision)
	if err != nil || held.Author != config.AuthorUnknown {
		t.Fatalf("after an edit of its title: %+v, %v", held, err)
	}
	if _, err := s.Claim([]Claim{{ID: held.ID, SQL: held.SQL, Revision: "stale"}}); !errors.Is(err, ErrChanged) {
		t.Errorf("a claim of another revision: %v", err)
	}
	ai, _ := s.Get(drawn.ID)
	if _, err := s.Claim([]Claim{{ID: held.ID, SQL: held.SQL, Revision: held.File.Revision}, {ID: ai.ID, SQL: ai.SQL, Revision: ai.File.Revision}}); !errors.Is(err, config.ErrInvalid) {
		t.Errorf("a claim of an AI client's: %v", err)
	}
	if strings.Count(text(), "authorUnknown") != 1 {
		t.Errorf("a claim that was refused was kept:\n%s", text())
	}
	claimed, err := s.Claim([]Claim{{ID: held.ID, SQL: held.SQL, Revision: held.File.Revision}})
	if err != nil || len(claimed) != 1 || claimed[0].Author != config.AuthorPerson || strings.Contains(text(), "authorUnknown") {
		t.Fatalf("claimed %+v, %v:\n%s", claimed, err, text())
	}
	if _, err := s.folder.MoveOut(); err != nil {
		t.Fatal(err)
	}
	for _, c := range file.Config().Charts {
		if want := map[string]config.Author{"Older": config.AuthorPerson, "Drawn": config.AuthorAI}[c.Title]; c.Author != want {
			t.Errorf("%s came back as %v, want %v", c.Title, c.Author, want)
		}
	}
}
