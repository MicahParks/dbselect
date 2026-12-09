import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faBracketsCurly } from "@fortawesome/sharp-solid-svg-icons/faBracketsCurly";
import { faChartSimple } from "@fortawesome/sharp-solid-svg-icons/faChartSimple";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faTableCells } from "@fortawesome/sharp-solid-svg-icons/faTableCells";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { AdvancedOptions, advancedText, withAdvanced } from "~/chart/advanced";
import { ChartExport } from "~/chart/chart-export";
import { ChartOptions } from "~/chart/chart-options";
import { ChartSkeleton, ChartView, type ChartViewHandle } from "~/chart/chart-view";
import { GoneTab, TitleHead } from "~/chart/saved-tab";
import { ChartStatement } from "~/chart/statement";
import { cellsOf, specInit, specOf, type Spec } from "~/chart/spec";
import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { TabPanel, Tabs } from "~/components/tabs";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { useAddToDashboard } from "~/dashboard/add-to-dashboard";
import type { Chart } from "~/gen/dbselect/v1/chart_pb";
import { gridColumns, toGridRows } from "~/grid/cells";
import { ResultGrid } from "~/grid/result-grid";
import { chartClient } from "~/lib/api";
import { chartQuery, chartRunQuery, refreshCharts } from "~/lib/charts";
import { refreshDashboards } from "~/lib/dashboards";
import { fileNameOf } from "~/lib/download";
import { useSaveKey } from "~/lib/save-key";
import { countOf, formatDuration } from "~/lib/text";
import { chartIcons } from "~/workspace/chart-list";
import { useWorkspace } from "~/workspace/context";
import { hrefAfter, tabHref } from "~/workspace/store";
import type { Route } from "./+types/chart";

type View = "chart" | "grid" | "statement";

export default function ChartTab({ params }: Route.ComponentProps) {
  const { store } = useWorkspace();
  const found = useQuery(chartQuery(params.chartId));
  const chart = found.data?.chart;
  useEffect(() => {
    if (chart) {
      store.openChart(chart.id, chart.title);
    }
  }, [store, chart]);

  if (found.isPending) {
    return (
      <div className="tab-pane" data-busy="true">
        <div className="pane-state">
          <ChartSkeleton />
          <Busy>Opening the chart…</Busy>
        </div>
      </div>
    );
  }
  if (!chart) {
    return (
      <GoneTab
        noun="chart"
        error={found.error}
        retrying={found.isFetching}
        onRetry={() => void found.refetch()}
        close={() => store.closeChart(params.chartId)}
      >
        It was deleted, or made before dbSelect last started and never saved.
      </GoneTab>
    );
  }
  // A saved change comes back as a new chart: the page starts over from it.
  return (
    <ChartPage key={`${chart.id}:${JSON.stringify(specInit(specOf(chart.spec)))}`} chart={chart} />
  );
}

