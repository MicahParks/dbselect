import { describe, expect, it } from "vitest";

import type { ResultRun, StatementRun } from "./runs";
import { resultViews } from "./views";

function result(n: number, rows: number, done = true): ResultRun {
  return {
    result: n,
    columns: [],
    rows: Array.from({ length: rows }, () => ({ cells: [] }) as never),
    gridRows: [],
    rowCount: done ? BigInt(rows) : 0n,
    truncated: false,
    done,
  };
}

function statement(
  index: number,
  status: StatementRun["status"],
  results: ResultRun[],
): StatementRun {
  return { index, offset: 0, length: 0, status, results, rowsAffected: 0n, durationMs: 0n };
}

describe("resultViews", () => {
  const cases: Record<
    string,
    {
      statements: StatementRun[];
      want: { key: string; number: string; status: string; rows: bigint }[];
    }
  > = {
    "a statement of one result set, and one of none, a tab each": {
      statements: [statement(0, "done", [result(0, 3)]), statement(1, "done", [])],
      want: [
        { key: "s0", number: "1", status: "done", rows: 3n },
        { key: "s1", number: "2", status: "done", rows: 0n },
      ],
    },
    "a statement of several result sets, a tab each, the first keeping the statement's key": {
      statements: [statement(0, "done", [result(0, 2), result(1, 5)])],
      want: [
        { key: "s0", number: "1.1", status: "done", rows: 2n },
        { key: "s0r1", number: "1.2", status: "done", rows: 5n },
      ],
    },
    "a result set still coming counts the rows so far": {
      statements: [statement(0, "running", [result(0, 2), result(1, 4, false)])],
      want: [
        { key: "s0", number: "1.1", status: "done", rows: 2n },
        { key: "s0r1", number: "1.2", status: "running", rows: 4n },
      ],
    },
    "a failure after several result sets has a tab of its own": {
      statements: [statement(0, "failed", [result(0, 1), result(1, 1)])],
      want: [
        { key: "s0", number: "1.1", status: "done", rows: 1n },
        { key: "s0r1", number: "1.2", status: "done", rows: 1n },
        { key: "s0f", number: "1.3", status: "failed", rows: 0n },
      ],
    },
    "a failure in a result set of several is that result set's tab": {
      statements: [statement(0, "failed", [result(0, 1), result(1, 0, false)])],
      want: [
        { key: "s0", number: "1.1", status: "done", rows: 1n },
        { key: "s0r1", number: "1.2", status: "failed", rows: 0n },
      ],
    },
    "a failure after one result set is the statement's tab, as before": {
      statements: [statement(0, "failed", [result(0, 1, false)])],
      want: [{ key: "s0", number: "1", status: "failed", rows: 1n }],
    },
  };
  for (const [name, tt] of Object.entries(cases)) {
    it(name, () => {
      const got = resultViews(tt.statements).map((v) => ({
        key: v.key,
        number: v.number,
        status: v.status,
        rows: v.rowCount,
      }));
      expect(got).toEqual(tt.want);
    });
  }
});
