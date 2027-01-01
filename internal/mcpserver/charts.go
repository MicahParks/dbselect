package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// previewRows is how many of a chart's rows its tool returns, for the model to see what it drew.
const previewRows = 10

func (s *Server) addChartTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_chart",
		Title:       "Draw a chart",
		Description: "Draw a chart in dbSelect from the result of one SQL statement that reads. The chart appears in dbSelect for its owner, who keeps or discards it; nothing in the database changes. The chart draws the rows as they come, so the SQL does the grouping and the ordering. Beyond its type and columns, a chart can mix bars, lines, and areas, measure a column on a second axis, write numbers as currency, percents, or units, show more columns in a tooltip, fix or log an axis, and mark targets with reference lines and bands. A date column across a line, area, or bar chart is spaced by time. Colors are dbSelect's own and cannot be chosen. With dashboard_id, the chart is added to the end of a dashboard made with create_dashboard. Returns the chart's id, where its owner finds it in dbSelect, and its first rows. To change a chart, use update_chart.",
		Annotations: &mcp.ToolAnnotations{Title: "Draw a chart", DestructiveHint: new(false), OpenWorldHint: new(false)},
	}, s.createChart)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "update_chart",
		Title:       "Change a chart",
		Description: "Replace a chart made with create_chart, by its id, with new SQL or another way of drawing it. Takes all that create_chart takes. A chart its owner saved is theirs: it cannot be changed here, and create_chart makes another.",
		Annotations: &mcp.ToolAnnotations{Title: "Change a chart", DestructiveHint: new(false), IdempotentHint: true, OpenWorldHint: new(false)},
	}, s.updateChart)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_charts",
		Title:       "List charts",
		Description: "List the charts dbSelect holds for the connections turned on for AI access: each one's id, title, connection, type, and whether its owner saved it.",
		Annotations: reads("List charts"),
	}, s.listCharts)
}

type chartIn struct {
	Connection string          `json:"connection" jsonschema:"a connection's name, from list_connections"`
	Title      string          `json:"title" jsonschema:"what the chart shows, as its owner will see it listed"`
	SQL        string          `json:"sql" jsonschema:"one statement that reads, in the connection's dialect, whose result the chart draws"`
	Type       string          `json:"type" jsonschema:"bar, line, area, scatter, bubble, pie, doughnut, polarArea, or radar"`
	X          string          `json:"x" jsonschema:"the result column that labels each row: a category, a date, or for a scatter or a bubble a number; a radar's spokes"`
	Y          []string        `json:"y" jsonschema:"the result's number columns to draw, a dataset each; a pie, a doughnut, or a polarArea takes one"`
	Series     string          `json:"series,omitempty" jsonschema:"with one y column, a result column whose values split the rows into a dataset each"`
	Stacked    bool            `json:"stacked,omitempty" jsonschema:"stack the datasets of a bar, line, or area chart; in a mixed chart, bars stack with bars and lines with lines"`
	Horizontal bool            `json:"horizontal,omitempty" jsonschema:"draw a bar chart's bars sideways"`
	Size       string          `json:"size,omitempty" jsonschema:"a bubble chart's number column, which sets each point's area; required for a bubble and for nothing else"`
	Columns    []columnStyleIn `json:"columns,omitempty" jsonschema:"how y columns are drawn where they differ from the chart: a mixed chart, a second axis, a number format; one entry per column at most"`
	Tooltip    []string        `json:"tooltip,omitempty" jsonschema:"more result columns a point's tooltip shows, from the row the point came from"`
	XAxis      *axisIn         `json:"x_axis,omitempty" jsonschema:"the labels' axis of a bar, line, area, scatter, or bubble chart: a title; min, max, and log only where x is a number"`
	LeftAxis   *axisIn         `json:"left_axis,omitempty" jsonschema:"the value axis: along the bottom of a sideways bar chart; a radar's or a polarArea's spokes, which take min and max only"`
	RightAxis  *axisIn         `json:"right_axis,omitempty" jsonschema:"the second value axis, for the columns styled with right_axis"`
	References []referenceIn   `json:"references,omitempty" jsonschema:"lines across a value axis, such as a target, or bands between two values; for a bar, line, area, scatter, or bubble chart"`
	Legend     string          `json:"legend,omitempty" jsonschema:"top, bottom, left, right, or none; left out, a legend is drawn above a chart of two datasets or more and above every pie"`
	LineShape  string          `json:"line_shape,omitempty" jsonschema:"smooth or stepped, for the lines and areas drawn; left out, straight; a radar can be smooth"`
}

