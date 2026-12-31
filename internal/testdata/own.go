package testdata

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"regexp"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// owns write a value of a type that one engine has, by the name DataType.Own or the declared type gives it.
var owns = map[dbselectv1.Engine]map[string]func(buf []byte, d *draws) []byte{
	dbselectv1.Engine_ENGINE_POSTGRESQL: {
		"interval": func(buf []byte, d *draws) []byte {
			buf = strconv.AppendUint(buf, d.below(30), 10)
			return appendClock(append(buf, " days "...), int64(d.below(day)))
		},
		"money": func(buf []byte, d *draws) []byte { return appendScaled(buf, int64(d.below(100_000)), 2, false) },
		"inet": func(buf []byte, d *draws) []byte {
			return strconv.AppendUint(append(buf, "192.0.2."...), 1+d.below(254), 10)
		},
		"cidr": func(buf []byte, d *draws) []byte {
			return append(strconv.AppendUint(append(buf, "198.51.100."...), 16*d.below(16), 10), "/28"...)
		},
		"macaddr":  func(buf []byte, d *draws) []byte { return hexed(append(buf, "02:00:5e:00:53"...), d, 1) },
		"macaddr8": func(buf []byte, d *draws) []byte { return hexed(append(buf, "02:00:5e:ff:fe:00:53"...), d, 1) },
		"point":    func(buf []byte, d *draws) []byte { return pointed(buf, d) },
		"line": func(buf []byte, d *draws) []byte {
			return append(strconv.AppendUint(append(buf, "{1,-1,"...), d.below(100), 10), '}')
		},
		"lseg": func(buf []byte, d *draws) []byte {
			return append(pointed(append(pointed(append(buf, '['), d), ','), d), ']')
		},
		"box": func(buf []byte, d *draws) []byte { return pointed(append(append(buf, "(200,200)"...), ','), d) },
		"path": func(buf []byte, d *draws) []byte {
			return append(pointed(append(pointed(append(buf, '['), d), ','), d), ']')
		},
		"polygon": func(buf []byte, d *draws) []byte {
			return append(pointed(append(append(buf, "((0,0),(0,200)"...), ','), d), ')')
		},
		"circle": func(buf []byte, d *draws) []byte {
			return append(strconv.AppendUint(append(pointed(append(buf, '<'), d), ','), 1+d.below(20), 10), '>')
		},
		"tsvector": func(buf []byte, d *draws) []byte {
			return append(append(append(append(append(buf, '\''), pickOf(d, plainWords)...), "':1 '"...), pickOf(d, plainWords)...), "':2"...)
		},
		"tsquery": func(buf []byte, d *draws) []byte {
			return append(append(append(buf, '\''), pickOf(d, plainWords)...), '\'')
		},
		"xml":         xmled,
		"bit varying": func(buf []byte, d *draws) []byte { return bitted(buf, d, 8) },
		"int4range":   func(buf []byte, d *draws) []byte { return rangedText(buf, d, ',') },
		"int8range":   func(buf []byte, d *draws) []byte { return rangedText(buf, d, ',') },
		"numrange":    func(buf []byte, d *draws) []byte { return rangedText(buf, d, ',') },
		"daterange": func(buf []byte, d *draws) []byte {
			from := rangeDay + int64(d.below(usualDays))
			return append(appendDay(append(appendDay(append(buf, '['), from), ','), from+1+int64(d.below(30))), ')')
		},
		"tsrange":   momentRange,
		"tstzrange": momentRange,
		"time with time zone": func(buf []byte, d *draws) []byte {
			return append(appendClock(buf, int64(d.below(day))), "+00"...)
		},
		"jsonpath": func(buf []byte, d *draws) []byte { return append(append(buf, "$."...), pickOf(d, plainWords)...) },
		"hstore": func(buf []byte, d *draws) []byte {
			return append(append(append(append(append(buf, '"'), pickOf(d, plainWords)...), `"=>"`...), pickOf(d, plainWords)...), '"')
		},
		"ltree": func(buf []byte, d *draws) []byte {
			return append(append(append(buf, pickOf(d, plainWords)...), '.'), pickOf(d, plainWords)...)
		},
	},
	dbselectv1.Engine_ENGINE_SQLSERVER: {
		"xml": xmled,
		"hierarchyid": func(buf []byte, d *draws) []byte {
			return append(strconv.AppendUint(append(buf, '/'), 1+d.below(1000), 10), '/')
		},
		"geography":   func(buf []byte, d *draws) []byte { return welled(buf, d) },
		"geometry":    func(buf []byte, d *draws) []byte { return welled(buf, d) },
		"sql_variant": func(buf []byte, d *draws) []byte { return append(buf, pickOf(d, plainWords)...) },
	},
	dbselectv1.Engine_ENGINE_ORACLE: {
		"INTERVAL DAY TO SECOND": func(buf []byte, d *draws) []byte {
			buf = append(strconv.AppendUint(append(buf, '+'), 10+d.below(20), 10), ' ')
			return append(appendClock(buf, int64(d.below(day))), ".000000"...)
		},
		"INTERVAL YEAR TO MONTH": func(buf []byte, d *draws) []byte {
			buf = append(strconv.AppendUint(append(buf, '+'), 10+d.below(20), 10), '-')
			return append(buf, "0123456789"[d.below(10)])
		},
		"XMLTYPE": xmled,
	},
	dbselectv1.Engine_ENGINE_MYSQL:   mysqlOwns,
	dbselectv1.Engine_ENGINE_MARIADB: mysqlOwns,
}

