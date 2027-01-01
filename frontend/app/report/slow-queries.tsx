import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { faArrowDown } from "@fortawesome/sharp-solid-svg-icons/faArrowDown";
import { faArrowUp } from "@fortawesome/sharp-solid-svg-icons/faArrowUp";
import { faStopwatch } from "@fortawesome/sharp-solid-svg-icons/faStopwatch";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMemo, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import type { IndexReport, QueryStatistic } from "~/gen/dbselect/v1/index_report_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import type { GridRow } from "~/grid/cells";
import { CellViewer, movedCell, type ViewerCell } from "~/grid/cell-viewer";
import { engineName } from "~/lib/engine";
import { typed } from "~/lib/events";
import { countOf, formatCount } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import {
  dayText,
  mayLack,
  millisText,
  openedText,
  queryKey,
  queryMatches,
  sortedQueries,
  type QuerySort,
} from "./model";
import { toggled, useReport, type ReportStore } from "./store";

/** SHOWN is the most statements drawn at once. */
const SHOWN = 50;

const columns = [
  "id",
  "database",
  "user",
  "calls",
  "rows",
  "total time",
  "mean time",
  "longest call",
  "query",
].map((name) => ({ name, dataType: "text", category: TypeCategory.TEXT }));

function viewed(q: QueryStatistic, i: number): GridRow {
  return {
    __i: i,
    c0: q.id,
    c1: q.database,
    c2: q.username,
    c3: formatCount(q.calls),
    c4: formatCount(q.rows),
    c5: millisText(q.totalMillis),
    c6: millisText(q.meanMillis),
    c7: q.maxMillis > 0 ? millisText(q.maxMillis) : "",
    c8: q.query,
  };
}

const figures: { key: QuerySort; label: string; short: string }[] = [
  { key: "total", label: "Total time", short: "Total" },
  { key: "mean", label: "Mean", short: "Mean" },
  { key: "calls", label: "Calls", short: "Calls" },
];

const clock = (at: Timestamp | undefined) =>
  at ? timestampDate(at).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" }) : "";