type columnStyleIn struct {
	Column    string    `json:"column" jsonschema:"one of y"`
	Type      string    `json:"type,omitempty" jsonschema:"bar, line, or area: draws this column so on a bar, line, or area chart that is not sideways, making a mixed chart"`
	RightAxis bool      `json:"right_axis,omitempty" jsonschema:"measure this column on a second axis, on the right, for a measure of another scale or unit; one y column stays on the left"`
	Format    *formatIn `json:"format,omitempty" jsonschema:"how this column's numbers are written in tooltips and on its axis"`
}

type formatIn struct {
	Style    string `json:"style,omitempty" jsonschema:"currency, percent (a ratio: 0.25 is 25%), or unit; left out, a plain number"`
	Currency string `json:"currency,omitempty" jsonschema:"with the currency style: an ISO 4217 code, such as USD"`
	Unit     string `json:"unit,omitempty" jsonschema:"with the unit style: an ECMA-402 unit, such as millisecond, megabyte, or percent (25 is 25%), or two joined by -per-, such as kilometer-per-hour"`
	Decimals *int   `json:"decimals,omitempty" jsonschema:"the digits after the point, 0 to 20; left out, the format chooses"`
	Compact  bool   `json:"compact,omitempty" jsonschema:"write 1,200 as 1.2K"`
}

type axisIn struct {
	Title string   `json:"title,omitempty"`
	Min   *float64 `json:"min,omitempty" jsonschema:"the axis's low end; left out, it follows the data"`
	Max   *float64 `json:"max,omitempty" jsonschema:"the axis's high end; left out, it follows the data"`
	Log   bool     `json:"log,omitempty" jsonschema:"a logarithmic scale; a value of zero or less is left out"`
}

type referenceIn struct {
	Label     string   `json:"label,omitempty" jsonschema:"what the line marks, written on it, such as Target"`
	Value     float64  `json:"value"`
	To        *float64 `json:"to,omitempty" jsonschema:"makes a band from value to this"`
	RightAxis bool     `json:"right_axis,omitempty" jsonschema:"place it on the right axis"`
}

func (in chartIn) chart() config.Chart {
	c := config.Chart{
		Title:      strings.TrimSpace(in.Title),
		Connection: in.Connection,
		SQL:        in.SQL,
		Author:     config.AuthorAI,
		ChartSpec: config.ChartSpec{
			Type:       in.Type,
			X:          in.X,
			Y:          in.Y,
			Series:     in.Series,
			Stacked:    in.Stacked,
			Horizontal: in.Horizontal,
			Size:       in.Size,
			Tooltip:    in.Tooltip,
			XAxis:      in.XAxis.config(),
			LeftAxis:   in.LeftAxis.config(),
			RightAxis:  in.RightAxis.config(),
			Legend:     in.Legend,
			LineShape:  in.LineShape,
		},
	}
	for _, col := range in.Columns {
		c.Columns = append(c.Columns, config.ChartColumn{Column: col.Column, Type: col.Type, RightAxis: col.RightAxis, Format: col.Format.config()})
	}
	for _, ref := range in.References {
		c.References = append(c.References, config.ChartReference{Label: ref.Label, RightAxis: ref.RightAxis, Value: ref.Value, To: ref.To})
	}
	return c
}

func (a *axisIn) config() *config.ChartAxis {
	if a == nil {
		return nil
	}
	return &config.ChartAxis{Title: a.Title, Min: a.Min, Max: a.Max, Log: a.Log}
}

func (f *formatIn) config() *config.NumberFormat {
	if f == nil {
		return nil
	}
	return &config.NumberFormat{Style: f.Style, Currency: f.Currency, Unit: f.Unit, Decimals: f.Decimals, Compact: f.Compact}
}

