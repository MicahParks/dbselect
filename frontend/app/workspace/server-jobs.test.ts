import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  JobOutcome,
  type ServerJob,
  ServerJobSchema,
  ServerTimeSchema,
} from "~/gen/dbselect/v1/server_job_pb";
import {
  clockText,
  compareJobs,
  jobName,
  type JobSort,
  localText,
  matches,
  took,
} from "./server-jobs";

const at = (clock: string, zone = "UTC") => create(ServerTimeSchema, { clock, zone });

describe("clockText", () => {
  const read = at("2026-03-01T00:10:00");
  const cases: Record<string, { time: ReturnType<typeof at> | undefined; want: string }> = {
    none: { time: undefined, want: "" },
    today: { time: at("2026-03-01T23:59:00"), want: "today 23:59" },
    "yesterday, over a month's end": {
      time: at("2026-02-28T23:59:30"),
      want: "yesterday 23:59:30",
    },
    tomorrow: { time: at("2026-03-02T02:00:00"), want: "tomorrow 02:00" },
    "further off": { time: at("2026-03-03T02:00:00"), want: "2026-03-03 02:00" },
    "another zone names its own": {
      time: at("2026-03-01T02:00:00", "+05:30"),
      want: "2026-03-01 02:00 +05:30",
    },
  };
  for (const [name, { time, want }] of Object.entries(cases)) {
    it(name, () => expect(clockText(time, read)).toBe(want));
  }
  it("a run's seconds, of none too", () =>
    expect(clockText(at("2026-03-01T02:00:00"), read, true)).toBe("today 02:00:00"));
});

it("has this machine's clock only where the server says which moment a time is", () => {
  expect(localText(at("2026-03-01T00:10:00"))).toBeUndefined();
  expect(
    localText(create(ServerTimeSchema, { clock: "", zone: "UTC", instant: { seconds: 1n } })),
  ).toContain("on this machine's clock");
});

it("says how long a run took", () => {
  const job = create(ServerJobSchema, {
    lastRun: { runDuration: { seconds: 240n, nanos: 0 } },
  });
  expect(took(job.lastRun?.runDuration)).toBe("4 min 0 s");
  expect(took(undefined)).toBe("");
});

describe("compareJobs", () => {
  const job = (name: string, init: Partial<Parameters<typeof create>[1]> = {}): ServerJob =>
    create(ServerJobSchema, { key: { name }, ...init });
  const jobs = [
    job("own", { system: true }),
    job("b", { nextRunTime: at("2026-03-02T00:00:00") }),
    job("a", { nextRunTime: at("2026-03-03T00:00:00") }),
    job("runs", { running: true, lastRun: { outcome: JobOutcome.RUNNING } }),
    job("broke", { lastRun: { outcome: JobOutcome.FAILED } }),
  ];
  const cases: Record<string, { sort: JobSort; want: string[] }> = {
    "what failed first, the server's own last": {
      sort: { key: "last", down: false },
      want: ["broke", "runs", "a", "b", "own"],
    },
    "by name, down": {
      sort: { key: "name", down: true },
      want: ["runs", "own", "broke", "b", "a"],
    },
    "by next run, those with none last": {
      sort: { key: "next", down: false },
      want: ["b", "a", "broke", "own", "runs"],
    },
    "by next run down, those with none still last": {
      sort: { key: "next", down: true },
      want: ["a", "b", "broke", "own", "runs"],
    },
  };
  for (const [name, { sort, want }] of Object.entries(cases)) {
    it(name, () =>
      expect([...jobs].sort((a, b) => compareJobs(a, b, sort)).map(jobName)).toEqual(want),
    );
  }
});

it("finds a job by what it runs, its owner, and its error", () => {
  const job = create(ServerJobSchema, {
    key: { schema: "shop", name: "nightly" },
    owner: "ops",
    steps: [{ command: "CALL rollup()" }],
    lastRun: { outcome: JobOutcome.FAILED, message: "Deadlock found" },
  });
  for (const words of ["shop.nightly", "ops", "rollup", "deadlock"]) {
    expect(matches(job, words)).toBe(true);
  }
  expect(matches(job, "weekly")).toBe(false);
});
