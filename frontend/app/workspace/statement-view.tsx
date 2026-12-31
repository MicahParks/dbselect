import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { Code, ConnectError } from "@connectrpc/connect";
import { faCaretDown } from "@fortawesome/sharp-solid-svg-icons/faCaretDown";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faCircleStop } from "@fortawesome/sharp-solid-svg-icons/faCircleStop";
import { faLocationCrosshairs } from "@fortawesome/sharp-solid-svg-icons/faLocationCrosshairs";
import { faTableCells } from "@fortawesome/sharp-solid-svg-icons/faTableCells";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { use, useId, useMemo, useRef, useState } from "react";

import { ChartExport } from "~/chart/chart-export";
import { ChartOptions } from "~/chart/chart-options";
import { ChartView, type ChartViewHandle } from "~/chart/chart-view";
import { SaveChart } from "~/chart/save-chart";
import { blankSpec, guessSpec, type Spec } from "~/chart/spec";
import { ViewSwitch, type View } from "~/chart/view-switch";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { Reasoned, Toolbar, type ToolbarItem } from "~/components/toolbar";
import { CellMenu, type MenuState } from "~/grid/cell-menu";
import { CellViewer, type ViewerCell, movedCell } from "~/grid/cell-viewer";
import { ExportAll, exportTool } from "~/grid/export-tool";
import type { ResultGridHandle } from "~/grid/result-grid";
import { sourceTable } from "~/grid/source";
import { shownRows, STORED_PAGE, StoredGrid } from "~/grid/stored-grid";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { ExplainMode } from "~/gen/dbselect/v1/dbselect_service_pb";
import { QueryErrorSchema, type QueryError } from "~/gen/dbselect/v1/result_pb";
import { selectedValue } from "~/lib/events";
import { countUsage } from "~/lib/reporting";
import { formatCount, formatDuration, utf16Index } from "~/lib/text";
import { ranStatement } from "~/tools/export";
import { useUnit, useWorkspace } from "./context";
import type { ErrorPlace } from "./error-place";
import { PlanView } from "./plan-view";
import { RanWith } from "./ran-with";
import type { QueryRun, StatementRun } from "./runs";
import { numbered, type ResultView } from "./views";

function failureOf(error: QueryError): ConnectError {
  return new ConnectError(
    error.severity ? `${error.severity}: ${error.message}` : error.message,
    Code.Unknown,
    undefined,
    [{ desc: QueryErrorSchema, value: error }],
  );
}

/**
 * StatementView is one tab of a run's results: a statement's failure, its plan, what it changed, or its rows, as a
 * grid or a chart. alone is a run's one view, whose failure needs no number. onCountAll runs a statement again to
 * count every row of a result that was read only to the rows kept.
 */
