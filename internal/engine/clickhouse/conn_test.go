package clickhouse

import "testing"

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
