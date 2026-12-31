import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faListCheck } from "@fortawesome/sharp-solid-svg-icons/faListCheck";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, type RefObject, useEffect } from "react";
import { Link } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, Elapsed } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar } from "~/components/toolbar";
import {
  TestDataStage,
  type TestDataCount,
  type TestDataRefusal,
} from "~/gen/dbselect/v1/test_data_pb";
import { label } from "~/lib/session";
import { countOf, formatCount, formatDuration } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { CellText } from "./column-item";
import { roughly } from "./model";
import {
  filling,
  outcomeOf,
  refusedColumn,
  standingOf,
  tookOf,
  type Run,
  type Standing,
} from "./run";
import type { TestData, TestDataState } from "./store";
import { heldText } from "./table-item";

/** RunRow is one table of a fill under way: its name, where it stands, and how many of its rows are written. */
function RunRow({ run, place, standing }: { run: Run; place: number; standing: Standing }) {
  const table = run.tables[place]!;
  const rows = Number(table.rows);
  const written = run.written[place] ?? 0;
  const took = tookOf(run, place);
  return (
    <li className="diff-group">
      <div className="diff convert-row">
        <span className="diff-object mono">{table.table}</span>
        {standing === "waiting" && <span className="chip chip-quiet">waiting</span>}
        {standing === "written" && (
          <>
            <span className="chip">written</span>
            <span className="diff-text text-quiet pair-rows">
              {countOf(rows, "row")}
              {took !== undefined && `, ${formatDuration(took)}`}
            </span>
          </>
        )}
        {(standing === "trying" || standing === "filling") && (
          <>
            <span className="chip chip-brand">
              <span className="live-dot" aria-hidden="true"></span>
              {standing}
            </span>
            {standing === "filling" && (
              <>
                <span className="diff-text text-quiet pair-rows">
                  {formatCount(written)} of {countOf(rows, "row")}
                </span>
                <wa-progress-bar
                  className="convert-row-bar"
                  label={`Filling ${table.table}`}
                  value={rows === 0 ? 100 : Math.min(100, (100 * written) / rows)}
                ></wa-progress-bar>
              </>
            )}
          </>
        )}
      </div>
    </li>
  );
}

const PARTS: [string, readonly Standing[], string][] = [
  ["Filling", ["trying", "filling"], "chip chip-brand"],
  ["Waiting", ["waiting"], "chip"],
  ["Written", ["written"], "chip"],
];

