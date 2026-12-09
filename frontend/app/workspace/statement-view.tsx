import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { Code, ConnectError } from "@connectrpc/connect";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faCircleStop } from "@fortawesome/sharp-solid-svg-icons/faCircleStop";
import { faLocationCrosshairs } from "@fortawesome/sharp-solid-svg-icons/faLocationCrosshairs";
import { faTableCells } from "@fortawesome/sharp-solid-svg-icons/faTableCells";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useMemo, useRef, useState } from "react";

import { ChartExport } from "~/chart/chart-export";
import { ChartOptions } from "~/chart/chart-options";
import { ChartView, type ChartViewHandle } from "~/chart/chart-view";
import { SaveChart } from "~/chart/save-chart";
import { blankSpec, cellsOf, guessSpec, type Spec } from "~/chart/spec";
import { ViewSwitch, type View } from "~/chart/view-switch";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { gridColumns } from "~/grid/cells";
import { CellMenu, type MenuState } from "~/grid/cell-menu";
import { CellViewer, type ViewerCell, movedCell } from "~/grid/cell-viewer";
import { exportTool } from "~/grid/export-tool";
import { ResultGrid, type ResultGridHandle } from "~/grid/result-grid";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { ExplainMode } from "~/gen/dbselect/v1/dbselect_service_pb";
import { QueryErrorSchema, type QueryError } from "~/gen/dbselect/v1/result_pb";
import { countUsage } from "~/lib/reporting";
import { formatCount, formatDuration, utf16Index } from "~/lib/text";
import { useUnit, useWorkspace } from "./context";
import type { ErrorPlace } from "./error-place";
import { PlanView } from "./plan-tree";
import type { QueryRun } from "./runs";
import { numbered, type ResultView } from "./views";

function failureOf(error: QueryError): ConnectError {
  return new ConnectError(
    `${error.severity || "ERROR"}: ${error.message}`,
    Code.Unknown,
    undefined,
    [{ desc: QueryErrorSchema, value: error }],
  );
}

/**
 * StatementView is one tab of a run's results: a statement's failure, its plan, what it changed, or its rows, as a
 * grid or a chart. alone is a run's one view, whose failure needs no number.
 */
