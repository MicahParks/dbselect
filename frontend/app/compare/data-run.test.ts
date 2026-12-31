import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import {
  DataCascadeSchema,
  DataCascadesSchema,
  DataSyncRefusalSchema,
} from "~/gen/dbselect/v1/data_compare_pb";
import {
  CompareDataResponseSchema,
  SyncDataResponseSchema,
  WriteDataSyncResponseSchema,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import {
  begun,
  cascadesOf,
  cascadeWords,
  compared,
  idleScript,
  idleSync,
  notHeld,
  progressOf,
  reduceRun,
  reduceScript,
  reduceSync,
  refusalOf,
  sameRows,
  sections,
  standing,
  tooLong,
  unsure,
  type Run,
} from "./data-run";

type Event = MessageInitShape<typeof CompareDataResponseSchema>["event"];

function tell(run: Run, ...events: Event[]): Run {
  return reduceRun(run, {
    type: "events",
    events: events.map((event) => create(CompareDataResponseSchema, { event })),
  });
}

const started: Event = {
  case: "started",
  value: {
    compareId: "c1",
    tables: ["accounts", "plans", "regions", "settings"].map((name) => ({
      source: name,
      target: name,
    })),
  },
};
const result = (table: number, counts: object): Event => ({
  case: "result",
  value: { table, ...counts },
});

describe("a compare as its events tell it", () => {
  const specs = [{ source: "accounts", target: "accounts" }];
  const running = tell(
    begun(specs, 1000),
    started,
    { case: "progress", value: { table: 0, sourceRows: 256n, targetRows: 128n } },
    result(0, { same: 40n, updates: 2n }),
    { case: "progress", value: { table: 1, sourceRows: 10n, targetRows: 10n } },
  );

  it("keeps what it was asked for, and merges progress and results by table", () => {
    expect(running).toMatchObject({ phase: "running", compareId: "c1", specs, startTime: 1000 });
    expect(running.tables).toHaveLength(4);
    expect(running.reading).toMatchObject({ table: 1, sourceRows: 10n });
    expect([0, 1, 2].map((i) => standing(running, i))).toEqual(["differs", "reading", "unread"]);
    expect(compared(running)).toBe(1);
  });

  it("is done only once the server says so, whatever its stream ends with", () => {
    const told = tell(
      running,
      result(1, { same: 6n }),
      result(2, { error: "the target: no such column: nope" }),
      result(3, { error: "name repeats", keyError: true }),
      { case: "done", value: { readTime: { seconds: 1700000000n, nanos: 5e8 }, notes: ["moved"] } },
    );
    const done = reduceRun(told, { type: "closed", time: 3000, cancelled: true });
    expect(done).toMatchObject({ phase: "done", readTime: 1700000000500, notes: ["moved"] });
    expect(done.reading).toBeUndefined();
    expect([0, 1, 2, 3].map((i) => standing(done, i))).toEqual([
      "differs",
      "same",
      "failed",
      "failed",
    ]);

    const cancelled = reduceRun(running, { type: "closed", time: 3000, cancelled: true });
    expect(cancelled.phase).toBe("cancelled");
    // A table being read when the compare stopped was not compared.
    expect(standing(cancelled, 1)).toBe("unread");
    const failed = reduceRun(running, { type: "closed", time: 3000, cancelled: false, error: "x" });
    expect(failed).toMatchObject({ phase: "failed", error: "x" });
  });

  it("says how far it is, by the rows its tables are thought to have", () => {
    const told = tell(
      begun(specs, 0),
      {
        case: "started",
        value: {
          compareId: "c",
          tables: [
            { sourceRows: 100, targetRows: 50 },
            { sourceRows: -1, targetRows: -1 },
          ],
        },
      },
      { case: "progress", value: { table: 0, sourceRows: 50n, targetRows: 50n } },
    );
    expect(progressOf(begun(specs, 0))).toBeUndefined();
    expect(progressOf(told)).toBe(37.5);
    const next = tell(told, result(0, { same: 5n }));
    expect(progressOf(next)).toBe(50);
    expect(progressOf(tell(next, { case: "progress", value: { table: 1, done: 0.5 } }))).toBe(75);
  });

  it("holds a file's repeated keys and rows not compared as differences", () => {
    const told = tell(
      running,
      result(1, { same: 6n, repeatedKeys: 1n }),
      result(2, { notCompared: 1n }),
    );
    expect([1, 2].map((i) => standing(told, i))).toEqual(["differs", "differs"]);
  });

  it("files the tables a filter finds under where they stand", () => {
    const told = tell(running, result(1, { same: 6n }), result(2, { error: "refused" }));
    expect(sections(told, "")).toEqual({ differ: [0], failed: [2], same: [1], unread: [3] });
    expect(sections(told, "PLAN")).toEqual({ differ: [], failed: [], same: [1], unread: [] });
    expect(sections(running, "")).toEqual({ differ: [0], failed: [], same: [], unread: [1, 2, 3] });
    expect(sameRows(told, [0, 1, 3])).toBe(46n);
  });
});

describe("a sync and a script as their events tell them", () => {
  it("is done once the server says what it wrote", () => {
    const start = reduceSync(idleSync, { type: "start", time: 1 });
    const writing = reduceSync(start, {
      type: "events",
      events: [
        create(SyncDataResponseSchema, {
          event: { case: "progress", value: { table: 2, rows: 40n } },
        }),
      ],
    });
    expect(writing.writing).toMatchObject({ table: 2, rows: 40n });
    expect(reduceSync(writing, { type: "closed", time: 2, cancelled: false }).phase).toBe("failed");
    const done = reduceSync(writing, {
      type: "events",
      events: [
        create(SyncDataResponseSchema, {
          event: { case: "done", value: { tables: [{ table: 2, inserts: 40n }] } },
        }),
      ],
    });
    expect(reduceSync(done, { type: "closed", time: 2, cancelled: true })).toMatchObject({
      phase: "done",
      writing: undefined,
    });
  });

  it("counts a script's rows, and holds its text or its file", () => {
    const events = [
      { case: "progress" as const, value: { table: 0, rows: 3n } },
      { case: "done" as const, value: { rows: 9n, text: "UPDATE t;" } },
    ].map((event) => create(WriteDataSyncResponseSchema, { event }));
    const run = reduceScript(reduceScript(idleScript, { type: "start", time: 1 }), {
      type: "events",
      events,
    });
    expect(run).toMatchObject({ rows: 9n, script: { text: "UPDATE t;" } });
  });
});

describe("why a sync or a script was refused", () => {
  const cascade = { table: "notes", onDelete: "cascade", rows: 2n };
  const refused = (code: Code, ...details: ConstructorParameters<typeof ConnectError>[3] & {}) =>
    new ConnectError("refused", code, undefined, details);

  it("reads the rows a delete would reach, and the table a refusal names", () => {
    const asked = refused(Code.FailedPrecondition, {
      desc: DataCascadesSchema,
      value: { cascades: [cascade] },
    });
    expect(cascadesOf(asked)).toMatchObject([{ table: "notes", rows: 2n }]);
    expect(refusalOf(asked)).toBeUndefined();
    const changed = refused(Code.FailedPrecondition, {
      desc: DataSyncRefusalSchema,
      value: { table: "people", changed: true, changedRows: 3n },
    });
    expect(refusalOf(changed)).toMatchObject({ table: "people", changed: true });
    expect(cascadesOf(changed)).toBeUndefined();
    expect(cascadesOf(new Error("x"))).toBeUndefined();
    expect(refusalOf("x")).toBeUndefined();
  });

  it("tells a script too long for an editor from a compare no longer held", () => {
    const cases: Record<string, { error: unknown; long: boolean; gone: boolean }> = {
      "too long": { error: refused(Code.FailedPrecondition), long: true, gone: false },
      "let go of": { error: refused(Code.NotFound), long: false, gone: true },
      "rows changed": {
        error: refused(Code.FailedPrecondition, {
          desc: DataSyncRefusalSchema,
          value: { changed: true },
        }),
        long: false,
        gone: false,
      },
      "not the server's": { error: new Error("offline"), long: false, gone: false },
    };
    for (const [name, { error, long, gone }] of Object.entries(cases)) {
      expect(tooLong(error), name).toBe(long);
      expect(notHeld(error), name).toBe(gone);
    }
  });

  it("knows a sync that ended without the server's word from one the server refused", () => {
    const cases: Record<string, { error: unknown; lost: boolean }> = {
      "the page lost it": { error: new Error("Failed to fetch"), lost: true },
      "the server went away": { error: refused(Code.Unavailable), lost: true },
      "a row refused": { error: refused(Code.InvalidArgument), lost: false },
      "read-only": { error: refused(Code.FailedPrecondition), lost: false },
      "let go of": { error: refused(Code.NotFound), lost: false },
    };
    for (const [name, { error, lost }] of Object.entries(cases)) {
      expect(unsure(error), name).toBe(lost);
    }
  });

  it("says what a foreign key does to the rows a delete reaches", () => {
    const words = (onDelete: string, rows = 2n, more = false) =>
      cascadeWords(create(DataCascadeSchema, { onDelete, rows, more }));
    expect(words("cascade")).toBe("are deleted too");
    expect(words("cascade", 1n)).toBe("is deleted too");
    expect(words("cascade", 1n, true)).toBe("are deleted too");
    expect(words("set null")).toMatch(/^have .* NULL$/);
    expect(words("set null", 1n)).toMatch(/^has .* NULL$/);
    expect(words("set default")).toMatch(/default/);
  });
});
