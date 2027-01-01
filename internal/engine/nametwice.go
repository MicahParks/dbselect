package engine

import (
	"bytes"
	"encoding/json"
)

// NameTwice reports valid JSON in which an object holds a name more than once.
func NameTwice(v []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(v))
	decoder.UseNumber()
	// names are those of each object that is open, nil for a list, and due is a name next in the innermost.
	var names []map[string]bool
	due := false
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		switch t := token.(type) {
		case json.Delim:
			switch t {
			case '{':
				names, due = append(names, map[string]bool{}), true
				continue
			case '[':
				names, due = append(names, nil), false
				continue
			}
			names = names[:len(names)-1]
		case string:
			if due {
				open := names[len(names)-1]
				if open[t] {
					return true
				}
				open[t], due = true, false
				continue
			}
		}
		// A value is over, so an object that holds it goes on with a name.
		due = len(names) > 0 && names[len(names)-1] != nil
	}
}
