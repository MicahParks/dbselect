package engine

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// ExtraArguments appends a dump's or a restore's extra arguments to args, split as a shell splits words and run
// with no shell.
func ExtraArguments(args []string, line string) ([]string, error) {
	words, err := sshtunnel.SplitWords(line)
	if err != nil {
		return nil, fmt.Errorf("extra arguments: %w", err)
	}
	return append(args, words...), nil
}

// On reports a switch turned on, by its DumpSwitch id.
func On(switches []string, id string) bool {
	return slices.Contains(switches, id)
}

// MajorVersion is a version's first number: 18 of "18.4 (Debian 18.4-1.pgdg13+1)", 0 where it has none.
func MajorVersion(version string) int {
	fields := strings.FieldsFunc(version, func(r rune) bool { return r < '0' || r > '9' })
	if len(fields) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(fields[0])
	return n
}
