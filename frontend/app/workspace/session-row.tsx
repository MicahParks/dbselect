import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { faPowerOff } from "@fortawesome/sharp-solid-svg-icons/faPowerOff";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { Fragment, useEffect, useRef } from "react";

import { countOf, formatDuration } from "~/lib/text";
import { drawnOf, inTransaction, type Chain, type Session } from "./activity";

function stateChip(s: Session): string {
  if (s.state === "active") return "chip chip-brand";
  if (inTransaction(s)) return "chip chip-warning";
  return "chip";
}

/** SessionId draws the part of a long id that tells it from the others; its whole text is there to read and copy. */
function SessionId({ id }: { id: string }) {
  const [before, drawn, after] = drawnOf(id);
  return (
    <span className="session-id">
      {before !== "" && <span className="session-id-cut session-id-before">{before}</span>}
      {drawn}
      {after !== "" && <span className="session-id-cut session-id-after">{after}</span>}
    </span>
  );
}

/**
 * SessionRow is one session: what it is doing, for how long, who it is, its statement, and the ways to stop it.
 * Where the server lists lock waits, a waiter names the sessions it waits for, each a way to that session's row,
 * and a holder how many wait behind it.
 */
export function SessionRow({
  session: s,
  chain,
  marked,
  cancels,
  terminates,
  onAsk,
  onView,
  onShow,
}: {
  session: Session;
  /** chain is the session's place among the lock waits, where it has one. */
  chain?: Chain;
  /** marked is when a waiter's link last asked for this row, 0 while it is not marked: it comes into view. */
  marked: number;
  cancels: boolean;
  terminates: boolean;
  onAsk: (session: Session, terminate: boolean) => void;
  onView: () => void;
  onShow: (holder: Session) => void;
}) {
  const row = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (marked === 0) return;
    row.current?.scrollIntoView({ block: "nearest" });
    row.current?.focus({ preventScroll: true });
  }, [marked]);
  const stoppable = s.state !== "" && s.client;
  const running = s.state === "active";
  // A root blocker holds what others wait for and waits for nothing: ending it is what frees them.
  const rootBlocker = chain !== undefined && chain.blocking > 0 && chain.holders.length === 0;
  const loud = running || rootBlocker;
  const who = [s.user, s.database].filter(Boolean).join(" @ ");
  const from = [s.application, s.address].filter(Boolean).join(" · ");
  const blocking = chain?.blocking ?? 0;
  return (
    <div
      ref={row}
      role="row"
      className="session"
      tabIndex={-1}
      data-state={s.state === "active" ? "active" : s.state === "" ? "none" : "other"}
      data-marked={marked === 0 ? undefined : true}
    >
      <div role="cell" className="session-cell session-state">
        {s.state !== "" && (
          <span className={stateChip(s)}>
            {s.state === "active" && <span className="live-dot" aria-hidden="true"></span>}
            {s.state}
          </span>
        )}
        {(s.wait !== "" || s.blockedBy.length > 0 || blocking > 0) && (
          <div className="session-wait">
            {s.wait !== "" && <span className="truncate">{s.wait}</span>}
            {s.blockedBy.length > 0 && (
              <span className="session-waits-for">
                Waiting for{" "}
                {s.blockedBy.map((id, i) => {
                  const holder = chain?.holders.find((h) => h.id === id);
                  return (
                    <Fragment key={id}>
                      {i > 0 && ", "}
                      {holder ? (
                        <button
                          type="button"
                          className="session-holder mono"
                          aria-label={`Show session ${holder.name}`}
                          title={`Show session ${holder.name}`}
                          onClick={() => onShow(holder)}
                        >
                          <SessionId id={id} />
                        </button>
                      ) : (
                        <span className="mono" title={id}>
                          <SessionId id={id} />
                        </span>
                      )}
                    </Fragment>
                  );
                })}
              </span>
            )}
            {blocking > 0 && (
              <span
                className="chip chip-danger"
                title={`${countOf(blocking, "session")} ${blocking === 1 ? "waits" : "wait"} behind this one`}
              >
                Blocking {blocking}
              </span>
            )}
          </div>
        )}
      </div>
      <div role="cell" className="session-cell session-ran mono">
        {s.ran === null ? "" : formatDuration(s.ran)}
      </div>
      <div role="cell" className="session-cell session-name mono">
        <span title={s.name}>
          <SessionId id={s.name} />
        </span>
        {s.self && (
          <span className="chip" title="One of this connection's own sessions">
            yours
          </span>
        )}
      </div>
      <div role="cell" className="session-cell session-who">
        <span className="mono truncate">{who || s.kind}</span>
        {(from !== "" || (who !== "" && s.kind !== "" && !s.client)) && (
          <span className="session-from truncate">{from || s.kind}</span>
        )}
      </div>
      <div role="cell" className="session-cell session-query">
        {s.query !== "" && (
          <button
            type="button"
            className="session-sql mono"
            title="Show the whole query"
            onClick={onView}
          >
            <span>{s.query}</span>
          </button>
        )}
      </div>
      <div role="cell" className="session-cell session-actions">
        {stoppable && cancels && s.state !== "idle" && (
          <wa-button
            size="s"
            appearance={running ? "outlined" : "plain"}
            onClick={() => onAsk(s, false)}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faBan} />
            </span>
            Cancel
            <span className="wa-visually-hidden">
              {" "}
              the query of {s.queryId ? "" : "session "}
              {s.name}
            </span>
          </wa-button>
        )}
        {stoppable && terminates && (
          <wa-button
            size="s"
            appearance={loud ? "outlined" : "plain"}
            variant={loud ? "danger" : "neutral"}
            onClick={() => onAsk(s, true)}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPowerOff} />
            </span>
            Terminate
            <span className="wa-visually-hidden"> session {s.name}</span>
          </wa-button>
        )}
      </div>
    </div>
  );
}
