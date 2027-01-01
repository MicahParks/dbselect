import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  ExecuteQueryResponseSchema,
  type ExecuteQueryRequest,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import { TransactionState } from "~/gen/dbselect/v1/result_pb";

type Event = MessageInitShape<typeof ExecuteQueryResponseSchema>["event"];

const sent: Partial<ExecuteQueryRequest>[] = [];
let events: Event[] = [];

vi.mock("~/lib/api", () => ({
  client: {
    async *executeQuery(request: Partial<ExecuteQueryRequest>) {
      sent.push(request);
      for (const event of events) {
        yield create(ExecuteQueryResponseSchema, { event });
      }
    },
  },
  errorMessage: (err: unknown) => String(err),
}));
vi.mock("./consoles", () => ({ refreshTransactions: vi.fn(), setTransaction: vi.fn() }));

const { runs } = await import("./runs");
const { tabPlace } = await import("./tab-place");

function batch(index: number, result: number, from: number, count: number): Event {
  const rows = Array.from({ length: count }, (_, i) => ({ cells: [{ text: `${from + i}` }] }));
  return { case: "rows", value: { index, result, rows } };
}

const columns = (index: number, result = 0): Event => ({
  case: "columns",
  value: { index, result, columns: [{ name: "n" }] },
});

const finished: Event = {
  case: "finished",
  value: { statementCount: 1, transaction: TransactionState.NONE },
};

beforeEach(() => {
  sent.length = 0;
  vi.stubGlobal("requestAnimationFrame", (frame: () => void) => setTimeout(frame, 0));
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("RunStore", () => {
  it("appends each batch to the result's one store, and says how many it keeps", async () => {
    events = [
      { case: "started", value: { index: 0, offset: 0, length: 8 } },
      columns(0),
      batch(0, 0, 0, 256),
      batch(0, 0, 256, 256),
      batch(0, 0, 512, 3),
      { case: "done", value: { index: 0, rowCount: 515n, commandTag: "SELECT 515" } },
      finished,
    ];
    const stores = new Set<unknown>();
    const kept: number[] = [];
    const stop = runs.subscribe(tabPlace("c", "t1"), () => {
      const result = runs.get(tabPlace("c", "t1"))?.statements[0]?.results[0];
      if (result) {
        stores.add(result.rows);
        kept.push(result.kept);
      }
    });
    const run = await runs.start("t1", "c", { text: "SELECT n", offset: 0 });
    stop();
    const result = run.statements[0]!.results[0]!;
    expect(stores.size).toBe(1);
    expect(kept.at(-1)).toBe(515);
    expect(result.rows.length).toBe(515);
    expect(result.rows.at(514)).toEqual({ __i: 514, c0: "514" });
    expect(result).toMatchObject({ kept: 515, rowCount: 515n, capped: false, done: true });
    expect(run).toMatchObject({ status: "done", countAll: false });
    expect(run.statements[0]).toMatchObject({ status: "done", commandTag: "SELECT 515" });
    expect(sent[0]).toMatchObject({ consoleId: "t1", sql: "SELECT n", countAll: false });
  });

  it("marks a result read only to the rows kept", async () => {
    events = [
      { case: "started", value: { index: 0, offset: 0, length: 8 } },
      columns(0),
      batch(0, 0, 0, 100),
      {
        case: "done",
        value: { index: 0, rowCount: 100n, truncated: true, rowCountCapped: true },
      },
      finished,
    ];
    const run = await runs.start("t2", "c", { text: "SELECT n", offset: 0 });
    expect(run.statements[0]!.results[0]).toMatchObject({
      kept: 100,
      rowCount: 100n,
      truncated: true,
      capped: true,
    });
    expect(run.statements[0]!.commandTag).toBe("");
  });

  it("marks each result set of several by its own end", async () => {
    events = [
      { case: "started", value: { index: 0, offset: 0, length: 8 } },
      columns(0, 0),
      batch(0, 0, 0, 10),
      {
        case: "resultDone",
        value: { index: 0, result: 0, rowCount: 10n, truncated: true, rowCountCapped: true },
      },
      columns(0, 1),
      batch(0, 1, 0, 4),
      { case: "done", value: { index: 0, rowCount: 4n } },
      finished,
    ];
    const run = await runs.start("t3", "c", { text: "CALL two()", offset: 0 });
    const [first, second] = run.statements[0]!.results;
    expect(first).toMatchObject({ kept: 10, rowCount: 10n, capped: true, done: true });
    expect(second).toMatchObject({ kept: 4, rowCount: 4n, capped: false, done: true });
    expect(first!.rows).not.toBe(second!.rows);
  });

  it("runs one statement again to count all its rows, in the last run's place", async () => {
    events = [finished];
    await runs.start("t4", "c", { text: "SELECT 1; SELECT n", offset: 0 });
    const again = runs.start("t4", "c", { text: "SELECT 1; SELECT n", offset: 0, cursor: 10 }, 0, {
      countAll: true,
    });
    expect(runs.get(tabPlace("c", "t4"))).toMatchObject({
      status: "running",
      statements: [],
      countAll: true,
    });
    const run = await again;
    expect(run).toMatchObject({ cursor: 10, countAll: true });
    expect(sent[1]).toMatchObject({ cursor: 10, countAll: true });
    expect(runs.get(tabPlace("c", "t4"))).toBe(run);
  });

  it("keeps each connection's run of one tab, and drops a closed connection's", async () => {
    events = [finished];
    await runs.start("t5", "c", { text: "SELECT here", offset: 0 });
    await runs.start("t5", "d", { text: "SELECT there", offset: 0 });
    const texts = () =>
      ["c", "d"].map((id) => runs.get(tabPlace(id, "t5"))?.statements.length ?? null);
    expect(runs.get(tabPlace("c", "t5"))).not.toBe(runs.get(tabPlace("d", "t5")));
    runs.forget("d");
    expect(texts()).toEqual([0, null]);
  });
});
