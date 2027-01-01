import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronUp } from "@fortawesome/sharp-solid-svg-icons/faChevronUp";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useId, useRef, useState } from "react";

import { Busy } from "~/components/feedback";
import type { AcrossSource, PlanAcrossResponse } from "~/gen/dbselect/v1/across_pb";
import { client, connectionsNeeded, errorMessage } from "~/lib/api";
import { markOf } from "~/lib/mark";
import { persist, persisted } from "~/lib/persist";
import { countOf, listOf } from "~/lib/text";
import { askedAt, howOf, howWords, large, largeWords, tableOf, totalsOf } from "./model";
import { useColors } from "./open";
import { OpenSources } from "./open-sources";
import { ReadsList } from "./reads";

/** Asked is the text a plan is asked for: a selection, or the tab's text and where its cursor is. */
export interface Asked {
  sql: string;
  /** cursor is a code point offset of sql, which names the statement there. */
  cursor?: number;
}

/** Planned is what a statement would ask of each connection, or why that cannot be said. */
export interface Planned {
  plan: PlanAcrossResponse | undefined;
  error: unknown;
  /** closed are the saved connections the statement names that are not open. */
  closed: string[] | undefined;
  /** stale is a plan of an earlier text, shown while this text's is read, or has none. */
  stale: boolean;
  reading: boolean;
}

/**
 * usePlan asks what a statement would send to each connection. Nothing runs: the databases are asked for their
 * estimates alone. stamp changes when a connection opens or closes, and the plan is read again.
 */
export function usePlan(connectionId: string, asked: Asked | undefined, stamp: string): Planned {
  const blank = asked === undefined || asked.sql.trim() === "";
  const query = useQuery({
    queryKey: ["acrossPlan", connectionId, asked?.sql, asked?.cursor, stamp],
    queryFn: ({ signal }) =>
      client.planAcross({ connectionId, sql: asked?.sql ?? "", cursor: asked?.cursor }, { signal }),
    enabled: !blank,
    retry: false,
    staleTime: 15_000,
    gcTime: 60_000,
    placeholderData: keepPreviousData,
  });
  // A text being typed is often no statement yet: the last plan stays under why, and nothing jumps.
  const last = useRef<PlanAcrossResponse>(undefined);
  if (blank) {
    last.current = undefined;
    return { plan: undefined, error: undefined, closed: undefined, stale: false, reading: false };
  }
  if (query.data) {
    last.current = query.data;
  }
  const failed = query.isError && !query.isFetching;
  const closed = failed ? connectionsNeeded(query.error) : undefined;
  return {
    plan: failed ? (closed ? undefined : last.current) : query.data,
    error: failed ? query.error : undefined,
    closed,
    stale: failed || query.isPlaceholderData,
    reading: query.isFetching,
  };
}

const OPEN_KEY = "dbselect.acrossPlan";

/** usePlanOpen is whether the plan is unfolded, which is kept. */
export function usePlanOpen(): [boolean, () => void] {
  const [open, setOpen] = useState(() => persisted(OPEN_KEY) !== "shut");
  const turn = () => {
    persist(OPEN_KEY, open ? "shut" : "open");
    setOpen(!open);
  };
  return [open, turn];
}

/**
 * PlanPanel stands under the editor of a query across connections: one line that says how many tables of how many
 * connections the statement at the cursor reads, and unfolded, each read in order.
 */
