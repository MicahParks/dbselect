import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faBan } from "@fortawesome/sharp-solid-svg-icons/faBan";
import { faPowerOff } from "@fortawesome/sharp-solid-svg-icons/faPowerOff";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { formatDuration } from "~/lib/text";
import { inTransaction, type Session } from "./activity";

function stateChip(s: Session): string {
  if (s.state === "active") return "chip chip-brand";
  if (inTransaction(s)) return "chip chip-warning";
  return "chip";
}

/** SessionRow is one session: what it is doing, for how long, who it is, its statement, and the ways to stop it. */
export function SessionRow({
  session: s,
  cancels,
  terminates,
  onAsk,
  onView,
}: {
  session: Session;
  cancels: boolean;
  terminates: boolean;
  onAsk: (session: Session, terminate: boolean) => void;
  onView: () => void;
}) {
  const stoppable = s.state !== "" && s.client;
  const running = s.state === "active";
  const who = [s.user, s.database].filter(Boolean).join(" @ ");
  const from = [s.application, s.address].filter(Boolean).join(" · ");
  return (
    <div
      role="row"
      className="session"
      data-state={s.state === "active" ? "active" : s.state === "" ? "none" : "other"}
    >
      <div role="cell" className="session-cell session-state">
        {s.state !== "" && (
          <span className={stateChip(s)}>
            {s.state === "active" && <span className="live-dot" aria-hidden="true"></span>}
            {s.state}
          </span>
        )}
        {s.wait !== "" && <span className="session-wait truncate">{s.wait}</span>}
      </div>
      <div role="cell" className="session-cell session-ran mono">
        {s.ran === null ? "" : formatDuration(s.ran)}
      </div>
      <div role="cell" className="session-cell session-name mono">
        <span>{s.name}</span>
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
            appearance={running ? "outlined" : "plain"}
            variant={running ? "danger" : "neutral"}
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
