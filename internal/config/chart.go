package config

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Chart is one saved chart: a statement on a saved connection, and how its result is drawn.
type Chart struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Connection names the saved connection the statement runs on.
	Connection string `json:"connection"`
	// SQL is one statement, run as a read-only query.
	SQL string `json:"sql"`
	ChartSpec
	Created time.Time `json:"created,omitzero"`
	// Author is who wrote the statement, whether an AI client or not, and left out where that is not known.
	Author Author `json:"byAI,omitzero"`
}

// ChartSpec is how a chart's result is drawn. It names the result's columns, never their positions. The order of its
// fields is the order of a chart file's keys, so a new one goes at the end.
type ChartSpec struct {
	// Type is one of ChartTypes.
	Type string `json:"type"`
	// X names the result column that labels each row, and Y the number columns drawn, a dataset each.
	X string   `json:"x"`
	Y []string `json:"y"`
	// Series, with one Y, splits the rows into a dataset for each of this column's values.
	Series     string `json:"series,omitempty"`
	Stacked    bool   `json:"stacked,omitempty"`
	Horizontal bool   `json:"horizontal,omitempty"`
	// Size is a bubble chart's number column that sets each point's area.
	Size string `json:"size,omitempty"`
	// Columns style Y columns, one entry each at most.
	Columns []ChartColumn `json:"columns,omitempty"`
	// Tooltip names more columns a point's tooltip shows.
	Tooltip    []string         `json:"tooltip,omitempty"`
	XAxis      *ChartAxis       `json:"xAxis,omitempty"`
	LeftAxis   *ChartAxis       `json:"leftAxis,omitempty"`
	RightAxis  *ChartAxis       `json:"rightAxis,omitempty"`
	References []ChartReference `json:"references,omitempty"`
	// Legend is one of LegendPositions; empty draws one above a chart of two datasets or more, and above a pie.
	Legend string `json:"legend,omitempty"`
	// LineShape is one of LineShapes; empty is straight.
	LineShape string `json:"lineShape,omitempty"`
}

// ChartColumn is how one Y column is drawn where it differs from the chart.
type ChartColumn struct {
	Column string `json:"column"`
	// Type is bar, line, or area, on a bar, line, or area chart.
	Type      string        `json:"type,omitempty"`
	RightAxis bool          `json:"rightAxis,omitempty"`
	Format    *NumberFormat `json:"format,omitempty"`
}

// NumberFormat is how a column's numbers are written: ECMA-402's, in the browser.
type NumberFormat struct {
	// Style is one of NumberStyles; empty is a plain number.
	Style    string `json:"style,omitempty"`
	Currency string `json:"currency,omitempty"`
	Unit     string `json:"unit,omitempty"`
	Decimals *int   `json:"decimals,omitempty"`
	Compact  bool   `json:"compact,omitempty"`
}

type ChartAxis struct {
	Title string   `json:"title,omitempty"`
	Min   *float64 `json:"min,omitempty"`
	Max   *float64 `json:"max,omitempty"`
	Log   bool     `json:"log,omitempty"`
}

// ChartReference is a line across a value axis, or with To a band.
type ChartReference struct {
	Label     string   `json:"label,omitempty"`
	RightAxis bool     `json:"rightAxis,omitempty"`
	Value     float64  `json:"value"`
	To        *float64 `json:"to,omitempty"`
}

// The values of a chart's type key.
const (
	ChartBar       = "bar"
	ChartLine      = "line"
	ChartArea      = "area"
	ChartScatter   = "scatter"
	ChartPie       = "pie"
	ChartDoughnut  = "doughnut"
	ChartRadar     = "radar"
	ChartPolarArea = "polarArea"
	ChartBubble    = "bubble"
)

var ChartTypes = []string{ChartBar, ChartLine, ChartArea, ChartScatter, ChartPie, ChartDoughnut, ChartRadar, ChartPolarArea, ChartBubble}