var mysqlOwns = map[string]func(buf []byte, d *draws) []byte{
	"geometry": pointWKB, "point": pointWKB,
	"inet4": func(buf []byte, d *draws) []byte {
		return strconv.AppendUint(append(buf, "192.0.2."...), 1+d.below(254), 10)
	},
	"inet6": func(buf []byte, d *draws) []byte {
		return strconv.AppendUint(append(buf, "2001:db8::"...), 1+d.below(9999), 16)
	},
	"bit": func(buf []byte, d *draws) []byte { return append(buf, "01"[d.below(2)]) },
}

// rangeDay is where a range of a type of its own begins, 2024-01-01.
const rangeDay = 19723

func hexed(buf []byte, d *draws, n int) []byte {
	for range n {
		buf = hex.AppendEncode(append(buf, ':'), []byte{byte(d.next())})
	}
	return buf
}

func pointed(buf []byte, d *draws) []byte {
	buf = append(strconv.AppendUint(append(buf, '('), d.below(180), 10), ',')
	return append(strconv.AppendUint(buf, d.below(180), 10), ')')
}

func rangedText(buf []byte, d *draws, joint byte) []byte {
	from := d.below(1000)
	buf = append(strconv.AppendUint(append(buf, '['), from, 10), joint)
	return append(strconv.AppendUint(buf, from+1+d.below(100), 10), ')')
}

func momentRange(buf []byte, d *draws) []byte {
	from := rangeDay*day + int64(d.below(usualDays*day))
	buf = append(appendMoment(append(buf, `["`...), from), `","`...)
	return append(appendMoment(buf, from+1+int64(d.below(30*day))), `")`...)
}

func xmled(buf []byte, d *draws) []byte {
	return append(append(append(buf, "<item><name>"...), pickOf(d, plainWords)...), "</name></item>"...)
}

func welled(buf []byte, d *draws) []byte {
	buf = strconv.AppendInt(append(buf, "POINT ("...), int64(d.below(360))-180, 10)
	return append(strconv.AppendInt(append(buf, ' '), int64(d.below(160))-80, 10), ')')
}

func bitted(buf []byte, d *draws, n int) []byte {
	for range n {
		buf = append(buf, "01"[d.below(2)])
	}
	return buf
}

// pointWKB is a point as MySQL stores one, in hexadecimal: its reference system, its byte order, its type, and its two
// numbers.
func pointWKB(buf []byte, d *draws) []byte {
	var raw [25]byte
	raw[4] = 1
	binary.LittleEndian.PutUint32(raw[5:], 1)
	binary.LittleEndian.PutUint64(raw[9:], math.Float64bits(float64(int64(d.below(360))-180)))
	binary.LittleEndian.PutUint64(raw[17:], math.Float64bits(float64(int64(d.below(160))-80)))
	return []byte(string(buf) + strings.ToUpper(hex.EncodeToString(raw[:])))
}

