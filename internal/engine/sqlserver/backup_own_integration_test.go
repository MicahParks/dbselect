//go:build integration

package sqlserver

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MicahParks/dbselect/internal/bakfile"
)

// shapesGiven are shapes of every kind, with what each may lack, and every form of one that SQL Server stores.
var shapesGiven = []string{
	"POINT (1 2)", "POINT (1 2 3)", "POINT (1 2 3 4)", "POINT (1 2 NULL 4)", "POINT EMPTY", "LINESTRING (0 0, 1 1)", "LINESTRING (0 0 1, 1 1)", "LINESTRING (0 0 1 2, 1 1 3 4)",
	"LINESTRING (0 0, 1 1, 2 2)", "LINESTRING (0 0 5, 1 1, 2 2 NULL 7)", "LINESTRING EMPTY", "LINESTRING (1 1, 1 1)", "LINESTRING (0 0, 10 10, 10 0, 0 10)",
	"POLYGON EMPTY", "POLYGON ((0 0, 10 0, 10 10, 0 10, 0 0))", "POLYGON ((0 0, 10 0, 10 10, 0 10, 0 0), (1 1, 1 2, 2 2, 2 1, 1 1), (5 5, 5 6, 6 6, 6 5, 5 5))",
	"MULTIPOINT EMPTY", "MULTIPOINT ((1 1), (2 2))", "MULTIPOINT ((1 1), EMPTY)", "MULTIPOINT ((1 1 3), (2 2))", "MULTILINESTRING EMPTY",
	"MULTILINESTRING ((0 0, 1 1), (2 2, 3 3, 4 5))", "MULTILINESTRING (EMPTY, (0 0, 1 1))", "MULTIPOLYGON EMPTY", "MULTIPOLYGON (EMPTY, ((0 0, 1 0, 1 1, 0 0)), EMPTY)",
	"MULTIPOLYGON (((0 0, 1 0, 1 1, 0 0)), ((5 5, 9 5, 9 9, 5 9, 5 5), (6 6, 6 7, 7 7, 6 6)))", "GEOMETRYCOLLECTION EMPTY",
	"GEOMETRYCOLLECTION (POINT (1 2), LINESTRING (0 0, 1 1), GEOMETRYCOLLECTION (POINT EMPTY, POLYGON ((0 0, 1 0, 1 1, 0 0)), GEOMETRYCOLLECTION EMPTY), MULTIPOINT ((1 1)), POINT (3 3))",
	"GEOMETRYCOLLECTION (GEOMETRYCOLLECTION (GEOMETRYCOLLECTION (POINT (1 1))))", "CIRCULARSTRING EMPTY", "CIRCULARSTRING (0 0, 1 1, 2 0)", "CIRCULARSTRING (0 0 1 2, 1 1 1 3, 2 0 1, 3 -1 1 5, 4 0 1)", "CIRCULARSTRING (0 0, 1 1, 2 0, 3 -1, 4 0)",
	"COMPOUNDCURVE EMPTY", "COMPOUNDCURVE ((0 0, 1 1))", "COMPOUNDCURVE (CIRCULARSTRING (0 0, 1 1, 2 0), (2 0, 3 0, 4 0))", "COMPOUNDCURVE (CIRCULARSTRING (0 0, 1 1, 2 0), CIRCULARSTRING (2 0, 3 1, 4 0))",
	"COMPOUNDCURVE ((0 0, 1 1), CIRCULARSTRING (1 1, 2 2, 3 1), (3 1, 4 1, 5 5), (5 5, 6 6))", "COMPOUNDCURVE (CIRCULARSTRING (0 0, 1 1, 2 0, 3 1, 4 0))", "CURVEPOLYGON EMPTY",
	"CURVEPOLYGON ((0 0, 10 0, 10 10, 0 0))", "CURVEPOLYGON (CIRCULARSTRING (0 0, 1 1, 2 0, 1 -1, 0 0))", "CURVEPOLYGON ((0 0, 10 0, 10 10, 0 0), CIRCULARSTRING (5 3, 6 4, 7 3, 6 2, 5 3))",
	"CURVEPOLYGON (COMPOUNDCURVE (CIRCULARSTRING (0 0, 1 1, 2 0), (2 0, 0 0)), COMPOUNDCURVE ((1 0.1, 1 0.2), (1 0.2, 1.1 0.2), (1.1 0.2, 1 0.1)))",
	"GEOMETRYCOLLECTION (CIRCULARSTRING (0 0, 1 1, 2 0), POINT (1 1), COMPOUNDCURVE ((0 0, 1 1), CIRCULARSTRING (1 1, 2 2, 3 1)), CURVEPOLYGON (CIRCULARSTRING (0 0, 1 1, 2 0, 1 -1, 0 0)), LINESTRING (0 0, 1 1, 2 2))",
	"GEOMETRYCOLLECTION (POLYGON ((0 0, 10 0, 10 10, 0 0), (5 1, 6 1, 6 2, 5 1)), CIRCULARSTRING (0 0, 1 1, 2 0), MULTIPOINT ((1 1), (2 2)), MULTIPOLYGON (((0 0, 1 0, 1 1, 0 0)), EMPTY))",
}