function ChartPage({ chart }: { chart: Chart }) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const [title, setTitle] = useState(chart.title);
  const [spec, setSpec] = useState(() => specOf(chart.spec));
  // advanced is the Advanced fold's text while it is edited; another control's change replaces it.
  const [advanced, setAdvanced] = useState<string>();
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const fromAdvanced = advanced === undefined ? undefined : withAdvanced(spec, advanced);
  const advancedError = typeof fromAdvanced === "string" ? fromAdvanced : undefined;
  const change = (next: Spec) => {
    setSpec(next);
    setAdvanced(undefined);
  };
  const [view, setView] = useState<View>("chart");
  const [deleting, setDeleting] = useState(false);
  const image = useRef<ChartViewHandle>(null);
  const mine = connection.savedName === chart.connection;
  const run = useQuery({ ...chartRunQuery(chart.id, connection.id, chart.sql), enabled: mine });
  const columns = useMemo(() => run.data?.result?.columns ?? [], [run.data]);
  const rows = useMemo(() => run.data?.result?.rows ?? [], [run.data]);
  const cells = useMemo(() => cellsOf(rows), [rows]);
  const grid = useMemo(
    () => ({
      columns: gridColumns(columns, { sortable: true, filterable: false }),
      rows: toGridRows(rows),
    }),
    [columns, rows],
  );
  const changed =
    title.trim() !== chart.title ||
    JSON.stringify(specInit(spec)) !== JSON.stringify(specInit(specOf(chart.spec)));

  const save = useMutation({
    mutationFn: () =>
      chartClient.updateChart({
        chart: {
          id: chart.id,
          title: title.trim(),
          connection: chart.connection,
          sql: chart.sql,
          spec: specInit(spec),
          saved: true,
        },
      }),
    onSuccess: async (response) => {
      await refreshCharts(chart.id);
      notify(`Saved ${response.chart?.title ?? chart.title}`);
    },
  });
  const remove = useMutation({
    mutationFn: () => chartClient.deleteChart({ id: chart.id }),
    onSuccess: async () => {
      setDeleting(false);
      const next = store.closeChart(chart.id);
      // The dashboards that held it let go of it in the same save.
      await Promise.all([refreshCharts(), refreshDashboards()]);
      notify(`Deleted ${chart.title}`);
      await navigate(hrefAfter(connection.id, next), {
        replace: true,
      });
    },
  });
  const unsavable =
    title.trim() === ""
      ? "A chart needs a title"
      : advancedError !== undefined
        ? "The Advanced settings are not valid"
        : chart.saved && !changed
          ? "Nothing has changed since it was saved"
          : "";
  const saveNow = () => {
    if (unsavable === "" && !save.isPending) {
      save.mutate();
    }
  };
  useSaveKey(saveNow);
  const runAgain = () => void run.refetch();
  const openInQuery = () => void navigate(tabHref(connection.id, store.newQueryTab(chart.sql)));
  const askDelete = () => {
    remove.reset();
    setDeleting(true);
  };
  const showAdvanced = () => {
    setView("chart");
    setAdvancedOpen(true);
  };
  const board = useAddToDashboard(chart);

  useCommands((): Command[] => [
    {
      id: "chart:run",
      group: "This chart",
      label: "Run again",
      icon: faArrowsRotate,
      keywords: "refresh reload rerun statement",
      run: runAgain,
    },
    {
      id: "chart:save",
      group: "This chart",
      label: chart.saved ? "Save changes" : "Save chart",
      detail: "Ctrl S",
      icon: faFloppyDisk,
      run: saveNow,
    },
    {
      id: "chart:query",
      group: "This chart",
      label: "Open in a query tab",
      icon: faTerminal,
      keywords: "sql edit",
      run: openInQuery,
    },
    {
      id: "chart:dashboard",
      group: "This chart",
      label: "Add to a new dashboard…",
      icon: board.tool.icon,
      run: board.startNew,
    },
    {
      id: "chart:advanced",
      group: "This chart",
      label: "Advanced settings",
      icon: faBracketsCurly,
      keywords: "legend line shape axis title json",
      run: showAdvanced,
    },
    {
      id: "chart:delete",
      group: "This chart",
      label: "Delete this chart…",
      icon: faTrash,
      run: askDelete,
    },
  ]);

  const tools: ToolbarItem[] = [
    {
      id: "save",
      label: chart.saved ? "Save changes" : "Save chart",
      icon: faFloppyDisk,
      place: "pinned",
      variant: "brand",
      appearance: "accent",
      disabled: unsavable !== "",
      loading: save.isPending,
      why: unsavable || "Keep the chart, its title, and its options in the config file",
      hint: "Ctrl+S",
      onSelect: saveNow,
    },
    {
      id: "run",
      label: "Run again",
      icon: faArrowsRotate,
      keep: 3,
      disabled: !mine,
      loading: run.isFetching && !run.isPending,
      why: "Run the chart's statement again and draw what it returns now",
      onSelect: runAgain,
    },
    { ...board.tool, keep: 1 },
    ...(view === "chart" && run.data
      ? [
          {
            id: "export",
            slot: <ChartExport chart={image} filename={fileNameOf(title, "chart")} />,
          },
        ]
      : []),
    {
      id: "query",
      label: "Open in a query tab",
      icon: faTerminal,
      place: "more",
      why: "the statement, to change or run by hand",
      onSelect: openInQuery,
    },
    {
      id: "advanced",
      label: "Advanced settings",
      icon: faBracketsCurly,
      place: "more",
      why: "the legend, the line shape, the axes' titles",
      onSelect: showAdvanced,
    },
    {
      id: "delete",
      label: "Delete",
      icon: faTrash,
      place: "more",
      variant: "danger",
      onSelect: askDelete,
    },
  ];

  // What stands where the chart or its rows would be, while there is neither.
  const waiting = !mine ? (
    <div className="pane-state">
      <EmptyState
        icon={faPlug}
        title={`This chart is ${chart.connection}'s`}
        actions={
          <wa-button
            variant="brand"
            onClick={() => void navigate(`/charts/${chart.id}`, { viewTransition: true })}
          >
            Open it there
            <span slot="end">
              <FontAwesomeIcon icon={faArrowRight} />
            </span>
          </wa-button>
        }
      >
        A chart runs on the saved connection it was made on, which this tab's connection was not
        opened from.
      </EmptyState>
    </div>
  ) : run.isPending ? (
    <div className="pane-state" data-busy="true">
      <ChartSkeleton />
      <Busy>Running the chart's statement…</Busy>
    </div>
  ) : run.error ? (
    <div className="pane-state">
      <ErrorCallout
        title="The chart's statement failed"
        error={run.error}
        onRetry={runAgain}
        retrying={run.isFetching}
      >
        <wa-button size="s" appearance="plain" onClick={() => setView("statement")}>
          See the statement
        </wa-button>
      </ErrorCallout>
    </div>
  ) : rows.length === 0 ? (
    <div className="pane-state">
      <EmptyState
        icon={faChartSimple}
        title="The statement returned no rows"
        actions={
          <>
            <wa-button appearance="outlined" loading={run.isFetching} onClick={runAgain}>
              Run again
            </wa-button>
            <wa-button appearance="plain" onClick={() => setView("statement")}>
              See the statement
            </wa-button>
          </>
        }
      >
        There is nothing to draw until it returns some.
      </EmptyState>
    </div>
  ) : null;

  const base = `chart-${chart.id}`;
  const ran = run.data && (
    <>
      <span>
        {countOf(Number(run.data.rowCount), "row")} in {formatDuration(run.data.durationMs)}
      </span>
      <span>ran {new Date(run.dataUpdatedAt).toLocaleTimeString()}</span>
    </>
  );
  return (
    <div className="tab-pane chart-tab">
      <div className="pane-head">
        <TitleHead
          icon={chartIcons[spec.type]}
          label="Chart title"
          title={title}
          saved={chart.saved}
          changed={changed}
          onTitle={setTitle}
        />
        <Tabs
          label="Show as"
          base={base}
          active={view}
          onChange={setView}
          tabs={[
            { name: "chart", label: "Chart", icon: chartIcons[spec.type] },
            { name: "grid", label: "Grid", icon: faTableCells },
            { name: "statement", label: "Statement", icon: faTerminal },
          ]}
        />
        <div className="pane-facts">{ran}</div>
      </div>
      <Toolbar label="Chart" items={tools} />
      {!chart.saved && (
        <p className="pane-note pane-note-highlight">
          This chart is kept in memory and goes when dbSelect stops. Save it to keep it in the
          config file.
        </p>
      )}
      {run.data?.truncated && (
        <p className="pane-note">
          The statement returned {countOf(Number(run.data.rowCount), "row")}: the first{" "}
          {countOf(rows.length, "row")} are drawn. Settings, General sets how many are kept.
        </p>
      )}
      {save.error && (
        <div className="pane-alert">
          <ErrorCallout title="The chart was not saved" error={save.error} onRetry={saveNow} />
        </div>
      )}

      <TabPanel base={base} name="chart" active={view === "chart"} className="chart-panel">
        {view === "chart" &&
          (waiting ?? (
            <div className="chart-pane" data-busy={run.isFetching}>
              <ChartOptions
                spec={spec}
                columns={columns}
                onChange={change}
                after={
                  <AdvancedOptions
                    text={advanced ?? advancedText(spec)}
                    error={advancedError}
                    open={advancedOpen}
                    onToggle={setAdvancedOpen}
                    onInput={(text) => {
                      setAdvanced(text);
                      const next = withAdvanced(spec, text);
                      if (typeof next !== "string") {
                        setSpec(next);
                      }
                    }}
                  />
                }
              />
              <ChartView ref={image} title={title} spec={spec} columns={columns} cells={cells} />
            </div>
          ))}
      </TabPanel>
      <TabPanel base={base} name="grid" active={view === "grid"} className="chart-panel">
        {view === "grid" &&
          (waiting ?? (
            <ResultGrid
              label={`Rows of ${title}`}
              columns={grid.columns}
              rows={grid.rows}
              selectable={false}
            />
          ))}
      </TabPanel>
      <TabPanel base={base} name="statement" active={view === "statement"} className="chart-panel">
        <ChartStatement chart={chart} onOpenInQuery={openInQuery} />
      </TabPanel>

      {board.dialog}
      <ConfirmDialog
        open={deleting}
        title={`Delete ${chart.title}?`}
        confirmLabel="Delete"
        busy={remove.isPending}
        onConfirm={() => remove.mutate()}
        onCancel={() => setDeleting(false)}
      >
        <p style={{ margin: 0 }}>
          {chart.saved
            ? "The chart leaves dbSelect's config file, and every dashboard it is on. Its statement is not kept anywhere else."
            : "The chart was never saved, and is gone for good, from every dashboard it is on too."}
        </p>
        {remove.error && <ErrorCallout title="The chart was not deleted" error={remove.error} />}
      </ConfirmDialog>
    </div>
  );
}
