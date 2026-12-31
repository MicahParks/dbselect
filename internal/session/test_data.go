package session

import (
	"context"
	"slices"

	"github.com/MicahParks/dbselect/internal/testdata"
)

// TestDataFill is a fill that runs, held so that another request can cancel it.
type TestDataFill struct {
	ID string
	// Conn is the connection's id.
	Conn   string
	Cancel context.CancelFunc
}

func (s *Session) HoldFill(f *TestDataFill) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fills = append(s.fills, f)
}

// Fill finds a fill that still runs.
func (s *Session) Fill(id string) (*TestDataFill, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.fills, func(f *TestDataFill) bool { return f.ID == id })
	if i < 0 {
		return nil, false
	}
	return s.fills[i], true
}

func (s *Session) DropFill(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fills = slices.DeleteFunc(s.fills, func(f *TestDataFill) bool { return f.ID == id })
}

// endFills cancels a closed connection's fills. The session's lock is held.
func (s *Session) endFills(conn string) {
	for _, f := range s.fills {
		if f.Conn == conn {
			f.Cancel()
		}
	}
}

// Facts is what the plans of a schema's test data have read, nil where none has.
func (c *Conn) Facts(schema string) *testdata.Facts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.facts[schema]
}

// KeepFacts keeps them for the next plan, or drops them where f is nil.
func (c *Conn) KeepFacts(schema string, f *testdata.Facts) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f == nil {
		delete(c.facts, schema)
		return
	}
	if c.facts == nil {
		c.facts = map[string]*testdata.Facts{}
	}
	c.facts[schema] = f
}