type createChartIn struct {
	chartIn
	DashboardID string `json:"dashboard_id,omitempty" jsonschema:"a dashboard's id, from create_dashboard or list_dashboards, of the same connection: the chart is added to its end as a small tile"`
}

type updateChartIn struct {
	ID string `json:"id" jsonschema:"the chart's id, as create_chart or list_charts gave it"`
	chartIn
}

type chartOut struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Connection     string   `json:"connection"`
	Connections    []string `json:"connections,omitempty" jsonschema:"every connection a chart of dbSelect's folder of files is for"`
	Type           string   `json:"type"`
	Saved          bool     `json:"saved" jsonschema:"whether dbSelect's owner saved the chart; one not saved lasts until dbSelect stops"`
	Where          string   `json:"where,omitempty" jsonschema:"where the chart is in dbSelect: tell the user, so they go and look at it"`
	Columns        []column `json:"columns,omitempty"`
	Rows           [][]any  `json:"rows,omitempty" jsonschema:"the first rows of the result the chart draws"`
	RowCount       uint64   `json:"row_count,omitempty" jsonschema:"how many rows the chart draws"`
	RowCountCapped bool     `json:"row_count_capped,omitempty" jsonschema:"true when the result holds more rows than the chart draws: dbSelect stops at its row limit, which its user can raise in its settings"`
}

func (s *Server) createChart(ctx context.Context, _ *mcp.CallToolRequest, in createChartIn) (*mcp.CallToolResult, chartOut, error) {
	var out chartOut
	err := s.call(ctx, "create_chart", in.Connection, func(ctx context.Context, db engine.DB, entry config.Connection) error {
		var on chart.Dashboard
		if in.DashboardID != "" {
			var err error
			if on, err = s.unsavedDashboard(in.DashboardID); err != nil {
				return err
			}
			if on.Connection != in.Connection {
				return fmt.Errorf("the dashboard %q holds the charts of %q, not %q", on.Title, on.Connection, in.Connection)
			}
		}
		c := in.chart()
		drawn, err := s.drawable(ctx, db, entry, c)
		if err != nil {
			return err
		}
		var made chart.Chart
		if in.DashboardID == "" {
			made, err = s.charts.Create(c, false, nil)
		} else {
			made, on, err = s.charts.CreateOnDashboard(c, in.DashboardID)
		}
		if err != nil {
			return err
		}
		out = chartOf(made, drawn)
		if on.ID != "" {
			out.Where = fmt.Sprintf("%q is ready in dbSelect: find it on the dashboard %q under Dashboards in the sidebar's Saved view, and under Charts, where you can keep it or discard it.", made.Title, on.Title)
		}
		return nil
	})
	return nil, out, err
}

func (s *Server) updateChart(ctx context.Context, _ *mcp.CallToolRequest, in updateChartIn) (*mcp.CallToolResult, chartOut, error) {
	var out chartOut
	err := s.call(ctx, "update_chart", in.Connection, func(ctx context.Context, db engine.DB, entry config.Connection) error {
		old, ok := s.charts.Get(in.ID)
		if !ok || !s.offers(old) {
			return fmt.Errorf("no chart has the id %q: list_charts names the ones there are", in.ID)
		}
		if old.Saved {
			return fmt.Errorf("%q was saved by dbSelect's owner and is theirs to change: create_chart makes another", old.Title)
		}
		c := in.chart()
		c.ID = in.ID
		drawn, err := s.drawable(ctx, db, entry, c)
		if err != nil {
			return err
		}
		kept, err := s.charts.Update(c, false, nil, "")
		if err != nil {
			return err
		}
		out = chartOf(kept, drawn)
		return nil
	})
	return nil, out, err
}

type listChartsIn struct {
	Connection string `json:"connection,omitempty" jsonschema:"only this connection's charts; every connection turned on when left out"`
}

type listChartsOut struct {
	Charts []chartOut `json:"charts"`
}

