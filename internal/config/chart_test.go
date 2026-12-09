package config

import (
	"strings"
	"testing"
)

func TestChartSpecRules(t *testing.T) {
	right := ChartColumn{Column: "orders", RightAxis: true}
	tests := map[string]struct {
		change  func(s *ChartSpec)
		wantErr string
	}{
		"bars":                   {change: func(*ChartSpec) {}},
		"a radar of two columns": {change: func(s *ChartSpec) { s.Type = ChartRadar }},
		"a radar split by a column": {change: func(s *ChartSpec) {
			s.Type, s.Y, s.Series = ChartRadar, []string{"revenue"}, "region"
		}},
		"a polar area of one column": {change: func(s *ChartSpec) { s.Type, s.Y = ChartPolarArea, []string{"revenue"} }},
		"a polar area of two columns": {
			change:  func(s *ChartSpec) { s.Type = ChartPolarArea },
			wantErr: "a polarArea takes one y column and no series",
		},
		"a bubble":         {change: func(s *ChartSpec) { s.Type, s.Size = ChartBubble, "orders" }},
		"a bubble no size": {change: func(s *ChartSpec) { s.Type = ChartBubble }, wantErr: "a bubble takes size"},
		"a size on bars":   {change: func(s *ChartSpec) { s.Size = "orders" }, wantErr: "size sizes a bubble's points, and a bar has none"},
		"tooltip columns":  {change: func(s *ChartSpec) { s.Tooltip = []string{"region", "notes"} }},
		"a tooltip column twice": {
			change:  func(s *ChartSpec) { s.Tooltip = []string{"region", "region"} },
			wantErr: "tooltip names a column twice",
		},
		"a legend at the bottom":   {change: func(s *ChartSpec) { s.Legend = "bottom" }},
		"a legend that is not one": {change: func(s *ChartSpec) { s.Legend = "middle" }, wantErr: `legend "middle" is not one of`},
		"a mixed chart": {change: func(s *ChartSpec) {
			s.Columns = []ChartColumn{{Column: "orders", Type: ChartLine, RightAxis: true}}
		}},
		"a style of a column not drawn": {
			change:  func(s *ChartSpec) { s.Columns = []ChartColumn{{Column: "region", Type: ChartLine}} },
			wantErr: `columns styles "region", which is not one of y`,
		},
		"a column styled twice": {
			change:  func(s *ChartSpec) { s.Columns = []ChartColumn{right, right} },
			wantErr: `columns styles "orders" twice`,
		},
		"a column drawn as a pie": {
			change:  func(s *ChartSpec) { s.Columns = []ChartColumn{{Column: "orders", Type: ChartPie}} },
			wantErr: `type "pie" is not bar, line, or area`,
		},
		"a mixed sideways chart": {
			change: func(s *ChartSpec) {
				s.Horizontal, s.Columns = true, []ChartColumn{{Column: "orders", Type: ChartLine}}
			},
			wantErr: "this is a sideways bar",
		},
		"a mixed scatter": {
			change: func(s *ChartSpec) {
				s.Type, s.Columns = ChartScatter, []ChartColumn{{Column: "orders", Type: ChartBar}}
			},
			wantErr: "this is a scatter",
		},
		"a right axis on a radar": {
			change:  func(s *ChartSpec) { s.Type, s.Columns = ChartRadar, []ChartColumn{right} },
			wantErr: "a right axis is for",
		},
		"every column on the right": {
			change: func(s *ChartSpec) {
				s.Columns = []ChartColumn{right, {Column: "revenue", RightAxis: true}}
			},
			wantErr: "keep one on the left",
		},
		"a right axis of a scatter": {change: func(s *ChartSpec) { s.Type, s.Columns = ChartScatter, []ChartColumn{right} }},
		"a currency": {change: func(s *ChartSpec) {
			s.Columns = []ChartColumn{{Column: "revenue", Format: &NumberFormat{Style: NumberCurrency, Currency: "USD", Decimals: new(0), Compact: true}}}
		}},
		"a currency in lower case": {
			change: func(s *ChartSpec) {
				s.Columns = []ChartColumn{{Column: "revenue", Format: &NumberFormat{Style: NumberCurrency, Currency: "usd"}}}
			},
			wantErr: `column "revenue": format currency "usd" is not an ISO 4217 code`,
		},
		"a unit per a unit": {change: func(s *ChartSpec) {
			s.Columns = []ChartColumn{{Column: "revenue", Format: &NumberFormat{Style: NumberUnit, Unit: "megabyte-per-second"}}}
		}},
		"a unit that is not one": {
			change: func(s *ChartSpec) {
				s.Columns = []ChartColumn{{Column: "revenue", Format: &NumberFormat{Style: NumberUnit, Unit: "parsec"}}}
			},
			wantErr: `format unit "parsec" is not one of`,
		},
		"a unit without its style": {
			change: func(s *ChartSpec) {
				s.Columns = []ChartColumn{{Column: "revenue", Format: &NumberFormat{Unit: "byte"}}}
			},
			wantErr: "format unit goes with the unit style",
		},
		"too many decimals": {
			change: func(s *ChartSpec) {
				s.Columns = []ChartColumn{{Column: "revenue", Format: &NumberFormat{Decimals: new(21)}}}
			},
			wantErr: "format decimals is 0 to 20",
		},
		"a styled pie": {change: func(s *ChartSpec) {
			s.Type, s.Y = ChartPie, []string{"revenue"}
			s.Columns = []ChartColumn{{Column: "revenue", Format: &NumberFormat{Style: NumberPercent}}}
		}},
		"axes": {change: func(s *ChartSpec) {
			s.Columns = []ChartColumn{right}
			s.XAxis = &ChartAxis{Title: "Month"}
			s.LeftAxis = &ChartAxis{Title: "Revenue", Min: new(0.0), Max: new(100.0)}
			s.RightAxis = &ChartAxis{Log: true}
		}},
		"an x axis of a pie": {
			change:  func(s *ChartSpec) { s.Type, s.Y, s.XAxis = ChartPie, []string{"revenue"}, &ChartAxis{Title: "Month"} },
			wantErr: "xAxis is for",
		},
		"a log axis of labels": {
			change:  func(s *ChartSpec) { s.XAxis = &ChartAxis{Log: true} },
			wantErr: "a title is all a labels axis takes",
		},
		"a log axis of a scatter's x": {change: func(s *ChartSpec) {
			s.Type, s.XAxis = ChartScatter, &ChartAxis{Log: true, Min: new(1.0)}
		}},
		"a radar's spokes": {change: func(s *ChartSpec) { s.Type, s.LeftAxis = ChartRadar, &ChartAxis{Min: new(0.0)} }},
		"a radar's log spokes": {
			change:  func(s *ChartSpec) { s.Type, s.LeftAxis = ChartRadar, &ChartAxis{Log: true} },
			wantErr: "no title or log",
		},
		"a pie's value axis": {
			change: func(s *ChartSpec) {
				s.Type, s.Y, s.LeftAxis = ChartDoughnut, []string{"revenue"}, &ChartAxis{Max: new(1.0)}
			},
			wantErr: "a doughnut has no value axis",
		},
		"a right axis no column is on": {
			change:  func(s *ChartSpec) { s.RightAxis = &ChartAxis{Title: "Orders"} },
			wantErr: "rightAxis sets an axis no column is on",
		},
		"a min above the max": {
			change:  func(s *ChartSpec) { s.LeftAxis = &ChartAxis{Min: new(5.0), Max: new(5.0)} },
			wantErr: "leftAxis: min is not below max",
		},
		"a log axis from zero": {
			change:  func(s *ChartSpec) { s.LeftAxis = &ChartAxis{Log: true, Min: new(0.0)} },
			wantErr: "leftAxis: a log axis has no place for zero or less",
		},
		"a line and a band": {change: func(s *ChartSpec) {
			s.Columns = []ChartColumn{right}
			s.References = []ChartReference{{Label: "Target", Value: 100}, {RightAxis: true, Value: 1, To: new(2.0)}}
		}},
		"a reference on a pie": {
			change: func(s *ChartSpec) {
				s.Type, s.Y, s.References = ChartPie, []string{"revenue"}, []ChartReference{{Value: 1}}
			},
			wantErr: "references are for",
		},
		"a reference on a right axis no column is on": {
			change:  func(s *ChartSpec) { s.References = []ChartReference{{Value: 1, RightAxis: true}} },
			wantErr: "references[0] is on the right axis, which no column is on",
		},
		"a reference below a log axis": {
			change: func(s *ChartSpec) {
				s.LeftAxis, s.References = &ChartAxis{Log: true}, []ChartReference{{Value: 0}}
			},
			wantErr: "references[0]: a log axis has no place for zero or less",
		},
		"smooth lines": {change: func(s *ChartSpec) { s.Type, s.LineShape = ChartLine, "smooth" }},
		"steps of a mixed chart's line": {change: func(s *ChartSpec) {
			s.LineShape, s.Columns = "stepped", []ChartColumn{{Column: "orders", Type: ChartArea}}
		}},
		"a shape of bars": {
			change:  func(s *ChartSpec) { s.LineShape = "smooth" },
			wantErr: "lineShape shapes lines, and a bar draws none",
		},
		"a stepped radar": {
			change:  func(s *ChartSpec) { s.Type, s.LineShape = ChartRadar, "stepped" },
			wantErr: "a radar's lines can be smooth, not stepped",
		},
		"a shape that is not one": {
			change:  func(s *ChartSpec) { s.Type, s.LineShape = ChartLine, "wavy" },
			wantErr: `lineShape "wavy" is not one of`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := ChartSpec{Type: ChartBar, X: "month", Y: []string{"revenue", "orders"}}
			tt.change(&s)
			err := s.validate()
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatal(err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
