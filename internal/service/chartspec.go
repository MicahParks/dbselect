package service

import (
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
)

// The values of the config file's keys as the API carries them. A key's empty value is the enum's zero.
var (
	chartTypes = map[string]dbselectv1.ChartType{
		config.ChartBar:       dbselectv1.ChartType_CHART_TYPE_BAR,
		config.ChartLine:      dbselectv1.ChartType_CHART_TYPE_LINE,
		config.ChartArea:      dbselectv1.ChartType_CHART_TYPE_AREA,
		config.ChartScatter:   dbselectv1.ChartType_CHART_TYPE_SCATTER,
		config.ChartPie:       dbselectv1.ChartType_CHART_TYPE_PIE,
		config.ChartDoughnut:  dbselectv1.ChartType_CHART_TYPE_DOUGHNUT,
		config.ChartRadar:     dbselectv1.ChartType_CHART_TYPE_RADAR,
		config.ChartPolarArea: dbselectv1.ChartType_CHART_TYPE_POLAR_AREA,
		config.ChartBubble:    dbselectv1.ChartType_CHART_TYPE_BUBBLE,
	}
	legendPositions = map[string]dbselectv1.LegendPosition{
		"top":    dbselectv1.LegendPosition_LEGEND_POSITION_TOP,
		"bottom": dbselectv1.LegendPosition_LEGEND_POSITION_BOTTOM,
		"left":   dbselectv1.LegendPosition_LEGEND_POSITION_LEFT,
		"right":  dbselectv1.LegendPosition_LEGEND_POSITION_RIGHT,
		"none":   dbselectv1.LegendPosition_LEGEND_POSITION_NONE,
	}
	lineShapes = map[string]dbselectv1.LineShape{
		"smooth":  dbselectv1.LineShape_LINE_SHAPE_SMOOTH,
		"stepped": dbselectv1.LineShape_LINE_SHAPE_STEPPED,
	}
	numberStyles = map[string]dbselectv1.NumberStyle{
		config.NumberCurrency: dbselectv1.NumberStyle_NUMBER_STYLE_CURRENCY,
		config.NumberPercent:  dbselectv1.NumberStyle_NUMBER_STYLE_PERCENT,
		config.NumberUnit:     dbselectv1.NumberStyle_NUMBER_STYLE_UNIT,
	}
)

func chartProto(c chart.Chart) *dbselectv1.Chart {
	return dbselectv1.Chart_builder{
		Id:         proto.String(c.ID),
		Title:      proto.String(c.Title),
		Connection: proto.String(c.Connection),
		Sql:        proto.String(c.SQL),
		Spec:       specProto(c.ChartSpec),
		Saved:      proto.Bool(c.Saved),
		CreateTime: createTime(c.Created),
		File:       fileProto(c.File),
		Author:     chartAuthors[c.Author].Enum(),
	}.Build()
}

// createTime is unset for what the folder keeps: when a file was made is Git's to say.
func createTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func specProto(s config.ChartSpec) *dbselectv1.ChartSpec {
	b := dbselectv1.ChartSpec_builder{
		Type:       chartTypes[s.Type].Enum(),
		X:          proto.String(s.X),
		Y:          s.Y,
		Series:     proto.String(s.Series),
		Stacked:    proto.Bool(s.Stacked),
		Horizontal: proto.Bool(s.Horizontal),
		Size:       proto.String(s.Size),
		Tooltip:    s.Tooltip,
		XAxis:      axisProto(s.XAxis),
		LeftAxis:   axisProto(s.LeftAxis),
		RightAxis:  axisProto(s.RightAxis),
		Legend:     legendPositions[s.Legend].Enum(),
		LineShape:  lineShapes[s.LineShape].Enum(),
	}
	for _, col := range s.Columns {
		b.Columns = append(b.Columns, dbselectv1.ColumnStyle_builder{
			Column:    proto.String(col.Column),
			Type:      chartTypes[col.Type].Enum(),
			RightAxis: proto.Bool(col.RightAxis),
			Format:    formatProto(col.Format),
		}.Build())
	}
	for _, ref := range s.References {
		b.References = append(b.References, dbselectv1.Reference_builder{
			Label:     proto.String(ref.Label),
			RightAxis: proto.Bool(ref.RightAxis),
			Value:     proto.Float64(ref.Value),
			To:        ref.To,
		}.Build())
	}
	return b.Build()
}

