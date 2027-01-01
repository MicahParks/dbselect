// Package progress tells how much of a long piece of work is done, to whoever asks while it runs.
package progress

import (
	"context"
	"math"
	"sync/atomic"
)

// Share is how much is done of a piece of work, or of a part of one. A nil one is told nothing.
type Share struct {
	of       *Share
	from, to float64

	done   atomic.Uint64
	follow atomic.Pointer[followed]
}

// followed is another's share as a part of this one's.
type followed struct {
	other    *Share
	from, to float64
}

// Part is the share of a part of the work, which takes it from one share to another.
func (s *Share) Part(from, to float64) *Share {
	if s == nil {
		return nil
	}
	return &Share{of: s, from: from, to: to}
}

// Set says that done of total is done.
func (s *Share) Set(done, total int64) {
	if s != nil && total > 0 {
		s.set(min(1, float64(done)/float64(total)))
	}
}

func (s *Share) set(share float64) {
	for s.of != nil {
		share = s.from + share*(s.to-s.from)
		s = s.of
	}
	s.done.Store(math.Float64bits(share))
}

// Follow makes other's share this one's from here on, as when another's work is waited for.
func (s *Share) Follow(other *Share) {
	if s == nil || other == nil || s == other {
		return
	}
	from, to := 0.0, 1.0
	for s.of != nil {
		from, to = s.from+from*(s.to-s.from), s.from+to*(s.to-s.from)
		s = s.of
	}
	s.follow.Store(&followed{other: other, from: from, to: to})
}

// Done is the share done, from 0 to 1.
func (s *Share) Done() float64 {
	if s == nil {
		return 0
	}
	if other := s.follow.Load(); other != nil {
		return other.from + other.other.Done()*(other.to-other.from)
	}
	return math.Float64frombits(s.done.Load())
}

type key struct{}

// With gives the work done under a context a share to tell.
func With(ctx context.Context, s *Share) context.Context { return context.WithValue(ctx, key{}, s) }

// Of is the share a context's work tells, nil where nobody asks.
func Of(ctx context.Context) *Share {
	s, _ := ctx.Value(key{}).(*Share)
	return s
}