export function StatementView({
  view: shown,
  run,
  place,
  alone,
  onCountAll,
}: {
  view: ResultView;
  run: QueryRun;
  place?: ErrorPlace;
  alone?: boolean;
  onCountAll?: (statement: StatementRun) => void;
}) {
  const { statement, result, status } = shown;
  const { connection, traits } = useWorkspace();
  const { engine } = connection;
  const unit = useUnit();
  const tip = useId();
  const keptLabel = useId();
  const [viewer, setViewer] = useState<ViewerCell | null>(null);
  const [menu, setMenu] = useState<MenuState | null>(null);
  const [view, setView] = useState<View>("grid");
  const [chosen, setChosen] = useState<{ columns: string; spec: Spec }>();
  const columnsKey = result?.columns.map((c) => c.name).join("\u0000") ?? "";
  const spec = chosen?.columns === columnsKey ? chosen.spec : undefined;
  const grid = useRef<ResultGridHandle>(null);
  const chart = useRef<ChartViewHandle>(null);
  const rows = result?.rows;
  const kept = result?.kept ?? 0;
  const drawable =
    run.explain === ExplainMode.UNSPECIFIED &&
    status === "done" &&
    result !== undefined &&
    kept > 0;
  const charted = drawable && view === "chart";
  // A chart's cells are made when it is drawn: a grid reads the rows from their store.
  const cells = useMemo(() => (charted && rows ? rows.cells() : []), [charted, rows, kept]);
  const failure = useMemo(
    () => (statement.error ? failureOf(statement.error) : undefined),
    [statement.error],
  );
  // What an INSERT of the result's rows names: their table, where the statement selects from that one alone.
  const dialect = traits?.editorDialect ?? "";
  const table = useMemo(
    () => sourceTable(ranStatement(run.sql, statement).text ?? "", dialect) ?? "table",
    [run.sql, statement.offset, statement.length, dialect],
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
          title={
            statement.refused
              ? "Nothing ran"
              : alone
                ? `The ${unit} failed`
                : `${numbered(unit, statement.index)} failed`
          }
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
    return <PlanView plan={statement.plan} duration={statement.durationMs} tabId={run.tabId} />;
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
              <RanWith names={statement.parameters} values={run.parameters} />
            </span>
          </EmptyState>
        )}
      </div>
    );
  }

  const first = (
    <>
      <FontAwesomeIcon icon={faTriangleExclamation} />
      <span id={keptLabel} className="result-kept">
        first {formatCount(kept)} shown
      </span>
    </>
  );
  // What a result with rows past the ones shown offers of them, a menu on its chip.
  const more: { id: string; label: string; why: string; onSelect: () => void }[] = [];
  // A run that asked for every row and was still stopped is at the database's own limit: asking again gets no further.
  if (result.capped && !run.countAll && onCountAll && run.status !== "running") {
    more.push({
      id: "count-all",
      label: "Count all",
      why: `Runs the ${unit} again and reads it to its end`,
      onSelect: () => onCountAll(statement),
    });
  }
  const everyRow = use(ExportAll);
  if (everyRow) {
    more.push({
      id: "export-all",
      label: "Export all rows to file…",
      why: `Runs the ${unit} again and writes every row to a file`,
      onSelect: everyRow,
    });
  }
  const facts = (
    <div className="result-facts">
      {reading && <Busy timed={false}>Reading</Busy>}
      <span className="result-count">
        <strong>
          {formatCount(shown.rowCount)}
          {shown.capped ? "+" : ""}
        </strong>{" "}
        {shown.rowCount === 1n && !shown.capped ? "row" : "rows"}
        {reading ? " so far" : ""}
      </span>
      {status === "done" && statement.commandTag && (
        <span
          className={`chip chip-success result-tag${statement.scripted ? " result-tag-command" : ""}`}
        >
          {statement.commandTag}
        </span>
      )}
      {statement.status === "done" && (
        <span className="result-duration mono">{formatDuration(statement.durationMs)}</span>
      )}
      {result.truncated && (
        <>
          {more.length === 0 ? (
            <span id={tip} className="chip chip-warning" tabIndex={0}>
              {first}
            </span>
          ) : (
            <wa-dropdown
              size="s"
              onwa-select={(e) => more.find((m) => m.id === selectedValue(e))?.onSelect()}
            >
              <button
                id={tip}
                slot="trigger"
                type="button"
                className="chip chip-warning chip-menu"
                aria-labelledby={keptLabel}
              >
                {first}
                <FontAwesomeIcon icon={faCaretDown} />
              </button>
              {more.map((m) => (
                <wa-dropdown-item key={m.id} value={m.id}>
                  <Reasoned why={m.why}>{m.label}</Reasoned>
                </wa-dropdown-item>
              ))}
            </wa-dropdown>
          )}
          {/* wa-tooltip finds its anchor once, as it connects: a new anchor needs a new tooltip. */}
          <wa-tooltip key={more.length === 0 ? "chip" : "menu"} for={tip}>
            {!result.capped
              ? "dbSelect keeps the first rows of a result and counts the rest."
              : run.countAll
                ? "The database sends no more of this result than these rows, and no count of the rest."
                : "dbSelect read the first rows of the result and stopped the statement there, so the rest are not counted."}{" "}
            Change “Rows kept from a query” in the settings to keep more.
          </wa-tooltip>
        </>
      )}
      {stopped && <span className="chip chip-warning">stopped</span>}
      <RanWith names={statement.parameters} values={run.parameters} />
    </div>
  );
  // A result with rows past the ones shown keeps room for its count and its chip, which a narrow bar draws as a mark,
  // and one that ran with parameters for the chip that counts them.
  const basis = (result.truncated ? 10 : 5) + (statement.parameters.length > 0 ? 8 : 0);
  const items: ToolbarItem[] = [{ id: "facts", slot: facts, grow: true, basis }];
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
  } else if (kept > 0) {
    items.push(
      exportTool(engine, {
        columns: result.columns,
        rows: (keys) => shownRows(result.rows, result.columns, grid.current?.grid(), keys),
        filename,
        table,
        grid,
        paged: kept > STORED_PAGE,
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
                  : statement.scripted
                    ? "A saved chart runs one SQL statement by itself. This is a command, or takes a variable the script sets."
                    : statement.parameters.length > 0
                      ? "A saved chart can't ask for a value. Put the value into the query."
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
  if (kept === 0) {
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
      rows: result.rows,
      rowIndex: cell.rowIndex,
      col: cell.col,
    });
  return (
    <div className="statement-view">
      {head}
      <StoredGrid
        ref={grid}
        label={label}
        rows={result.rows}
        kept={kept}
        settled={!reading}
        columns={result.columns}
        onCellClick={open}
        onCellContextMenu={(cell, event) => setMenu({ cell, x: event.clientX, y: event.clientY })}
      />
      <CellMenu
        state={menu}
        columns={result.columns}
        table={table}
        onClose={() => setMenu(null)}
        onView={open}
      />
      <CellViewer
        cell={viewer}
        onClose={() => setViewer(null)}
        onMove={(dr, dc) => setViewer((v) => v && movedCell(v, dr, dc))}
      />
    </div>
  );
}