// LegendPositions are the values of a chart's legend key.
var LegendPositions = []string{"top", "bottom", "left", "right", "none"}

// LineShapes are the values of a chart's lineShape key.
var LineShapes = []string{"smooth", "stepped"}

// The values of a number format's style key.
const (
	NumberCurrency = "currency"
	NumberPercent  = "percent"
	NumberUnit     = "unit"
)

var NumberStyles = []string{NumberCurrency, NumberPercent, NumberUnit}

// units are ECMA-402's sanctioned units, every one a browser formats. Two may be joined by -per-.
var units = []string{
	"acre", "bit", "byte", "celsius", "centimeter", "day", "degree", "fahrenheit", "fluid-ounce", "foot", "gallon",
	"gigabit", "gigabyte", "gram", "hectare", "hour", "inch", "kilobit", "kilobyte", "kilogram", "kilometer", "liter",
	"megabit", "megabyte", "meter", "microsecond", "mile", "mile-scandinavian", "milliliter", "millimeter",
	"millisecond", "minute", "month", "nanosecond", "ounce", "percent", "petabyte", "pound", "second", "stone",
	"terabit", "terabyte", "week", "yard", "year",
}

// Validate checks a chart against the saved connections it may name, wherever the chart is kept. A chart it
// refuses is ErrInvalid.
func (c Chart) Validate(connections []Connection) error {
	return Invalid(c.validate(connections))
}

func (c Chart) validate(connections []Connection) error {
	switch {
	case strings.TrimSpace(c.Title) == "":
		return errors.New("title is required")
	case !slices.ContainsFunc(connections, func(conn Connection) bool { return conn.Name == c.Connection }):
		return fmt.Errorf("connection %q is not a saved connection", c.Connection)
	case strings.TrimSpace(c.SQL) == "":
		return errors.New("sql is required")
	}
	return c.ChartSpec.Validate()
}

func (s ChartSpec) round() bool {
	return s.Type == ChartPie || s.Type == ChartDoughnut || s.Type == ChartPolarArea
}

// cartesian reports a chart drawn on an x and a y axis.
func (s ChartSpec) cartesian() bool {
	return slices.Contains([]string{ChartBar, ChartLine, ChartArea, ChartScatter, ChartBubble}, s.Type)
}

// numberX reports a chart whose x is a number column.
func (s ChartSpec) numberX() bool {
	return s.Type == ChartScatter || s.Type == ChartBubble
}

// rightColumns are the Y columns measured on the right axis.
func (s ChartSpec) rightColumns() []string {
	var right []string
	for _, col := range s.Columns {
		if col.RightAxis {
			right = append(right, col.Column)
		}
	}
	return right
}

// Validate checks how a chart is drawn, wherever the chart is kept.
func (s ChartSpec) Validate() error {
	switch {
	case !slices.Contains(ChartTypes, s.Type):
		return fmt.Errorf("type %q is not one of %v", s.Type, ChartTypes)
	case s.X == "":
		return errors.New("x is required: the column that labels each row")
	case len(s.Y) == 0 || slices.Contains(s.Y, ""):
		return errors.New("y needs at least one column")
	case !distinct(s.Y):
		return errors.New("y names a column twice")
	case s.Series != "" && len(s.Y) != 1:
		return errors.New("series splits one y column, and y names more")
	case s.round() && (len(s.Y) != 1 || s.Series != ""):
		return fmt.Errorf("a %s takes one y column and no series", s.Type)
	case s.Type == ChartBubble && s.Size == "":
		return errors.New("a bubble takes size: the number column that sets each point's area")
	case s.Type != ChartBubble && s.Size != "":
		return fmt.Errorf("size sizes a bubble's points, and a %s has none", s.Type)
	case slices.Contains(s.Tooltip, "") || !distinct(s.Tooltip):
		return errors.New("tooltip names a column twice, or an empty one")
	case !slices.Contains(append([]string{""}, LegendPositions...), s.Legend):
		return fmt.Errorf("legend %q is not one of %v", s.Legend, LegendPositions)
	}
	if err := s.validateColumns(); err != nil {
		return err
	}
	if err := s.validateAxes(); err != nil {
		return err
	}
	if err := s.validateReferences(); err != nil {
		return err
	}
	return s.validateLineShape()
}

