import { describe, expect, it } from "vitest";

import type { PlanNode } from "~/gen/dbselect/v1/result_pb";
import { flameOf, moved, zoomed, type FlameCell, type FlameMove } from "./flame";
import { stepsOf } from "./plan";
import { node, planOf } from "./plan-fixtures";

/** boxes are cells as [step, depth, x, width], rounded to thousandths. */
function boxes(cells: FlameCell[]): number[][] {
  const round = (n: number) => Math.round(n * 1000) / 1000;
  return cells.map((c) => [c.step, c.depth, round(c.x), round(c.width)]);
}

// A root of 100 ms: a join of 80 over a scan of 50 and a scan of 10, then a subplan of 10.
const timed = stepsOf(
  planOf(
    node(
      "Limit",
      { actualMillis: 100 },
      node(
        "Hash Join",
        { actualMillis: 80 },
        node("Seq Scan", { actualMillis: 50 }),
        node("Index Scan", { actualMillis: 10 }),
      ),
      node("SubPlan", { actualMillis: 10 }),
    ),
  ),
);

describe("flameOf", () => {
  it("makes a step as wide as its time, under its parent, from the parent's left", () => {
    const flame = flameOf(timed);
    expect([flame.by, flame.rows]).toEqual(["time", 3]);
    expect(boxes(flame.cells)).toEqual([
      [0, 0, 0, 1],
      [1, 1, 0, 0.8],
      [2, 2, 0, 0.5],
      [3, 2, 0.5, 0.1],
      [4, 1, 0.8, 0.1],
    ]);
  });

  it("colors a step by its own share of the whole", () => {
    expect(flameOf(timed).cells.map((c) => [c.share, c.heat])).toEqual([
      [0.1, 1],
      [0.2, 2],
      [0.5, 4],
      [0.1, 1],
      [0.1, 1],
    ]);
  });

  const cases: Record<string, { root: PlanNode; by: string; want: number[][] }> = {
    "a step that took no time keeps a sliver, so it can be seen and reached": {
      root: node(
        "Append",
        { actualMillis: 100 },
        node("Scan", { actualMillis: 100 }),
        node("Never", { actualMillis: 0, loops: 0 }),
      ),
      by: "time",
      want: [
        [0, 0, 0, 1],
        [1, 1, 0, 0.996],
        [2, 1, 0.996, 0.002],
      ],
    },
    "children that report more than their parent make it as wide as they are": {
      root: node(
        "Limit",
        { actualMillis: 10 },
        node("Scan", { actualMillis: 30 }),
        node("Scan", { actualMillis: 10 }),
      ),
      by: "time",
      want: [
        [0, 0, 0, 1],
        [1, 1, 0, 0.749],
        [2, 1, 0.749, 0.25],
      ],
    },
    "a plan that did not run is measured by its cost": {
      root: node("Sort", { cost: 40 }, node("Scan", { cost: 30 })),
      by: "cost",
      want: [
        [0, 0, 0, 1],
        [1, 1, 0, 0.75],
      ],
    },
    "a plan with neither is drawn by its shape, a leaf a share": {
      root: node("Join", {}, node("Scan"), node("Join", {}, node("Scan"), node("Scan"))),
      by: "shape",
      want: [
        [0, 0, 0, 1],
        [1, 1, 0, 0.333],
        [2, 1, 0.333, 0.667],
        [3, 2, 0.333, 0.333],
        [4, 2, 0.667, 0.333],
      ],
    },
  };
  for (const [name, tc] of Object.entries(cases)) {
    it(name, () => {
      const flame = flameOf(stepsOf(planOf(tc.root)));
      expect(flame.by).toBe(tc.by);
      expect(boxes(flame.cells)).toEqual(tc.want);
    });
  }

  it("gives a plan drawn by its shape one color", () => {
    const flame = flameOf(stepsOf(planOf(node("Join", {}, node("Scan"), node("Scan")))));
    expect(flame.cells.map((c) => c.heat)).toEqual([0, 0, 0]);
  });

  it("draws nothing for a plan with no tree", () => {
    expect(flameOf([])).toEqual({ by: "shape", cells: [], rows: 0 });
  });
});

describe("zoomed", () => {
  const flame = flameOf(timed);

  it("spreads a step's subtree across the graph, under the steps above it", () => {
    const cells = zoomed(flame, timed, 1);
    expect(boxes(cells)).toEqual([
      [0, 0, 0, 1],
      [1, 1, 0, 1],
      [2, 2, 0, 0.625],
      [3, 2, 0.625, 0.125],
    ]);
    expect(cells.map((c) => c.above)).toEqual([true, false, false, false]);
  });

  it("keeps each step's color: a zoom changes no share", () => {
    expect(zoomed(flame, timed, 2).map((c) => [c.step, c.heat, c.above])).toEqual([
      [0, 1, true],
      [1, 2, true],
      [2, 4, false],
    ]);
  });

  it("is the whole graph at the root", () => {
    expect(zoomed(flame, timed, 0)).toBe(flame.cells);
  });
});

describe("moved", () => {
  const flame = flameOf(timed);
  const cases: Record<string, { root?: number; from: number; move: FlameMove; want: number }> = {
    "down is a step's first child": { from: 0, move: "down", want: 1 },
    "down from a leaf stays": { from: 2, move: "down", want: 2 },
    "up is the step it feeds": { from: 3, move: "up", want: 1 },
    "up from the root stays": { from: 0, move: "up", want: 0 },
    "right is the next step of the same depth": { from: 1, move: "right", want: 4 },
    "right crosses to a cousin": { from: 2, move: "right", want: 3 },
    "right from the last stays": { from: 4, move: "right", want: 4 },
    "left is the one before": { from: 4, move: "left", want: 1 },
    "first is the top": { from: 3, move: "first", want: 0 },
    "last is the last drawn": { from: 0, move: "last", want: 4 },
    "zoomed, a step not drawn is not reached": { root: 1, from: 1, move: "right", want: 1 },
    "zoomed, up reaches the steps above": { root: 1, from: 1, move: "up", want: 0 },
    "a step no longer drawn gives way to the first": { root: 1, from: 4, move: "down", want: 0 },
  };
  for (const [name, tc] of Object.entries(cases)) {
    it(name, () => {
      expect(moved(zoomed(flame, timed, tc.root ?? 0), timed, tc.from, tc.move)).toBe(tc.want);
    });
  }
});