// damagedEach is how many damaged copies of each shape are tried.
const damagedEach = 30

// numberGiven is a number of one of the ways a coordinate comes: whole, of a few digits, or of any bits.
func numberGiven(r *rand.Rand, within float64) float64 {
	switch r.IntN(6) {
	case 0:
		return float64(r.IntN(int(2*within))) - within
	case 1:
		return math.Round((r.Float64()*2-1)*within*1e6) / 1e6
	case 2:
		if within < 100 {
			return (r.Float64()*2 - 1) * within * math.Pow(10, -float64(r.IntN(20)))
		}
		for {
			if v := math.Float64frombits(r.Uint64()); !math.IsNaN(v) && !math.IsInf(v, 0) && v != 0 {
				return v
			}
		}
	case 3:
		return float64(float32((r.Float64()*2 - 1) * within))
	default:
		return (r.Float64()*2 - 1) * within
	}
}

// pathGiven is a path of a hierarchy, its numbers mostly where one form of them ends and the next begins.
func pathGiven(r *rand.Rand) string {
	edges := []int64{0, 4, 8, 16, 80, 1104, 5200, 4294972496, 281479271683150, -1, -8, -72, -4168, -4294971464, -281479271682120}
	out := "/"
	for range r.IntN(12) {
		for range r.IntN(3) {
			out += strconv.FormatInt(numberIn(r, edges), 10) + "."
		}
		out += strconv.FormatInt(numberIn(r, edges), 10) + "/"
	}
	return out
}

func numberIn(r *rand.Rand, edges []int64) int64 {
	least, most := edges[len(edges)-1], edges[8]
	v := edges[r.IntN(len(edges))] + r.Int64N(5) - 2
	if r.IntN(4) == 0 {
		v = r.Int64N(1<<(1+r.IntN(47))) - r.Int64N(1<<(1+r.IntN(47)))
	}
	return min(max(v, least), most)
}