func (s ChartSpec) validateColumns() error {
	mixable := (s.Type == ChartBar || s.Type == ChartLine || s.Type == ChartArea) && !s.Horizontal
	styled := make([]string, 0, len(s.Columns))
	for _, col := range s.Columns {
		switch {
		case !slices.Contains(s.Y, col.Column):
			return fmt.Errorf("columns styles %q, which is not one of y", col.Column)
		case slices.Contains(styled, col.Column):
			return fmt.Errorf("columns styles %q twice", col.Column)
		case col.Type != "" && !slices.Contains([]string{ChartBar, ChartLine, ChartArea}, col.Type):
			return fmt.Errorf("column %q: type %q is not bar, line, or area", col.Column, col.Type)
		case col.Type != "" && !mixable:
			return fmt.Errorf("column %q: a type of its own mixes a bar, line, or area chart that is not sideways, and this is a %s", col.Column, s.describe())
		case col.RightAxis && (!s.cartesian() || s.Horizontal):
			return fmt.Errorf("column %q: a right axis is for a bar, line, area, scatter, or bubble chart that is not sideways", col.Column)
		}
		styled = append(styled, col.Column)
		if err := col.Format.validate(); err != nil {
			return fmt.Errorf("column %q: %w", col.Column, err)
		}
	}
	if right := s.rightColumns(); len(right) > 0 && len(right) == len(s.Y) {
		return errors.New("every y column is on the right axis: keep one on the left")
	}
	return nil
}

func (s ChartSpec) describe() string {
	if s.Horizontal && s.Type == ChartBar {
		return "sideways bar"
	}
	return s.Type
}

func (s ChartSpec) validateAxes() error {
	switch {
	case s.XAxis != nil && !s.cartesian():
		return fmt.Errorf("xAxis is for a bar, line, area, scatter, or bubble chart, and this is a %s", s.Type)
	case s.XAxis != nil && !s.numberX() && (s.XAxis.Min != nil || s.XAxis.Max != nil || s.XAxis.Log):
		return errors.New("xAxis: min, max, and log are for the number x of a scatter or a bubble; a title is all a labels axis takes")
	case s.LeftAxis != nil && !s.cartesian() && s.Type != ChartRadar && s.Type != ChartPolarArea:
		return fmt.Errorf("a %s has no value axis", s.Type)
	case s.LeftAxis != nil && !s.cartesian() && (s.LeftAxis.Title != "" || s.LeftAxis.Log):
		return fmt.Errorf("leftAxis: a %s's spokes take a min and a max, no title or log", s.Type)
	case s.RightAxis != nil && len(s.rightColumns()) == 0:
		return errors.New("rightAxis sets an axis no column is on: style a column with rightAxis")
	}
	if err := s.XAxis.validate(); err != nil {
		return fmt.Errorf("xAxis: %w", err)
	}
	if err := s.LeftAxis.validate(); err != nil {
		return fmt.Errorf("leftAxis: %w", err)
	}
	if err := s.RightAxis.validate(); err != nil {
		return fmt.Errorf("rightAxis: %w", err)
	}
	return nil
}

func (a *ChartAxis) validate() error {
	switch {
	case a == nil:
	case a.Min != nil && !finite(*a.Min), a.Max != nil && !finite(*a.Max):
		return errors.New("min and max are finite numbers")
	case a.Min != nil && a.Max != nil && *a.Min >= *a.Max:
		return errors.New("min is not below max")
	case a.Log && (a.Min != nil && *a.Min <= 0 || a.Max != nil && *a.Max <= 0):
		return errors.New("a log axis has no place for zero or less")
	}
	return nil
}

