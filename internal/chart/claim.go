package chart

import (
	"errors"
	"fmt"

	"github.com/MicahParks/dbselect/internal/config"
)

var (
	// ErrChanged refuses a write over a statement that is not the one that was seen.
	ErrChanged = errors.New("the chart's statement changed since it was shown")
	// errAIs refuses to call an AI client's statement its customer's.
	errAIs = errors.New("an AI client wrote this statement: open it in a query tab to make a chart of your own from it")
)

// Claim is a chart by its id, with the statement the customer saw and calls theirs, and its file's revision in the folder.
type Claim struct {
	ID       string
	SQL      string
	Revision string
}

// Claim records that the customer wrote the statements of charts whose author is not known, as they were shown. Nothing
// is written where one of them has changed, is gone, or is an AI client's. The config file's are kept in one save.
func (s *Store) Claim(claims []Claim) ([]Chart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wanted := make(map[string]string)
	for _, claim := range claims {
		c, ok := s.get(claim.ID)
		if err := claimable(c, ok, claim); err != nil {
			return nil, err
		}
		if c.File == nil && c.Saved {
			wanted[claim.ID] = claim.SQL
		}
	}
	if len(wanted) > 0 {
		if _, err := s.config.Update(func(cfg *config.Config) error {
			for id, sql := range wanted {
				// The file is read again for the save, and may hold another statement by now.
				i := index(cfg.Charts, id)
				if i < 0 {
					return ErrNotFound
				}
				if err := claimable(Chart{Chart: cfg.Charts[i]}, true, Claim{ID: id, SQL: sql}); err != nil {
					return err
				}
				cfg.Charts[i].Author = config.AuthorPerson
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	out := make([]Chart, 0, len(claims))
	for _, claim := range claims {
		c, _ := s.get(claim.ID)
		if c.File != nil && c.Author == config.AuthorUnknown {
			mine := c.Chart
			mine.Author = config.AuthorPerson
			kept, err := s.folder.UpdateChart(claim.Revision, mine)
			if err != nil {
				return nil, err
			}
			c = filed(kept)
		}
		out = append(out, c)
	}
	return out, nil
}

func claimable(c Chart, found bool, claim Claim) error {
	switch {
	case !found:
		return ErrNotFound
	case c.SQL != claim.SQL, c.File != nil && c.File.Revision != claim.Revision:
		return fmt.Errorf("%w: %s", ErrChanged, c.Title)
	case c.Author == config.AuthorAI:
		return config.Invalid(errAIs)
	}
	return nil
}
