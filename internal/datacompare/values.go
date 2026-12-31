package datacompare

import "github.com/MicahParks/dbselect/internal/engine"

// Values turns the values of a source's column into a target's, as a compare holds them to each other and a sync
// writes them.
type Values struct{ pair valuePair }

func ValuesOf(src, dst engine.DataType) *Values { return &Values{pair: pairOf(src, dst)} }

// Written is the value the target is given, nil for NULL. One its kind cannot read is given as it is.
func (v *Values) Written(value []byte) []byte { return v.pair.written(value) }

// Kept appends the value to out as the target's column keeps it. rounded is one it keeps less of; ok is false for
// one the column's kind cannot read.
func (v *Values) Kept(out, value []byte) (kept []byte, rounded, ok bool) {
	return v.pair.source.convert(out, value)
}

// Unreadable says why a target's column takes no value of a source's, or nothing where it does. oneEngine is two
// databases of one engine, whose own types are then alike.
func Unreadable(src, dst engine.DataType, oneEngine bool) string {
	return unreadable(src, dst, oneEngine)
}

// CompareNumbers orders two numbers written in plain digits, as Kept writes them.
func CompareNumbers(a, b []byte) int { return compareNumbers(a, b) }
