package clickhouse

import (
	"maps"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func TestMergeOf(t *testing.T) {
	tests := map[string]struct {
		typeName string
		want     string
		ok       bool
	}{
		"a function":            {typeName: "AggregateFunction(sum, UInt64)", want: "sumMerge", ok: true},
		"a parametric function": {typeName: "AggregateFunction(quantiles(0.5, 0.9), Float64)", want: "quantilesMerge(0.5, 0.9)", ok: true},
		"a versioned state":     {typeName: "AggregateFunction(1, sumMap, Array(UInt8), Array(UInt64))", want: "sumMapMerge", ok: true},
		"another type":          {typeName: "Tuple()"},
		"a simple function":     {typeName: "SimpleAggregateFunction(sum, UInt64)"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got, ok := mergeOf(tt.typeName); got != tt.want || ok != tt.ok {
				t.Errorf("mergeOf(%q) = %q, %v", tt.typeName, got, ok)
			}
		})
	}
}

func TestSettings(t *testing.T) {
	const cancel = "cancel_http_readonly_queries_on_client_close"
	tests := map[string]struct {
		login    login
		http     bool
		readOnly bool
		want     clickhouse.Settings
	}{
		"any setting":               {login: login{flattened: true}, want: clickhouse.Settings{flattened: 1}},
		"before 25.6":               {want: clickhouse.Settings{}},
		"read-only":                 {readOnly: true, want: clickhouse.Settings{"readonly": readOnlyLevel}},
		"over HTTP":                 {http: true, want: clickhouse.Settings{cancel: 1}},
		"readonly 1 changes none":   {login: login{readOnly: 1, flattened: true}, http: true, readOnly: true, want: clickhouse.Settings{}},
		"readonly 2 keeps readonly": {login: login{readOnly: 2, flattened: true}, http: true, readOnly: true, want: clickhouse.Settings{cancel: 1, flattened: 1}},
		"readonly 2 natively":       {login: login{readOnly: 2}, readOnly: true, want: clickhouse.Settings{}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c := newConnector(nil, tc.http, tc.readOnly)
			c.login.Store(&tc.login)
			got := (&conn{connector: c}).settings(t.Context())
			if !maps.Equal(got, tc.want) {
				t.Errorf("settings = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAtLeast(t *testing.T) {
	tests := map[string]struct {
		version string
		want    bool
	}{
		"the same":       {"25.6.1.1", true},
		"a later minor":  {"25.10.2.1", true},
		"a later major":  {"26.3.1.1", true},
		"an earlier one": {"25.5.9.1", false},
		"an old major":   {"24.12.1.1", false},
		"not a version":  {"x", false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := atLeast(tc.version, 25, 6); got != tc.want {
				t.Errorf("atLeast(%q) = %t", tc.version, got)
			}
		})
	}
}
