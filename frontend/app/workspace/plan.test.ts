import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { PlanSchema, PlanUnit, PlanWarning, type PlanNode } from "~/gen/dbselect/v1/result_pb";
import {
  formatCost,
  formatMeasure,
  formatMillis,
  formatRows,
  formatShare,
  readingsOf,
  rowsSay,
  shapeOf,
  stepsOf,
} from "./plan";
import { node, parallel, planOf } from "./plan-fixtures";

describe("stepsOf", () => {
  it("times a parallel step by the clock, and a step's own time without its children's", () => {
    expect(
      stepsOf(parallel).map((s) => [s.node.operation, s.path, s.depth, s.parent, s.time, s.own]),
    ).toEqual([
      ["Sort", "0", 0, -1, 1200, 200],
      ["Gather", "0.0", 1, 0, 1000, 100],
      ["Seq Scan", "0.0.0", 2, 1, 900, 900],
    ]);
  });

  const cases: Record<string, { root: PlanNode; want: [number | undefined, number][] }> = {
    "a step's loops are all counted": {
      root: node(
        "Nested Loop",
        { actualMillis: 50, loops: 1 },
        node("Index Scan", { actualMillis: 0.01, loops: 4000 }),
      ),
      want: [
        [50, 10],
        [40, 40],
      ],
    },
    "a step with no time passes its children's up": {
      root: node(
        "Limit",
        { actualMillis: 30 },
        node("Render", {}, node("Scan", { actualMillis: 20 })),
      ),
      want: [
        [30, 10],
        [undefined, 0],
        [20, 20],
      ],
    },
    "children that report more than their parent leave it none of its own": {
      root: node("Limit", { actualMillis: 5 }, node("Scan", { actualMillis: 9 })),
      want: [
        [5, 0],
        [9, 9],
      ],
    },
    "a plan that did not run has no times": {
      root: node("Limit", { cost: 3 }, node("Scan", { cost: 2 })),
      want: [
        [undefined, 0],
        [undefined, 0],
      ],
    },
  };
  for (const [name, tc] of Object.entries(cases)) {
    it(name, () => {
      expect(stepsOf(planOf(tc.root)).map((s) => [s.time, s.own])).toEqual(tc.want);
    });
  }

  it("is empty for a plan with no tree", () => {
    expect(stepsOf(create(PlanSchema, { raw: "text" }))).toEqual([]);
  });
});

describe("shapeOf", () => {
  it("says which numbers a plan that ran carries, and counts its warnings", () => {
    const shape = shapeOf(parallel);
    expect({ ...shape, steps: shape.steps.length }).toEqual({
      steps: 3,
      total: 1200,
      estimated: true,
      costed: false,
      ran: true,
      looped: true,
      timed: true,
      repeats: true,
      analyzed: true,
      counts: [
        { warning: PlanWarning.DISK_READ, count: 1 },
        { warning: PlanWarning.MISESTIMATE, count: 1 },
      ],
    });
  });

  it("knows a plan that did not run from one whose steps carry no times", () => {
    const planned = shapeOf(planOf(node("Scan", { cost: 2, estimatedRows: 4 })));
    expect([planned.analyzed, planned.costed, planned.timed, planned.ran]).toEqual([
      false,
      true,
      false,
      false,
    ]);
    expect(shapeOf(planOf(node("Scan"), { executionMillis: 3 })).analyzed).toBe(true);
  });

  it("names rows as one loop's only where a step ran more or less than once", () => {
    const once = shapeOf(planOf(node("Scan", { actualRows: 4, loops: 1 })));
    const never = shapeOf(planOf(node("Scan", { actualRows: 0, loops: 0 })));
    expect([once.repeats, never.repeats, shapeOf(parallel).repeats]).toEqual([false, true, true]);
    expect([rowsSay("rows", once), rowsSay("est. rows", once, never)]).toEqual([
      "rows",
      "est. rows / loop",
    ]);
  });
});

describe("formats", () => {
  it("groups digits and keeps a loop's average to two decimals", () => {
    expect(formatRows(4109391.33)).toBe("4,109,391.33");
    expect(formatRows(5214049)).toBe("5,214,049");
    expect(formatRows(0.333)).toBe("0.33");
  });

  it("writes a time with two decimals", () => {
    expect(formatMillis(11613.4)).toBe("11,613.40 ms");
    expect(formatMillis(0.004)).toBe("0.00 ms");
  });

  it("keeps two digits of a cost under 10", () => {
    expect([formatCost(1234567.89), formatCost(12), formatCost(0.0032), formatCost(0)]).toEqual([
      "1,234,567.9",
      "12.0",
      "0.0032",
      "0.0",
    ]);
  });

  it("says a share too small to round is under one percent", () => {
    expect([formatShare(0), formatShare(0.004), formatShare(0.126), formatShare(1)]).toEqual([
      "0%",
      "<1%",
      "13%",
      "100%",
    ]);
  });

  it("writes a measure in its unit", () => {
    expect([
      formatMeasure(9_600_000_000, PlanUnit.BYTES),
      formatMeasure(12.5, PlanUnit.MILLIS),
      formatMeasure(1200, PlanUnit.COUNT),
    ]).toEqual(["9.6 GB", "12.50 ms", "1,200"]);
  });
});

describe("readingsOf", () => {
  const read = (value: number, total?: number) => ({
    name: "Read",
    unit: PlanUnit.BYTES,
    value,
    total,
  });
  const steps = stepsOf(
    planOf(
      node(
        "Limit",
        { measures: [read(0, 9_000_000)] },
        node(
          "Sort",
          {
            measures: [read(0, 9_000_000), { name: "Memory", unit: PlanUnit.BYTES, value: 26_000 }],
          },
          node(
            "Seq Scan",
            { measures: [read(8_000_000, 9_000_000)] },
            node("Init", { measures: [read(1_000_000, 1_000_000)] }),
          ),
        ),
      ),
    ),
  );
  const cases: Record<string, { step: number; want: ReturnType<typeof readingsOf> }> = {
    "the root shows the plan's totals, though none is its own": {
      step: 0,
      want: [{ name: "Read", own: undefined, total: "9.0 MB" }],
    },
    "a step shows only what it has a number of its own for": {
      step: 1,
      want: [{ name: "Memory", own: "26 kB", total: undefined }],
    },
    "a number with its children's follows where that is more": {
      step: 2,
      want: [{ name: "Read", own: "8.0 MB", total: "9.0 MB" }],
    },
    "a total that is the step's own is said once": {
      step: 3,
      want: [{ name: "Read", own: "1.0 MB", total: undefined }],
    },
  };
  for (const [name, tc] of Object.entries(cases)) {
    it(name, () => {
      expect(readingsOf(steps[tc.step]!)).toEqual(tc.want);
    });
  }
});
