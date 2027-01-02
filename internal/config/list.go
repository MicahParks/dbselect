package config

import (
	"fmt"
	"slices"
)

// listed is an entry of one of the config's lists, told from the rest by its id.
type listed interface{ id() string }

func (c Chart) id() string        { return c.ID }
func (d Dashboard) id() string    { return d.ID }
func (q SavedQuery) id() string   { return q.ID }
func (l DatabaseList) id() string { return l.ID }
func (s Snippet) id() string      { return s.ID }

// validateList checks each entry of the list under key, and that each has an id of its own.
func validateList[T listed](key string, list []T, validate func(i int, entry T) error) error {
	seen := make(map[string]int, len(list))
	for i, entry := range list {
		id := entry.id()
		if id == "" {
			return fmt.Errorf("%s[%d]: id is required", key, i)
		}
		if first, ok := seen[id]; ok {
			return fmt.Errorf("%s[%d]: id %q is already used by %s[%d]", key, i, id, key, first)
		}
		seen[id] = i
		if err := validate(i, entry); err != nil {
			return err
		}
	}
	return nil
}

// placeOf is where the entry of an id is, or -1.
func placeOf[T listed](list []T, id string) int {
	return slices.IndexFunc(list, func(saved T) bool { return saved.id() == id })
}

// put is the list with entry in place of the one of its id, or at the end.
func put[T listed](list []T, entry T) []T {
	if at := placeOf(list, entry.id()); at >= 0 {
		list[at] = entry
		return list
	}
	return append(list, entry)
}
