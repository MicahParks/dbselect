package convert

import (
	"bytes"
	"math"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// limits are what an engine's columns refuse beside what their types say.
type limits struct {
	// depth is how far a KindJSON's arrays and objects may be within each other, 0 where no value comes to it, and pairs
	// one that refuses half of a pair of surrogates.
	depth int
	pairs bool
	// rooted is a KindJSON that holds an object or an array alone.
	rooted bool
	// most is the exponent a KindJSON's numbers are below, 0 for no such limit, and digits how many it keeps of one.
	most, digits int
}

// limit sets what the target refuses of a column's values that its type does not name.
func (p *Plan) limit(c *Column) {
	// MySQL's and MariaDB's JSON are not one type, and MariaDB's moments go on to 2106.
	own := c.holds.Kind == engine.KindJSON || c.holds.Kind == engine.KindInstant
	c.same = c.keep && strings.EqualFold(c.Type, c.Suggested) && (!own || p.oneEngine())
	switch e := p.Target.DB.Info().Engine; {
	case c.holds.Kind == engine.KindJSON:
		switch e {
		case dbselectv1.Engine_ENGINE_MARIADB:
			c.limits = limits{depth: 31, pairs: true}
		case dbselectv1.Engine_ENGINE_MYSQL:
			c.limits = limits{depth: 100, pairs: true, most: 309}
		case dbselectv1.Engine_ENGINE_SQLSERVER:
			c.limits = limits{depth: 128, pairs: true, rooted: true}
		case dbselectv1.Engine_ENGINE_ORACLE:
			c.limits = limits{depth: 1024, most: 126, digits: 38}
		}
	case e == dbselectv1.Engine_ENGINE_POSTGRESQL && c.holds.First == "" && !c.keep:
		// It has no year 0, and writes one before the first another way.
		switch c.holds.Kind {
		case engine.KindDate:
			c.holds.First = "0001-01-01"
		case engine.KindTimestamp, engine.KindInstant:
			c.holds.First = "0001-01-01 00:00:00"
		}
	}
}

// nested is how far a JSON's arrays and objects are within each other.
func nested(v []byte) int {
	depth, most, text := 0, 0, false
	for i := 0; i < len(v); i++ {
		switch b := v[i]; {
		case text && b == '\\':
			i++
		case b == '"':
			text = !text
		case text:
		case b == '[', b == '{':
			depth++
			most = max(most, depth)
		case b == ']', b == '}':
			depth--
		}
	}
	return most
}

// number holds a JSON's number to what the column keeps of one.
func (l limits) number(n string) Issue {
	if l.most == 0 && l.digits == 0 {
		return IssueNone
	}
	significant, exponent := magnitude([]byte(n))
	switch {
	case l.most > 0 && exponent > l.most:
		return IssueRange
	case l.most == 309:
		if f, err := strconv.ParseFloat(n, 64); err != nil || math.IsInf(f, 0) {
			return IssueRange
		}
	case l.digits > 0 && significant > l.digits:
		return IssueRound
	}
	return IssueNone
}

// magnitude is how many digits a number has from its first to its last that is no zero, and how many it has before
// its point: below zero for the zeros that come first after it. A zero has neither.
func magnitude(n []byte) (significant, exponent int) {
	n = bytes.TrimLeft(n, "+-")
	if e := bytes.IndexAny(n, "eE"); e >= 0 {
		exponent, _ = strconv.Atoi(string(n[e+1:]))
		n = n[:e]
	}
	whole, fraction, _ := bytes.Cut(n, []byte("."))
	all := append(append(make([]byte, 0, len(whole)+len(fraction)), whole...), fraction...)
	trimmed := bytes.TrimLeft(all, "0")
	if len(trimmed) == 0 {
		return 0, 0
	}
	exponent += len(whole) - (len(all) - len(trimmed))
	return len(bytes.TrimRight(trimmed, "0")), exponent
}
