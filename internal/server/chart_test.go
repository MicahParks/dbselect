package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// scores is a bar chart of seedSQL's people on a saved connection.
func scores(connection string, saved bool) *dbselectv1.Chart {
	return dbselectv1.Chart_builder{
		Title:      proto.String("Scores"),
		Connection: proto.String(connection),
		Sql:        proto.String("SELECT name, score FROM people ORDER BY id"),
		Spec: dbselectv1.ChartSpec_builder{
			Type: dbselectv1.ChartType_CHART_TYPE_BAR.Enum(),
			X:    proto.String("name"),
			Y:    []string{"score"},
		}.Build(),
		Saved: proto.Bool(saved),
	}.Build()
}

func (b *browser) chartTitles(t *testing.T) string {
	t.Helper()
	resp, err := b.charts.ListCharts(t.Context(), &dbselectv1.ListChartsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(resp.GetCharts()))
	for i, c := range resp.GetCharts() {
		out[i] = c.GetConnection() + "/" + c.GetTitle()
		if c.GetSaved() {
			out[i] += "*"
		}
	}
	return strings.Join(out, " ")
}

func TestCharts(t *testing.T) {
	s, b, _ := seeded(t)
	create := func(c *dbselectv1.Chart) (*dbselectv1.Chart, error) {
		resp, err := b.charts.CreateChart(t.Context(), dbselectv1.CreateChartRequest_builder{Chart: c}.Build())
		return resp.GetChart(), err
	}
	update := func(c *dbselectv1.Chart) (*dbselectv1.Chart, error) {
		resp, err := b.charts.UpdateChart(t.Context(), dbselectv1.UpdateChartRequest_builder{Chart: c}.Build())
		return resp.GetChart(), err
	}
	inFile := func() string {
		t.Helper()
		data, err := os.ReadFile(s.store.Path())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	kept, err := create(scores("notes", true))
	if err != nil {
		t.Fatal(err)
	}
	if kept.GetId() == "" || !kept.GetSaved() || !kept.HasCreateTime() || kept.GetSpec().GetType() != dbselectv1.ChartType_CHART_TYPE_BAR {
		t.Errorf("created = %v", kept)
	}
	for _, want := range []string{`"title": "Scores"`, `"connection": "notes"`, `"type": "bar"`, `"y": [`} {
		if !strings.Contains(inFile(), want) {
			t.Errorf("the config file lacks %s:\n%s", want, inFile())
		}
	}
	draft := scores("notes", false)
	draft.SetTitle("Draft")
	unsaved, err := create(draft)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(inFile(), "Draft") {
		t.Errorf("an unsaved chart is in the config file:\n%s", inFile())
	}
	if got := b.chartTitles(t); got != "notes/Draft notes/Scores*" {
		t.Errorf("charts = %s", got)
	}
	got, err := b.charts.GetChart(t.Context(), dbselectv1.GetChartRequest_builder{Id: proto.String(unsaved.GetId())}.Build())
	if err != nil || got.GetChart().GetTitle() != "Draft" || got.GetChart().GetSql() != draft.GetSql() {
		t.Errorf("GetChart = %v, %v", got, err)
	}

	refused := map[string]struct {
		call func() error
		want connect.Code
	}{
		"a chart of a connection that is not saved": {call: func() error { _, err := create(scores("gone", true)); return err }, want: connect.CodeInvalidArgument},
		"an unsaved chart the rules refuse": {call: func() error {
			c := scores("notes", false)
			c.GetSpec().SetY(nil)
			_, err := create(c)
			return err
		}, want: connect.CodeInvalidArgument},
		"a chart type that is not one": {call: func() error {
			c := scores("notes", true)
			c.GetSpec().SetType(dbselectv1.ChartType_CHART_TYPE_UNSPECIFIED)
			_, err := create(c)
			return err
		}, want: connect.CodeInvalidArgument},
		"an update of a chart that is not there": {call: func() error {
			c := scores("notes", true)
			c.SetId("nope")
			_, err := update(c)
			return err
		}, want: connect.CodeNotFound},
		"a saved chart made unsaved": {call: func() error {
			c := scores("notes", false)
			c.SetId(kept.GetId())
			_, err := update(c)
			return err
		}, want: connect.CodeInvalidArgument},
		"a chart that is not there": {call: func() error {
			_, err := b.charts.GetChart(t.Context(), dbselectv1.GetChartRequest_builder{Id: proto.String("nope")}.Build())
			return err
		}, want: connect.CodeNotFound},
		"a delete of a chart that is not there": {call: func() error {
			_, err := b.charts.DeleteChart(t.Context(), dbselectv1.DeleteChartRequest_builder{Id: proto.String("nope")}.Build())
			return err
		}, want: connect.CodeNotFound},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			wantCode(t, tt.call(), tt.want)
		})
	}
	if got := b.chartTitles(t); got != "notes/Draft notes/Scores*" {
		t.Fatalf("a refused call changed the charts: %s", got)
	}

	t.Run("an unsaved chart is saved by an update", func(t *testing.T) {
		unsaved.SetSaved(true)
		unsaved.SetTitle("Kept draft")
		unsaved.GetSpec().SetType(dbselectv1.ChartType_CHART_TYPE_LINE)
		got, err := update(unsaved)
		if err != nil || !got.GetSaved() || got.GetCreateTime().AsTime() != unsaved.GetCreateTime().AsTime() {
			t.Fatalf("update = %v, %v", got, err)
		}
		if !strings.Contains(inFile(), `"title": "Kept draft"`) || !strings.Contains(inFile(), `"type": "line"`) {
			t.Errorf("the config file:\n%s", inFile())
		}
		if got := b.chartTitles(t); got != "notes/Scores* notes/Kept draft*" {
			t.Errorf("charts = %s", got)
		}
	})

	t.Run("a rename takes a connection's charts along, and a delete takes them away", func(t *testing.T) {
		draft := scores("notes", false)
		draft.SetTitle("Unsaved")
		if _, err := create(draft); err != nil {
			t.Fatal(err)
		}
		renamed := savedFile("journal", s.store.Config().Connections[0].File)
		if _, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: renamed}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := b.chartTitles(t); got != "journal/Unsaved journal/Scores* journal/Kept draft*" {
			t.Errorf("after the rename: %s", got)
		}
		if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("journal")}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := b.chartTitles(t); got != "" || strings.Contains(inFile(), "charts") {
			t.Errorf("after the delete: %q\n%s", got, inFile())
		}
	})
}

