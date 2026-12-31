package undo

import (
	"slices"
	"sync"
)

// Held are a connection's commits that can be undone, oldest first: at most MaxBytes of old values between them.
type Held struct {
	mu      sync.Mutex
	commits []*Commit
	size    int
	count   int
}

// Hold keeps a commit, and lets go of the oldest where they are too large together. It returns the ids of those.
func (h *Held) Hold(c *Commit) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count++
	c.order = h.count
	h.commits = append(h.commits, c)
	h.size += c.size
	var dropped []string
	for h.size > MaxBytes && len(h.commits) > 1 {
		dropped = append(dropped, h.commits[0].ID)
		h.size -= h.commits[0].size
		h.commits[0] = nil
		h.commits = h.commits[1:]
	}
	return dropped
}

func (h *Held) Find(id string) (*Commit, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.commits, func(c *Commit) bool { return c.ID == id })
	if i < 0 {
		return nil, false
	}
	return h.commits[i], true
}

// Used lets go of the commits whose every row that could be put back now is, and returns their ids.
func (h *Held) Used(backs []Back) []string {
	rows := map[*Commit]int{}
	for _, b := range backs {
		rows[b.Commit]++
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var used []string
	h.commits = slices.DeleteFunc(h.commits, func(c *Commit) bool {
		if n, ok := rows[c]; !ok || n < c.Covered() {
			return false
		}
		h.size -= c.size
		used = append(used, c.ID)
		return true
	})
	return used
}

// Clear lets go of them all.
func (h *Held) Clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.commits, h.size = nil, 0
}
