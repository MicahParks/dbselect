package chart

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
)

// dashboardLimit is how many dashboards are kept unsaved. One more drops the oldest, as for charts.
const dashboardLimit = 20

var (
	ErrNoDashboard = errors.New("no such dashboard")
	// errUnsaveDashboard refuses what DeleteDashboard is for.
	errUnsaveDashboard = errors.New("a saved dashboard stays saved: delete it instead")
)

type Dashboard struct {
	config.Dashboard
	// Saved reports a dashboard of the config file or of the folder.
	Saved bool
	// File is the dashboard's file where the folder keeps it, as a Chart's is.
	File *folder.File
}

// On reports a dashboard whose charts run on the saved connection.
func (d Dashboard) On(connection string) bool {
	if d.File != nil {
		return slices.Contains(d.File.Connections, connection)
	}
	return d.Connection == connection
}

func filedDashboard(d folder.Dashboard) Dashboard {
	return Dashboard{Dashboard: d.Dashboard, Saved: true, File: &d.File}
}

// ListDashboards is every dashboard: the unsaved with the newest first, then the saved as the config file orders
// them, then the folder's by path.
func (s *Store) ListDashboards() []Dashboard {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Dashboard, 0, len(s.dashboards))
	for _, d := range slices.Backward(s.dashboards) {
		out = append(out, Dashboard{Dashboard: d})
	}
	for _, d := range s.config.Config().Dashboards {
		out = append(out, Dashboard{Dashboard: d, Saved: true})
	}
	for _, d := range s.folder.List().Dashboards {
		out = append(out, filedDashboard(d))
	}
	return out
}

func (s *Store) GetDashboard(id string) (Dashboard, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getDashboard(id)
}

func (s *Store) getDashboard(id string) (Dashboard, bool) {
	if i := dashboardIndex(s.dashboards, id); i >= 0 {
		return Dashboard{Dashboard: s.dashboards[i]}, true
	}
	saved := s.config.Config().Dashboards
	if i := dashboardIndex(saved, id); i >= 0 {
		return Dashboard{Dashboard: saved[i], Saved: true}, true
	}
	if d, err := s.folder.Dashboard(id); err == nil {
		return filedDashboard(d), true
	}
	return Dashboard{}, false
}

// CreateDashboard keeps a new dashboard under an id of its own: when saved, with the unsaved charts it holds, in the
// folder where place says, else in the config file, and in memory otherwise. A dashboard the rules refuse is
// config.ErrInvalid.
func (s *Store) CreateDashboard(d config.Dashboard, saved bool, place *folder.Place) (Dashboard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if saved && place != nil {
		made, ids, err := s.folder.CreateDashboard(d, s.unsavedOn(d), *place)
		return s.became(made, ids, "", err)
	}
	d.ID = newID()
	d.Created = s.now().UTC().Truncate(time.Second)
	if saved {
		return s.saveDashboard(d)
	}
	if err := s.validateUnsaved(d); err != nil {
		return Dashboard{}, err
	}
	s.dashboards = append(s.dashboards, d)
	if over := len(s.dashboards) - dashboardLimit; over > 0 {
		s.dashboards = slices.Delete(s.dashboards, 0, over)
	}
	return Dashboard{Dashboard: d}, nil
}

// UpdateDashboard replaces the dashboard with d's id, keeping when it was made. An unsaved dashboard becomes saved
// when saved is set, in the folder where place says, and a saved one never goes back; saving moves the unsaved charts
// it holds along. A dashboard of the folder is written over revision.
func (s *Store) UpdateDashboard(d config.Dashboard, saved bool, place *folder.Place, revision string) (Dashboard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.getDashboard(d.ID)
	if !ok {
		return Dashboard{}, ErrNoDashboard
	}
	d.Created = old.Created
	switch {
	case old.Saved && !saved:
		return Dashboard{}, config.Invalid(errUnsaveDashboard)
	case old.File != nil:
		kept, ids, err := s.folder.UpdateDashboard(revision, d, s.unsavedOn(d))
		return s.became(kept, ids, "", err)
	case !old.Saved && saved && place != nil:
		made, ids, err := s.folder.CreateDashboard(d, s.unsavedOn(d), *place)
		return s.became(made, ids, d.ID, err)
	case saved:
		return s.saveDashboard(d)
	}
	if err := s.validateUnsaved(d); err != nil {
		return Dashboard{}, err
	}
	s.dashboards[dashboardIndex(s.dashboards, d.ID)] = d
	return Dashboard{Dashboard: d}, nil
}

// unsavedOn are the unsaved charts a dashboard holds.
func (s *Store) unsavedOn(d config.Dashboard) []config.Chart {
	var out []config.Chart
	for _, t := range d.Tiles {
		if i := index(s.unsaved, t.Chart); i >= 0 {
			out = append(out, s.unsaved[i])
		}
	}
	return out
}