// TestChartSpec saves a chart with every key of a spec and reads it back as the file and the API hold it.
func TestChartSpec(t *testing.T) {
	s, b, _ := seeded(t)
	c := scores("notes", true)
	c.SetSpec(dbselectv1.ChartSpec_builder{
		Type: dbselectv1.ChartType_CHART_TYPE_BAR.Enum(),
		X:    proto.String("name"),
		Y:    []string{"score", "id"},
		Columns: []*dbselectv1.ColumnStyle{
			dbselectv1.ColumnStyle_builder{
				Column:    proto.String("id"),
				Type:      dbselectv1.ChartType_CHART_TYPE_LINE.Enum(),
				RightAxis: proto.Bool(true),
				Format: dbselectv1.NumberFormat_builder{
					Style:    dbselectv1.NumberStyle_NUMBER_STYLE_CURRENCY.Enum(),
					Currency: proto.String("EUR"),
					Decimals: proto.Int32(0),
				}.Build(),
			}.Build(),
			// A column styled as the chart draws it is left out.
			dbselectv1.ColumnStyle_builder{Column: proto.String("score"), Format: &dbselectv1.NumberFormat{}}.Build(),
		},
		Tooltip:   []string{"name"},
		XAxis:     &dbselectv1.Axis{},
		LeftAxis:  dbselectv1.Axis_builder{Title: proto.String("Score"), Min: proto.Float64(0)}.Build(),
		RightAxis: dbselectv1.Axis_builder{Log: proto.Bool(true)}.Build(),
		References: []*dbselectv1.Reference{
			dbselectv1.Reference_builder{Label: proto.String("Pass"), Value: proto.Float64(50)}.Build(),
			dbselectv1.Reference_builder{RightAxis: proto.Bool(true), Value: proto.Float64(1), To: proto.Float64(2)}.Build(),
		},
		Legend:    dbselectv1.LegendPosition_LEGEND_POSITION_BOTTOM.Enum(),
		LineShape: dbselectv1.LineShape_LINE_SHAPE_STEPPED.Enum(),
	}.Build())
	resp, err := b.charts.CreateChart(t.Context(), dbselectv1.CreateChartRequest_builder{Chart: c}.Build())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	file := strings.Join(strings.Fields(string(data)), " ")
	for _, want := range []string{
		`"columns": [ { "column": "id", "type": "line", "rightAxis": true, "format": { "style": "currency", "currency": "EUR", "decimals": 0 } } ]`,
		`"tooltip": [ "name" ]`,
		`"leftAxis": { "title": "Score", "min": 0 }`,
		`"rightAxis": { "log": true }`,
		`"references": [ { "label": "Pass", "value": 50 }, { "rightAxis": true, "value": 1, "to": 2 } ]`,
		`"legend": "bottom"`,
		`"lineShape": "stepped"`,
	} {
		if !strings.Contains(file, want) {
			t.Errorf("the config file lacks %s:\n%s", want, data)
		}
	}
	if strings.Contains(file, "xAxis") {
		t.Errorf("an axis with nothing set is in the file:\n%s", data)
	}

	got, err := b.charts.GetChart(t.Context(), dbselectv1.GetChartRequest_builder{Id: proto.String(resp.GetChart().GetId())}.Build())
	if err != nil {
		t.Fatal(err)
	}
	spec := got.GetChart().GetSpec()
	col := spec.GetColumns()[0]
	refs := spec.GetReferences()
	switch {
	case len(spec.GetColumns()) != 1, col.GetType() != dbselectv1.ChartType_CHART_TYPE_LINE, !col.GetRightAxis(),
		col.GetFormat().GetCurrency() != "EUR", !col.GetFormat().HasDecimals(), col.GetFormat().GetDecimals() != 0:
		t.Errorf("columns = %v", spec.GetColumns())
	case spec.HasXAxis(), !spec.GetLeftAxis().HasMin(), spec.GetLeftAxis().HasMax(), !spec.GetRightAxis().GetLog():
		t.Errorf("axes = %v, %v, %v", spec.GetXAxis(), spec.GetLeftAxis(), spec.GetRightAxis())
	case len(refs) != 2, refs[0].HasTo(), refs[1].GetTo() != 2:
		t.Errorf("references = %v", refs)
	case spec.GetLegend() != dbselectv1.LegendPosition_LEGEND_POSITION_BOTTOM, spec.GetLineShape() != dbselectv1.LineShape_LINE_SHAPE_STEPPED:
		t.Errorf("legend, line shape = %v, %v", spec.GetLegend(), spec.GetLineShape())
	}
}

