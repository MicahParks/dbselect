import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faSliders } from "@fortawesome/sharp-solid-svg-icons/faSliders";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { type Command, useCommands } from "~/components/palette";
import { countOf, formatCount, formatDuration } from "~/lib/text";
import { pairName } from "./data-plan";
import type { DataCompare, DataState } from "./data-store";
import type { Frame } from "./frame";

/**
 * DataSynced is what a sync wrote, once it has: each table's rows by kind, the sequences it moved, and what it
 * left alone. The compare it was made from is spent, since the target is no longer as it was read, so the next
 * step is to compare again, which the customer starts.
 */
export function DataSynced({
  frame,
  store,
  state,
}: {
  frame: Frame;
  store: DataCompare;
  state: DataState;
}) {
  const { run, sync } = state;
  const { targetName } = frame;
  const tables = sync.done?.tables ?? [];
  const moved = sync.done?.movedSequences ?? [];
  const sequenceError = sync.done?.sequenceError ?? "";
  const written = tables.reduce((sum, t) => sum + t.inserts + t.updates + t.deletes, 0n);
  const late = tables.filter((t) => t.newDifferences > 0n);
  const altered = tables.filter((t) => t.altered > 0n);
  const alteredRows = Number(altered.reduce((sum, t) => sum + t.altered, 0n));
  const again = () => store.again();
  const change = () => store.clear();

  useCommands((): Command[] => [
    {
      id: "data:again",
      group: "This compare",
      label: "Compare again",
      detail: `${frame.sourceName} → ${targetName}`,
      icon: faArrowsRotate,
      keywords: "refresh reload read rows diff",
      run: again,
    },
    {
      id: "data:tables",
      group: "This compare",
      label: "Change the tables compared",
      icon: faSliders,
      keywords: "pick narrow columns key where setup",
      run: change,
    },
  ]);

  return (
    <div className="pane-scroll compare-scroll" tabIndex={-1}>
      <div className="data-synced enter">
        <h2 className="data-synced-title">
          <FontAwesomeIcon icon={faCircleCheck} />
          <span>
            {countOf(Number(written), "row")} written to {targetName}
          </span>
        </h2>
        <p className="stage-note">
          In one transaction, which took{" "}
          {formatDuration(Math.max(0, sync.endTime - sync.startTime))}.
        </p>
        {sequenceError !== "" && (
          <wa-callout variant="warning" role="alert">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            <strong>The rows are written, and a sequence was not moved.</strong> The next row the
            target numbers for itself may collide with an inserted one until its sequence is moved
            by hand.
            <div className="mono error-callout-message">{sequenceError}</div>
          </wa-callout>
        )}
        {late.length > 0 && (
          <wa-callout variant="warning" role="status">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            <strong>Rows came to differ after the compare, and were left alone.</strong> The sync
            wrote what was compared and checked, and nothing else: compare again to see them.
          </wa-callout>
        )}
        {altered.length > 0 && (
          <wa-callout variant="warning" role="status">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            <strong>
              A trigger changed {countOf(alteredRows, "row")} as{" "}
              {alteredRows === 1 ? "it was" : "they were"} written.
            </strong>{" "}
            What it left there is not what the source has:{" "}
            <span className="mono">
              {altered
                .map((t) => (run.tables[t.table] ? pairName(run.tables[t.table]!) : t.table))
                .join(", ")}
            </span>
            .
          </wa-callout>
        )}
        <div className="data-table-scroll">
          <table className="data-table">
            <caption>What was written</caption>
            <thead>
              <tr>
                <th scope="col">Table</th>
                <th scope="col" className="data-table-num">
                  Inserted
                </th>
                <th scope="col" className="data-table-num">
                  Updated
                </th>
                <th scope="col" className="data-table-num">
                  Deleted
                </th>
                {late.length > 0 && (
                  <th scope="col" className="data-table-num">
                    Differ since
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              {tables.map((t) => (
                <tr key={t.table}>
                  <th scope="row" className="mono">
                    {run.tables[t.table] ? pairName(run.tables[t.table]!) : t.table}
                  </th>
                  <td className="data-table-num mono">{formatCount(t.inserts)}</td>
                  <td className="data-table-num mono">{formatCount(t.updates)}</td>
                  <td className="data-table-num mono">{formatCount(t.deletes)}</td>
                  {late.length > 0 && (
                    <td className="data-table-num mono">{formatCount(t.newDifferences)}</td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {moved.length > 0 && (
          <div className="data-table-scroll">
            <table className="data-table">
              <caption>Sequences moved past the inserted rows</caption>
              <thead>
                <tr>
                  <th scope="col">Column</th>
                  <th scope="col" className="data-table-num">
                    Next number
                  </th>
                </tr>
              </thead>
              <tbody>
                {moved.map((m) => (
                  <tr key={`${m.table} ${m.column}`}>
                    <th scope="row" className="mono">
                      {m.table}.{m.column}
                    </th>
                    <td className="data-table-num mono">{m.next}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <p className="stage-note">
          The compare these rows came from is spent: {targetName} is no longer as it was read.
          Nothing is compared again until you say so.
        </p>
        <div className="form-actions">
          <wa-button variant="brand" className="cta" onClick={again}>
            <span slot="start">
              <FontAwesomeIcon icon={faArrowsRotate} />
            </span>
            Compare again
          </wa-button>
          <wa-button appearance="outlined" onClick={change}>
            Change tables
          </wa-button>
        </div>
      </div>
    </div>
  );
}
