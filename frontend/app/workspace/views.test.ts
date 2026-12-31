import { describe, expect, it } from "vitest";

import { ResultRows } from "~/grid/result-rows";
import type { ResultRun, StatementRun } from "./runs";
import { resultViews, rowsText } from "./views";

function result(n: number, rows: number, done = true, capped = false): ResultRun {
  return {
    result: n,
    columns: [],
    rows: new ResultRows(0),
    kept: rows,
    rowCount: done ? BigInt(rows) : 0n,
    truncated: capped,
    capped,
    done,
  };
}

function statement(
  index: number,
  status: StatementRun["status"],
  results: ResultRun[],
): StatementRun {
  return {
    index,
    offset: 0,
    length: 0,
    status,
    scripted: false,
    results,
    rowsAffected: 0n,
    durationMs: 0n,
    parameters: [],
  };
}

describe("resultViews", () => {
  const cases: Record<
    string,
    {
      statements: StatementRun[];
      want: { key: string; number: string; status: string; rows: bigint; capped?: boolean }[];
    }
  > = {
    "a result read only to the rows kept says its count is capped": {
      statements: [
        statement(0, "done", [result(0, 3, true, true)]),
        statement(1, "done", [result(0, 2, true, true), result(1, 5)]),
      ],
      want: [
        { key: "s0", number: "1", status: "done", rows: 3n, capped: true },
        { key: "s1", number: "2.1", status: "done", rows: 2n, capped: true },
        { key: "s1r1", number: "2.2", status: "done", rows: 5n },
      ],
    },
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
        ...(v.capped ? { capped: true } : {}),
      }));
      expect(got).toEqual(tt.want);
    });
  }
});

describe("rowsText", () => {
  const cases: Record<string, { rowCount: bigint; capped: boolean; want: string }> = {
    "no rows": { rowCount: 0n, capped: false, want: "0 rows" },
    "one row": { rowCount: 1n, capped: false, want: "1 row" },
    "many rows, grouped": { rowCount: 1234567n, capped: false, want: "1,234,567 rows" },
    "a capped count": { rowCount: 10000n, capped: true, want: "10,000+ rows" },
    "a capped count of one is still of several": { rowCount: 1n, capped: true, want: "1+ rows" },
  };
  for (const [name, tt] of Object.entries(cases)) {
    it(name, () => {
      expect(rowsText(tt)).toBe(tt.want);
    });
  }
});
