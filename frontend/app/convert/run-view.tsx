import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/progress-bar/progress-bar.js";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { faListCheck } from "@fortawesome/sharp-solid-svg-icons/faListCheck";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type ReactNode, useEffect, useRef } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Elapsed } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import {
  ConversionStage,
  type ConversionTable,
  type ConvertedTable,
} from "~/gen/dbselect/v1/convert_pb";
import { countOf, formatCount, formatDuration, listOf } from "~/lib/text";
import { useDrop } from "./drop";
import { changedText, made } from "./model";
import { converting, type Conversion, type ConvertState, type Going, type Run } from "./store";
import type { Names } from "./view";

/** Standing is where a table of a run stands. */
type Standing = "failed" | "stopped" | "converting" | "waiting" | "done";

/** standingOf is where the table at a place stands: by what was made of it, else by how far the run is at it. */
export function standingOf(run: Run, place: number): Standing {
  const converted = run.tables[place];
  if (converted) {
    if (converted.error === "") {
      return "done";
    }
    return run.done?.canceled && run.cut.includes(place) ? "stopped" : "failed";
  }
  return run.going[place] && converting(run) ? "converting" : "waiting";
}

/** useFocused puts the keyboard on a view's heading as the view is shown. */
export function useFocused() {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => heading.current?.focus(), []);
  return heading;
}

function tableName(table: ConversionTable): ReactNode {
  return (
    <span className="diff-object mono">
      {table.source === table.target ? table.target : `${table.source} → ${table.target}`}
    </span>
  );
}

/** keysText counts what is made beside a table's columns: "adding 3 indexes and 2 keys". */
function keysText(table: ConversionTable): string {
  const keys = table.uniqueKeys + table.foreignKeys;
  const parts = [
    table.indexes > 0 && countOf(table.indexes, "index", "indexes"),
    keys > 0 && countOf(keys, "key"),
    table.checks > 0 && countOf(table.checks, "check"),
  ].filter((part) => part !== false);
  return parts.length === 0 ? "finishing" : `adding ${listOf(parts)}`;
}