// TestBackupOwn holds the text that a HIERARCHYID, a GEOMETRY, and a GEOGRAPHY of a backup is shown as to the server's.
func TestBackupOwn(t *testing.T) {
	eachServer(t, func(t *testing.T, year, url string) {
		db, err := sql.Open("sqlserver", url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		seed := rand.Uint64()
		t.Logf("seed %d", seed)
		r := rand.New(rand.NewPCG(seed, 1))
		// same asks the server for a value of each text, and for that value's text, and takes the bytes to it.
		same := func(t *testing.T, base, parse string, texts []string, sure bool) {
			t.Helper()
			refused := 0
			for len(texts) > 0 {
				few := texts[:min(len(texts), 200)]
				texts = texts[len(few):]
				rows, err := db.QueryContext(t.Context(), fmt.Sprintf(`SELECT j.value, CAST(v.v AS VARBINARY(MAX)), v.v.ToString() FROM OPENJSON(@p1) WITH (value NVARCHAR(MAX) '$') j CROSS APPLY (SELECT %s AS v) v`, parse), jsonOf(t, few))
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for rows.Next() {
					var given string
					var held []byte
					var want sql.NullString
					if err := rows.Scan(&given, &held, &want); err != nil {
						t.Fatal(err)
					}
					n++
					got, ok := bakfile.AppendOwn(nil, base, held, year == "2025")
					if !ok && !sure {
						refused++
						continue
					}
					if !ok || string(got) != want.String {
						t.Errorf("%s %.300s, held as %.400X, is\n%.600s (%v), and not\n%.600s", base, given, held, got, ok, want.String)
					}
				}
				if err := rows.Err(); err != nil {
					t.Fatalf("%.200s: %v", few[max(n-1, 0)], err)
				}
				_ = rows.Close()
			}
			if refused > 0 {
				t.Logf("%d are not read for certain", refused)
			}
		}
		t.Run("hierarchyid", func(t *testing.T) {
			paths := []string{"/"}
			for range 20000 {
				paths = append(paths, pathGiven(r))
			}
			same(t, "hierarchyid", "CAST(j.value AS HIERARCHYID)", paths, true)
		})
		t.Run("geometry", func(t *testing.T) {
			same(t, "geometry", "geometry::STGeomFromText(j.value, 3857)", shapesGiven, true)
		})
		// one is a shape that an expression makes, or nothing where the server has none of it.
		one := func(t *testing.T, base, expression string, args ...any) (held []byte, want string, ok bool) {
			t.Helper()
			query := "SELECT CAST(v.v AS VARBINARY(MAX)), v.v.ToString() FROM (SELECT " + expression + " AS v) v"
			if err := db.QueryRowContext(t.Context(), query, args...).Scan(&held, &want); err != nil {
				return nil, err.Error(), false
			}
			got, ok := bakfile.AppendOwn(nil, base, held, year == "2025")
			if !ok || string(got) != want {
				t.Errorf("%s, held as %.600X, is %.600s, %v, and not %.600s", expression, held, got, ok, want)
			}
			return held, want, true
		}
		t.Run("geography", func(t *testing.T) {
			more := []string{
				"FULLGLOBE", "POLYGON ((0 0, 0 1, 1 1, 1 0, 0 0))", "POLYGON ((0 -80, 90 -80, 180 -80, -90 -80, 0 -80))", "POINT (180 90)", "POINT (-180 -90 4 5)",
				"CIRCULARSTRING (0 0, 1 1, 2 0, 3 -1, 4 0)", "CURVEPOLYGON (CIRCULARSTRING (0 0, 1 -1, 2 0, 1 1, 0 0))", "POLYGON ((0 0, 1 0, 1 1, 0 0))",
			}
			none := 0
			for _, text := range append(more, shapesGiven...) {
				if _, _, ok := one(t, "geography", "geography::STGeomFromText(@p1, 4326)", text); !ok {
					none++
				}
			}
			if none > 5 {
				t.Errorf("the server has no geography of %d shapes", none)
			}
		})
		t.Run("made", func(t *testing.T) {
			for _, of := range [][2]string{
				{"geometry", "geometry::Point(1.1, 2.2, 0)"},
				{"geometry", "geometry::STGeomFromText('POINT (1 2)', 0).STBuffer(3.3)"},
				{"geometry", "geometry::STGeomFromText('POINT (1 2)', 0).BufferWithCurves(3.3)"},
				{"geometry", "geometry::STGeomFromText('LINESTRING (0 0, 5 5, 9 0)', 0).BufferWithCurves(1.7)"},
				{"geometry", "geometry::STGeomFromText('LINESTRING (0 0, 5 5, 9 0)', 0).BufferWithTolerance(1.7, 0.0001, 0)"},
				{"geometry", "geometry::STGeomFromText('POLYGON ((0 0, 10 10, 10 0, 0 10, 0 0))', 0).MakeValid()"},
				{"geometry", "geometry::STGeomFromText('POLYGON ((0 0, 10 0, 10 10, 0 10, 0 0))', 0).STDifference(geometry::STGeomFromText('POINT (5 5)', 0).BufferWithCurves(2))"},
				{"geometry", "geometry::STGeomFromText('POLYGON ((0 0, 10 0, 10 10, 0 10, 0 0))', 0).STUnion(geometry::STGeomFromText('MULTIPOINT ((50 5), (60 6))', 0))"},
				{"geometry", "geometry::STGeomFromText('CIRCULARSTRING (0 0, 1 1, 2 0)', 0).STCurveToLine()"},
				{"geometry", "geometry::STGeomFromText('POINT (1 1)', 0).STIntersection(geometry::STGeomFromText('POINT (2 2)', 0))"},
				{"geography", "geography::Point(47.6, -122.3, 4326)"},
				{"geography", "geography::Point(47.6, -122.3, 4326).STBuffer(1000)"},
				{"geography", "geography::Point(47.6, -122.3, 4326).BufferWithCurves(1000)"},
				{"geography", "geography::Point(47.6, -122.3, 4326).STBuffer(15000000)"},
				{"geography", "geography::Point(47.6, -122.3, 4326).STBuffer(1000).ReorientObject()"},
				{"geography", "geography::STGeomFromText('FULLGLOBE', 4326).STDifference(geography::Point(10, 20, 4326).STBuffer(100000))"},
				{"geography", "geography::STGeomFromText('LINESTRING (0 0, 10 10, 20 0)', 4326).BufferWithCurves(5000)"},
			} {
				if _, why, ok := one(t, of[0], of[1]); !ok {
					t.Errorf("%s: %.300s", of[1], why)
				}
			}
			var b strings.Builder
			for i := range 60000 {
				fmt.Fprintf(&b, ", %d %v", i, r.Float64()*1000)
			}
			if _, why, ok := one(t, "geometry", "geometry::STGeomFromText(@p1, 0)", "LINESTRING (0 0"+b.String()+")"); !ok {
				t.Errorf("a line of 60,000 points: %.300s", why)
			}
		})
		// Bytes that are nearly a shape's. What the server makes a text of is that text here, or is not sure.
		t.Run("damaged", func(t *testing.T) {
			type damaged struct {
				base string
				b    []byte
			}
			var all []damaged
			for _, text := range shapesGiven {
				for _, base := range []string{"geometry", "geography"} {
					var whole []byte
					if err := db.QueryRowContext(t.Context(), "SELECT CAST("+base+"::STGeomFromText(@p1, 4326) AS VARBINARY(MAX))", text).Scan(&whole); err != nil {
						continue
					}
					for range damagedEach {
						b := slices.Clone(whole)
						at := 4 + r.IntN(len(b)-4)
						switch r.IntN(4) {
						case 0:
							b[at] ^= 1 << r.IntN(8)
						case 1:
							b[at] = byte(r.IntN(12))
						case 2:
							b[len(b)-1-r.IntN(min(len(b)-4, 30))] = byte(r.IntN(12))
						case 3:
							b = b[:at]
						}
						if !claimsMore(b) {
							all = append(all, damaged{base, b})
						}
					}
				}
			}
			// Any bytes can be cast to a path.
			for range 10 * damagedEach {
				b := make([]byte, 1+r.IntN(9))
				for i := range b {
					b[i] = byte(r.Uint32())
				}
				all = append(all, damaged{"hierarchyid", b})
			}
			var wrong, same, unsure, refused, more atomic.Int64
			var wg sync.WaitGroup
			next := make(chan damaged)
			for range 8 {
				wg.Go(func() {
					for d := range next {
						got, ok := bakfile.AppendOwn(nil, d.base, d.b, year == "2025")
						var want string
						err := db.QueryRowContext(t.Context(), "SELECT CAST(@p1 AS "+d.base+").ToString()", d.b).Scan(&want)
						switch {
						case err != nil && !ok:
							refused.Add(1)
						case err != nil:
							more.Add(1)
						case !ok:
							unsure.Add(1)
						case string(got) == want:
							same.Add(1)
						default:
							if wrong.Add(1) < 20 {
								t.Errorf("%s %X is %s, and not %s", d.base, d.b, got, want)
							}
						}
					}
				})
			}
			for _, d := range all {
				next <- d
			}
			close(next)
			wg.Wait()
			t.Logf("of %d damaged values, %d are the same, %d wrong, %d not sure here alone, %d refused by both, %d by the server alone", len(all), same.Load(), wrong.Load(), unsure.Load(), refused.Load(), more.Load())
		})
		t.Run("numbers", func(t *testing.T) {
			for base, within := range map[string]float64{"geometry": 1e7, "geography": 89} {
				var texts []string
				for range 100 {
					var b strings.Builder
					b.WriteString("MULTIPOINT (")
					for i := range 1000 {
						if i > 0 {
							b.WriteString(", ")
						}
						b.WriteString("(" + strconv.FormatFloat(numberGiven(r, within), 'g', -1, 64) + " " + strconv.FormatFloat(numberGiven(r, within), 'g', -1, 64) + ")")
					}
					texts = append(texts, b.String()+")")
				}
				for _, text := range texts {
					var held []byte
					var want string
					if err := db.QueryRowContext(t.Context(), "SELECT CAST(v.v AS VARBINARY(MAX)), v.v.ToString() FROM (SELECT "+base+"::STGeomFromText(@p1, 4326) AS v) v", text).Scan(&held, &want); err != nil {
						t.Fatal(err)
					}
					got, ok := bakfile.AppendOwn(nil, base, held, year == "2025")
					if !ok || string(got) != want {
						a, b := strings.Split(string(got), ", "), strings.Split(want, ", ")
						for i := range min(len(a), len(b)) {
							if a[i] != b[i] {
								t.Errorf("%s: %s, and not %s", base, a[i], b[i])
							}
						}
					}
				}
			}
		})
	})
}

// claimsMore is whether a shape counts more points, figures, or shapes than it has bytes. The server takes memory for
// as many as are claimed before it refuses them, and can run out.
func claimsMore(b []byte) bool {
	const z, m, single = 0x01, 0x02, 0x18
	if len(b) < 6 || b[5]&single != 0 {
		return false
	}
	point := 16
	if b[5]&z != 0 {
		point += 8
	}
	if b[5]&m != 0 {
		point += 8
	}
	at := 6
	for _, size := range []int{point, 5, 9, 1} {
		if at+4 > len(b) {
			return false
		}
		n := int(binary.LittleEndian.Uint32(b[at:]))
		if n > len(b) {
			return true
		}
		at += 4 + n*size
	}
	return false
}

func jsonOf(t *testing.T, texts []string) string {
	t.Helper()
	parts := make([]string, len(texts))
	for i, text := range texts {
		parts[i] = strconv.Quote(text)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
