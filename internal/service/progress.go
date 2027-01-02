package service

import (
	"slices"
	"time"
)

const (
	// dataProgress is how often a compare, a sync, a conversion, or a fill says how far it is, and fileProgress how
	// often a file being read or written does.
	dataProgress = 200 * time.Millisecond
	fileProgress = 250 * time.Millisecond
)

// pace holds what says how far a long request is to once in every.
type pace struct {
	every time.Duration
	// last is when it was said, and at what: a table, and a stage of it.
	last time.Time
	at   []int
}

// due reports whether to say it now, and takes it as said. What is at another table or stage is said at once.
func (p *pace) due(at ...int) bool {
	if time.Since(p.last) < p.every && slices.Equal(at, p.at) {
		return false
	}
	p.last, p.at = time.Now(), at
	return true
}