/** RunRow is one table of a run: its name, where it stands, and what there is to say of that. */
export function RunRow({
  table,
  converted,
  going,
  standing,
  ended,
  names,
}: {
  table: ConversionTable;
  converted: ConvertedTable | undefined;
  going: Going | undefined;
  standing: Standing;
  /** ended is a run that is over, where a table still waiting was never started. */
  ended: boolean;
  names: Names;
}) {
  const copying = going?.stage === ConversionStage.ROWS;
  const changed = converted ? changedText([converted]) : "";
  return (
    <li className="diff-group">
      <div className="diff convert-row">
        {tableName(table)}
        {standing === "waiting" ? (
          <span className="chip chip-quiet">{ended ? "not started" : "waiting"}</span>
        ) : standing === "converting" ? (
          <>
            <span className="chip chip-brand">
              <span className="live-dot" aria-hidden="true"></span>
              {copying ? "copying" : going?.stage === ConversionStage.CREATE ? "making" : "indexes"}
            </span>
            <span className="diff-text text-quiet pair-rows">
              {copying || going?.stage === ConversionStage.CREATE
                ? `${formatCount(going.rows)}${table.rows < 0 ? "" : ` of about ${formatCount(Math.round(table.rows))}`} rows`
                : keysText(table)}
            </span>
            {copying && (
              <wa-progress-bar
                className="convert-row-bar"
                label={`Copying ${table.source}`}
                indeterminate={table.rows <= 0}
                value={
                  table.rows <= 0
                    ? undefined
                    : Math.min(100, (100 * Number(going.rows)) / table.rows)
                }
              ></wa-progress-bar>
            )}
          </>
        ) : standing === "done" && converted ? (
          <>
            <span className="chip chip-success">done</span>
            <span className="diff-text text-quiet pair-rows">
              {countOf(Number(converted.rows), "row")}, {formatDuration(converted.durationMillis)}
              {changed !== "" && `, ${changed}`}
            </span>
            {converted.nextNumber !== "" && (
              <span className="diff-text text-quiet">next number {converted.nextNumber}</span>
            )}
            {converted.leftBehind.length > 0 && (
              <ul className="data-notes">
                {converted.leftBehind.map((r, i) => (
                  <li key={i}>
                    <span className="chip chip-warning">left behind</span>
                    <span>
                      The {r.kind} <span className="mono">{r.name}</span>
                      {r.reason !== "" && `: ${r.reason}`}
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </>
        ) : (
          converted &&
          (standing === "stopped" ? (
            <>
              <span className="chip chip-warning">stopped</span>
              <span className="diff-text text-quiet">
                {converted.created
                  ? `It was being copied, and is in ${names.target} as far as it got.`
                  : `It was half copied and was dropped from ${names.target}.`}
              </span>
            </>
          ) : (
            <>
              <span className="chip chip-danger">failed</span>
              <div className="table-failure">
                <div className="mono error-callout-message">{converted.error}</div>
                <span className="text-quiet">
                  {converted.created
                    ? `It is in ${names.target} as far as it got.`
                    : `It is not in ${names.target}: nothing of it was kept.`}
                </span>
              </div>
            </>
          ))
        )}
      </div>
    </li>
  );
}

const PARTS: [Standing, string, string][] = [
  ["failed", "Failed", "chip chip-danger"],
  ["stopped", "Stopped", "chip chip-warning"],
  ["converting", "Converting", "chip chip-brand"],
  ["waiting", "Waiting", "chip"],
  ["done", "Done", "chip chip-success"],
];

/**
 * RunView is a conversion while it runs and once it stopped short: how far it is, each table by where it
 * stands, and what a cancel or a failure left in the target.
 */
export function RunView({
  store,
  state,
  names,
}: {
  store: Conversion;
  state: ConvertState;
  names: Names;
}) {
  const { run } = state;
  const heading = useFocused();
  const drop = useDrop(store, state, names);
  const going = converting(run);
  const tables = run.plan?.tables ?? [];
  const standings = tables.map((_, place) => standingOf(run, place));
  const whole = tables.filter((_, place) => made(run.tables[place])).length;
  const failed = standings.filter((s) => s === "failed").length;
  const waiting = standings.filter((s) => s === "waiting").length;
  const estimate = tables.reduce((sum, t) => sum + Math.max(0, t.rows), 0);
  const copied = tables.reduce(
    (sum, _, place) => sum + Number(run.tables[place]?.rows ?? run.going[place]?.rows ?? 0n),
    0,
  );
  const at = Math.min(tables.length, Object.keys(run.tables).length + 1);
  const ended = run.phase === "done";
  const dropped = run.dropped.length > 0;
  const rest = tables.length - whole;
  const stopped = tables.flatMap((t, place) =>
    standings[place] === "stopped" && !run.tables[place]?.created ? [t.target] : [],
  );
  const counts = [
    `${countOf(whole, "table is", "tables are")} whole in ${names.target} and ${whole === 1 ? "stays" : "stay"}.`,
    stopped.length > 0 &&
      `${listOf(stopped)} ${stopped.length === 1 ? "was" : "were"} half copied and ${stopped.length === 1 ? "was" : "were"} dropped.`,
    failed > 0 && `${countOf(failed, "table")} failed.`,
    waiting > 0 && `${countOf(waiting, "was", "were")} not started.`,
  ]
    .filter((part) => part !== false)
    .join(" ");

  useCommands((): Command[] => [
    ...(run.phase === "running"
      ? [
          {
            id: "convert:cancel",
            group: "This conversion",
            label: "Cancel the conversion",
            icon: faBan,
            keywords: "stop abort",
            run: () => store.cancel(),
          },
        ]
      : []),
    ...(ended && rest > 0
      ? [
          {
            id: "convert:rest",
            group: "This conversion",
            label: "Convert the rest",
            icon: faRightLongToLine,
            keywords: "again retry remaining",
            run: () => store.rest(),
          },
        ]
      : []),
    ...(ended
      ? [
          {
            id: "convert:plan",
            group: "This conversion",
            label: "Back to the plan",
            icon: faListCheck,
            keywords: "tables columns types change",
            run: () => store.set({ view: "plan" }),
          },
        ]
      : []),
  ]);

  const actions = ended && (
    <div className="form-actions">
      {rest > 0 && (
        <wa-button size="s" variant="brand" onClick={() => store.rest()}>
          Convert the rest
        </wa-button>
      )}
      <wa-button size="s" appearance="outlined" onClick={() => store.set({ view: "plan" })}>
        Back to the plan
      </wa-button>
      {drop.able && (
        <wa-button size="s" appearance="outlined" variant="danger" onClick={drop.ask}>
          Drop the tables this made…
        </wa-button>
      )}
    </div>
  );

  return (
    <>
      {going && (
        <div className="data-progress">
          <div className="tool-progress">
            <wa-progress-bar
              label="Converting"
              indeterminate={estimate <= 0 && tables.length === 0}
              value={
                estimate > 0
                  ? Math.min(100, (100 * copied) / estimate)
                  : tables.length > 0
                    ? (100 * Object.keys(run.tables).length) / tables.length
                    : undefined
              }
            ></wa-progress-bar>
            <span className="tool-progress-text" role="status">
              <span>
                {run.phase === "cancelling"
                  ? "Cancelling: the table being copied is dropped…"
                  : `Table ${at} of ${tables.length} · ${formatCount(copied)}${estimate > 0 ? ` of about ${formatCount(Math.round(estimate))}` : ""} rows`}
              </span>
              <Elapsed />
            </span>
          </div>
          <wa-button
            size="s"
            appearance="outlined"
            variant="danger"
            disabled={run.phase === "cancelling"}
            onClick={() => store.cancel()}
          >
            Cancel the conversion
          </wa-button>
        </div>
      )}
      <div className="pane-scroll compare-scroll data-results" tabIndex={-1}>
        <h2 ref={heading} tabIndex={-1} className="convert-heading">
          {going
            ? `Converting ${names.source} into ${names.target}`
            : dropped && !drop.able
              ? "Converted, then dropped"
              : run.done?.canceled
                ? "The conversion was cancelled"
                : whole === tables.length && tables.length > 0
                  ? `Converted ${countOf(whole, "table")}`
                  : "The conversion stopped"}
        </h2>
        {ended && dropped && (
          <wa-callout variant="neutral" role="status">
            The {countOf(run.dropped.length, "table")} this conversion made{" "}
            {run.dropped.length === 1 ? "was" : "were"} dropped from {names.target}.{actions}
          </wa-callout>
        )}
        {ended && !dropped && run.done?.canceled && (
          <wa-callout variant="warning" role="status">
            <span slot="icon">
              <FontAwesomeIcon icon={faTriangleExclamation} />
            </span>
            <strong>The conversion was cancelled.</strong> {counts}
            {actions}
          </wa-callout>
        )}
        {ended && !dropped && run.done && !run.done.canceled && run.done.error !== "" && (
          <ErrorCallout title="The conversion stopped" error={new Error(run.done.error)}>
            <p className="stage-note">{counts}</p>
            {actions}
          </ErrorCallout>
        )}
        {ended && !dropped && !run.done && (
          <ErrorCallout
            title={`dbSelect lost ${names.target} and cannot say how the conversion ended`}
            error={run.error}
          >
            <p className="stage-note">
              Convert the rest plans again: a table that is in {names.target} already is named
              there, and is never written over.
            </p>
            {actions}
          </ErrorCallout>
        )}
        {ended && !dropped && run.done && !run.done.canceled && run.done.error === "" && (
          <wa-callout variant={whole === 0 ? "danger" : "neutral"} role="status">
            {whole === 0 ? <strong>No table was converted.</strong> : counts}
            {actions}
          </wa-callout>
        )}
        {run.done?.notes.map((note) => (
          <p key={note} className="stage-note">
            {note}
          </p>
        ))}
        {PARTS.map(([standing, title, chip]) => {
          const places = standings.flatMap((s, place) => (s === standing ? [place] : []));
          return (
            places.length > 0 && (
              <section key={standing} className="data-part">
                <div className="section-head">
                  <h3 className="eyebrow">
                    {ended && standing === "waiting" ? "Not started" : title}
                  </h3>
                  <span className={chip}>{formatCount(places.length)}</span>
                </div>
                <ul className="diff-list" aria-label={`${title} tables`}>
                  {places.map((place) => (
                    <RunRow
                      key={place}
                      table={tables[place]!}
                      converted={run.tables[place]}
                      going={run.going[place]}
                      standing={standing}
                      ended={ended}
                      names={names}
                    />
                  ))}
                </ul>
              </section>
            )
          );
        })}
      </div>
      {drop.dialog}
    </>
  );
}
