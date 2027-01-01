import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faBug } from "@fortawesome/sharp-solid-svg-icons/faBug";
import { faCircleStop } from "@fortawesome/sharp-solid-svg-icons/faCircleStop";

import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { DebugEndReason } from "~/gen/dbselect/v1/debug_pb";
import { RunOutput } from "~/routine/run-output";
import type { QueryRun } from "~/workspace/runs";
import { frameName, leavesSays, lineOf, outcomeOf, sentence } from "./model";
import type { Live } from "./store";

const tones = {
  success: "success",
  neutral: "neutral",
  warning: "warning",
  danger: "danger",
} as const;

/**
 * DebugOutcome says once how a debugged run ended and what became of what it wrote: kept, or rolled back but for
 * what no rollback takes back.
 */
export function DebugOutcome({ live, onDismiss }: { live: Live; onDismiss: () => void }) {
  const ended = live.ended;
  const actions = (
    <wa-button size="s" appearance="plain" onClick={onDismiss}>
      Dismiss
    </wa-button>
  );
  if (!ended) {
    return (
      <div className="pane-alert">
        <ErrorCallout
          title={live.unstarted ? "The debugger did not start" : "The debugger lost the routine"}
          error={live.lost ?? ""}
        >
          {actions}
        </ErrorCallout>
      </div>
    );
  }
  const outcome = outcomeOf(ended, live.wrote, live.limit, live.noTransaction);
  const leaves = ended.kept ? "" : leavesSays(ended.notUndone);
  if (ended.reason === DebugEndReason.FAILED || ended.reason === DebugEndReason.LOST) {
    const raised = ended.frames[0];
    return (
      <div className="pane-alert">
        <ErrorCallout
          title={
            ended.reason === DebugEndReason.FAILED
              ? `${live.name} failed${raised && raised.line > 0 ? ` at ${lineOf(raised)} of ${frameName(raised)}` : ""}`
              : `${live.name}: its connection ended`
          }
          error={ended.error?.message ?? outcome.says}
          details={ended.error}
        >
          <p className="routine-alert-line">
            {ended.error ? outcome.says : ""} {leaves} {sentence(ended.left)}
          </p>
          {actions}
        </ErrorCallout>
      </div>
    );
  }
  return (
    <div className="pane-alert">
      <wa-callout variant={tones[outcome.tone]} className="debug-outcome">
        <div className="file-callout">
          <p className="routine-alert-line">
            <span className={outcome.tone === "success" ? "chip chip-success" : "chip"}>
              {outcome.word}
            </span>{" "}
            {outcome.says} {leaves && <strong>{leaves}</strong>} {sentence(ended.left)}
          </p>
          {actions}
        </div>
      </wa-callout>
    </div>
  );
}

/**
 * DebugOutput is the Output tab of a run that a debugger stepped through: what it returned as a run shows it, and
 * until it has returned, or where it was stopped first, that it has nothing to show and why.
 */
export function DebugOutput({
  live,
  run,
  name,
  onRetry,
}: {
  live: Live | undefined;
  run: QueryRun | undefined;
  name: string;
  onRetry: () => void;
}) {
  if (live && run && live.queryId === run.queryId) {
    const reason = live.ended?.reason;
    if (live.phase !== "ended" && live.phase !== "returned") {
      return (
        <div className="results-state">
          <EmptyState icon={faBug} title="Not returned yet">
            {name} is being debugged. What it returns is shown here when it has run to its end.
          </EmptyState>
        </div>
      );
    }
    if (
      live.phase === "ended" &&
      reason !== DebugEndReason.RETURNED &&
      reason !== DebugEndReason.FAILED
    ) {
      return (
        <div className="results-state">
          <EmptyState icon={faCircleStop} title="It did not return">
            {live.ended
              ? outcomeOf(live.ended, live.wrote, live.limit, live.noTransaction).says
              : "The debugger ended before the routine did."}
          </EmptyState>
        </div>
      );
    }
  }
  // A routine that has returned has said all it will, though its run lasts until what it wrote is kept or not.
  const statement = run?.statements[0];
  const settled: QueryRun | undefined =
    run && live?.phase === "returned" && run.status === "running" && live.queryId === run.queryId
      ? {
          ...run,
          status: statement?.status === "failed" ? "failed" : "done",
          durationMs: statement?.durationMs ?? BigInt(Date.now() - run.startedAt),
        }
      : run;
  return <RunOutput run={settled} name={name} onRetry={onRetry} />;
}