export function StatementView({
  view: shown,
  run,
  place,
  alone,
}: {
  view: ResultView;
  run: QueryRun;
  place?: ErrorPlace;
  alone?: boolean;
}) {
  const { statement, result, status } = shown;
  const { engine } = useWorkspace().connection;
  const unit = useUnit();
  const tip = useId();
  const [viewer, setViewer] = useState<ViewerCell | null>(null);
  const [menu, setMenu] = useState<MenuState | null>(null);
  const [view, setView] = useState<View>("grid");
  const [chosen, setChosen] = useState<{ columns: string; spec: Spec }>();
  const columnsKey = result?.columns.map((c) => c.name).join("\u0000") ?? "";
  const spec = chosen?.columns === columnsKey ? chosen.spec : undefined;
  const grid = useRef<ResultGridHandle>(null);
  const chart = useRef<ChartViewHandle>(null);
  const rows = result?.rows;
  const gridRows = result?.gridRows ?? [];
  const cells = useMemo(() => cellsOf(rows ?? []), [rows]);
  const drawable =
    run.explain === ExplainMode.UNSPECIFIED &&
    status === "done" &&
    result !== undefined &&
    result.rows.length > 0;
  const charted = drawable && view === "chart";
  const resultColumns = result?.columns;
  const columns = useMemo(
    () => (resultColumns ? gridColumns(resultColumns, { sortable: true, filterable: false }) : []),
    [resultColumns],
  );
  const failure = useMemo(
    () => (statement.error ? failureOf(statement.error) : undefined),
    [statement.error],
  );
  const filename = shown.several
    ? `statement-${statement.index + 1}-result-${(result?.result ?? 0) + 1}`
    : `statement-${statement.index + 1}`;
  const label = shown.several
    ? `Result ${(result?.result ?? 0) + 1} of statement ${statement.index + 1}`
    : `Result of statement ${statement.index + 1}`;
  const reading = status === "running" && run.status === "running";
  const stopped = status === "running" && run.status !== "running";

  if (status === "failed" && failure) {
    if (run.status === "cancelled") {
      return (
        <div className="results-state">
          <EmptyState icon={faCircleStop} title="Cancelled">
            You stopped the {unit}
            {run.durationMs === undefined ? "" : ` after ${formatDuration(run.durationMs)}`}.
            <span className="mono results-said">{statement.error?.message}</span>
          </EmptyState>
        </div>
      );
    }
    return (
      <div className="results-state">
        <ErrorCallout
          title={alone ? `The ${unit} failed` : `${numbered(unit, statement.index)} failed`}
          error={failure}
        >
          {place && (
            <wa-button size="s" appearance="outlined" onClick={place.show}>
              <span slot="start">
                <FontAwesomeIcon icon={faLocationCrosshairs} />
              </span>
              Go to line {formatCount(place.line)}, column {formatCount(place.column)}
            </wa-button>
          )}
        </ErrorCallout>
      </div>
    );
  }
  if (statement.plan) {
    return (
      <PlanView
        plan={statement.plan}
        duration={statement.durationMs}
        analyze={run.explain === ExplainMode.ANALYZE}
      />
    );
  }
  if (!result) {
    return (
      <div className="results-state">
        {reading ? (
          <div className="results-wait">
            <Busy>Waiting for the database</Busy>
          </div>
        ) : stopped ? (
          <EmptyState icon={faCircleStop} title="Stopped">
            The run ended before this {unit} did.
          </EmptyState>
        ) : (
          <EmptyState
            icon={faCircleCheck}
            title={`${formatCount(statement.rowsAffected)} ${statement.rowsAffected === 1n ? "row" : "rows"} affected`}
          >
            <span className="result-facts results-done">
              {statement.commandTag && (
                <span className="chip chip-success">{statement.commandTag}</span>
              )}
              <span className="result-duration mono">{formatDuration(statement.durationMs)}</span>
            </span>
          </EmptyState>
        )}
      </div>
    );
  }

  const facts = (
    <div className="result-facts">
      {reading && <Busy timed={false}>Reading</Busy>}
      <span className="result-count">
        <strong>{formatCount(shown.rowCount)}</strong> {shown.rowCount === 1n ? "row" : "rows"}
        {reading ? " so far" : ""}
      </span>
      {status === "done" && statement.commandTag && (
        <span className="chip chip-success result-tag">{statement.commandTag}</span>
      )}
      {statement.status === "done" && (
        <span className="result-duration mono">{formatDuration(statement.durationMs)}</span>
      )}
      {result.truncated && (
        <>
          <span id={tip} className="chip chip-warning" tabIndex={0}>
            <FontAwesomeIcon icon={faTriangleExclamation} />
            first {formatCount(result.rows.length)} shown
          </span>
          <wa-tooltip for={tip}>
            dbSelect keeps the first rows of a result and counts the rest. Change “Rows kept from a
            query” in the settings to keep more.
          </wa-tooltip>
        </>
      )}
      {stopped && <span className="chip chip-warning">stopped</span>}
    </div>
  );
  const items: ToolbarItem[] = [{ id: "facts", slot: facts, grow: true, basis: 5 }];
  if (drawable) {
    items.push({
      id: "view",
      slot: (
        <ViewSwitch
          view={view}
          onChange={(next) => {
            if (next === "chart") countUsage(Feature.CHARTS_DRAWN);
            setView(next);
          }}
        />
      ),
    });
  }
  if (charted) {
    items.push({ id: "chart-export", slot: <ChartExport chart={chart} filename={filename} /> });
  } else if (gridRows.length > 0) {
    items.push(
      exportTool(engine, {
        columns: result.columns,
        rows: gridRows,
        filename,
        table: "table",
        grid,
      }),
    );
  }
  const head = <Toolbar label="Result" className="result-bar" items={items} />;

  if (charted) {
    const columns = result.columns;
    const drawn =
      spec ?? guessSpec(columns) ?? blankSpec(ChartType.BAR, columns[0]?.name ?? "", []);
    const from = utf16Index(run.sql, statement.offset);
    return (
      <div className="statement-view">
        {head}
        <div className="chart-pane">
          <ChartOptions
            spec={drawn}
            columns={columns}
            onChange={(next) => setChosen({ columns: columnsKey, spec: next })}
          >
            <SaveChart
              sql={run.sql.slice(from, utf16Index(run.sql, statement.offset + statement.length))}
              spec={drawn}
              blocked={
                shown.several
                  ? "A saved chart draws a statement of one result set, and this one returns several."
                  : undefined
              }
            />
          </ChartOptions>
          <ChartView
            ref={chart}
            title={drawn.y.length > 0 ? `${drawn.y.join(", ")} by ${drawn.x}` : "Chart"}
            spec={drawn}
            columns={columns}
            cells={cells}
          />
        </div>
      </div>
    );
  }
  if (gridRows.length === 0) {
    return (
      <div className="statement-view">
        {head}
        <div className="results-state">
          {reading ? (
            <div className="results-wait">
              <Busy>Waiting for the first rows</Busy>
            </div>
          ) : (
            <EmptyState icon={faTableCells} title="No rows">
              The {unit} ran and returned none.{" "}
              <span className="mono results-columns">
                {result.columns.map((c) => c.name).join(", ")}
              </span>
            </EmptyState>
          )}
        </div>
      </div>
    );
  }
  const open = (cell: { rowIndex: number; col: number }) =>
    setViewer({
      columns: result.columns,
      rows: gridRows,
      rowIndex: cell.rowIndex,
      col: cell.col,
    });
  return (
    <div className="statement-view">
      {head}
      <ResultGrid
        ref={grid}
        label={label}
        columns={columns}
        rows={gridRows}
        selectable
        onCellClick={open}
        onCellContextMenu={(cell, event) => setMenu({ cell, x: event.clientX, y: event.clientY })}
      />
      <CellMenu state={menu} columns={result.columns} onClose={() => setMenu(null)} onView={open} />
      <CellViewer
        cell={viewer}
        onClose={() => setViewer(null)}
        onMove={(dr, dc) => setViewer((v) => v && movedCell(v, dr, dc))}
      />
    </div>
  );
}