/** SlowQueries are the statements that took the server longest, since its counters began or in a measured minute. */
export function SlowQueries({
  report,
  store,
  onPlan,
}: {
  report: IndexReport;
  store: ReportStore;
  /** onPlan plans one query for the indexes it lacks, undefined where the engine says them itself. */
  onPlan?: (q: QueryStatistic) => void;
}) {
  const { connection, store: tabs } = useWorkspace();
  const navigate = useNavigate();
  const { sort, needle, withText, measuring, planning } = useReport(store);
  const [viewer, setViewer] = useState<ViewerCell | null>(null);
  const statistics = measuring.found ?? report.queries;
  const found = useMemo(
    () =>
      sortedQueries(
        (statistics?.queries ?? []).filter((q) => queryMatches(q, needle)),
        sort,
      ).slice(0, SHOWN),
    [statistics, needle, sort],
  );
  const rows = useMemo(() => found.map(viewed), [found]);
  const since = report.queries?.sinceTime;
  const engine = engineName(connection.engine);
  const measured = measuring.found;
  const open = (q: QueryStatistic) =>
    void navigate(
      tabHref(
        connection.id,
        tabs.newQueryTab(openedText(q, connection.engine, connection.serverVersion)),
      ),
    );
  const sorter = ({ key, label }: (typeof figures)[number]) => (
    <div
      key={key}
      role="columnheader"
      className="slow-cell slow-figure"
      aria-sort={sort.key === key ? (sort.down ? "descending" : "ascending") : "none"}
    >
      <button
        type="button"
        className="session-sort"
        onClick={() => store.set({ sort: { key, down: sort.key === key ? !sort.down : true } })}
      >
        {label}
        {sort.key === key && <FontAwesomeIcon icon={sort.down ? faArrowDown : faArrowUp} />}
      </button>
    </div>
  );
  return (
    <section className="report-section" aria-labelledby="report-queries">
      <div className="section-head">
        <h2 id="report-queries" tabIndex={-1}>
          Slowest queries
        </h2>
        {statistics && <span className="chip">{formatCount(found.length)}</span>}
        {measured && (
          <span className="chip chip-brand">
            only {clock(measured.sinceTime)} to {clock(measured.readTime)}
          </span>
        )}
        {statistics && (
          <div className="section-head-actions">
            <wa-select
              className="slow-sort"
              size="s"
              label="Sort by"
              value={sort.key}
              onChange={(e) => store.set({ sort: { key: typed(e) as QuerySort, down: true } })}
            >
              {figures.map(({ key, label }) => (
                <wa-option key={key} value={key}>
                  {label}
                </wa-option>
              ))}
            </wa-select>
            {measured && !measuring.busy && (
              <wa-button
                size="s"
                appearance="plain"
                onClick={() => store.set({ measuring: { busy: false } })}
              >
                {since ? `Show since ${dayText(since)}` : "Show everything kept"}
              </wa-button>
            )}
            {measuring.busy ? (
              <>
                <Busy>Measuring for one minute…</Busy>
                <wa-button size="s" appearance="outlined" onClick={() => store.stopMeasuring()}>
                  Cancel
                </wa-button>
              </>
            ) : (
              <wa-button
                size="s"
                appearance="outlined"
                title="Read the counters twice, a minute apart, and show only that minute"
                onClick={() => void store.measure()}
              >
                <span slot="start">
                  <FontAwesomeIcon icon={faStopwatch} />
                </span>
                Measure now
              </wa-button>
            )}
          </div>
        )}
      </div>
      {measuring.error !== undefined && (
        <ErrorCallout
          title="The statements could not be measured"
          error={measuring.error}
          onRetry={() => void store.measure()}
        />
      )}
      {!statistics ? (
        <p className="stage-note">Query statistics were not read.</p>
      ) : found.length === 0 ? (
        <p className="stage-note">
          {needle.trim() !== "" && statistics.queries.length > 0
            ? `No statement matches “${needle.trim()}”.`
            : measured
              ? "No statement ran in that minute."
              : since
                ? `No statement has run since ${dayText(since)}.`
                : "The server lists no statement."}
        </p>
      ) : (
        <div className="slow" role="table" aria-label="Slowest queries">
          <div role="rowgroup" className="slow-group">
            <div role="row" className="slow-row slow-head">
              <div role="columnheader" className="slow-cell">
                <span className="wa-visually-hidden">In the file</span>
              </div>
              {figures.map(sorter)}
              <div role="columnheader" className="slow-cell">
                Query
              </div>
              <div role="columnheader" className="slow-cell">
                <span className="wa-visually-hidden">Open</span>
              </div>
            </div>
          </div>
          <div role="rowgroup" className="slow-group">
            {found.map((q, i) => {
              const key = queryKey(q);
              const line = q.query.replace(/\s+/g, " ").trim();
              const values = [
                millisText(q.totalMillis),
                millisText(q.meanMillis),
                formatCount(q.calls),
              ];
              return (
                <div role="row" className="slow-row" key={key}>
                  <div role="cell" className="slow-cell slow-box">
                    <wa-checkbox
                      size="s"
                      title="Include the text of this query in the file"
                      checked={withText.has(key)}
                      onInput={(e) =>
                        store.set({
                          withText: toggled(withText, key, (e.target as WaCheckbox).checked),
                        })
                      }
                    >
                      <span className="wa-visually-hidden">
                        Include the text of this query in the file
                      </span>
                    </wa-checkbox>
                  </div>
                  {figures.map(({ key: figure, short }, at) => (
                    <div role="cell" className="slow-cell slow-figure" key={figure}>
                      <span className="slow-label" aria-hidden="true">
                        {short}
                      </span>
                      <span className="mono">{values[at]}</span>
                    </div>
                  ))}
                  <div role="cell" className="slow-cell slow-query">
                    <button
                      type="button"
                      className="slow-sql mono"
                      title="Read the whole statement"
                      onClick={() =>
                        setViewer({ columns, rows, rowIndex: i, col: columns.length - 1 })
                      }
                    >
                      {line}
                    </button>
                  </div>
                  <div role="cell" className="slow-cell slow-open">
                    {onPlan && mayLack(q) && (
                      <wa-button
                        size="s"
                        appearance="outlined"
                        title="Plan this query, without running it, to see which index it lacks"
                        disabled={running(planning)}
                        onClick={() => onPlan(q)}
                      >
                        Suggest indexes
                      </wa-button>
                    )}
                    <wa-button size="s" appearance="outlined" onClick={() => open(q)}>
                      <span slot="start">
                        <FontAwesomeIcon icon={faTerminal} />
                      </span>
                      Open in a query tab
                    </wa-button>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
      {statistics && statistics.dropped > 0n && (
        <p className="stage-note">
          {engine} let go of its least run statements {countOf(Number(statistics.dropped), "time")}{" "}
          to make room, so one that ran may be missing.
        </p>
      )}
      {statistics && statistics.unlisted > 0n && (
        <p className="stage-note">
          {countOf(Number(statistics.unlisted), "call")} are counted together: {engine} kept no text
          for them.
        </p>
      )}
      {statistics?.wholeServer && (
        <p className="stage-note">
          {statistics.source} lists the statements of every database of the server.
        </p>
      )}
      <CellViewer
        cell={viewer}
        onClose={() => setViewer(null)}
        onMove={(dr, dc) => setViewer((v) => (v ? movedCell(v, dr, dc) : v))}
      />
    </section>
  );
}