func (s *Server) listCharts(_ context.Context, _ *mcp.CallToolRequest, in listChartsIn) (*mcp.CallToolResult, listChartsOut, error) {
	out := listChartsOut{Charts: []chartOut{}}
	if in.Connection != "" && !s.offered(in.Connection) {
		return nil, out, notOffered(in.Connection)
	}
	for _, c := range s.charts.List() {
		if c.File != nil {
			if on := s.offeredOf(*c.File, in.Connection); len(on) > 0 {
				c.Connection = on[0]
				listed := chartOf(c, nil)
				listed.Connections = on
				out.Charts = append(out.Charts, listed)
			}
			continue
		}
		if s.offered(c.Connection) && (in.Connection == "" || c.Connection == in.Connection) {
			out.Charts = append(out.Charts, chartOf(c, nil))
		}
	}
	return nil, out, nil
}

// offers reports a chart of a connection turned on.
func (s *Server) offers(c chart.Chart) bool {
	if c.File != nil {
		return len(s.offeredOf(*c.File, "")) > 0
	}
	return s.offered(c.Connection)
}

// drawable runs the chart's statement, as a read-only query where the engine has one, and checks that the result
// holds what the chart names, so a model learns of a mistake now and not from its owner. It returns the first rows.
func (s *Server) drawable(ctx context.Context, db engine.DB, entry config.Connection, c config.Chart) (*result, error) {
	if entry.MCP == config.MCPApproveWrites && !s.refusesWrites(db) {
		return nil, fmt.Errorf("%q asks dbSelect's owner before each statement, since its database cannot refuse every write in one that reads, and a chart's runs again each time it is drawn: no chart can be made there. execute reads the rows, once they approve it", entry.Name)
	}
	if err := c.Validate(s.store.Config().Connections); err != nil {
		return nil, err
	}
	results, err := s.run(ctx, db, engine.ChartParams(db, c.SQL, previewRows), "")
	if errors.Is(err, engine.ErrManyStatements) {
		return nil, errors.New("a chart draws the result of one statement, and this SQL holds more")
	}
	if err != nil {
		return nil, err
	}
	if last := results[len(results)-1]; last.Error != "" {
		return nil, errors.New(last.Error)
	}
	if len(results) > 1 {
		return nil, engine.ErrManyResultSets
	}
	drawn := results[0]
	if len(drawn.Columns) == 0 {
		return nil, errors.New("the statement returned no columns, so there is nothing to draw")
	}
	names := make([]string, len(drawn.Columns))
	for i, col := range drawn.Columns {
		names[i] = col.Name
	}
	numbers := slices.Concat(c.Y, []string{c.Size})
	if c.Type == config.ChartScatter || c.Type == config.ChartBubble {
		numbers = append(numbers, c.X)
	}
	for _, name := range slices.Concat([]string{c.X}, c.Y, []string{c.Series, c.Size}, c.Tooltip) {
		at := slices.Index(names, name)
		switch {
		case name == "":
		case at < 0:
			return nil, fmt.Errorf("the result has no column %q: its columns are %s", name, strings.Join(names, ", "))
		case slices.Contains(numbers, name) && !drawsAsNumber(drawn.source[at].GetCategory()):
			return nil, fmt.Errorf("column %q is %s, not a number: draw a count, a sum, or a cast of it", name, drawn.Columns[at].Type)
		}
	}
	return drawn, nil
}

// drawsAsNumber reports a column a chart can measure. An engine does not always know: SQLite types a result by
// its first row, and a NULL there says nothing.
func drawsAsNumber(category dbselectv1.TypeCategory) bool {
	switch category {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, dbselectv1.TypeCategory_TYPE_CATEGORY_UNSPECIFIED, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER:
		return true
	}
	return false
}

// chartOf is a chart as a tool returns it, with the rows it draws when the tool ran them.
func chartOf(c chart.Chart, drawn *result) chartOut {
	out := chartOut{
		ID:         c.ID,
		Title:      c.Title,
		Connection: c.Connection,
		Type:       c.Type,
		Saved:      c.Saved,
	}
	if drawn != nil {
		out.Where = fmt.Sprintf("%q is ready in dbSelect: find it under Charts in the sidebar's Saved view, where you can keep it or discard it.", c.Title)
		out.Columns, out.Rows, out.RowCount, out.RowCountCapped = drawn.Columns, drawn.Rows, drawn.RowCount, drawn.RowCountCapped
	}
	return out
}
