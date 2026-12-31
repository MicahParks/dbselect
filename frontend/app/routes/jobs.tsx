import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faArrowDown } from "@fortawesome/sharp-solid-svg-icons/faArrowDown";
import { faArrowUp } from "@fortawesome/sharp-solid-svg-icons/faArrowUp";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCalendarClock } from "@fortawesome/sharp-solid-svg-icons/faCalendarClock";
import { faCalendarXmark } from "@fortawesome/sharp-solid-svg-icons/faCalendarXmark";
import { faCircleCheck } from "@fortawesome/sharp-solid-svg-icons/faCircleCheck";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { type JobScheduler, JobSchedulerState } from "~/gen/dbselect/v1/server_job_pb";
import { client } from "~/lib/api";
import { can, engineName } from "~/lib/engine";
import { typed } from "~/lib/events";
import { label } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { JobDialog } from "~/workspace/job-dialog";
import { JobDrawer } from "~/workspace/job-drawer";
import { JobButtons, JobRow } from "~/workspace/job-row";
import {
  compareJobs,
  failed as failedLast,
  type JobChange,
  jobId,
  jobName,
  type JobSort,
  type JobSortKey,
  matches,
} from "~/workspace/server-jobs";
import { StatementToRun } from "~/workspace/statement-to-run";

/** REFRESH is how often the list is read again while a job runs. */
const REFRESH = 5000;

/** STARTING is how long a job just started is looked for before it is seen running: a scheduler takes a moment. */
const STARTING = 15_000;

const done = { run: "Started", enable: "Enabled", disable: "Disabled" };

