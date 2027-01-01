// Package chart holds every chart and dashboard: the ones a customer saved, which live in the config file or in the
// folder, and the ones not saved, which live here in memory until the server stops.
package chart

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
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
	// Saved reports a chart of the config file or of the folder.
	Saved bool
	// File is the chart's file where the folder keeps it: its Connection is then empty, and File says which it is for.
	File *folder.File
}

// On reports a chart that runs on the saved connection.
func (c Chart) On(connection string) bool {
	if c.File != nil {
		return slices.Contains(c.File.Connections, connection)
	}
	return c.Connection == connection
}

// Drawable reports a chart that was read whole. A file with Git's marks, or a broken one, is listed and never run.
func (c Chart) Drawable() bool {
	return c.SQL != ""
}

func filed(c folder.Chart) Chart {
	return Chart{Chart: c.Chart, Saved: true, File: &c.File}
}

type Store struct {
	config *config.Store
	folder *folder.Folder
	now    func() time.Time

	// mu also orders a save against the config: a chart is never in both places.
	mu sync.Mutex
	// unsaved holds the oldest first.
	unsaved []config.Chart
	// dashboards holds the unsaved dashboards, the oldest first.
	dashboards []config.Dashboard
}

func New(cfg *config.Store, files *folder.Folder) *Store {
	return &Store{config: cfg, folder: files, now: time.Now}
}

// List is every chart: the unsaved with the newest first, then the saved as the config file orders them, then the
// folder's by path.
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
	for _, c := range s.folder.List().Charts {
		out = append(out, filed(c))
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
	if c, err := s.folder.Chart(id); err == nil {
		return filed(c), true
	}
	return Chart{}, false
}

// Create keeps a new chart under an id of its own: when saved, in the folder where place says, else in the config
// file, and in memory otherwise. A chart the rules refuse is config.ErrInvalid.
func (s *Store) Create(c config.Chart, saved bool, place *folder.Place) (Chart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if saved && place != nil {
		made, err := s.folder.CreateChart(c, *place)
		return filed(made), err
	}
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

// Update replaces the chart with c's id, keeping when it was made, and who wrote its statement while that is as it was: a
// statement in place of another is by c's author. An unsaved chart becomes saved when saved is set, in the folder where
// place says; a saved one never goes back. A chart of the folder is written over revision.
func (s *Store) Update(c config.Chart, saved bool, place *folder.Place, revision string) (Chart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.get(c.ID)
	if !ok {
		return Chart{}, ErrNotFound
	}
	c.Created = old.Created
	switch {
	case c.SQL == old.SQL && c.Author != config.AuthorAI:
		c.Author = old.Author
	case c.SQL != old.SQL && !old.Saved && old.Author == config.AuthorAI && (saved || c.Author != config.AuthorAI):
		// The client may replace its chart at any time, so the statement sent is one it wrote before, not the customer's.
		return Chart{}, ErrChanged
	}
	switch {
	case old.Saved && !saved:
		return Chart{}, config.Invalid(errUnsave)
	case old.File != nil:
		kept, err := s.folder.UpdateChart(revision, c)
		return filed(kept), err
	case !old.Saved && saved && place != nil:
		made, err := s.folder.CreateChart(c, *place)
		if err != nil {
			return Chart{}, err
		}
		s.unsaved = slices.DeleteFunc(s.unsaved, func(u config.Chart) bool { return u.ID == c.ID })
		s.renumber(map[string]string{c.ID: made.Path})
		return filed(made), nil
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

// Renumbered tells the unsaved dashboards the new ids of charts that became files, by their old.
func (s *Store) Renumbered(ids map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.renumber(ids)
}

func (s *Store) renumber(ids map[string]string) {
	for i, d := range s.dashboards {
		tiles := slices.Clone(d.Tiles)
		for at, t := range tiles {
			if id, ok := ids[t.Chart]; ok {
				tiles[at].Chart = id
			}
		}
		s.dashboards[i].Tiles = tiles
	}
}

// FolderMissing reports a folder that could not be read, whose charts and dashboards the lists then lack.
func (s *Store) FolderMissing() bool {
	return s.folder.List().Status == folder.Missing
}

// Unsaved is how many charts and dashboards are in memory alone.
func (s *Store) Unsaved() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.unsaved) + len(s.dashboards)
}

// Delete removes the chart, and its tiles from every dashboard in the same save. One of the folder is deleted over
// revision.
func (s *Store) Delete(id, revision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := index(s.unsaved, id); i >= 0 {
		s.unsaved = slices.Delete(s.unsaved, i, i+1)
		s.untile(id)
		return nil
	}
	if index(s.config.Config().Charts, id) < 0 {
		if _, err := s.folder.Chart(id); err != nil {
			return ErrNotFound
		}
		err := s.folder.DeleteChart(id, revision)
		if err == nil {
			s.untile(id)
		}
		return err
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