export function PlanPanel({
  planned,
  sources,
  blank,
  open,
  onTurn,
  onOpened,
}: {
  planned: Planned;
  sources: AcrossSource[];
  /** blank is an editor with no statement to plan. */
  blank: boolean;
  open: boolean;
  onTurn: () => void;
  /** onOpened is told that a closed connection was opened. */
  onOpened: () => void;
}) {
  const body = useId();
  const colorOf = useColors();
  const { plan, error, closed } = planned;
  const reads = plan?.reads ?? [];
  const totals = totalsOf(reads);
  const asks = error ? undefined : plan?.tooLarge;
  const words = asks && largeWords(asks, sources);
  const asked = asks ? askedAt(asks) : -1;
  const message = error ? errorMessage(error) : "";
  const unreadable = (name: string) => sources.some((s) => s.name === name && s.unreadable !== "");
  return (
    <section
      className="across-plan"
      aria-label="Plan"
      data-open={open}
      data-stale={planned.stale || undefined}
    >
      <div className="across-plan-bar">
        <button
          type="button"
          className="across-plan-toggle"
          aria-expanded={open}
          aria-controls={open && !blank ? body : undefined}
          onClick={onTurn}
        >
          <FontAwesomeIcon icon={open ? faChevronDown : faChevronUp} fixedWidth />
          <span className="eyebrow">Plan</span>
        </button>
        <div className="across-plan-line" aria-live="polite">
          {blank ? (
            <span className="text-quiet across-plan-blank">
              What each connection is asked shows here as you write.
            </span>
          ) : error ? (
            <span className="across-plan-fault truncate" title={message}>
              <FontAwesomeIcon icon={faTriangleExclamation} />
              {closed
                ? closed.every(unreadable)
                  ? `${listOf(closed)} can't be read`
                  : `${listOf(closed)} ${closed.length === 1 ? "is" : "are"} not open`
                : "No plan yet"}
            </span>
          ) : plan ? (
            <>
              <span className="across-plan-count">
                {countOf(totals.tables, "table")} of {countOf(totals.connections, "connection")}
                {words && (
                  <span className="wa-visually-hidden">
                    . A run asks first: {words.size} of {words.table} are read.
                  </span>
                )}
              </span>
              <span className="across-plan-chips">
                {reads.map((read, i) => {
                  const how = howOf(read);
                  return (
                    <span
                      key={i}
                      className={`chip chip-name across-plan-chip${large(read) || i === asked ? " chip-warning" : ""}`}
                      title={`${tableOf(read, sources)}: ${howWords[how].long}`}
                    >
                      <span
                        className="mark-swatch"
                        aria-hidden="true"
                        {...markOf(
                          colorOf({ connectionId: read.connectionId, name: read.connection }),
                        )}
                      ></span>
                      <span className="truncate">{tableOf(read, sources)}</span>
                      <span className="across-plan-how">{howWords[how].short}</span>
                    </span>
                  );
                })}
              </span>
            </>
          ) : (
            <Busy timed={false}>Reading the plan</Busy>
          )}
        </div>
        {asks && (
          <span className="chip chip-warning across-plan-asks">
            <FontAwesomeIcon icon={faTriangleExclamation} />
            asks first
          </span>
        )}
      </div>
      {open && !blank && (
        <div id={body} className="across-plan-body">
          {error !== undefined && (
            <div className="across-plan-error">
              {!closed && <p className="mono">{message}</p>}
              {closed ? (
                <OpenSources names={closed} onOpened={onOpened} />
              ) : (
                <p className="text-quiet">
                  {plan
                    ? "The plan below is the last one that could be read."
                    : "The plan is of the statement at the cursor. It shows once the statement can be read."}
                </p>
              )}
            </div>
          )}
          {plan && (
            <div className="across-plan-reads">
              {words && (
                <div className="across-plan-large" role="note">
                  <FontAwesomeIcon icon={faTriangleExclamation} />
                  <p>
                    <strong>
                      {words.size.charAt(0).toUpperCase() + words.size.slice(1)} of {words.table}{" "}
                      are read
                      {words.held ? " and held in memory" : ""}.
                    </strong>{" "}
                    {words.filter}
                  </p>
                </div>
              )}
              {plan.notices.length > 0 && <Notices notices={plan.notices} />}
              <ReadsList reads={reads} sources={sources} phase="plan" asked={asked} />
            </div>
          )}
        </div>
      )}
    </section>
  );
}

/** Notices are the sentences a statement's plan or run says of its comparisons: what may differ between databases. */
export function Notices({ notices }: { notices: string[] }) {
  return (
    <ul className="across-notices" aria-label="Notices">
      {notices.map((notice) => (
        <li key={notice}>{notice}</li>
      ))}
    </ul>
  );
}
