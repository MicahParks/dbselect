package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/MicahParks/dbselect/internal/engine"
)

// Snippet is SQL a customer keeps for the SQL editor, written in place of a few letters.
type Snippet struct {
	ID      string `json:"id"`
	Letters string `json:"letters"`
	Name    string `json:"name,omitempty"`
	// Engines are the databases it is offered on, by engine.Names; none is every one that speaks SQL.
	Engines []string `json:"engines,omitempty"`
	// SQL holds ${name} where something is to be filled in, and ${} where the cursor ends.
	SQL string `json:"sql"`
}

// maxLetters is the longest a snippet's letters may be.
const maxLetters = 32

var letters = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func validateLetters(s string) error {
	switch {
	case s == "":
		return errors.New("letters is required")
	case !letters.MatchString(s):
		return errors.New("letters must be letters, digits, and _ alone")
	case len(s) > maxLetters:
		return fmt.Errorf("letters must be at most %d characters", maxLetters)
	}
	return nil
}

func (s Snippet) validate() error {
	if err := validateLetters(s.Letters); err != nil {
		return err
	}
	if strings.ContainsFunc(s.Name, unicode.IsControl) {
		return errors.New("name cannot hold a control character")
	}
	for i, name := range s.Engines {
		if _, ok := engine.ByName(name); !ok {
			return fmt.Errorf("engines names %q, which is no engine", name)
		}
		if slices.Contains(s.Engines[:i], name) {
			return fmt.Errorf("engines names %q twice", name)
		}
	}
	if strings.TrimSpace(s.SQL) == "" {
		return errors.New("sql is required")
	}
	return nil
}

// validateSnippets says what is wrong by a snippet's place alone: its letters, its name, and its SQL are the
// customer's, and an error may be logged.
func validateSnippets(snippets []Snippet, off []string) error {
	for i, name := range off {
		if err := validateLetters(name); err != nil {
			return fmt.Errorf("snippetsOff[%d]: %w", i, err)
		}
	}
	ids := make(map[string]int, len(snippets))
	taken := make(map[string]int, len(snippets))
	for i, s := range snippets {
		if s.ID == "" {
			return fmt.Errorf("snippets[%d]: id is required", i)
		}
		if first, ok := ids[s.ID]; ok {
			return fmt.Errorf("snippets[%d]: id %q is already used by snippets[%d]", i, s.ID, first)
		}
		ids[s.ID] = i
		if err := s.validate(); err != nil {
			return fmt.Errorf("snippets[%d]: %w", i, err)
		}
		if first, ok := taken[strings.ToLower(s.Letters)]; ok {
			return fmt.Errorf("snippets[%d]: letters are already those of snippets[%d]", i, first)
		}
		taken[strings.ToLower(s.Letters)] = i
	}
	return nil
}
