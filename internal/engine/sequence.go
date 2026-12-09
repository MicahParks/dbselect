package engine

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// SequenceWords are how an engine spells what ALTER SEQUENCE sets to its default.
type SequenceWords struct {
	// NoMin, NoMax, NoCache, and NoCycle are whole clauses: NO MINVALUE, NOMAXVALUE, CACHE 1, NOCYCLE.
	NoMin, NoMax, NoCache, NoCycle string
	// Restart begins the clause that sets the next value: RESTART WITH, or Oracle's RESTART START WITH.
	Restart string
}

// SequenceWordsSQL are the standard's, which SQL Server spells: NO MINVALUE, NO MAXVALUE, NO CACHE, NO CYCLE.
var SequenceWordsSQL = SequenceWords{
	NoMin:   "NO MINVALUE",
	NoMax:   "NO MAXVALUE",
	NoCache: "NO CACHE",
	NoCycle: "NO CYCLE",
	Restart: "RESTART WITH",
}

var integer = regexp.MustCompile(`^[+-]?[0-9]+$`)

// wholeNumber is a sequence's setting as a statement splices it: a decimal integer, as typed.
func wholeNumber(label, value string) (string, error) {
	value = strings.TrimSpace(value)
	if !integer.MatchString(value) {
		return "", fmt.Errorf("a sequence's %s is a whole number: %q", label, value)
	}
	return value, nil
}

// SequenceClauses are what ALTER SEQUENCE sets for a change, in the order the change's fields are declared. A
// number is a decimal integer, spliced as typed.
func SequenceClauses(c *dbselectv1.SequenceChange, w SequenceWords) ([]string, error) {
	var clauses []string
	if c.HasIncrement() {
		n, err := wholeNumber("increment", c.GetIncrement())
		if err != nil {
			return nil, err
		}
		if strings.TrimLeft(n, "+-0") == "" {
			return nil, errors.New("a sequence's increment cannot be zero")
		}
		clauses = append(clauses, "INCREMENT BY "+n)
	}
	bound := func(label, value, keyword, none string) error {
		if strings.TrimSpace(value) == "" {
			clauses = append(clauses, none)
			return nil
		}
		n, err := wholeNumber(label, value)
		if err != nil {
			return err
		}
		clauses = append(clauses, keyword+" "+n)
		return nil
	}
	if c.HasMinValue() {
		if err := bound("minimum", c.GetMinValue(), "MINVALUE", w.NoMin); err != nil {
			return nil, err
		}
	}
	if c.HasMaxValue() {
		if err := bound("maximum", c.GetMaxValue(), "MAXVALUE", w.NoMax); err != nil {
			return nil, err
		}
	}
	if c.HasCache() {
		cache := strings.TrimSpace(c.GetCache())
		if cache == "1" {
			cache = ""
		}
		if err := bound("cache", cache, "CACHE", w.NoCache); err != nil {
			return nil, err
		}
	}
	if c.HasCycle() {
		if c.GetCycle() {
			clauses = append(clauses, "CYCLE")
		} else {
			clauses = append(clauses, w.NoCycle)
		}
	}
	if c.HasRestartWith() {
		n, err := wholeNumber("next value", c.GetRestartWith())
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, w.Restart+" "+n)
	}
	if len(clauses) == 0 {
		return nil, errors.New("nothing to change")
	}
	return clauses, nil
}

// CreateSequence is a CREATE SEQUENCE of s's settings in w's words, AS its type where typed: each number a
// decimal integer spliced as typed, the type as typed, an empty start the engine's default, an empty bound or
// cache its default, and a cache of default, as SQL Server reads one, the server's own size.
func CreateSequence(rel string, s *dbselectv1.SequenceDetails, w SequenceWords, typed bool) (Statement, error) {
	clauses := []string{"CREATE SEQUENCE " + rel}
	if dataType := strings.TrimSpace(s.GetDataType()); typed && dataType != "" {
		clauses = append(clauses, "AS "+dataType)
	}
	if start := strings.TrimSpace(s.GetStartValue()); start != "" {
		n, err := wholeNumber("start", start)
		if err != nil {
			return Statement{}, err
		}
		clauses = append(clauses, "START WITH "+n)
	}
	if increment := strings.TrimSpace(s.GetIncrement()); increment != "" {
		n, err := wholeNumber("increment", increment)
		if err != nil {
			return Statement{}, err
		}
		clauses = append(clauses, "INCREMENT BY "+n)
	}
	for _, bound := range []struct{ label, value, keyword, none string }{
		{"minimum", s.GetMinValue(), "MINVALUE", w.NoMin},
		{"maximum", s.GetMaxValue(), "MAXVALUE", w.NoMax},
	} {
		if strings.TrimSpace(bound.value) == "" {
			clauses = append(clauses, bound.none)
			continue
		}
		n, err := wholeNumber(bound.label, bound.value)
		if err != nil {
			return Statement{}, err
		}
		clauses = append(clauses, bound.keyword+" "+n)
	}
	if s.GetCycle() {
		clauses = append(clauses, "CYCLE")
	} else {
		clauses = append(clauses, w.NoCycle)
	}
	switch cache := cacheOf(s); cache {
	case "":
		clauses = append(clauses, w.NoCache)
	case "default":
		clauses = append(clauses, "CACHE")
	default:
		n, err := wholeNumber("cache", cache)
		if err != nil {
			return Statement{}, err
		}
		clauses = append(clauses, "CACHE "+n)
	}
	return DDL(strings.Join(clauses, " ")), nil
}
