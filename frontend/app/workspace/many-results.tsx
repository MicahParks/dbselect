import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import type { DataGridColumn } from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import { useMutation } from "@tanstack/react-query";
import { faArrowUpRightFromSquare } from "@fortawesome/sharp-solid-svg-icons/faArrowUpRightFromSquare";
import { faRotateRight } from "@fortawesome/sharp-solid-svg-icons/faRotateRight";
import { faTableCells } from "@fortawesome/sharp-solid-svg-icons/faTableCells";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { html } from "lit";
import { styleMap } from "lit/directives/style-map.js";
import { type ReactNode, useId, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ChartExport } from "~/chart/chart-export";
import type { ChartViewHandle } from "~/chart/chart-view";
import { ViewSwitch, type View } from "~/chart/view-switch";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { TabPanel, Tabs } from "~/components/tabs";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { Feature } from "~/gen/dbselect/report/v1/report_service_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { CellMenu, type MenuState } from "~/grid/cell-menu";
import { CellViewer, movedCell, type ViewerCell } from "~/grid/cell-viewer";
import { gridColumns } from "~/grid/cells";
import { exportTool } from "~/grid/export-tool";
import type { ResultGridHandle } from "~/grid/result-grid";
import { sourceTable } from "~/grid/source";
import { shownRows, StoredGrid } from "~/grid/stored-grid";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { validColor } from "~/lib/mark";
import { useNarrow } from "~/lib/narrow";
import { countUsage } from "~/lib/reporting";
import { fetchSavedConnections, identity, refreshSession, rememberConnection } from "~/lib/session";
import { countOf, formatCount, formatDuration, listOf } from "~/lib/text";
import { ranStatement } from "~/tools/export";
import { adopt } from "./adopt";
import { useWorkspace } from "./context";
import {
  answered,
  answeredOf,
  DATABASE,
  fileColumns,
  headOf,
  isOwn,
  lacking,
  ManyRows,
  mergeColumns,
  missingFrom,
  type Answer,
  type ManyColumn,
} from "./many";
import { differing, ManyList, type Only } from "./many-list";
import type { ManyRun } from "./many-runs";
import { RanWith } from "./ran-with";
import { ResultChart, useChosen } from "./result-chart";
import { tabHref, WorkspaceStore } from "./store";

/** NARROW is a pane, in rem, too narrow for the list of databases beside their rows. */
const NARROW = 44;

/** drawnColumns are the grid's: the database first and pinned, its name beside its connection's color. */
function drawnColumns(columns: ManyColumn[], answers: Answer[], narrow: boolean): DataGridColumn[] {
  const colors = new Map(answers.map((a) => [a.name, a.color]));
  const [first, ...rest] = gridColumns(
    [
      { name: DATABASE, category: TypeCategory.TEXT },
      ...columns.map((c) => ({ name: headOf(c), category: c.column.category })),
    ],
    { sortable: true, filterable: false },
  );
  const width = narrow ? 152 : 176;
  return [
    {
      ...first!,
      pinned: "left",
      width,
      minWidth: Math.min(width, first!.minWidth ?? width),
      maxWidth: narrow ? width : 320,
      formatter: (value) => {
        const name = String(value);
        const color = colors.get(name) ?? "";
        return validColor(color)
          ? html`<span class="pg-mark" style=${styleMap({ backgroundColor: color })}></span>${name}`
          : html`<span class="pg-mark pg-mark-none"></span>${name}`;
      },
    },
    ...rest,
  ];
}

/**
 * ManyResults is what a run on many databases answered: which did, their rows in one grid, and the list that
 * accounts for each.
 */