// writes are how a type of its own is read and written as what owns makes of it, where a compare of data keeps its bytes.
var writes = map[dbselectv1.Engine]map[string]struct{ from, to func(string) string }{
	dbselectv1.Engine_ENGINE_SQLSERVER: {
		"hierarchyid": {from: asText, to: func(param string) string { return "hierarchyid::Parse(" + param + ")" }},
		"geography":   {from: asText, to: func(param string) string { return "geography::STGeomFromText(" + param + ", 4326)" }},
		"geometry":    {from: asText, to: func(param string) string { return "geometry::STGeomFromText(" + param + ", 0)" }},
	},
}

func asText(expr string) string { return "(" + expr + ").ToString()" }

var bitsOf = regexp.MustCompile(`(?i)^bit\((\d+)\)$`)

var lengthOf = regexp.MustCompile(`\((\d+)`)

func (c *Column) ownType(stream uint64) (made, *Problem) {
	name := c.data.Type.Own
	write := owns[c.engine][name]
	lower := strings.ToLower(c.declared)
	length := 0
	if m := lengthOf.FindStringSubmatch(lower); m != nil {
		length, _ = strconv.Atoi(m[1])
	}
	switch {
	case strings.HasPrefix(lower, "bit") && c.engine == dbselectv1.Engine_ENGINE_POSTGRESQL && !strings.HasPrefix(lower, "bit varying"):
		write = func(buf []byte, d *draws) []byte { return bitted(buf, d, max(length, 1)) }
	case strings.HasPrefix(lower, "bit varying") && length > 0:
		write = func(buf []byte, d *draws) []byte { return bitted(buf, d, min(length, 8)) }
	case strings.HasPrefix(lower, "vector") && length > 0 && c.engine != dbselectv1.Engine_ENGINE_MYSQL && c.engine != dbselectv1.Engine_ENGINE_MARIADB:
		write = func(buf []byte, d *draws) []byte {
			buf = append(buf, '[')
			for i := range length {
				if i > 0 {
					buf = append(buf, ',')
				}
				buf = appendScaled(buf, int64(d.below(2000))-1000, 3, false)
			}
			return append(buf, ']')
		}
	case strings.HasPrefix(lower, "vector") && length > 0:
		write = func(buf []byte, d *draws) []byte {
			var raw [4]byte
			for range length {
				binary.LittleEndian.PutUint32(raw[:], math.Float32bits(float32(int64(d.below(2000))-1000)/1000))
				buf = append(buf, strings.ToUpper(hex.EncodeToString(raw[:]))...)
			}
			return buf
		}
	case strings.HasSuffix(name, "[]"):
		write = arrays[strings.TrimSuffix(name, "[]")]
	}
	if write == nil {
		p := problem("No generator makes a %s.", c.Type)
		p.Generators = []string{genFixed}
		if c.Nullable {
			p.Generators = append(p.Generators, genNull)
		}
		if c.HasDefault {
			p.Generators = append(p.Generators, genDefault)
		}
		return made{}, p
	}
	return made{source: &written{stream: stream, draw: func(buf []byte, d *draws, _ uint64) []byte { return write(buf, d) }}}, nil
}

func several(one func(buf []byte, d *draws) []byte) func(buf []byte, d *draws) []byte {
	return func(buf []byte, d *draws) []byte {
		buf = append(buf, '{')
		for i := range 1 + d.below(3) {
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = one(buf, d)
		}
		return append(buf, '}')
	}
}

var (
	arrayText = several(func(buf []byte, d *draws) []byte { return append(buf, pickOf(d, plainWords)...) })
	arrayInt  = several(func(buf []byte, d *draws) []byte { return strconv.AppendUint(buf, d.below(1000), 10) })
	arrays    = map[string]func(buf []byte, d *draws) []byte{
		"text": arrayText, "character varying": arrayText, "citext": arrayText, "name": arrayText,
		"integer": arrayInt, "bigint": arrayInt, "smallint": arrayInt, "numeric": arrayInt, "real": arrayInt, "double precision": arrayInt,
		"boolean": several(func(buf []byte, d *draws) []byte { return append(buf, "tf"[d.below(2)]) }),
		"uuid":    several(func(buf []byte, d *draws) []byte { return appendUUID(buf, d.next(), 0) }),
		"date":    several(func(buf []byte, d *draws) []byte { return appendDay(buf, rangeDay+int64(d.below(usualDays))) }),
	}
)
