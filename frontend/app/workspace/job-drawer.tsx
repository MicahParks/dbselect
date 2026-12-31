import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import {
  JobOutcome,
  type ServerJob,
  type ServerJobRun,
  type ServerJobStepRun,
  type ServerTime,
} from "~/gen/dbselect/v1/server_job_pb";
import { client } from "~/lib/api";
import { own } from "~/lib/events";
import { countOf } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "./context";
import { clockText, jobId, jobName, jobSchedule, localText, outcomes, took } from "./server-jobs";

/** PAGE is how many more runs Show more reads. */
const PAGE = 50;

/** JobDrawer is all the server says of a job: its facts, what it runs, and how its runs went. */
export function JobDrawer({
  job,
  open,
  read,
  buttons,
  onClose,
}: {
  /** job is the one shown, which stays through the drawer's close. */
  job: ServerJob | undefined;
  open: boolean;
  read: ServerTime | undefined;
  buttons: ReactNode;
  onClose: () => void;
}) {
  return (
    <wa-drawer
      className="job-drawer"
      label={job ? jobName(job) : "Job"}
      placement="end"
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
    >
      {job && (
        <div className="wa-stack wa-gap-l">
          <Facts job={job} read={read} />
          <section className="wa-stack wa-gap-xs">
            <h3 className="eyebrow">What it runs</h3>
            <Steps job={job} />
          </section>
          {open && <History key={jobId(job)} job={job} read={read} />}
        </div>
      )}
      <div slot="footer" className="job-drawer-foot">
        {buttons}
        <wa-button size="s" appearance="plain" onClick={onClose}>
          Close
        </wa-button>
      </div>
    </wa-drawer>
  );
}

function Facts({ job, read }: { job: ServerJob; read: ServerTime | undefined }) {
  const schedule = jobSchedule(job);
  const facts: [string, ReactNode][] = [
    ["Owner", job.owner && <span className="mono">{job.owner}</span>],
    [
      "State",
      [job.enabled ? "enabled" : "disabled", job.running && "running now", job.state]
        .filter(Boolean)
        .join(", "),
    ],
    ["Schedule", schedule ? <span className="mono job-lines">{schedule}</span> : "On demand"],
    [
      "Next run",
      job.nextRunTime ? (
        <span title={localText(job.nextRunTime)}>{clockText(job.nextRunTime, read)}</span>
      ) : (
        "not scheduled"
      ),
    ],
    ["About", job.description],
    ["Created", clockText(job.createTime, read)],
    ["Changed", clockText(job.updateTime, read)],
    ["Changes", job.refusal],
  ];
  return (
    <dl className="facts">
      {facts
        .filter(([, value]) => Boolean(value))
        .map(([name, value]) => (
          <div key={name} className="job-fact">
            <dt>{name}</dt>
            <dd>{value}</dd>
          </div>
        ))}
    </dl>
  );
}

function Steps({ job }: { job: ServerJob }) {
  if (job.steps.length === 0) return <p className="form-note">It has no step.</p>;
  return (
    <ol className="job-steps" data-one={job.steps.length === 1 || undefined}>
      {job.steps.map((s) => (
        <li key={s.number}>
          <div className="job-step-head">
            {s.name !== "" && (
              <span>
                {job.steps.length > 1 && `${s.number}. `}
                {s.name}
              </span>
            )}
            {s.kind !== "" && <span className="chip chip-quiet">{s.kind}</span>}
            {s.database !== "" && <span className="text-quiet mono">in {s.database}</span>}
          </div>
          <SqlText
            text={s.command}
            label={s.name === "" ? "The job's statement" : `The step ${s.name}`}
          />
        </li>
      ))}
    </ol>
  );
}

function History({ job, read }: { job: ServerJob; read: ServerTime | undefined }) {
  const { connection } = useWorkspace();
  const [size, setSize] = useState(PAGE);
  const runs = useQuery({
    queryKey: ["server-job-runs", connection.id, jobId(job), size],
    queryFn: () =>
      client.listServerJobRuns({ connectionId: connection.id, job: job.key, pageSize: size }),
    placeholderData: keepPreviousData,
  });
  // A run that ends while the drawer is open is read into the history under it.
  const { refetch } = runs;
  const last = `${job.lastRun?.id} ${job.lastRun?.outcome} ${job.lastRun?.startTime?.clock}`;
  const [seen, setSeen] = useState(last);
  useEffect(() => {
    if (seen !== last) {
      setSeen(last);
      void refetch();
    }
  }, [seen, last, refetch]);
  const { data } = runs;
  return (
    <section className="wa-stack wa-gap-xs" aria-label="History">
      <h3 className="eyebrow">History</h3>
      {runs.isPending && <Busy>Reading the history…</Busy>}
      {runs.error && (
        <ErrorCallout
          title="The history could not be read"
          error={runs.error}
          onRetry={() => void refetch()}
          retrying={runs.isFetching}
        />
      )}
      {data && data.note !== "" && <wa-callout variant="neutral">{data.note}</wa-callout>}
      {data && data.runs.length === 0 && data.note === "" && (
        <p className="form-note">It has not run since the server began keeping history.</p>
      )}
      {data && data.runs.length > 0 && (
        <ol className="job-runs">
          {data.runs.map((run) => (
            <Run key={run.id} run={run} read={read} />
          ))}
        </ol>
      )}
      {data?.more && (
        <div className="job-more">
          <span className="text-quiet">The last {countOf(data.runs.length, "run")}</span>
          <wa-button
            size="s"
            appearance="outlined"
            loading={runs.isPlaceholderData}
            onClick={() => setSize(size + PAGE)}
          >
            Show more
          </wa-button>
        </div>
      )}
    </section>
  );
}

function Run({ run, read }: { run: ServerJobRun; read: ServerTime | undefined }) {
  return (
    <li>
      <Result
        run={run}
        when={
          <span title={localText(run.startTime)}>
            {clockText(run.startTime, read, true) || "—"}
          </span>
        }
      />
      {run.steps.length > 0 && (
        <wa-details appearance="plain" summary={countOf(run.steps.length, "step")}>
          <ol className="job-runs">
            {run.steps.map((s, i) => (
              <li key={i}>
                <Result
                  run={s}
                  when={
                    <span>
                      {s.number}. {s.name}
                    </span>
                  }
                />
              </li>
            ))}
          </ol>
        </wa-details>
      )}
    </li>
  );
}

function Result({ run, when }: { run: ServerJobRun | ServerJobStepRun; when: ReactNode }) {
  const { word, chip } = outcomes[run.outcome];
  const failure = run.outcome === JobOutcome.FAILED;
  return (
    <>
      <div className="job-run-head">
        {when}
        <span className="text-quiet">{took(run.runDuration)}</span>
        <span className={chip}>{word}</span>
        {failure && run.message !== "" && (
          <wa-copy-button value={run.message} copy-label="Copy the error"></wa-copy-button>
        )}
      </div>
      {run.message !== "" && (
        <p className={failure ? "job-message mono" : "job-message text-quiet"}>{run.message}</p>
      )}
    </>
  );
}
