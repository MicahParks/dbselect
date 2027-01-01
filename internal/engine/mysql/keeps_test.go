package mysql

import (
	"database/sql"
	"testing"
)

func TestKeeps(t *testing.T) {
	number := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	type want int
	const (
		whole want = iota
		// told is cut by an import, and kept as typed by hand.
		told
		cut
		refused
	)
	for name, tt := range map[string]struct {
		kind, declared         string
		scale, seconds, length sql.NullInt64
		values                 map[string]want
	}{
		"int": {kind: "int", declared: "int", scale: number(0), values: map[string]want{
			"1": whole, "-7": whole, "1.0": whole, "1e3": whole, "15e-1": cut, "1.9": cut, "0.4": cut, "x": whole, "": whole,
		}},
		"decimal": {kind: "decimal", declared: "decimal(5,2)", scale: number(2), values: map[string]want{
			"1.23": whole, "1.230": whole, "1.239": cut, "123e-3": cut, "0.001": cut, "99999": whole,
		}},
		"float": {kind: "float", declared: "float", values: map[string]want{"0.1": whole, "16777217": told}},
		"double": {kind: "double", declared: "double", values: map[string]want{
			"0.1": whole, "16777217": whole, "0.12345678901234567": told,
		}},
		"double(5,2)": {kind: "double", declared: "double(5,2)", scale: number(2), values: map[string]want{"1.25": whole, "1.255": cut}},
		"date": {kind: "date", declared: "date", values: map[string]want{
			"2026-01-02": whole, "20260102": whole, "2026-01-02 00:00:00": whole, "2026-01-02T00:00": whole,
			"2026-01-02 10:20:30": cut, "2026-01-02T10:20": cut, "20260102102030": cut, "0000-00-00": whole,
		}},
		"time": {kind: "time", declared: "time", values: map[string]want{
			"10:20:30": whole, "-10:20:30": whole, "10:20:30.0": whole, "10:20:30.5": cut, "2026-01-02 10:20:30": cut,
		}},
		"time(3)": {kind: "time", declared: "time(3)", seconds: number(3), values: map[string]want{"10:20:30.123": whole, "10:20:30.1234": cut}},
		"datetime": {kind: "datetime", declared: "datetime", seconds: number(0), values: map[string]want{
			"2026-01-02 10:20:30": whole, "2026-01-02": whole, "2026.01.02": whole, "2026-01-02 10:20:30.000": whole,
			"2026-01-02 10:20:30.7": cut, "20260102102030.7": cut, "2026-01-02 10:20:30.7+00:00": cut,
		}},
		"timestamp(6)": {kind: "timestamp", declared: "timestamp(6)", seconds: number(6), values: map[string]want{
			"2026-01-02 10:20:30.123456": whole, "2026-01-02 10:20:30.1234567": cut, "2026-01-02 10:20:30.123456+00:00": whole,
		}},
		"varchar": {kind: "varchar", declared: "varchar(3)", length: number(3), values: map[string]want{
			"abc": whole, "äöü": whole, "ab ": whole, "abc ": cut, "äöü ": cut, "abcd": whole,
		}},
		"enum": {kind: "enum", declared: "enum('a','7')", values: map[string]want{"a": whole, "7": whole, "1": refused, "": whole}},
		"json": {kind: "json", declared: "json", values: map[string]want{
			`{"a": 1, "b": [18446744073709551615, -1.5, 1e300]}`: whole, `{"a": 18446744073709551616}`: whole, `[18446744073709551617]`: cut,
			`[1.2345678901234567891]`: cut, `{"a": 1, "a": 2}`: cut, `{"a": {"a": 1}}`: whole, `{"a"`: whole,
		}},
		"set": {kind: "set", declared: "set('a','b')", values: map[string]want{"a,b": whole, "3": refused}},
	} {
		t.Run(name, func(t *testing.T) {
			keep := keeper{declared: tt.declared, scale: tt.scale, seconds: tt.seconds, length: tt.length}.of(tt.kind)
			for value, want := range tt.values {
				loss, err := keep(value)
				got := whole
				switch {
				case err != nil:
					got = refused
				case loss.Why != "":
					got = cut
				case loss.Cut:
					got = told
				}
				if got != want {
					t.Errorf("%q: %d, want %d (%v, %v)", value, got, want, loss, err)
				}
			}
		})
	}
	if keep := (keeper{}).of("blob"); keep != nil {
		t.Error("a column of bytes is checked")
	}
}
