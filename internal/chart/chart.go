// Package chart holds every chart and dashboard: the ones a customer saved, which live in the config file, and the
// ones not saved, which live here in memory until the server stops.
package chart

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
)

// unsavedLimit is how many charts are kept unsaved. One more drops the oldest: an AI client makes them freely.
const unsavedLimit = 50

var (
	ErrNotFound = errors.New("no such chart")
	// errUnsave refuses what Delete is for.
	errUnsave = errors.New("a saved chart stays saved: delete it instead")
)

type Chart struct {
	config.Chart
	// Saved reports a chart of the config file.
	Saved bool
}

type Store struct {
	config *config.Store
	now    func() time.Time

	// mu also orders a save against the config: a chart is never in both places.
	mu sync.Mutex
	// unsaved holds the oldest first.
	unsaved []config.Chart
	// dashboards holds the unsaved dashboards, the oldest first.
	dashboards []config.Dashboard
}

func New(cfg *config.Store) *Store {
	return &Store{config: cfg, now: time.Now}
}

// List is every chart: the unsaved with the newest first, then the saved as the file orders them.
func (s *Store) List() []Chart {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Chart, 0, len(s.unsaved))
	for _, c := range slices.Backward(s.unsaved) {
		out = append(out, Chart{Chart: c})
	}
	for _, c := range s.config.Config().Charts {
		out = append(out, Chart{Chart: c, Saved: true})
	}
	return out
}

func (s *Store) Get(id string) (Chart, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(id)
}

func (s *Store) get(id string) (Chart, bool) {
	if i := index(s.unsaved, id); i >= 0 {
		return Chart{Chart: s.unsaved[i]}, true
	}
	saved := s.config.Config().Charts
	if i := index(saved, id); i >= 0 {
		return Chart{Chart: saved[i], Saved: true}, true
	}
	return Chart{}, false
}

// Create keeps a new chart under an id of its own: in the config file when saved, in memory otherwise. A chart
// the rules refuse is config.ErrInvalid.
func (s *Store) Create(c config.Chart, saved bool) (Chart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if saved {
		c.ID = newID()
		c.Created = s.now().UTC().Truncate(time.Second)
		return s.save(c)
	}
	return s.create(c)
}

// create keeps a new unsaved chart. One past the cap drops the oldest, and its tiles with it.
func (s *Store) create(c config.Chart) (Chart, error) {
	c.ID = newID()
	c.Created = s.now().UTC().Truncate(time.Second)
	if err := c.Validate(s.config.Config().Connections); err != nil {
		return Chart{}, err
	}
	s.unsaved = append(s.unsaved, c)
	if over := len(s.unsaved) - unsavedLimit; over > 0 {
		for _, dropped := range s.unsaved[:over] {
			s.untile(dropped.ID)
		}
		s.unsaved = slices.Delete(s.unsaved, 0, over)
	}
	return Chart{Chart: c}, nil
}

// Update replaces the chart with c's id, keeping when it was made. An unsaved chart becomes saved when saved is
// set; a saved one never goes back.
func (s *Store) Update(c config.Chart, saved bool) (Chart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.get(c.ID)
	if !ok {
		return Chart{}, ErrNotFound
	}
	c.Created = old.Created
	switch {
	case old.Saved && !saved:
		return Chart{}, config.Invalid(errUnsave)
	case saved:
		kept, err := s.save(c)
		if err == nil {
			s.unsaved = slices.DeleteFunc(s.unsaved, func(u config.Chart) bool { return u.ID == c.ID })
		}
		return kept, err
	}
	if err := c.Validate(s.config.Config().Connections); err != nil {
		return Chart{}, err
	}
	s.unsaved[index(s.unsaved, c.ID)] = c
	s.untileMoved(c)
	return Chart{Chart: c}, nil
}

// save writes c into the config file, in place of a saved chart with its id. A dashboard of another connection
// lets go of it.
func (s *Store) save(c config.Chart) (Chart, error) {
	_, err := s.config.Update(func(cfg *config.Config) error {
		if i := index(cfg.Charts, c.ID); i >= 0 {
			cfg.Charts[i] = c
		} else {
			cfg.Charts = append(cfg.Charts, c)
		}
		cfg.Dashboards = untiled(cfg.Dashboards, c.ID, func(d config.Dashboard) bool { return d.Connection != c.Connection })
		return nil
	})
	if err == nil {
		s.untileMoved(c)
	}
	return Chart{Chart: c, Saved: true}, err
}

// Delete removes the chart, and its tiles from every dashboard in the same save.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := index(s.unsaved, id); i >= 0 {
		s.unsaved = slices.Delete(s.unsaved, i, i+1)
		s.untile(id)
		return nil
	}
	if index(s.config.Config().Charts, id) < 0 {
		return ErrNotFound
	}
	_, err := s.config.Update(func(cfg *config.Config) error {
		cfg.Charts = slices.DeleteFunc(cfg.Charts, func(c config.Chart) bool { return c.ID == id })
		cfg.Dashboards = untiled(cfg.Dashboards, id, func(config.Dashboard) bool { return true })
		return nil
	})
	if err == nil {
		s.untile(id)
	}
	return err
}

// Renamed moves the unsaved charts and dashboards of a saved connection to its new name. The config's own follow
// in the save that renames it.
func (s *Store) Renamed(from, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.unsaved {
		if s.unsaved[i].Connection == from {
			s.unsaved[i].Connection = to
		}
	}
	for i := range s.dashboards {
		if s.dashboards[i].Connection == from {
			s.dashboards[i].Connection = to
		}
	}
}

// Dropped forgets the unsaved charts and dashboards of a saved connection that was deleted.
func (s *Store) Dropped(connection string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unsaved = slices.DeleteFunc(s.unsaved, func(c config.Chart) bool { return c.Connection == connection })
	s.dashboards = slices.DeleteFunc(s.dashboards, func(d config.Dashboard) bool { return d.Connection == connection })
}

func index(charts []config.Chart, id string) int {
	return slices.IndexFunc(charts, func(c config.Chart) bool { return c.ID == id })
}

func newID() string {
	buf := make([]byte, 8)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}
