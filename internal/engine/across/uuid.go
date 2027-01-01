package across

import (
	"cmp"
	"encoding/hex"
)

// byUUID is the collation of a UUID's text, which passes over the case of its letters, its hyphens, and its braces.
const byUUID = "dbselect_uuid"

// parseUUID reads a UUID's 32 digits, with or without hyphens and braces.
func parseUUID(text []byte) (id [16]byte, ok bool) {
	if len(text) > 2 && text[0] == '{' && text[len(text)-1] == '}' {
		text = text[1 : len(text)-1]
	}
	if len(text) != 32 && len(text) != 36 {
		return id, false
	}
	var hexed [32]byte
	n := 0
	for i, c := range text {
		if len(text) == 36 && (i == 8 || i == 13 || i == 18 || i == 23) {
			if c != '-' {
				return id, false
			}
			continue
		}
		hexed[n] = c
		n++
	}
	_, err := hex.Decode(id[:], hexed[:])
	return id, err == nil
}

func appendUUID(out []byte, id [16]byte) []byte {
	for i, from := range []int{0, 4, 6, 8, 10} {
		if i > 0 {
			out = append(out, '-')
		}
		out = hex.AppendEncode(out, id[from:[]int{4, 6, 8, 10, 16}[i]])
	}
	return out
}

func compareUUIDs(a, b string) int {
	if a == b {
		return 0
	}
	x, okX := parseUUID([]byte(a))
	y, okY := parseUUID([]byte(b))
	switch {
	case okX && okY:
		return cmp.Compare(string(x[:]), string(y[:]))
	case okX:
		return -1
	case okY:
		return 1
	}
	return cmp.Compare(a, b)
}