func TestRunChart(t *testing.T) {
	s, b, id := seeded(t)
	chartOf := func(sql string) string {
		t.Helper()
		c := scores("notes", false)
		c.SetSql(sql)
		resp, err := b.charts.CreateChart(t.Context(), dbselectv1.CreateChartRequest_builder{Chart: c}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetChart().GetId()
	}
	run := func(chart, connection string) (*dbselectv1.RunChartResponse, error) {
		return b.charts.RunChart(t.Context(), dbselectv1.RunChartRequest_builder{Id: proto.String(chart), ConnectionId: proto.String(connection)}.Build())
	}

	got, err := run(chartOf("SELECT name, score FROM people ORDER BY id"), id)
	if err != nil {
		t.Fatal(err)
	}
	rows := got.GetResult().GetRows()
	if len(rows) != 5 || rows[0].GetCells()[0].GetText() != "Ada" || rows[0].GetCells()[1].GetText() != "9" || got.GetRowCount() != 5 || got.GetTruncated() {
		t.Errorf("result = %v", got)
	}
	if columns := got.GetResult().GetColumns(); len(columns) != 2 || columns[1].GetName() != "score" || columns[1].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
		t.Errorf("columns = %v", columns)
	}

	t.Run("no more rows than the server allows", func(t *testing.T) {
		settings := settingsProtoOf(s)
		settings.SetMaxQueryRows(2)
		if _, err := b.configs.UpdateSettings(t.Context(), dbselectv1.UpdateSettingsRequest_builder{Settings: settings}.Build()); err != nil {
			t.Fatal(err)
		}
		got, err := run(chartOf("SELECT name, score FROM people"), id)
		if err != nil || len(got.GetResult().GetRows()) != 2 || got.GetRowCount() != 5 || !got.GetTruncated() {
			t.Errorf("result = %v, %v", got, err)
		}
	})

	// The session may write, and the statement may be an AI client's: the engine is what refuses it.
	t.Run("a statement that writes is refused on a connection that may write", func(t *testing.T) {
		_, err := run(chartOf("DELETE FROM people RETURNING name, score"), id)
		wantCode(t, err, connect.CodeInvalidArgument)
		if qe := queryError(t, err); qe.GetCode() != "SQLITE_READONLY" {
			t.Errorf("error = %v", qe)
		}
		count, err := b.db.CountRows(t.Context(), dbselectv1.CountRowsRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people")}.Build())
		if err != nil || count.GetCount() != 5 {
			t.Errorf("people = %v, %v", count, err)
		}
	})

	refused := map[string]struct {
		chart      string
		connection string
		want       connect.Code
	}{
		"two statements":                      {chart: chartOf("SELECT 1; DELETE FROM people"), connection: id, want: connect.CodeInvalidArgument},
		"SQL the database cannot read":        {chart: chartOf("SELECT * FORM people"), connection: id, want: connect.CodeInvalidArgument},
		"a chart that is not there":           {chart: "nope", connection: id, want: connect.CodeNotFound},
		"a connection that is not open":       {chart: chartOf("SELECT 1"), connection: "nope", want: connect.CodeUnauthenticated},
		"a connection the chart is not of":    {chart: chartOf("SELECT 1"), connection: b.connect(t, saved("notes-locked")).GetId(), want: connect.CodeFailedPrecondition},
		"a connection opened by its own file": {chart: chartOf("SELECT 1"), connection: b.connect(t, byFile(s.store.Config().Connections[0].File)).GetId(), want: connect.CodeFailedPrecondition},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := run(tt.chart, tt.connection)
			wantCode(t, err, tt.want)
		})
	}
}

