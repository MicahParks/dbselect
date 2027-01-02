package engine

import "strings"

// Lost are values within a document whose type its text does not tell, and what they become as the text is written back.
type Lost struct {
	Values []string
	Become string
}

// JSONLoses is Cell.inexact of a JSON: nothing where it loses nothing.
func JSONLoses(lost ...Lost) string {
	var parts []string
	for _, l := range lost {
		if len(l.Values) > 0 {
			parts = append(parts, and(l.Values)+" become "+l.Become)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "the JSON's " + strings.Join(parts, ", and its ")
}

func and(names []string) string {
	last := len(names) - 1
	if last == 0 {
		return names[0]
	}
	return strings.Join(names[:last], ", ") + " and " + names[last]
}
