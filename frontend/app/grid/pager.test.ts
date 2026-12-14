import { describe, expect, it } from "vitest";

import { pageRange } from "./pager";

describe("pageRange", () => {
  const tests: Record<
    string,
    { drawn: Parameters<typeof pageRange>[0]; total: Parameters<typeof pageRange>[1]; want: string }
  > = {
    "the first page": {
      drawn: { page: 0, pageSize: 25, rows: 25 },
      total: { rows: 120, estimated: false },
      want: "1–25 of 120",
    },
    "a last page of fewer rows": {
      drawn: { page: 4, pageSize: 25, rows: 20 },
      total: { rows: 120, estimated: false },
      want: "101–120 of 120",
    },
    "counts are grouped": {
      drawn: { page: 1_999_984, pageSize: 25, rows: 12 },
      total: { rows: 49_999_612, estimated: false },
      want: "49,999,601–49,999,612 of 49,999,612",
    },
    "an estimate is marked": {
      drawn: { page: 40, pageSize: 50, rows: 50 },
      total: { rows: 49_999_612, estimated: true },
      want: "2,001–2,050 of ~49,999,612",
    },
    "a page past the rows": {
      drawn: { page: 3, pageSize: 25, rows: 0 },
      total: { rows: 60, estimated: true },
      want: "0 of ~60",
    },
  };
  for (const [name, { drawn, total, want }] of Object.entries(tests)) {
    it(name, () => {
      expect(pageRange(drawn, total)).toBe(want);
    });
  }
});
