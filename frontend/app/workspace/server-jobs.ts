import { type Duration, timestampDate } from "@bufbuild/protobuf/wkt";

import { JobOutcome, type ServerJob, type ServerTime } from "~/gen/dbselect/v1/server_job_pb";
import { formatDuration } from "~/lib/text";

/** JobChange is what is asked of a job, before it is done. */
export interface JobChange {
  job: ServerJob;
  what: "run" | "enable" | "disable";
}

export type JobSortKey = "last" | "name" | "schedule" | "next";

export interface JobSort {
  key: JobSortKey;
  down: boolean;
}

/** jobName is a job as its server names it, under the schema that holds it where it has one. */
export function jobName(job: ServerJob): string {
  const { schema = "", name = "" } = job.key ?? {};
  return schema === "" ? name : `${schema}.${name}`;
}

/** jobId tells a job from every other the server lists. */
export function jobId(job: ServerJob): string {
  return JSON.stringify([job.key?.schema, job.key?.name, job.key?.id]);
}

export function failed(job: ServerJob): boolean {
  return job.lastRun?.outcome === JobOutcome.FAILED;
}

export function jobSchedule(job: ServerJob): string {
  return job.schedules.map((s) => s.text + (s.disabled ? " (disabled)" : "")).join("\n");
}

export function took(duration: Duration | undefined): string {
  return duration
    ? formatDuration(Math.round(Number(duration.seconds) * 1000 + duration.nanos / 1e6))
    : "";
}

const DAY = 86_400_000;

/**
 * clockText is a time as the server's own clock reads it: "today 02:00" beside read, that clock as the list was read,
 * and the whole date otherwise. One in another zone than read's names its own. Seconds of none are left out, but in a
 * list of runs, which are told apart by them.
 */
export function clockText(
  time: ServerTime | undefined,
  read: ServerTime | undefined,
  seconds = false,
): string {
  if (!time) return "";
  const [date = "", clock = ""] = time.clock.split("T");
  const at = seconds ? clock : clock.replace(/:00$/, "");
  if (time.zone !== read?.zone) return `${date} ${at} ${time.zone}`;
  // Both are read as UTC, whose days are all as long as each other, to count the days between them.
  const days = Math.round((Date.parse(date) - Date.parse(read.clock.split("T")[0]!)) / DAY);
  const near = new Map([
    [-1, "yesterday"],
    [0, "today"],
    [1, "tomorrow"],
  ]).get(days);
  return `${near ?? date} ${at}`;
}

/** localText is the same moment on this machine's clock, where the server says which moment it is. */
export function localText(time: ServerTime | undefined): string | undefined {
  return time?.instant && `${timestampDate(time.instant).toLocaleString()} on this machine's clock`;
}

/** outcomes are each a word and a chip; "result not kept" is a server that says when a job ran and not how it went. */
export const outcomes: Record<JobOutcome, { word: string; chip: string }> = {
  [JobOutcome.UNSPECIFIED]: { word: "result not kept", chip: "chip chip-quiet" },
  [JobOutcome.SUCCEEDED]: { word: "succeeded", chip: "chip chip-success" },
  [JobOutcome.FAILED]: { word: "failed", chip: "chip chip-danger" },
  [JobOutcome.STOPPED]: { word: "stopped", chip: "chip chip-warning" },
  [JobOutcome.RUNNING]: { word: "running", chip: "chip chip-brand" },
};

/** matches finds words in all that a job's row and drawer say of it. */
export function matches(job: ServerJob, words: string): boolean {
  return [
    jobName(job),
    job.owner,
    job.description,
    jobSchedule(job),
    job.state,
    ...job.steps.flatMap((s) => [s.name, s.command]),
    job.lastRun?.message ?? "",
  ]
    .join("\n")
    .toLowerCase()
    .includes(words);
}

/** rank puts what wants looking at first: a job that failed, one running, the rest, and the server's own last. */
function rank(job: ServerJob): number {
  if (failed(job)) return 0;
  if (job.running) return 1;
  return job.system ? 3 : 2;
}

function byName(a: ServerJob, b: ServerJob): number {
  return jobName(a).localeCompare(jobName(b));
}

/** moment orders times: by the moment where the server tells it, else by what its clock reads. */
function moment(time: ServerTime): number {
  return time.instant ? timestampDate(time.instant).getTime() : Date.parse(`${time.clock}Z`);
}

export function compareJobs(a: ServerJob, b: ServerJob, sort: JobSort): number {
  const way = sort.down ? -1 : 1;
  switch (sort.key) {
    case "name":
      return way * byName(a, b);
    case "schedule":
      return way * jobSchedule(a).localeCompare(jobSchedule(b)) || byName(a, b);
    case "next": {
      // A job that is not to run again is last either way.
      if (!a.nextRunTime || !b.nextRunTime) {
        return Number(!a.nextRunTime) - Number(!b.nextRunTime) || byName(a, b);
      }
      return way * (moment(a.nextRunTime) - moment(b.nextRunTime)) || byName(a, b);
    }
    default:
      return way * (rank(a) - rank(b)) || byName(a, b);
  }
}
