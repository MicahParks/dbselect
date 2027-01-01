import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  RunOnManyResponseSchema,
  TargetFailure,
  type RunOnManyRequest,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import type { Named } from "./many";

type Sent = MessageInitShape<typeof RunOnManyResponseSchema>;

const sent: Partial<RunOnManyRequest>[] = [];
let answers: (Sent | Error)[][] = [];
let signal: AbortSignal | undefined;

vi.mock("~/lib/api", () => ({
  client: {
    async *runOnMany(request: Partial<RunOnManyRequest>, options: { signal: AbortSignal }) {
      sent.push(request);
      signal = options.signal;
      for (const event of answers.shift() ?? []) {
        if (event instanceof Error) {
          throw event;
        }
        await Promise.resolve();
        yield create(RunOnManyResponseSchema, event);
      }
    },
  },
  errorMessage: (err: unknown) => String(err),
  parametersNeeded: () => undefined,
  writesToConfirm: () => undefined,
}));

const { manyRuns } = await import("./many-runs");
const { tabPlace } = await import("./tab-place");

const at = (tabId: string) => tabPlace("conn", tabId);

const on = ["a", "b", "c"].map((name): Named => {
  return { ref: { connection: name, database: "" }, name, color: "" };
});
const given = { parameters: new Map(), asWritten: false };
const start = (tabId: string) =>
  manyRuns.start(tabId, "conn", { text: "SELECT v", offset: 0 }, on, given);

const started: Sent = { event: { case: "started", value: { offset: 0, length: 8 } } };
const finished: Sent = { event: { case: "finished", value: {} } };
const columns = (target: number, name = "v"): Sent => ({
  target,
  event: { case: "columns", value: { columns: [{ name }] } },
});
const rows = (target: number, ...values: string[]): Sent => ({
  target,
  event: { case: "rows", value: { rows: values.map((text) => ({ cells: [{ text }] })) } },
});
const done = (target: number): Sent => ({ target, event: { case: "done", value: {} } });
const failed = (target: number, reason = TargetFailure.REFUSED): Sent => ({
  target,
  event: { case: "failed", value: { reason, error: { message: "no" } } },
});

beforeEach(() => {
  sent.length = 0;
  vi.stubGlobal("requestAnimationFrame", (frame: () => void) => setTimeout(frame, 0));
});
afterEach(() => vi.unstubAllGlobals());

function held(tabId: string) {
  const run = manyRuns.get(at(tabId))!;
  return run.rows.page(0, run.kept).map((r) => `${r.c0} ${r.c1}`);
}

describe("ManyRunStore", () => {
  it("keeps the rows of what answered, in the order picked, and runs the rest again in their places", async () => {
    answers = [
      [
        started,
        columns(2),
        rows(2, "3"),
        done(2),
        columns(1),
        rows(1, "half"),
        failed(1),
        columns(0),
        rows(0, "1"),
        done(0),
        finished,
      ],
      [started, columns(0), rows(0, "2", "2b"), done(0), finished],
    ];
    await start("t1");
    expect(manyRuns.get(at("t1"))!.answers.map((a) => a.state)).toEqual(["done", "failed", "done"]);
    expect(held("t1")).toEqual(["a 1", "c 3"]);

    await manyRuns.again("t1", "conn");
    expect(sent[1]).toMatchObject({
      sql: "SELECT v",
      targets: [{ savedName: "b", database: "" }],
      shares: 3,
    });
    expect(held("t1")).toEqual(["a 1", "b 2", "b 2b", "c 3"]);
    expect(await manyRuns.again("t1", "conn")).toBeUndefined();
  });
  it("shows the run before one that was refused", async () => {
    answers = [
      [started, columns(0), rows(0, "1"), done(0), done(1), done(2), finished],
      [new ConnectError("two", Code.InvalidArgument)],
    ];
    await start("t2");
    const before = manyRuns.get(at("t2"))!.queryId;
    expect(await start("t2")).toMatchObject({ kind: "unfit" });
    expect(manyRuns.get(at("t2"))!.queryId).toBe(before);
    expect(held("t2")).toEqual(["a 1"]);
  });
  it("leaves no answer waiting when the stream is lost, nor the rows of half of one", async () => {
    answers = [
      [started, columns(0), rows(0, "1"), done(0), columns(1), rows(1, "2"), new Error("lost")],
    ];
    await start("t3");
    const run = manyRuns.get(at("t3"))!;
    expect(run.error).toContain("lost");
    expect(run.answers.map((a) => a.state)).toEqual(["done", "cancelled", "cancelled"]);
    expect(held("t3")).toEqual(["a 1"]);
  });
  it("stops the run of a tab that closes", async () => {
    answers = [[started, columns(0), rows(0, "1"), done(0), done(1), done(2), finished]];
    const run = start("t4");
    manyRuns.forgetTab("t4");
    expect(signal?.aborted).toBe(true);
    await run;
    expect(manyRuns.get(at("t4"))).toBeUndefined();
  });
});
