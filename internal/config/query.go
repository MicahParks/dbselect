package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// SavedQuery is a query a customer saved from the SQL editor.
type SavedQuery struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Connection names the saved connection the query belongs to; empty offers it on every connection.
	Connection string `json:"connection,omitempty"`
	// Across is a query across connections, which names them in its SQL: it is offered where one is written alone.
	Across bool   `json:"across,omitempty"`
	SQL    string `json:"sql"`
}

func (q SavedQuery) validate(connections []Connection) error {
	switch {
	case strings.TrimSpace(q.Name) == "":
		return errors.New("name is required")
	case strings.ContainsFunc(q.Name, unicode.IsControl):
		return errors.New("name cannot hold a control character")
	case q.Connection != "" && !slices.ContainsFunc(connections, func(conn Connection) bool { return conn.Name == q.Connection }):
		return fmt.Errorf("connection %q is not a saved connection", q.Connection)
	case q.Across && q.Connection != "":
		return errors.New("a query across connections belongs to none: across and connection cannot both be set")
	case strings.TrimSpace(q.SQL) == "":
		return errors.New("sql is required")
	}
	return nil
}

func validateSavedQueries(queries []SavedQuery, connections []Connection) error {
	seen := make(map[string]int, len(queries))
	for i, q := range queries {
		if q.ID == "" {
			return fmt.Errorf("savedQueries[%d]: id is required", i)
		}
		if first, ok := seen[q.ID]; ok {
			return fmt.Errorf("savedQueries[%d]: id %q is already used by savedQueries[%d]", i, q.ID, first)
		}
		seen[q.ID] = i
		if err := q.validate(connections); err != nil {
			return fmt.Errorf("savedQueries[%d] %q: %w", i, q.Name, err)
		}
	}
	return nil
}
