import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faCircleStop } from "@fortawesome/sharp-solid-svg-icons/faCircleStop";
import { faStop } from "@fortawesome/sharp-solid-svg-icons/faStop";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

import { Busy } from "~/components/feedback";
import { formatDuration } from "~/lib/text";
import type { QueryRun } from "./runs";

/** Settled is what the bar says of a run that ended. */
export type Settled = Pick<QueryRun, "queryId" | "status" | "durationMs" | "statementCount"> & {
  statements?: QueryRun["statements"];
};

/**
 * QueryStatus is the query toolbar's end: while a run has lasted long enough to say so, the wait and Cancel, at
 * the bar's end and never in Run's place, where a double click would cancel; else the last run's outcome, fresh
 * where it ended while the tab was open.
 */
export function QueryStatus({
  waiting,
  going = "running…",
  cancelling,
  onCancel,
  settled,
  fresh,
}: {
  waiting: boolean;
  /** going is what the wait says of the run. */
  going?: ReactNode;
  cancelling: boolean;
  onCancel: () => void;
  settled: Settled | undefined;
  fresh: boolean;
}) {
  return (
    <span className="query-status">
      {waiting ? (
        <>
          <Busy>{cancelling ? "cancelling…" : going}</Busy>
          <wa-button
            className="query-cancel"
            size="s"
            variant="danger"
            appearance="outlined"
            loading={cancelling}
            onClick={onCancel}
          >
            <FontAwesomeIcon icon={faStop} />
            <span className="query-cancel-label">Cancel</span>
          </wa-button>
        </>
      ) : (
        settled && <RunStatus key={settled.queryId} run={settled} fresh={fresh} />
      )}
    </span>
  );
}

function RunStatus({ run, fresh }: { run: Settled; fresh: boolean }) {
  const took = formatDuration(run.durationMs ?? 0);
  const outcome = fresh ? "query-outcome fresh" : "query-outcome";
  switch (run.status) {
    case "running":
      return null;
    case "cancelled":
      return (
        <span className={`${outcome} cancelled`} role="status">
          <FontAwesomeIcon icon={faCircleStop} />
          <span className="query-outcome-words">cancelled after </span>
          {took}
        </span>
      );
    case "failed":
      return (
        <span className={`${outcome} failed`} role="status">
          <FontAwesomeIcon icon={faTriangleExclamation} />
          <span className="query-outcome-words">
            {run.statements?.some((s) => s.unheard) ? "no answer after " : "failed after "}
          </span>
          {took}
        </span>
      );
    case "done":
      return (
        <span className={outcome} role="status">
          <FontAwesomeIcon icon={faCheck} />
          {run.statementCount && run.statementCount > 1 ? (
            <span className="query-outcome-words">{run.statementCount} statements in </span>
          ) : null}
          {took}
        </span>
      );
  }
}