// twice is SQLite whose statements return their result set a second time, as a SQL Server batch or a procedure
// returns several.
type twice struct{ sqlite.Driver }

func (d twice) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := d.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return twiceDB{DB: db}, nil
}

type twiceDB struct{ engine.DB }

func (twiceDB) QueriesReadOnly() {}

func (d twiceDB) Console(ctx context.Context) (engine.Console, error) {
	console, err := d.DB.Console(ctx)
	if err != nil {
		return nil, err
	}
	return twiceConsole{Console: console}, nil
}

type twiceConsole struct{ engine.Console }

func (c twiceConsole) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	return c.Console.Execute(ctx, p, func(event *dbselectv1.ExecuteQueryResponse) error {
		if err := send(event); err != nil || !event.HasColumns() {
			return err
		}
		again := proto.CloneOf(event)
		again.GetColumns().SetResult(1)
		return send(again)
	})
}

func TestRunChartOfSeveralResultSets(t *testing.T) {
	all := drivers.All(nil)
	all[dbselectv1.Engine_ENGINE_SQLITE] = twice{}
	s := startWith(t, sqliteConfig(newFile(t)), all)
	b := s.browser(t)
	id := b.connect(t, saved("notes")).GetId()
	c := scores("notes", false)
	c.SetSql("SELECT 'Ada' AS name, 9 AS score")
	made, err := b.charts.CreateChart(t.Context(), dbselectv1.CreateChartRequest_builder{Chart: c}.Build())
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.charts.RunChart(t.Context(), dbselectv1.RunChartRequest_builder{Id: proto.String(made.GetChart().GetId()), ConnectionId: proto.String(id)}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "one result set") {
		t.Errorf("err = %v", err)
	}
}

func TestChartsInAnExportAndAnImport(t *testing.T) {
	file := newFile(t)
	source := start(t, sqliteConfig(file)).browser(t)
	targetServer := start(t, sqliteConfig(file))
	target := targetServer.browser(t)
	for _, connection := range []string{"notes", "notes-locked"} {
		if _, err := source.charts.CreateChart(t.Context(), dbselectv1.CreateChartRequest_builder{Chart: scores(connection, true)}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := source.charts.CreateChart(t.Context(), dbselectv1.CreateChartRequest_builder{Chart: scores("notes", false)}.Build()); err != nil {
		t.Fatal(err)
	}
	export := func(req *dbselectv1.ExportConfigRequest) string {
		t.Helper()
		resp, err := source.configs.ExportConfig(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetJson()
	}
	if plain := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}}.Build()); strings.Contains(plain, "charts") {
		t.Errorf("an export without charts:\n%s", plain)
	}
	// One connection's charts, and only the saved one of them.
	whole := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}, Charts: proto.Bool(true)}.Build())
	if strings.Count(whole, `"title": "Scores"`) != 1 || strings.Contains(whole, "notes-locked") {
		t.Fatalf("an export with charts:\n%s", whole)
	}

	preview, err := target.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(whole)}.Build())
	if err != nil || preview.GetChartCount() != 1 || preview.GetSettings() {
		t.Fatalf("preview = %v, %v", preview, err)
	}
	if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Connections: []string{"notes"}}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := target.chartTitles(t); got != "" {
		t.Errorf("charts that were not chosen were imported: %s", got)
	}
	for range 2 {
		if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Charts: proto.Bool(true)}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	if got := target.chartTitles(t); got != "notes/Scores*" {
		t.Errorf("charts after importing twice: %s", got)
	}

	// A chart whose connection the target does not have is left out, and the import still lands.
	if _, err := target.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("notes")}.Build()); err != nil {
		t.Fatal(err)
	}
	if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Charts: proto.Bool(true)}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := target.chartTitles(t); got != "" {
		t.Errorf("a chart landed without its connection: %s", got)
	}
}
