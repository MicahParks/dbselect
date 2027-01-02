package session

import (
	"context"
	"slices"
	"sync"

	"github.com/MicahParks/dbselect/internal/convert"
)

// maxConversions is how many conversions a session holds, one that runs among them never let go of.
const maxConversions = 8

// Conversion is one conversion between two connections, held for its proof, its report, and the drop of what it made.
type Conversion struct {
	ID string
	// Source and Target are the connections' ids, which may be one.
	Source, Target string
	Cancel         context.CancelFunc

	mu      sync.Mutex
	outcome *convert.Outcome
	proof   *convert.Proof
}

// Finish keeps what the run made.
func (c *Conversion) Finish(o *convert.Outcome) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.outcome = o
}

// Outcome is what the run made, nil until it has ended.
func (c *Conversion) Outcome() *convert.Outcome {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outcome
}

func (c *Conversion) Prove(p *convert.Proof) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proof = p
}

// Proof is the last one, nil where there is none.
func (c *Conversion) Proof() *convert.Proof {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.proof
}

// HoldConversion keeps a conversion, and lets go of the oldest that has ended where there are too many.
func (s *Session) HoldConversion(c *Conversion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.conversions) >= maxConversions {
		if i := slices.IndexFunc(s.conversions, func(c *Conversion) bool { return c.Outcome() != nil }); i >= 0 {
			s.conversions = slices.Delete(s.conversions, i, i+1)
		}
	}
	s.conversions = append(s.conversions, c)
}

// Conversion finds one still held.
func (s *Session) Conversion(id string) (*Conversion, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.conversions, func(c *Conversion) bool { return c.ID == id })
	if i < 0 {
		return nil, false
	}
	return s.conversions[i], true
}

// DropConversion lets go of one that made nothing.
func (s *Session) DropConversion(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conversions = slices.DeleteFunc(s.conversions, func(c *Conversion) bool { return c.ID == id })
}

// endConversions cancels and lets go of a closed connection's conversions. The session's lock is held.
func (s *Session) endConversions(conn string) {
	s.conversions = slices.DeleteFunc(s.conversions, func(c *Conversion) bool {
		if c.Source != conn && c.Target != conn {
			return false
		}
		c.Cancel()
		return true
	})
}