export function ManyResults({
  run,
  waiting,
  notice,
  only,
  onOnly,
  onAgain,
}: {
  run: ManyRun;
  waiting: boolean;
  notice?: ReactNode;
  only: Only;
  onOnly: (only: Only) => void;
  /** onAgain runs the statement again on what gave no answer, or on one database. */
  onAgain: (one?: Answer) => void;
}) {
  const { connection, traits } = useWorkspace();
  const base = useId();
  const pane = useRef<HTMLElement>(null);
  const grid = useRef<ResultGridHandle>(null);
  const chart = useRef<ChartViewHandle>(null);
  const narrow = useNarrow(pane, NARROW);
  const [tab, setTab] = useState<"rows" | "databases">("rows");
  const [chosen, setChosen] = useChosen();
  const [view, setView] = useState<View>("grid");
  const [viewer, setViewer] = useState<ViewerCell | null>(null);
  const [menu, setMenu] = useState<MenuState | null>(null);
  const [name, setName] = useState<string>();
  const { answers, columns } = run;
  const alone = answers.find((a) => a.name === name);
  const running = run.status === "running";

  // One shown alone keeps the run's columns, so what it lacks still shows.
  const own = useMemo(
    () => alone && new ManyRows([alone], pickedPlaces(answers, alone)),
    [alone?.name, alone?.rows, columns],
  );
  const rows = own ?? run.rows;
  const kept = own ? own.take() : run.kept;
  const settled = alone ? alone.state !== "running" : !running;
  const drawn = useMemo(
    () => drawnColumns(columns, answers, narrow),
    [columns, narrow, run.startedAt],
  );
  const files = useMemo(() => fileColumns(columns), [columns]);
  const charted = settled && kept > 0 && view === "chart";
  const cells = useMemo(() => (charted ? rows.cells() : []), [charted, rows, kept]);

  const ran = run.statement ? (ranStatement(run.sql, run.statement).text ?? run.sql) : run.sql;
  const table = useMemo(
    () => sourceTable(ran, traits?.editorDialect ?? "") ?? "table",
    [ran, traits?.editorDialect],
  );
  const names = [...run.parameters.keys()].filter((n) => !run.asWritten && ran.includes(`:${n}`));

  const failed = answers.filter((a) => a.state === "failed" || a.state === "not-run").length;
  const cancelled = answers.filter((a) => a.state === "cancelled").length;
  const cut = answers.filter((a) => a.cut).length;
  const odd = columns.filter((c) => c.lacks.length > 0 || c.mixed).length;
  const left = lacking(answers).length;
  const show = (what: Only) => {
    onOnly(what);
    setTab("databases");
  };

  const shownAlone = alone && (
    <>
      <span className="chip chip-brand chip-name">only {alone.name}</span>
      <wa-button size="s" appearance="plain" onClick={() => setName(undefined)}>
        Show all
      </wa-button>
    </>
  );
  // A narrow pane's tabs count the rows and mark the failed; one shown alone needs the bar's room for its name.
  const facts = (
    <div className="result-facts many-facts">
      <strong className="many-count">{answeredOf(answers)}</strong>
      {!narrow && <span className="many-count">{countOf(kept, "row")}</span>}
      {!narrow && shownAlone}
      {!narrow && !alone && (
        <>
          {failed > 0 && (
            <button
              type="button"
              className="chip chip-danger chip-menu"
              onClick={() => show("failed")}
            >
              {formatCount(failed)} failed
            </button>
          )}
          {!running && cancelled > 0 && (
            <button
              type="button"
              className="chip chip-warning chip-menu"
              onClick={() => show("failed")}
            >
              {formatCount(cancelled)} cancelled
            </button>
          )}
          {cut > 0 && (
            <button
              type="button"
              className="chip chip-warning chip-menu"
              onClick={() => show("cut")}
            >
              {formatCount(cut)} cut short
            </button>
          )}
          {odd > 0 && (
            <button
              type="button"
              className="chip chip-warning chip-menu"
              title="Shown for every database: one that lacks the column says so, and mixed types are shown and sorted as text."
              onClick={() => show(differing(answers, columns).length > 0 ? "differs" : "all")}
            >
              {countOf(odd, "column differs", "columns differ")}
            </button>
          )}
          {!running && failed + cancelled + cut + odd === 0 && (
            <span className="result-duration mono">{formatDuration(run.durationMs)}</span>
          )}
        </>
      )}
      <RanWith names={names} values={run.parameters} />
    </div>
  );
  const items: ToolbarItem[] = [{ id: "facts", slot: facts, grow: true, basis: 11 }];
  if (!running && left > 0) {
    items.push({
      id: "again",
      label: "Run the failed again",
      icon: faRotateRight,
      suffix: ` (${formatCount(left)})`,
      keep: 2,
      why: `Run the statement that ran, not the editor's text now, on the ${listOf([
        ...(failed > 0 ? [`${formatCount(failed)} that failed`] : []),
        ...(cancelled > 0 ? [`${formatCount(cancelled)} cancelled`] : []),
      ])}. The rest keep their rows.`,
      onSelect: () => onAgain(),
    });
  }
  if (settled && kept > 0) {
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
  const missing = alone ? "" : missingFrom(answers);
  const filename = alone
    ? `statement-1-${alone.name.replace(/[^\p{L}\p{N}._-]+/gu, "-")}`
    : answered(answers) < answers.length
      ? `statement-1-${answered(answers)}-of-${answers.length}`
      : "statement-1";
  if (charted) {
    items.push({ id: "chart-export", slot: <ChartExport chart={chart} filename={filename} /> });
  } else if (kept > 0) {
    items.push(
      exportTool(connection.engine, {
        columns: files,
        rows: (keys) => shownRows(rows, files, grid.current?.grid(), keys),
        filename,
        table,
        grid,
        paged: true,
        lacks: true,
        why: alone
          ? `the rows shown, of ${alone.name} alone`
          : `the rows shown, of ${answeredOf(answers)}`,
        onExport: () => {
          if (missing !== "") {
            notify(missing, "warning", 10_000);
          }
        },
      }),
    );
  }

  const list = (
    <ManyList
      answers={answers}
      columns={columns}
      alone={alone?.name}
      only={only}
      onOnly={onOnly}
      onAlone={(next) => {
        setName(next);
        setTab("rows");
      }}
    />
  );
  const open = (cell: { rowIndex: number; col: number }) =>
    setViewer({ columns: files, rows, rowIndex: cell.rowIndex, col: cell.col });
  const body =
    alone?.state === "failed" || alone?.state === "not-run" ? (
      <Failure answer={alone} sql={ran} running={running} onAgain={() => onAgain(alone)} />
    ) : kept === 0 ? (
      <div className="results-state">
        {!settled || alone?.state === "waiting" || alone?.state === "asking" ? (
          <div className="results-wait">
            <Busy>Waiting for the first rows</Busy>
          </div>
        ) : answered(answers) === 0 ? (
          <EmptyState
            icon={faTriangleExclamation}
            title="No database answered"
            actions={
              <wa-button size="s" appearance="outlined" onClick={() => onAgain()}>
                Run the failed again
              </wa-button>
            }
          >
            {cancelled === answers.length
              ? "The run was stopped before any did."
              : `None of the ${formatCount(answers.length)} did. The list says why, each in its database's words.`}
          </EmptyState>
        ) : (
          <EmptyState
            icon={faTableCells}
            title={
              alone
                ? `No rows in ${alone.name}`
                : `No rows in ${countOf(answered(answers), "database")}`
            }
          >
            {alone
              ? "It answered, and returned none."
              : left === 0
                ? "Every database answered, and none returned a row."
                : "None that answered returned a row."}
          </EmptyState>
        )}
      </div>
    ) : charted ? (
      <ResultChart
        ref={chart}
        columns={files}
        cells={cells}
        chosen={chosen}
        onChoose={setChosen}
        sql={ran}
        blocked="A saved chart draws one database's rows, and this statement ran on several."
      />
    ) : (
      <>
        <StoredGrid
          key={files.map((c) => c.name).join("\u0000")}
          ref={grid}
          label="Result on many databases"
          rows={rows}
          kept={kept}
          settled={settled}
          columns={files}
          drawn={drawn}
          onCellClick={open}
          onCellContextMenu={(cell, event) => setMenu({ cell, x: event.clientX, y: event.clientY })}
        />
        {cut > 0 && !running && (
          <p className="many-note text-quiet">
            Sort and filter see the {formatCount(kept)} rows kept here, not every row of every
            database.
          </p>
        )}
      </>
    );

  return (
    <section
      ref={pane}
      className="results many"
      aria-label="Results"
      data-busy={waiting}
      aria-busy={running}
    >
      {notice && <div className="results-notice">{notice}</div>}
      <div className="statement-view">
        <Toolbar label="Result" className="result-bar many-bar" items={items} />
        {run.error && (
          <div className="results-notice">
            <ErrorCallout title="The run was lost" error={run.error} />
          </div>
        )}
        {narrow ? (
          <>
            <div className="results-strip">
              <Tabs
                label="What the run answered"
                base={base}
                className="results-tabs"
                active={tab}
                onChange={setTab}
                tabs={[
                  { name: "rows", label: "Rows", count: kept },
                  {
                    name: "databases",
                    label: `Databases ${formatCount(answered(answers))} of ${formatCount(answers.length)}`,
                    icon: failed > 0 ? faTriangleExclamation : undefined,
                  },
                ]}
              />
              {shownAlone}
            </div>
            <TabPanel base={base} name="rows" active={tab === "rows"} className="results-panel">
              {body}
            </TabPanel>
            <TabPanel
              base={base}
              name="databases"
              active={tab === "databases"}
              className="results-panel"
            >
              {list}
            </TabPanel>
          </>
        ) : (
          <div className="many-parts">
            {list}
            <div className="many-rows">{body}</div>
          </div>
        )}
        <CellMenu
          state={menu}
          columns={files}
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
    </section>
  );
}

/** pickedPlaces are the merged columns of every answer, with where one of them holds each. */
function pickedPlaces(answers: Answer[], one: Answer) {
  const { columns, places } = mergeColumns(answers);
  return { columns, places: [places[answers.indexOf(one)]!] };
}

/** Failure is one database that gave no answer, in its own words, and what can be done about it. */
function Failure({
  answer,
  sql,
  running,
  onAgain,
}: {
  answer: Answer;
  sql: string;
  running: boolean;
  onAgain: () => void;
}) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const { ref, name, error, state } = answer;
  const saved = ref.connection !== "";
  const opens =
    isOwn(ref) || (saved ? ref.database === "" : can(connection, Capability.OTHER_DATABASES));
  const open = useMutation({
    mutationFn: async () => {
      if (isOwn(ref)) {
        return navigate(tabHref(connection.id, store.newQueryTab(sql)));
      }
      const opened = await client.connect({
        source: saved
          ? { case: "savedName", value: ref.connection }
          : { case: "clone", value: { connectionId: connection.id, database: ref.database } },
        readOnly: !saved && connection.readOnly,
      });
      if (!opened.connection) {
        throw new Error("The connection was not opened.");
      }
      const { id } = opened.connection;
      const { connections } = await refreshSession();
      await adopt(
        opened.connection,
        connections,
        async () => (await fetchSavedConnections()).connections,
      );
      const its = new WorkspaceStore(identity(opened.connection));
      const tab = its.newQueryTab(sql);
      its.save();
      rememberConnection(id);
      await navigate(tabHref(id, tab));
    },
  });
  return (
    <div className="results-state">
      <ErrorCallout
        title={state === "not-run" ? `${name} was not run` : `${name} failed`}
        error={error?.message ?? "It did not say why."}
        details={error}
      >
        <wa-button size="s" appearance="outlined" disabled={running} onClick={onAgain}>
          <span slot="start">
            <FontAwesomeIcon icon={faRotateRight} />
          </span>
          Run it again
        </wa-button>
        {opens && (
          <wa-button
            size="s"
            appearance="plain"
            loading={open.isPending}
            onClick={() => open.mutate()}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faArrowUpRightFromSquare} />
            </span>
            Open a query tab on {name}
          </wa-button>
        )}
      </ErrorCallout>
      {open.error && <ErrorCallout title={`${name} could not be opened`} error={open.error} />}
    </div>
  );
}