export default function JobsTab() {
  const { connection, store } = useWorkspace();
  useEffect(() => {
    store.openJobs();
  }, [store]);

  const [needle, setNeedle] = useState("");
  const [failedOnly, setFailedOnly] = useState(false);
  const [sort, setSort] = useState<JobSort>({ key: "last", down: false });
  const [asked, setAsked] = useState<JobChange | null>(null);
  const [drawn, setDrawn] = useState<{ id: string; open: boolean } | null>(null);
  const [byHand, setByHand] = useState(false);
  const [started, setStarted] = useState(0);
  const listed = useQuery({
    queryKey: ["server-jobs", connection.id],
    queryFn: () => client.listServerJobs({ connectionId: connection.id }),
    refetchInterval: (query) =>
      query.state.data?.jobs.some((j) => j.running) || Date.now() - started < STARTING
        ? REFRESH
        : false,
  });
  const refresh = () => {
    setByHand(true);
    void listed.refetch().finally(() => setByHand(false));
  };
  const change = useMutation({
    // The dialog is the confirmation, on a connection that confirms writes as on any other.
    mutationFn: async ({ job, what }: JobChange) => {
      const asked = { connectionId: connection.id, job: job.key, writesConfirmed: true };
      const { message } =
        what === "run"
          ? await client.runServerJob(asked)
          : await client.setServerJobEnabled({ ...asked, enabled: what === "enable" });
      return message;
    },
    onSuccess: (message, { job, what }) => {
      setAsked(null);
      const did = `${done[what]} ${jobName(job)}`;
      if (message === "") notify(did);
      else notify(`${did}. The server said: ${message}`, "neutral", 8000);
      if (what === "run") setStarted(Date.now());
      void listed.refetch();
    },
  });
  const ask = (next: JobChange) => {
    change.reset();
    setAsked(next);
  };

  const { data, dataUpdatedAt } = listed;
  const scheduler = data?.scheduler;
  const read = data?.readTime;
  const jobs = useMemo(() => data?.jobs ?? [], [data]);
  const failed = jobs.filter(failedLast).length;
  const running = jobs.filter((j) => j.running).length;
  const disabled = jobs.filter((j) => !j.enabled).length;
  const isStopped = scheduler?.state === JobSchedulerState.STOPPED;
  const isMissing = scheduler?.state === JobSchedulerState.MISSING;
  const found = useMemo(() => {
    const words = needle.trim().toLowerCase();
    return jobs
      .filter((j) => !failedOnly || failedLast(j))
      .filter((j) => words === "" || matches(j, words))
      .sort((a, b) => compareJobs(a, b, sort));
  }, [jobs, failedOnly, needle, sort]);

  const runs = can(connection, Capability.RUN_SERVER_JOB);
  const buttons = {
    runs,
    stopped: isStopped ? `${scheduler.name} is stopped, so it would not start.` : "",
    why: connection.readOnly
      ? "This session is read-only, so nothing on the server is changed from it."
      : "",
    onAsk: ask,
  };
  const open = jobs.find((j) => jobId(j) === drawn?.id);

  useCommands((): Command[] => [
    {
      id: "jobs:refresh",
      group: "Scheduled jobs",
      label: "Refresh",
      icon: faArrowsRotate,
      keywords: "reload jobs",
      run: refresh,
    },
    {
      id: "jobs:failed",
      group: "Scheduled jobs",
      label: failedOnly ? "Show every job" : "Show failed jobs only",
      icon: faCalendarClock,
      run: () => setFailedOnly(!failedOnly),
    },
  ]);

  const tools: ToolbarItem[] = [
    {
      id: "filter",
      grow: true,
      basis: 9,
      slot: (
        <wa-input
          className="label-hidden"
          label="Filter the jobs"
          placeholder="Filter by name, owner, or what it runs…"
          size="s"
          type="search"
          with-clear
          value={needle}
          onInput={(e) => setNeedle(typed(e))}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faMagnifyingGlass} />
          </span>
        </wa-input>
      ),
    },
    {
      id: "failed",
      slot: (
        <wa-switch
          size="s"
          checked={failedOnly}
          onInput={(e) => setFailedOnly((e.target as WaSwitch).checked)}
        >
          Failed only
        </wa-switch>
      ),
    },
    {
      id: "refresh",
      label: "Refresh",
      icon: faArrowsRotate,
      place: "pinned",
      iconOnly: true,
      loading: byHand,
      why: "Read the server's jobs again now",
      onSelect: refresh,
    },
  ];

  const sorter = (key: JobSortKey, name: string) => (
    <div
      role="columnheader"
      className="job-cell"
      aria-sort={sort.key === key ? (sort.down ? "descending" : "ascending") : "none"}
    >
      <button
        type="button"
        className="session-sort"
        onClick={() => setSort({ key, down: sort.key === key && !sort.down })}
      >
        {name}
        {sort.key === key && <FontAwesomeIcon icon={sort.down ? faArrowDown : faArrowUp} />}
      </button>
    </div>
  );

  return (
    <div className="tab-pane jobs-tab">
      <div className="pane-head">
        <FontAwesomeIcon icon={faCalendarClock} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">Scheduled jobs</h1>
        {failed > 0 && (
          <span className="chip chip-danger">{formatCount(failed)} failed last time</span>
        )}
        {running > 0 && (
          <span className="chip chip-brand">
            <span className="live-dot" aria-hidden="true"></span>
            {formatCount(running)} running
          </span>
        )}
        {disabled > 0 && <span className="chip chip-quiet">{formatCount(disabled)} disabled</span>}
        {isStopped && <span className="chip chip-warning">scheduler stopped</span>}
        {scheduler && scheduler.hidden !== "" && (
          <span className="chip chip-quiet">not every job</span>
        )}
        <div className="pane-facts">
          {scheduler && <span>{scheduler.name}</span>}
          {data && !isMissing && <span>{countOf(jobs.length, "job")}</span>}
          {data && <span>read {new Date(dataUpdatedAt).toLocaleTimeString()}</span>}
        </div>
      </div>
      <Toolbar
        label="Scheduled jobs"
        items={tools}
        end={
          data && found.length !== jobs.length ? (
            <span>
              {formatCount(found.length)} of {formatCount(jobs.length)}
            </span>
          ) : undefined
        }
      />
      {listed.error && (
        <div className="pane-alert">
          <ErrorCallout
            title="The jobs could not be read"
            error={listed.error}
            onRetry={refresh}
            retrying={listed.isFetching}
          />
        </div>
      )}
      {scheduler && !isMissing && <Said scheduler={scheduler} />}
      {read && jobs.length > 0 && (
        <p className="jobs-note">
          Times are on the server's clock, {read.zone}: it read{" "}
          <span className="mono">{read.clock.split("T")[1]}</span>.
          {!runs &&
            ` ${engineName(connection.engine)} cannot start a job outside its schedule, and dbSelect does not run the job's statement in its place.`}
          {buttons.why !== "" && ` ${buttons.why}`}
        </p>
      )}
      {listed.isPending ? (
        <div className="sessions-wait" data-busy="true">
          <Busy>Reading the server's jobs…</Busy>
          {Array.from({ length: 6 }, (_, i) => (
            <wa-skeleton key={i} effect="sheen"></wa-skeleton>
          ))}
        </div>
      ) : isMissing ? (
        <div className="pane-state">
          <EmptyState icon={faCalendarXmark} title="No scheduled jobs here">
            {scheduler.reason}
            {scheduler.database !== "" &&
              " Open it with Switch database, in the menu under the connection's name."}
          </EmptyState>
          {scheduler.remedy !== "" && (
            <StatementToRun
              title="The statement that installs it"
              text={scheduler.remedy}
              note={scheduler.remedyNote}
            />
          )}
        </div>
      ) : (
        data &&
        (found.length === 0 ? (
          <div className="pane-state">
            <Nothing
              needle={needle.trim()}
              failedOnly={failedOnly}
              jobs={jobs.length}
              scheduler={scheduler}
              onClear={() => setNeedle("")}
              onAll={() => setFailedOnly(false)}
            />
          </div>
        ) : (
          <div className="sessions-scroll">
            <div className="jobs" role="table" aria-label="Scheduled jobs" data-runs={runs}>
              <div role="rowgroup" className="sessions-head">
                <div role="row" className="job">
                  {sorter("last", "Last run")}
                  {sorter("name", "Job")}
                  {sorter("schedule", "Schedule")}
                  {sorter("next", "Next run")}
                  <div role="columnheader" className="job-cell job-actions">
                    <span className="wa-visually-hidden">Run, enable, or disable</span>
                  </div>
                </div>
              </div>
              <div role="rowgroup" className="jobs-body">
                {found.map((job) => (
                  <JobRow
                    key={jobId(job)}
                    job={job}
                    read={read}
                    {...buttons}
                    onOpen={() => setDrawn({ id: jobId(job), open: true })}
                  />
                ))}
              </div>
            </div>
          </div>
        ))
      )}
      <JobDrawer
        job={open}
        open={open !== undefined && drawn?.open === true}
        read={read}
        buttons={open && <JobButtons job={open} {...buttons} />}
        onClose={() => setDrawn((d) => d && { ...d, open: false })}
      />
      <JobDialog
        asked={asked}
        server={label(connection)}
        read={read}
        pending={change.isPending}
        error={change.error}
        onConfirm={(a) => change.mutate(a)}
        onClose={() => setAsked(null)}
        onRefresh={refresh}
      />
    </div>
  );
}

