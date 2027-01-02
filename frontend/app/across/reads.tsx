import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faMemory } from "@fortawesome/sharp-solid-svg-icons/faMemory";
import { faMerge } from "@fortawesome/sharp-solid-svg-icons/faMerge";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { CSSProperties } from "react";

import type { AcrossSource, SourceRead } from "~/gen/dbselect/v1/across_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { engineName } from "~/lib/engine";
import { markOf } from "~/lib/mark";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { ASKS_FROM, expects, howOf, howWords, large, tableOf, type How } from "./model";
import { useColors, useLetters } from "./open";

/** Phase is when the reads are shown: before a run, during it, or after. */
export type Phase = "plan" | "live" | "done";

/** The dialect each engine's statement is colored in, where it is not SQLite's. */
const DIALECTS: Partial<Record<Engine, string>> = {
  [Engine.POSTGRESQL]: "PostgreSQL",
  [Engine.MYSQL]: "MySQL",
  [Engine.MARIADB]: "MySQL",
  [Engine.SQLSERVER]: "MSSQL",
  [Engine.ORACLE]: "PLSQL",
};

const icons: Record<How, typeof faKey | undefined> = {
  once: undefined,
  keys: faKey,
  whole: faMemory,
};

/** The meter's scale: a decade a step up to ten times the size a run asks about. */
const DECADES = Math.log10(ASKS_FROM * 10);

/** share is where a count of rows stands on the meter, from 0 to 1. */
function share(rows: number): number {
  return rows <= 0 ? 0 : Math.min(1, Math.max(0.04, Math.log10(rows + 1) / DECADES));
}

/** took is what a read has brought so far: its rows, their size, and how often its connection was asked. */
function took(read: SourceRead): string {
  const parts = [`${formatCount(read.rows)} ${read.rows === 1n ? "row" : "rows"}`];
  if (read.bytes > 0n) {
    parts.push(formatBytes(read.bytes));
  }
  if (read.times > 1n) {
    parts.push(`asked ${countOf(Number(read.times), "time")}`);
  }
  return parts.join(" · ");
}

/**
 * ReadsList is what one statement asks of each connection, in the order it asks: whose table, how its rows come,
 * how many, and the statement the connection is sent, as it is sent. Before a run the counts are the databases'
 * estimates; during and after it they are what came.
 */
export function ReadsList({
  reads,
  sources,
  phase,
  asked = -1,
}: {
  reads: SourceRead[];
  sources: AcrossSource[];
  phase: Phase;
  /** asked is the read a run asks about first, which is marked as a large table held in memory is. */
  asked?: number;
}) {
  const colorOf = useColors();
  const lettersOf = useLetters();
  return (
    <ol className="reads" aria-label="What each connection is asked">
      {reads.map((read, i) => {
        const how = howOf(read);
        const source = sources.find(
          (s) => s.connectionId === read.connectionId || s.name === read.connection,
        );
        const engine = source?.engine ?? Engine.UNSPECIFIED;
        const asks = large(read) || i === asked;
        const icon = icons[how];
        const counted = phase !== "plan";
        const rows = counted ? Number(read.rows) : read.estimatedRows;
        const expected = expects(read);
        return (
          <li key={i} className="read" data-how={how} data-large={asks || undefined}>
            <span className="read-step" aria-hidden="true">
              {i + 1}
            </span>
            <div className="read-body">
              <div className="read-head">
                <span
                  className="mark-swatch"
                  aria-hidden="true"
                  {...markOf(colorOf({ connectionId: read.connectionId, name: read.connection }))}
                ></span>
                <strong className="mono read-table">{tableOf(read, sources)}</strong>
                <span
                  className={`chip read-how${asks ? " chip-warning" : ""}`}
                  title={howWords[how].long}
                >
                  {asks ? (
                    <FontAwesomeIcon icon={faTriangleExclamation} />
                  ) : (
                    icon && <FontAwesomeIcon icon={icon} />
                  )}
                  {howWords[how].short}
                </span>
              </div>
              <div className="read-facts">
                <span className="read-source">
                  <span className="engine-mark read-engine" aria-hidden="true">
                    {lettersOf({ connectionId: read.connectionId, name: read.connection, engine })}
                  </span>
                  <span className="truncate">
                    {read.connection}
                    <span className="wa-visually-hidden">, {engineName(engine)}</span>
                  </span>
                </span>
                <span className="read-size">
                  {rows >= 0 && (
                    <span
                      className="read-meter"
                      data-hollow={(how === "keys" && !counted) || undefined}
                      aria-hidden="true"
                      style={{ "--read-share": share(rows) } as CSSProperties}
                    ></span>
                  )}
                  {counted ? (
                    <span className="read-rows">
                      {phase === "live" && !read.ended && (
                        <span className="live-dot" aria-hidden="true"></span>
                      )}
                      {read.ended && phase === "live" && <FontAwesomeIcon icon={faCheck} />}
                      {took(read)}
                    </span>
                  ) : (
                    <span className="read-rows">{expected || "size not known"}</span>
                  )}
                </span>
              </div>
              {read.sql === "" ? (
                <p className="read-file">
                  Read from the file on this machine: no statement is sent.
                </p>
              ) : (
                <SqlText
                  text={read.sql}
                  dialect={DIALECTS[engine] ?? "SQLite"}
                  label={`Sent to ${read.connection}`}
                  className="read-sql"
                />
              )}
              {read.kept.length > 0 && (
                <ul className="read-kept">
                  {read.kept.map((why) => (
                    <li key={why}>{why}</li>
                  ))}
                </ul>
              )}
            </div>
          </li>
        );
      })}
      <li className="read read-join">
        <span className="read-step" aria-hidden="true">
          <FontAwesomeIcon icon={faMerge} />
        </span>
        <div className="read-body">
          {reads.length > 1
            ? "dbSelect joins the rows on this machine."
            : "dbSelect does the rest on this machine."}
        </div>
      </li>
    </ol>
  );
}