// became is a dashboard the folder now keeps. It lets go of the unsaved one it was, and of the charts that became
// files with it.
func (s *Store) became(d folder.Dashboard, ids map[string]string, was string, err error) (Dashboard, error) {
	if err != nil {
		return Dashboard{}, err
	}
	s.unsaved = slices.DeleteFunc(s.unsaved, func(c config.Chart) bool { return ids[c.ID] != "" })
	s.dashboards = slices.DeleteFunc(s.dashboards, func(u config.Dashboard) bool { return u.ID == was })
	s.renumber(ids)
	return filedDashboard(d), nil
}

// CreateOnDashboard keeps a new unsaved chart and adds it to the end of an unsaved dashboard of its connection,
// in one step.
func (s *Store) CreateOnDashboard(c config.Chart, dashboardID string) (Chart, Dashboard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.getDashboard(dashboardID)
	switch {
	case !ok:
		return Chart{}, Dashboard{}, ErrNoDashboard
	case d.Saved:
		return Chart{}, Dashboard{}, config.Invalid(fmt.Errorf("the dashboard %q is saved, and only its owner adds to it", d.Title))
	case d.Connection != c.Connection:
		return Chart{}, Dashboard{}, config.Invalid(fmt.Errorf("the dashboard %q holds the charts of %q, not %q", d.Title, d.Connection, c.Connection))
	}
	made, err := s.create(c)
	if err != nil {
		return Chart{}, Dashboard{}, err
	}
	// The cap may have dropped a chart of this dashboard: read it again.
	at := dashboardIndex(s.dashboards, dashboardID)
	tiled := s.dashboards[at]
	tiled.Tiles = append(slices.Clone(tiled.Tiles), config.Tile{Chart: made.ID})
	s.dashboards[at] = tiled
	return made, Dashboard{Dashboard: tiled}, nil
}

// DeleteDashboard removes the dashboard, and never its charts. One of the folder is deleted over revision.
func (s *Store) DeleteDashboard(id, revision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := dashboardIndex(s.dashboards, id); i >= 0 {
		s.dashboards = slices.Delete(s.dashboards, i, i+1)
		return nil
	}
	if dashboardIndex(s.config.Config().Dashboards, id) < 0 {
		if _, err := s.folder.Dashboard(id); err != nil {
			return ErrNoDashboard
		}
		return s.folder.DeleteDashboard(id, revision)
	}
	_, err := s.config.Update(func(cfg *config.Config) error {
		cfg.Dashboards = slices.DeleteFunc(cfg.Dashboards, func(d config.Dashboard) bool { return d.ID == id })
		return nil
	})
	return err
}

// validateUnsaved checks a dashboard kept in memory, whose tiles may hold charts saved or not, the folder's for its
// connection among them.
func (s *Store) validateUnsaved(d config.Dashboard) error {
	cfg := s.config.Config()
	charts := slices.Concat(cfg.Charts, s.unsaved)
	for _, c := range s.folder.List().Charts {
		if f := filed(c); f.On(d.Connection) {
			f.Connection = d.Connection
			charts = append(charts, f.Chart)
		}
	}
	return d.Validate(cfg.Connections, charts)
}

// saveDashboard writes d into the config file, in place of a saved dashboard with its id, and the unsaved charts
// it holds with it.
func (s *Store) saveDashboard(d config.Dashboard) (Dashboard, error) {
	var moved []string
	_, err := s.config.Update(func(cfg *config.Config) error {
		moved = nil
		for _, tile := range d.Tiles {
			if i := index(s.unsaved, tile.Chart); i >= 0 && index(cfg.Charts, tile.Chart) < 0 {
				cfg.Charts = append(cfg.Charts, s.unsaved[i])
				moved = append(moved, tile.Chart)
			}
		}
		if i := dashboardIndex(cfg.Dashboards, d.ID); i >= 0 {
			cfg.Dashboards[i] = d
		} else {
			cfg.Dashboards = append(cfg.Dashboards, d)
		}
		return nil
	})
	if err != nil {
		return Dashboard{}, err
	}
	s.unsaved = slices.DeleteFunc(s.unsaved, func(c config.Chart) bool { return slices.Contains(moved, c.ID) })
	s.dashboards = slices.DeleteFunc(s.dashboards, func(u config.Dashboard) bool { return u.ID == d.ID })
	return Dashboard{Dashboard: d, Saved: true}, nil
}

// untile drops a chart gone from the unsaved dashboards' tiles.
func (s *Store) untile(chart string) {
	s.dashboards = untiled(s.dashboards, chart, func(config.Dashboard) bool { return true })
}

// untileMoved drops a chart from the unsaved dashboards of a connection it is no longer of.
func (s *Store) untileMoved(c config.Chart) {
	s.dashboards = untiled(s.dashboards, c.ID, func(d config.Dashboard) bool { return d.Connection != c.Connection })
}

// untiled is dashboards with the chart's tiles dropped from each one which picks, in a slice of its own.
func untiled(dashboards []config.Dashboard, chart string, which func(config.Dashboard) bool) []config.Dashboard {
	out := slices.Clone(dashboards)
	for i, d := range out {
		if which(d) && d.Holds(chart) {
			out[i] = d.Untiled(chart)
		}
	}
	return out
}

func dashboardIndex(dashboards []config.Dashboard, id string) int {
	return slices.IndexFunc(dashboards, func(d config.Dashboard) bool { return d.ID == id })
}
