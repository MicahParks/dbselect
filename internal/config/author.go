package config

import (
	"encoding/json"
	"errors"
)

// Author is who wrote a chart's statement. The zero value is not known: every chart saved before dbSelect 1.3.0, which
// wrote no byAI, so a file of theirs opened at any later time tells of itself.
type Author int8

const (
	AuthorUnknown Author = iota
	// AuthorPerson is the person at the window, who wrote the statement or took it for theirs.
	AuthorPerson
	AuthorAI
)

func (a Author) MarshalJSON() ([]byte, error) {
	if a == AuthorUnknown {
		return []byte("null"), nil
	}
	return json.Marshal(a == AuthorAI)
}

func (a *Author) UnmarshalJSON(data []byte) error {
	var byAI *bool
	if err := json.Unmarshal(data, &byAI); err != nil {
		return errors.New(`"byAI" takes true or false`)
	}
	switch {
	case byAI == nil:
		*a = AuthorUnknown
	case *byAI:
		*a = AuthorAI
	default:
		*a = AuthorPerson
	}
	return nil
}
