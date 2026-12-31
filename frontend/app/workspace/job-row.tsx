import "@awesome.me/webawesome-pro/dist/components/button/button.js";

import type { ServerJob, ServerTime } from "~/gen/dbselect/v1/server_job_pb";
import {
  clockText,
  type JobChange,
  jobName,
  jobSchedule,
  localText,
  outcomes,
  took,
} from "./server-jobs";

/** LastRun is how a job's last run went: a word as well as a color, when it was, and a failure's first line. */
function LastRun({ job, read }: { job: ServerJob; read: ServerTime | undefined }) {
  const run = job.lastRun;
  if (!run) return <span className="chip chip-quiet">never ran</span>;
  const { word, chip } = outcomes[run.outcome];
  const at = clockText(run.startTime, read);
  return (
    <>
      <span
        className={chip}
        title={
          word === "result not kept"
            ? "The server keeps when it last ran, and not how it went"
            : undefined
        }
      >
        {job.running && <span className="live-dot" aria-hidden="true"></span>}
        {word}
      </span>
      <span className="job-when" title={localText(run.startTime)}>
        {job.running
          ? at && `since ${at}`
          : [at, took(run.runDuration)].filter((s) => s !== "").join(" · ")}
      </span>
    </>
  );
}

/** JobButtons are what can be asked of a job, each off with its reason where it cannot be. */
export function JobButtons({
  job,
  runs,
  stopped,
  why,
  onAsk,
  slot,
}: {
  job: ServerJob;
  /** runs is a server that runs a job outside its schedule. */
  runs: boolean;
  /** stopped says why a run would not start, or nothing. */
  stopped: string;
  /** why says why nothing may be asked of any job, or nothing. */
  why: string;
  onAsk: (change: JobChange) => void;
  slot?: string;
}) {
  const refusal = why || job.refusal;
  const what = job.enabled ? "disable" : "enable";
  return (
    <>
      {runs && (
        <wa-button
          slot={slot}
          size="s"
          appearance="outlined"
          disabled={(refusal || stopped) !== ""}
          title={refusal || stopped || undefined}
          onClick={() => onAsk({ job, what: "run" })}
        >
          Run now<span className="wa-visually-hidden"> {jobName(job)}</span>
        </wa-button>
      )}
      <wa-button
        slot={slot}
        size="s"
        appearance="plain"
        disabled={refusal !== ""}
        title={refusal || undefined}
        onClick={() => onAsk({ job, what })}
      >
        {job.enabled ? "Disable" : "Enable"}
        <span className="wa-visually-hidden"> {jobName(job)}</span>
      </wa-button>
    </>
  );
}

/** JobRow is one job: how it last went, what it is, when it runs, and what can be asked of it. */
export function JobRow({
  job,
  read,
  runs,
  stopped,
  why,
  onAsk,
  onOpen,
}: {
  job: ServerJob;
  read: ServerTime | undefined;
  runs: boolean;
  stopped: string;
  why: string;
  onAsk: (change: JobChange) => void;
  onOpen: () => void;
}) {
  const command = job.steps[0]?.command.trim().split("\n")[0] ?? "";
  const schedule = jobSchedule(job);
  const error = job.running ? "" : (job.lastRun?.message.trim().split("\n")[0] ?? "");
  return (
    <div role="row" className="job" data-off={!job.enabled || undefined}>
      <div role="cell" className="job-cell job-last">
        <LastRun job={job} read={read} />
        {error !== "" && outcomes[job.lastRun!.outcome].word === "failed" && (
          <span className="job-error mono" title={job.lastRun?.message}>
            {error}
          </span>
        )}
      </div>
      <div role="cell" className="job-cell job-name">
        <span className="job-title">
          <button type="button" className="job-open mono" onClick={onOpen}>
            {jobName(job)}
          </button>
          {!job.enabled && <span className="chip">disabled</span>}
          {job.state !== "" && <span className="chip chip-warning">{job.state}</span>}
          {job.system && (
            <span className="chip chip-quiet" title="One of the server's own, which it came with">
              system
            </span>
          )}
        </span>
        <span className="job-what">
          {job.owner !== "" && <span className="mono">{job.owner}</span>}
          {command !== "" && <span className="mono truncate">{command}</span>}
        </span>
      </div>
      <div role="cell" className="job-cell job-schedule">
        {schedule === "" ? (
          <span className="text-quiet">On demand</span>
        ) : (
          <span className="mono">{schedule}</span>
        )}
      </div>
      <div role="cell" className="job-cell job-next">
        {job.nextRunTime ? (
          <span title={localText(job.nextRunTime)}>
            <span className="job-next-label">next </span>
            {clockText(job.nextRunTime, read)}
          </span>
        ) : (
          <span className="text-quiet">
            {job.enabled && stopped === "" && schedule !== "" ? "not known" : "not scheduled"}
          </span>
        )}
      </div>
      <div role="cell" className="job-cell job-actions">
        <JobButtons job={job} runs={runs} stopped={stopped} why={why} onAsk={onAsk} />
      </div>
    </div>
  );
}
