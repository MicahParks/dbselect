package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// DatabaseList is a named list of the databases a run on many runs on.
type DatabaseList struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Databases are in the order of their rows.
	Databases []ListedDatabase `json:"databases"`
}

// ListedDatabase is one database of a list.
type ListedDatabase struct {
	// Connection names a saved connection. One that is no longer saved is no error: the list keeps it, so a run
	// says which database it is without.
	Connection string `json:"connection"`
	// Database is another database of the connection's server; empty is the connection's own.
	Database string `json:"database,omitempty"`
}

func (l DatabaseList) validate() error {
	switch {
	case strings.TrimSpace(l.Name) == "":
		return errors.New("name is required")
	case strings.ContainsFunc(l.Name, unicode.IsControl):
		return errors.New("name cannot hold a control character")
	case len(l.Databases) == 0:
		return errors.New("databases is required")
	}
	seen := make(map[ListedDatabase]int, len(l.Databases))
	for i, d := range l.Databases {
		if d.Connection == "" {
			return fmt.Errorf("databases[%d]: connection is required", i)
		}
		if first, ok := seen[d]; ok {
			return fmt.Errorf("databases[%d] is already databases[%d]", i, first)
		}
		seen[d] = i
	}
	return nil
}

func validateDatabaseLists(lists []DatabaseList) error {
	seen := make(map[string]int, len(lists))
	for i, l := range lists {
		if l.ID == "" {
			return fmt.Errorf("databaseLists[%d]: id is required", i)
		}
		if first, ok := seen[l.ID]; ok {
			return fmt.Errorf("databaseLists[%d]: id %q is already used by databaseLists[%d]", i, l.ID, first)
		}
		seen[l.ID] = i
		if err := l.validate(); err != nil {
			return fmt.Errorf("databaseLists[%d] %q: %w", i, l.Name, err)
		}
	}
	return nil
}

// onlyOn is the list with the databases whose connection has, and whether any is left.
func (l DatabaseList) onlyOn(has func(connection string) bool) (DatabaseList, bool) {
	l.Databases = slices.DeleteFunc(slices.Clone(l.Databases), func(d ListedDatabase) bool { return !has(d.Connection) })
	return l, len(l.Databases) > 0
}

// RenameListed gives a renamed connection its new name in every list. A list that has a database under both names
// keeps the first.
func (c *Config) RenameListed(from, to string) {
	if from == to {
		return
	}
	for i := range c.DatabaseLists {
		l := &c.DatabaseLists[i]
		renamed := make([]ListedDatabase, 0, len(l.Databases))
		for _, d := range l.Databases {
			if d.Connection == from {
				d.Connection = to
			}
			if !slices.Contains(renamed, d) {
				renamed = append(renamed, d)
			}
		}
		l.Databases = renamed
	}
}
