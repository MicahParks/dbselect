package bakfile

import (
	"math"
	"strconv"
)

// The bits of a shape's second byte that say what it has. A point and a line of two points each alone have no lists of
// figures and shapes.
const (
	shapeHasZ  = 0x01
	shapeHasM  = 0x02
	shapeValid = 0x04
	shapePoint = 0x08
	shapeLine  = 0x10
	// shapeWide is a GEOGRAPHY larger than half the globe.
	shapeWide = 0x20
)

// The kinds of shape, as OpenGIS numbers them.
const (
	shapeKindPoint      = 1
	shapeKindLine       = 2
	shapeKindPolygon    = 3
	shapeKindPoints     = 4
	shapeKindLines      = 5
	shapeKindPolygons   = 6
	shapeKindCollection = 7
	shapeKindArcs       = 8
	shapeKindCompound   = 9
	shapeKindCurved     = 10
	shapeKindGlobe      = 11
)

var shapeNames = [...]string{
	"", "POINT", "LINESTRING", "POLYGON", "MULTIPOINT", "MULTILINESTRING", "MULTIPOLYGON", "GEOMETRYCOLLECTION", "CIRCULARSTRING", "COMPOUNDCURVE",
	"CURVEPOLYGON", "FULLGLOBE",
}

// The kinds of a figure: in the first version of the form what it is of its polygon, and in the second what it is made of.
const (
	figureInner    = 0
	figureStroke   = 1
	figureOuter    = 2
	figurePoint    = 0
	figureStraight = 1
	figureArc      = 2
	figureCompound = 3
)

// The kinds of a segment of a figure made of straight lines and arcs, the first of each run of them apart.
const (
	segmentLine      = 0
	segmentArc       = 1
	segmentFirstLine = 2
	segmentFirstArc  = 3
)

// shapesDeep is how many collections may be in one another.
const shapesDeep = 256

// shapeWriter writes a GEOMETRY or a GEOGRAPHY as well-known text.
type shapeWriter struct {
	out []byte
	// turned is a GEOGRAPHY, which holds a point's latitude before its longitude, and is written the other way.
	turned bool
	// exact is how the server finds a number's digits.
	exact                                     bool
	version                                   byte
	points, zs, ms, figures, shapes, segments []byte
	pointCount, figureCount, shapeCount       int
	// shape, figure, point, and segment are the next of each to be written.
	shape, figure, point, segment int
}

// appendShape writes a shape as the server's ToString does, and is false for bytes that it is not sure of: of a later
// version, or whose parts do not add up.
func appendShape(out, b []byte, geography, exact bool) (_ []byte, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	if len(b) < 6 || b[4] != 1 && b[4] != 2 {
		return out, false
	}
	flags := b[5]
	w := &shapeWriter{out: out, turned: geography, exact: exact, version: b[4]}
	if flags>>6 != 0 || flags&shapeWide != 0 && (w.version < 2 || !geography) {
		return out, false
	}
	b = b[6:]
	// take is the next n parts of size bytes, no more than there are bytes for.
	take := func(n, size int) []byte {
		if n < 0 || n > len(b)/size {
			panic(errShape)
		}
		part := b[:n*size]
		b = b[n*size:]
		return part
	}
	count := func() int { return int(i32(take(1, 4), 0)) }
	coordinates := func(n int) {
		w.pointCount, w.points = n, take(n, 16)
		if flags&shapeHasZ != 0 {
			w.zs = take(n, 8)
		}
		if flags&shapeHasM != 0 {
			w.ms = take(n, 8)
		}
	}
	switch flags & (shapePoint | shapeLine) {
	case shapePoint:
		coordinates(1)
		w.out = append(w.out, "POINT ("...)
		w.coordinate()
		w.out = append(w.out, ')')
	case shapeLine:
		coordinates(2)
		w.out = append(w.out, "LINESTRING ("...)
		w.coordinate()
		w.out = append(w.out, ", "...)
		w.coordinate()
		w.out = append(w.out, ')')
	case 0:
		coordinates(count())
		w.figureCount = count()
		w.figures = take(w.figureCount, 5)
		w.shapeCount = count()
		w.shapes = take(w.shapeCount, 9)
		if w.version == 2 && len(b) > 0 {
			w.segments = take(count(), 1)
		}
		if w.shapeCount == 0 || i32(w.shapes, 0) != -1 {
			return out, false
		}
		w.write(0, true)
	default:
		return out, false
	}
	whole := len(b) == 0 && w.point == w.pointCount && w.figure == w.figureCount && w.shape == w.shapeCount && w.segment == len(w.segments)
	if !whole {
		return out, false
	}
	return w.out, true
}