/** Said is what a list leaves out: a scheduler that is stopped, and the jobs this login may not see. */
function Said({ scheduler }: { scheduler: JobScheduler }) {
  const stopped = scheduler.state === JobSchedulerState.STOPPED;
  const unsure = stopped ? "" : scheduler.reason;
  if (!stopped && unsure === "" && scheduler.hidden === "") return null;
  return (
    <div className="pane-alert jobs-said">
      {stopped && (
        <wa-callout variant="warning">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          <strong>{scheduler.name}: stopped</strong>
          <div>{scheduler.reason}</div>
          {scheduler.remedy === "" ? (
            scheduler.remedyNote
          ) : (
            <StatementToRun
              title="The statement that starts it"
              text={scheduler.remedy}
              note={scheduler.remedyNote}
            />
          )}
        </wa-callout>
      )}
      {(unsure !== "" || scheduler.hidden !== "") && (
        <wa-callout variant="neutral">
          {unsure !== "" && <div>{unsure}</div>}
          {scheduler.hidden !== "" && <div>{scheduler.hidden}</div>}
          {scheduler.grant !== "" && (
            <StatementToRun title="The grant that shows them" text={scheduler.grant} />
          )}
        </wa-callout>
      )}
    </div>
  );
}

/** Nothing says why no job is listed: none matches, none failed, the login sees none, or the server has none. */
function Nothing({
  needle,
  failedOnly,
  jobs,
  scheduler,
  onClear,
  onAll,
}: {
  needle: string;
  failedOnly: boolean;
  jobs: number;
  scheduler: JobScheduler | undefined;
  onClear: () => void;
  onAll: () => void;
}) {
  if (jobs > 0 && needle !== "") {
    return (
      <EmptyState
        icon={faMagnifyingGlass}
        title={`No job matches “${needle}”`}
        actions={
          <wa-button appearance="outlined" onClick={onClear}>
            Clear the filter
          </wa-button>
        }
      />
    );
  }
  if (jobs > 0 && failedOnly) {
    return (
      <EmptyState
        icon={faCircleCheck}
        title="No job failed last time"
        actions={
          <wa-button appearance="outlined" onClick={onAll}>
            Show all {countOf(jobs, "job")}
          </wa-button>
        }
      />
    );
  }
  if (scheduler && scheduler.hidden !== "") {
    return (
      <EmptyState icon={faCalendarClock} title="No job this login may see">
        The server may run others.
      </EmptyState>
    );
  }
  return (
    <EmptyState icon={faCalendarClock} title="No scheduled job">
      {scheduler?.name} has none. dbSelect lists the server's jobs; it does not make one.
    </EmptyState>
  );
}
