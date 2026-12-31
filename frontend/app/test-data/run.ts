import {
  TestDataStage,
  type TestDataCount,
  type TestDataDone,
  type TestDataProgress,
  type TestDataRefusal,
} from "~/gen/dbselect/v1/test_data_pb";
import type { FillTestDataResponse } from "~/gen/dbselect/v1/dbselect_service_pb";

/** Run is one fill: the tables it writes, how far it is, and how it ended. */
export interface Run {
  phase: "idle" | "running" | "cancelling" | "done";
  id: string;
  /** seed is the one its rows were made from. */
  seed: string;
  /** tables are in the order they are filled, each with the rows it held before. */
  tables: readonly TestDataCount[];
  /** at is what the fill does now. */
  at: TestDataProgress | undefined;
  /** written are the rows of each table so far, by its place. */
  written: Readonly<Record<number, number>>;
  /** began is when each table's rows began to be written, by its place, in milliseconds. */
  began: Readonly<Record<number, number>>;
  done: TestDataDone | undefined;
  /** error is what closed the stream before it said how the fill ended. */
  error: unknown;
  startTime: number;
  endTime: number;
}

export const idleRun: Run = {
  phase: "idle",
  id: "",
  seed: "",
  tables: [],
  at: undefined,
  written: {},
  began: {},
  done: undefined,
  error: undefined,
  startTime: 0,
  endTime: 0,
};

/** filling reports a run that has not ended. */
export function filling(run: Run): boolean {
  return run.phase === "running" || run.phase === "cancelling";
}

/** told is a run once it has heard what its stream sent. */
export function told(
  run: Run,
  events: readonly Pick<FillTestDataResponse, "event">[],
  now: number,
): Run {
  return events.reduce((next, { event }): Run => {
    switch (event.case) {
      case "started":
        return { ...next, id: event.value.fillId, tables: event.value.tables };
      case "progress": {
        const { stage, table, rows } = event.value;
        const writes = stage === TestDataStage.ROWS;
        return {
          ...next,
          at: event.value,
          written: writes ? { ...next.written, [table]: Number(rows) } : next.written,
          began:
            writes && next.began[table] === undefined
              ? { ...next.began, [table]: now }
              : next.began,
        };
      }
      case "done":
        return { ...next, done: event.value };
      default:
        return next;
    }
  }, run);
}

/** Standing is where a table of a run under way stands. Written is not kept: that is the commit's to say. */
export type Standing = "trying" | "filling" | "waiting" | "written";

export function standingOf(run: Run, place: number): Standing {
  const { at } = run;
  switch (at?.stage) {
    case TestDataStage.TRYING:
      return place === at.table ? "trying" : "waiting";
    case TestDataStage.ROWS:
      return place < at.table ? "written" : place === at.table ? "filling" : "waiting";
    case TestDataStage.KEYS:
    case TestDataStage.COMMITTING:
      return "written";
    default:
      return "waiting";
  }
}

/** tookOf is how long a written table took, in milliseconds: until the next one began. */
export function tookOf(run: Run, place: number): number | undefined {
  const from = run.began[place];
  const to = run.began[place + 1];
  return from === undefined || to === undefined ? undefined : to - from;
}

/** Outcome is how a run ended. Only "filled" kept rows; of "lost" the server cannot say. */
export type Outcome = "filled" | "canceled" | "trial" | "refused" | "unstarted" | "lost";

export function outcomeOf(run: Run): Outcome | undefined {
  if (run.phase !== "done") {
    return undefined;
  }
  const { done } = run;
  if (!done) {
    return run.id === "" ? "unstarted" : "lost";
  }
  if (done.canceled) {
    return "canceled";
  }
  if (done.refusal) {
    return done.refusal.unknown ? "lost" : done.refusal.trying ? "trial" : "refused";
  }
  return "filled";
}

/** refusedColumn is the column of a refused row the database's words name, or "" where they name none for certain. */
export function refusedColumn(refusal: TestDataRefusal): string {
  const words = new Set(refusal.message.toLowerCase().split(/[^\p{L}\p{N}_]+/u));
  const named = refusal.values.filter((v) => words.has(v.column.toLowerCase()));
  return named.length === 1 ? named[0]!.column : "";
}
