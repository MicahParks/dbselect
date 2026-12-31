import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";

import { ErrorCallout } from "~/components/error-callout";
import { JobOutcome, type ServerTime } from "~/gen/dbselect/v1/server_job_pb";
import { autofocus } from "~/lib/autofocus";
import { own } from "~/lib/events";
import { clockText, type JobChange, jobName, outcomes } from "./server-jobs";

const words = {
  run: {
    label: "Run job now",
    leave: "Don't run it",
    go: "Run now",
    refused: "The job was not started",
  },
  disable: {
    label: "Disable job",
    leave: "Leave it enabled",
    go: "Disable",
    refused: "The job was not disabled",
  },
  enable: {
    label: "Enable job",
    leave: "Leave it disabled",
    go: "Enable",
    refused: "The job was not enabled",
  },
};

function sentence({ job, what }: JobChange, server: string, read: ServerTime | undefined): string {
  const name = jobName(job);
  switch (what) {
    case "run":
      return [
        `${name} starts now on ${server}, outside its schedule, and goes on if dbSelect is closed.`,
        !job.enabled && "It is disabled. This runs it once and leaves it disabled.",
        job.running &&
          (job.lastRun?.outcome === JobOutcome.RUNNING && job.lastRun.startTime
            ? `It is running now, since ${clockText(job.lastRun.startTime, read)}.`
            : "It is running now."),
      ]
        .filter(Boolean)
        .join(" ");
    case "disable":
      return [
        `${name} stops running on its schedule until it is enabled again. A run under way goes on.`,
        job.nextRunTime && `Its next run would have been ${clockText(job.nextRunTime, read)}.`,
      ]
        .filter(Boolean)
        .join(" ");
    default:
      return `${name} runs on its schedule again.`;
  }
}

/** JobDialog asks before a job is run, disabled, or enabled, and shows why where the server refuses. */
export function JobDialog({
  asked,
  server,
  read,
  pending,
  error,
  onConfirm,
  onClose,
  onRefresh,
}: {
  asked: JobChange | null;
  server: string;
  read: ServerTime | undefined;
  pending: boolean;
  error: Error | null;
  onConfirm: (asked: JobChange) => void;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const say = words[asked?.what ?? "run"];
  const job = asked?.job;
  const last = job?.lastRun;
  const command = job?.steps
    .map((s) => s.command)
    .join("\n\n")
    .trim();
  return (
    <wa-dialog
      label={say.label}
      className="job-dialog"
      open={asked !== null}
      light-dismiss
      onwa-hide={own((event) => {
        // The dialog asks before every close, its caller's too: asked is still set only for the customer's.
        if (pending && asked) event.preventDefault();
      })}
      onwa-after-hide={own(onClose)}
    >
      {asked && job && (
        <div className="wa-stack wa-gap-s">
          <p style={{ margin: 0 }}>{sentence(asked, server, read)}</p>
          <dl className="facts session-facts">
            {job.owner !== "" && (
              <>
                <dt>Owner</dt>
                <dd className="mono">{job.owner}</dd>
              </>
            )}
            <dt>Last run</dt>
            <dd>
              {last
                ? [outcomes[last.outcome].word, clockText(last.startTime, read)]
                    .filter((s) => s !== "")
                    .join(", ")
                : "never ran"}
            </dd>
            <dt>Next run</dt>
            <dd>{job.nextRunTime ? clockText(job.nextRunTime, read) : "not scheduled"}</dd>
          </dl>
          {command && (
            <pre className="session-statement mono" tabIndex={0} aria-label="What it runs">
              {command}
            </pre>
          )}
          {error && (
            <ErrorCallout title={say.refused} error={error}>
              <wa-button size="s" appearance="plain" onClick={onRefresh}>
                Refresh
              </wa-button>
            </ErrorCallout>
          )}
        </div>
      )}
      <wa-button
        slot="footer"
        appearance="plain"
        ref={autofocus}
        disabled={pending}
        onClick={onClose}
      >
        {say.leave}
      </wa-button>
      <wa-button
        slot="footer"
        variant={asked?.what === "disable" ? "danger" : "brand"}
        loading={pending}
        onClick={() => asked && onConfirm(asked)}
      >
        {say.go}
      </wa-button>
    </wa-dialog>
  );
}