/** Counts is a table of what each table held, was given, or holds now. */
function Counts({
  caption,
  heads,
  tables,
  cells,
}: {
  caption: string;
  heads: readonly string[];
  tables: readonly TestDataCount[];
  cells: (table: TestDataCount) => readonly ReactNode[];
}) {
  return (
    <div className="data-table-scroll" tabIndex={0} role="group" aria-label={caption}>
      <table className="data-table">
        <caption>{caption}</caption>
        <thead>
          <tr>
            <th scope="col">Table</th>
            {heads.map((head) => (
              <th key={head} scope="col" className="data-table-num">
                {head}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {tables.map((t) => (
            <tr key={t.table}>
              {cells(t).map((cell, i) => (
                <td key={i} className={i === 0 ? "mono" : "data-table-num mono"}>
                  {cell}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** refusedRow says which row was refused, where the database could tell. */
function refusedRow(refusal: TestDataRefusal): string {
  const table = refusal.table || "The database";
  if (refusal.table === "") {
    return `${table} refused the fill.`;
  }
  if (refusal.trying) {
    return `${table} refused one of the 100 rows tried.`;
  }
  return refusal.row > 0n
    ? `${table} refused row ${formatCount(refusal.row)}.`
    : `${table} refused one of its rows.`;
}

/**
 * FillView is a fill while it runs, and how it ended. It is one transaction, so no table is said to be done before
 * the end, and one that was refused, cancelled, or cut off left every table as it was.
 */
export function FillView({
  heading,
  store,
  state,
  schema,
  onShow,
}: {
  /** heading takes the keyboard as a fill starts and as it ends. */
  heading: RefObject<HTMLHeadingElement | null>;
  store: TestData;
  state: TestDataState;
  schema: string;
  /** onShow shows a column in the plan. */
  onShow: (table: string, column: string) => void;
}) {
  const { connection } = useWorkspace();
  const { run, counted } = state;
  const name = label(connection);
  const going = filling(run);
  const outcome = outcomeOf(run);
  useEffect(() => heading.current?.focus(), [heading, outcome]);
  const plan = () => store.set({ view: "plan" });
  const again = () => store.question();
  const refusal = run.done?.refusal;
  const total = run.tables.reduce((sum, t) => sum + Number(t.rows), 0);
  const written = Object.values(run.written).reduce((sum, rows) => sum + rows, 0);
  const stage = run.at?.stage ?? TestDataStage.TRYING;
  const trying = stage === TestDataStage.TRYING;
  const committing = stage === TestDataStage.COMMITTING;
  const at = Math.min(run.tables.length, (run.at?.table ?? 0) + 1);
  const standings = run.tables.map((_, place) => standingOf(run, place));
  const column = refusal ? refusedColumn(refusal) : "";

  useCommands((): Command[] => {
    const group = "This test data";
    return [
      ...(run.phase === "running" && !committing
        ? [
            {
              id: "test-data:cancel",
              group,
              label: "Cancel the fill",
              icon: faBan,
              keywords: "stop abort roll back",
              run: () => store.cancel(),
            },
          ]
        : []),
      ...(going
        ? []
        : [
            {
              id: "test-data:again",
              group,
              label: "Fill again…",
              icon: faFlaskVial,
              keywords: "run repeat more rows",
              run: again,
            },
          ]),
      {
        id: "test-data:plan",
        group,
        label: "Back to the plan",
        icon: faListCheck,
        keywords: "tables columns generators change",
        run: plan,
      },
    ];
  });

  const back = (
    <wa-button size="s" appearance="outlined" onClick={plan}>
      Back to the plan
    </wa-button>
  );
  const title = {
    filled: `Filled ${countOf(run.done?.tables.length ?? 0, "table")}`,
    canceled: "The fill was cancelled",
    trial: "The trial fill was refused",
    refused: "The fill was refused",
    unstarted: "The fill did not start",
    lost: "How the fill ended is not known",
  };

  return (
    <>
      {going && (
        <div className="data-progress">
          <div className="tool-progress">
            <wa-progress-bar
              label={trying ? "Trying 100 rows a table" : "Filling"}
              indeterminate={run.tables.length === 0 || committing || run.phase === "cancelling"}
              value={
                trying
                  ? (100 * at) / Math.max(1, run.tables.length)
                  : Math.min(100, (100 * written) / Math.max(1, total))
              }
            ></wa-progress-bar>
            <span className="tool-progress-text" role="status">
              <span>
                {run.phase === "cancelling" ? (
                  <Busy timed={false}>
                    Rolling back{written > 0 ? ` ${roughly(written)} rows` : ""}…
                  </Busy>
                ) : run.tables.length === 0 ? (
                  "Starting…"
                ) : trying ? (
                  `Trying 100 rows a table: ${formatCount(at)} of ${formatCount(run.tables.length)}`
                ) : committing ? (
                  "Committing…"
                ) : stage === TestDataStage.KEYS ? (
                  "Setting the keys of tables that point at each other…"
                ) : (
                  `Table ${formatCount(at)} of ${formatCount(run.tables.length)} · ${roughly(written)} of ${roughly(total)} rows`
                )}
              </span>
              <Elapsed />
            </span>
          </div>
          <wa-button
            size="s"
            appearance="outlined"
            variant="danger"
            disabled={committing}
            loading={run.phase === "cancelling"}
            onClick={() => store.cancel()}
          >
            Cancel the fill
          </wa-button>
        </div>
      )}
      {outcome === "filled" && (
        <Toolbar
          label="After the fill"
          items={[
            {
              id: "again",
              label: "Fill again…",
              icon: faFlaskVial,
              why: "Adds as many rows again, after those now there",
              onSelect: again,
            },
            { id: "plan", label: "Back to the plan", icon: faListCheck, onSelect: plan },
          ]}
        />
      )}
      <div className="pane-scroll compare-scroll" tabIndex={-1}>
        <h2 ref={heading} tabIndex={-1} className="convert-heading">
          {outcome === "filled" && <FontAwesomeIcon icon={faCircleCheck} className="gen-kept" />}{" "}
          {outcome ? title[outcome] : `Filling ${name}`}
        </h2>
        {going && <p className="stage-note">Nothing is kept until every table is written.</p>}
        {going &&
          PARTS.map(([part, holds, chip]) => {
            const places = standings.flatMap((s, place) => (holds.includes(s) ? [place] : []));
            return (
              places.length > 0 && (
                <section key={part} className="data-part">
                  <div className="section-head">
                    <h3 className="eyebrow">{part}</h3>
                    <span className={chip}>{formatCount(places.length)}</span>
                  </div>
                  <ul className="diff-list" aria-label={`${part} tables`}>
                    {places.map((place) => (
                      <RunRow key={place} run={run} place={place} standing={standings[place]!} />
                    ))}
                  </ul>
                </section>
              )
            );
          })}
        {outcome === "unstarted" && (
          <ErrorCallout title="Nothing was written" error={run.error}>
            {back}
          </ErrorCallout>
        )}
        {(outcome === "trial" || outcome === "refused") && refusal && (
          <ErrorCallout title={refusedRow(refusal)} error={new Error(refusal.message)}>
            <div className="gen-refusal">
              <p className="stage-note">
                {outcome === "trial"
                  ? "Nothing was written: every table is as it was."
                  : "Nothing was kept: every table is as it was."}
              </p>
              {refusal.values.length > 0 && (
                <dl className="facts" aria-label="The refused row">
                  {refusal.values.map((v) => (
                    <div key={v.column} className="gen-fact">
                      <dt className="mono">{v.column}</dt>
                      <dd className="mono">
                        <CellText cell={v.value} />
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
              <div className="form-actions">
                {column !== "" && (
                  <wa-button
                    size="s"
                    appearance="outlined"
                    onClick={() => onShow(refusal.table, column)}
                  >
                    Show {column} in the plan
                  </wa-button>
                )}
                {back}
              </div>
            </div>
          </ErrorCallout>
        )}
        {outcome === "canceled" && (
          <wa-callout variant="warning" role="status">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            The fill was cancelled. Nothing was kept: every table is as it was.
            <div className="form-actions">
              <wa-button size="s" variant="brand" onClick={again}>
                Fill again…
              </wa-button>
              {back}
            </div>
          </wa-callout>
        )}
        {outcome === "lost" && (
          <>
            <ErrorCallout
              title={`dbSelect lost ${name} and cannot say how the fill ended.`}
              error={refusal ? new Error(refusal.message) : run.error}
            >
              <div className="gen-refusal">
                <p className="stage-note">
                  A fill that had not committed was rolled back by the database.
                </p>
                <div className="form-actions">
                  <wa-button
                    size="s"
                    appearance="outlined"
                    loading={state.counting}
                    onClick={() => void store.count()}
                  >
                    Count the rows
                  </wa-button>
                  {back}
                </div>
              </div>
            </ErrorCallout>
            {state.countError !== undefined && (
              <ErrorCallout title="The rows could not be counted" error={state.countError} />
            )}
            {counted && (
              <Counts
                caption="The rows there before and now"
                heads={["Held before", "Holds now"]}
                tables={run.tables}
                cells={(t) => [
                  t.table,
                  heldText(t),
                  counted[t.table] === undefined ? "" : heldText(counted[t.table]!),
                ]}
              />
            )}
          </>
        )}
        {outcome === "filled" && run.done && (
          <>
            <p className="stage-note">
              {countOf(
                run.done.tables.reduce((sum, t) => sum + Number(t.rows), 0),
                "row was",
                "rows were",
              )}{" "}
              added to {name} in {formatDuration(run.done.durationMillis)}, at{" "}
              {new Date(run.endTime).toLocaleTimeString([], {
                hour: "2-digit",
                minute: "2-digit",
              })}
              , with seed <span className="mono">{run.seed}</span>.
            </p>
            {run.done.notes.map((note) => (
              <p key={note} className="stage-note">
                {note}
              </p>
            ))}
            <Counts
              caption="What was filled"
              heads={["Held before", "Added", "Holds now"]}
              tables={run.done.tables}
              cells={(t) => [
                <Link
                  key={t.table}
                  to={tabHref(connection.id, {
                    id: "",
                    kind: "table",
                    schema,
                    name: t.table,
                  })}
                >
                  {t.table}
                </Link>,
                heldText(t),
                formatCount(t.rows),
                heldText({ ...t, heldRows: t.heldRows + t.rows }),
              ]}
            />
          </>
        )}
      </div>
    </>
  );
}