func axisProto(a *config.ChartAxis) *dbselectv1.Axis {
	if a == nil {
		return nil
	}
	return dbselectv1.Axis_builder{Title: proto.String(a.Title), Min: a.Min, Max: a.Max, Log: proto.Bool(a.Log)}.Build()
}

func formatProto(f *config.NumberFormat) *dbselectv1.NumberFormat {
	if f == nil {
		return nil
	}
	b := dbselectv1.NumberFormat_builder{
		Style:    numberStyles[f.Style].Enum(),
		Currency: proto.String(f.Currency),
		Unit:     proto.String(f.Unit),
		Compact:  proto.Bool(f.Compact),
	}
	if f.Decimals != nil {
		b.Decimals = proto.Int32(int32(*f.Decimals))
	}
	return b.Build()
}

// chartConfig is the chart a request describes. Its rules are checked where it is kept.
func chartConfig(msg *dbselectv1.Chart) config.Chart {
	return config.Chart{
		ID:         msg.GetId(),
		Title:      msg.GetTitle(),
		Connection: msg.GetConnection(),
		SQL:        msg.GetSql(),
		ChartSpec:  specConfig(msg.GetSpec()),
		Author:     config.AuthorPerson,
	}
}

func specConfig(spec *dbselectv1.ChartSpec) config.ChartSpec {
	s := config.ChartSpec{
		Type:       keyOf(chartTypes, spec.GetType()),
		X:          spec.GetX(),
		Y:          spec.GetY(),
		Series:     spec.GetSeries(),
		Stacked:    spec.GetStacked(),
		Horizontal: spec.GetHorizontal(),
		Size:       spec.GetSize(),
		Tooltip:    spec.GetTooltip(),
		XAxis:      axisConfig(spec.GetXAxis()),
		LeftAxis:   axisConfig(spec.GetLeftAxis()),
		RightAxis:  axisConfig(spec.GetRightAxis()),
		Legend:     keyOf(legendPositions, spec.GetLegend()),
		LineShape:  keyOf(lineShapes, spec.GetLineShape()),
	}
	for _, col := range spec.GetColumns() {
		c := config.ChartColumn{
			Column:    col.GetColumn(),
			Type:      keyOf(chartTypes, col.GetType()),
			RightAxis: col.GetRightAxis(),
			Format:    formatConfig(col.GetFormat()),
		}
		// A column styled as the chart already draws it is no style at all.
		if c.Type != "" || c.RightAxis || c.Format != nil {
			s.Columns = append(s.Columns, c)
		}
	}
	for _, ref := range spec.GetReferences() {
		r := config.ChartReference{Label: ref.GetLabel(), RightAxis: ref.GetRightAxis(), Value: ref.GetValue()}
		if ref.HasTo() {
			r.To = proto.Float64(ref.GetTo())
		}
		s.References = append(s.References, r)
	}
	return s
}

// axisConfig is nil for an axis with nothing set, so the file holds no empty one.
func axisConfig(a *dbselectv1.Axis) *config.ChartAxis {
	c := config.ChartAxis{Title: a.GetTitle(), Log: a.GetLog()}
	if a.HasMin() {
		c.Min = proto.Float64(a.GetMin())
	}
	if a.HasMax() {
		c.Max = proto.Float64(a.GetMax())
	}
	if c == (config.ChartAxis{}) {
		return nil
	}
	return &c
}

func formatConfig(f *dbselectv1.NumberFormat) *config.NumberFormat {
	c := config.NumberFormat{
		Style:    keyOf(numberStyles, f.GetStyle()),
		Currency: f.GetCurrency(),
		Unit:     f.GetUnit(),
		Compact:  f.GetCompact(),
	}
	if f.HasDecimals() {
		c.Decimals = new(int(f.GetDecimals()))
	}
	if c == (config.NumberFormat{}) {
		return nil
	}
	return &c
}