var errShape = damaged("a shape's parts do not add up")

func (w *shapeWriter) must(ok bool) {
	if !ok {
		panic(errShape)
	}
}

func (w *shapeWriter) text(s string) { w.out = append(w.out, s...) }

func (w *shapeWriter) number(b []byte, at int) {
	v := math.Float64frombits(u64(b, 8*at))
	w.must(!math.IsNaN(v) && !math.IsInf(v, 0))
	w.out = appendRoundTrip(w.out, v, w.exact)
}

// coordinate writes the next point's numbers.
func (w *shapeWriter) coordinate() {
	at := w.point
	w.must(at < w.pointCount && len(w.out) < valueMost)
	w.point++
	first, second := 2*at, 2*at+1
	if w.turned {
		first, second = second, first
	}
	w.number(w.points, first)
	w.text(" ")
	w.number(w.points, second)
	there := func(b []byte) bool { return b != nil && !math.IsNaN(math.Float64frombits(u64(b, 8*at))) }
	z, m := there(w.zs), there(w.ms)
	if z {
		w.text(" ")
		w.number(w.zs, at)
	} else if m {
		w.text(" NULL")
	}
	if m {
		w.text(" ")
		w.number(w.ms, at)
	}
}

// coordinates writes points up to one, in parentheses.
func (w *shapeWriter) coordinates(until int) {
	w.text("(")
	for first := true; w.point < until; first = false {
		if !first {
			w.text(", ")
		}
		w.coordinate()
	}
	w.text(")")
}

// parts writes what a shape is made of, in parentheses.
func (w *shapeWriter) parts(more func() bool, each func()) {
	w.text("(")
	for first := true; more(); first = false {
		if !first {
			w.text(", ")
		}
		each()
	}
	w.text(")")
}

// write writes the next shape and those in it, with its name where named.
func (w *shapeWriter) write(depth int, named bool) {
	at := w.shape
	w.must(at < w.shapeCount && depth < shapesDeep)
	w.shape++
	from, kind := int(i32(w.shapes, 9*at+4)), w.shapes[9*at+8]
	w.must(kind >= shapeKindPoint && kind <= shapeKindGlobe)
	if kind == shapeKindGlobe {
		w.must(w.turned && w.version == 2 && depth == 0 && from == -1)
		w.text("FULLGLOBE")
		return
	}
	if named {
		w.text(shapeNames[kind])
		w.text(" ")
	}
	if from == -1 {
		w.must(!w.within(at))
		w.text("EMPTY")
		return
	}
	w.must(from == w.figure)
	switch kind {
	case shapeKindPoints, shapeKindLines, shapeKindPolygons, shapeKindCollection:
		w.must(w.within(at))
		w.parts(func() bool { return w.within(at) }, func() {
			w.must(kind == shapeKindCollection || w.shapes[9*w.shape+8] == kind-shapeKindPoints+shapeKindPoint)
			w.write(depth+1, kind == shapeKindCollection)
		})
		return
	}
	w.must(!w.within(at))
	until := w.figureCount
	for next := w.shape; next < w.shapeCount; next++ {
		if of := int(i32(w.shapes, 9*next+4)); of != -1 {
			until = of
			break
		}
	}
	w.must(until > w.figure && until <= w.figureCount)
	if kind == shapeKindPolygon || kind == shapeKindCurved {
		first := true
		w.parts(func() bool { return w.figure < until }, func() {
			w.ring(kind, first)
			first = false
		})
		return
	}
	w.must(until == w.figure+1)
	held, end := w.nextFigure()
	switch kind {
	case shapeKindPoint:
		w.must(end == w.point+1 && held == figureStroke)
		w.coordinates(end)
	case shapeKindLine:
		w.must(end >= w.point+2 && held == figureStraight)
		w.coordinates(end)
	case shapeKindArcs:
		w.must(w.version == 2 && held == figureArc && arcs(end-w.point))
		w.coordinates(end)
	case shapeKindCompound:
		w.must(w.version == 2)
		w.curve(held, end, true)
	}
}