func (s ChartSpec) validateReferences() error {
	for i, ref := range s.References {
		axis := s.LeftAxis
		if ref.RightAxis {
			axis = s.RightAxis
		}
		switch {
		case !s.cartesian():
			return fmt.Errorf("references are for a bar, line, area, scatter, or bubble chart, and this is a %s", s.Type)
		case ref.RightAxis && len(s.rightColumns()) == 0:
			return fmt.Errorf("references[%d] is on the right axis, which no column is on", i)
		case !finite(ref.Value) || ref.To != nil && !finite(*ref.To):
			return fmt.Errorf("references[%d]: value and to are finite numbers", i)
		case axis != nil && axis.Log && (ref.Value <= 0 || ref.To != nil && *ref.To <= 0):
			return fmt.Errorf("references[%d]: a log axis has no place for zero or less", i)
		}
	}
	return nil
}

func (s ChartSpec) validateLineShape() error {
	if s.LineShape == "" {
		return nil
	}
	if !slices.Contains(LineShapes, s.LineShape) {
		return fmt.Errorf("lineShape %q is not one of %v", s.LineShape, LineShapes)
	}
	lines := s.Type == ChartLine || s.Type == ChartArea || s.Type == ChartRadar ||
		slices.ContainsFunc(s.Columns, func(col ChartColumn) bool { return col.Type == ChartLine || col.Type == ChartArea })
	switch {
	case !lines:
		return fmt.Errorf("lineShape shapes lines, and a %s draws none", s.describe())
	case s.Type == ChartRadar && s.LineShape == "stepped":
		return errors.New("a radar's lines can be smooth, not stepped")
	}
	return nil
}

func (f *NumberFormat) validate() error {
	switch {
	case f == nil:
	case f.Style != "" && !slices.Contains(NumberStyles, f.Style):
		return fmt.Errorf("format style %q is not one of %v", f.Style, NumberStyles)
	case f.Style == NumberCurrency && !currencyCode(f.Currency):
		return fmt.Errorf("format currency %q is not an ISO 4217 code, such as USD", f.Currency)
	case f.Style != NumberCurrency && f.Currency != "":
		return errors.New("format currency goes with the currency style")
	case f.Style == NumberUnit && !unit(f.Unit):
		return fmt.Errorf("format unit %q is not one of %v, or two of them joined by -per-", f.Unit, units)
	case f.Style != NumberUnit && f.Unit != "":
		return errors.New("format unit goes with the unit style")
	case f.Decimals != nil && (*f.Decimals < 0 || *f.Decimals > 20):
		return errors.New("format decimals is 0 to 20")
	}
	return nil
}

func currencyCode(code string) bool {
	return len(code) == 3 && strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
}

func unit(u string) bool {
	if slices.Contains(units, u) {
		return true
	}
	per, of, ok := strings.Cut(u, "-per-")
	return ok && slices.Contains(units, per) && slices.Contains(units, of)
}

func distinct(names []string) bool {
	return len(slices.Compact(slices.Sorted(slices.Values(names)))) == len(names)
}

func finite(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

// validateCharts checks each saved chart, and that each has an id of its own.
func validateCharts(charts []Chart, connections []Connection) error {
	seen := make(map[string]int, len(charts))
	for i, chart := range charts {
		if chart.ID == "" {
			return fmt.Errorf("charts[%d]: id is required", i)
		}
		if first, ok := seen[chart.ID]; ok {
			return fmt.Errorf("charts[%d]: id %q is already used by charts[%d]", i, chart.ID, first)
		}
		seen[chart.ID] = i
		if err := chart.validate(connections); err != nil {
			return fmt.Errorf("chart %q: %w", chart.Title, err)
		}
	}
	return nil
}