// within is a next shape that is in the one at a place.
func (w *shapeWriter) within(at int) bool {
	if w.shape >= w.shapeCount {
		return false
	}
	of := int(i32(w.shapes, 9*w.shape))
	w.must(of >= 0 && of < w.shape)
	return of == at
}

// arcs is a number of points that arcs can have.
func arcs(points int) bool { return points >= 3 && points%2 == 1 }

// nextFigure is the next figure's kind, and the point after its last.
func (w *shapeWriter) nextFigure() (kind byte, end int) {
	at := w.figure
	w.must(int(i32(w.figures, 5*at+1)) == w.point)
	w.figure++
	end = w.pointCount
	if w.figure < w.figureCount {
		end = int(i32(w.figures, 5*w.figure+1))
	}
	w.must(end > w.point && end <= w.pointCount)
	return w.figures[5*at], end
}

func (w *shapeWriter) ring(of byte, first bool) {
	kind, end := w.nextFigure()
	if w.version == 1 {
		w.must(of == shapeKindPolygon && (kind == figureOuter || kind == figureInner && !first))
		w.coordinates(end)
		return
	}
	if of == shapeKindPolygon {
		w.must(kind == figureStraight)
		w.coordinates(end)
		return
	}
	w.curve(kind, end, false)
}

// curve writes a figure of straight lines, of arcs, or of both, which alone is always written by its parts.
func (w *shapeWriter) curve(kind byte, end int, alone bool) {
	switch {
	case kind == figureStraight && !alone:
		w.must(end >= w.point+2)
		w.coordinates(end)
	case kind == figureArc && !alone:
		w.must(arcs(end - w.point))
		w.text("CIRCULARSTRING ")
		w.coordinates(end)
	case kind == figureCompound:
		if !alone {
			w.text("COMPOUNDCURVE ")
		}
		w.compound(end)
	default:
		panic(errShape)
	}
}

// compound writes a figure's runs of straight lines and of arcs. Each begins at the point where the one before it ends.
func (w *shapeWriter) compound(end int) {
	begun := w.point
	w.parts(func() bool { return w.point < end }, func() {
		if w.point > begun {
			w.point--
		}
		w.must(w.segment < len(w.segments))
		kind := w.segments[w.segment]
		w.must(kind == segmentFirstLine || kind == segmentFirstArc)
		same, each := byte(segmentLine), 1
		if kind == segmentFirstArc {
			same, each = segmentArc, 2
			w.text("CIRCULARSTRING ")
		}
		points := 1 + each
		for w.segment++; w.segment < len(w.segments) && w.segments[w.segment] == same && w.point+points < end; w.segment++ {
			points += each
		}
		w.must(w.point+points <= end)
		w.coordinates(w.point + points)
	})
}

// AppendOwn writes a value of SQL Server's own HIERARCHYID, GEOMETRY, or GEOGRAPHY, as base names it, in the words of the
// server's ToString: /1/2.5/, POINT (1 2). It is false for bytes that it is not sure of, and for any other type. exact is
// how SQL Server 2025 and later find a number's digits, by [Database.ExactDigits].
func AppendOwn(out []byte, base string, b []byte, exact bool) ([]byte, bool) {
	written, ok := out, false
	switch base {
	case "hierarchyid":
		written, ok = appendHierarchy(out, b)
	case "geometry", "geography":
		written, ok = appendShape(out, b, base == "geography", exact)
	}
	if !ok {
		return out, false
	}
	return written, true
}

// AppendSRID writes the number of the system that a shape's coordinates are of.
func AppendSRID(out, b []byte) []byte { return strconv.AppendInt(out, int64(i32(b, 0)), 10) }

// ExactDigits is whether the server that wrote the database finds a number's digits exactly, for AppendOwn.
func (d *Database) ExactDigits() bool { return d.version > versionWithout2025 }

// versionWithout2025 is the version of a database of SQL Server 2022.
const versionWithout2025 = 957

// Own is whether a type is one that AppendOwn writes.
func Own(base string) bool { return base == "hierarchyid" || base == "geometry" || base == "geography" }
