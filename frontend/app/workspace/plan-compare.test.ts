import { describe, expect, it } from "vitest";

import { PlanUnit, type PlanNode } from "~/gen/dbselect/v1/result_pb";
import { formatMillis, stepsOf } from "./plan";
import { changeOf, changeText, pairsOf, readsOf, rowsOf, type Change } from "./plan-compare";
import { node, planOf } from "./plan-fixtures";

describe("pairsOf", () => {
  const names = (now: PlanNode, then: PlanNode) =>
    pairsOf(stepsOf(planOf(now)), stepsOf(planOf(then))).map((p) => [
      p.path,
      p.depth,
      p.now?.node.operation ?? "",
      p.then?.node.operation ?? "",
    ]);
  const cases: Record<string, { now: PlanNode; then: PlanNode; want: (string | number)[][] }> = {
    "steps in the same places pair, whatever each is": {
      now: node("Limit", {}, node("Index Scan")),
      then: node("Limit", {}, node("Sort", {}, node("Seq Scan"))),
      want: [
        ["0", 0, "Limit", "Limit"],
        ["0.0", 1, "Index Scan", "Sort"],
        ["0.0.0", 2, "", "Seq Scan"],
      ],
    },
    "a child the other plan lacks is a pair of one, with all under it": {
      now: node("Join", {}, node("Scan a"), node("Hash", {}, node("Scan b"))),
      then: node("Join", {}, node("Scan a")),
      want: [
        ["0", 0, "Join", "Join"],
        ["0.0", 1, "Scan a", "Scan a"],
        ["0.1", 1, "Hash", ""],
        ["0.1.0", 2, "Scan b", ""],
      ],
    },
    "a parent comes before its children, each plan's in its own order": {
      now: node("A", {}, node("B", {}, node("C")), node("D")),
      then: node("A", {}, node("B"), node("D", {}, node("E"))),
      want: [
        ["0", 0, "A", "A"],
        ["0.0", 1, "B", "B"],
        ["0.0.0", 2, "C", ""],
        ["0.1", 1, "D", "D"],
        ["0.1.0", 2, "", "E"],
      ],
    },
  };
  for (const [name, tc] of Object.entries(cases)) {
    it(name, () => {
      expect(names(tc.now, tc.then)).toEqual(tc.want);
    });
  }

  it("pairs nothing where neither plan has a tree", () => {
    expect(pairsOf([], [])).toEqual([]);
  });
});

describe("changeOf", () => {
  const cases: Record<string, { now?: number; then?: number; less?: boolean; want: Change }> = {
    "less of what is better less is better": {
      now: 60,
      then: 100,
      less: true,
      want: { now: 60, then: 100, by: -40, ratio: 0.6, tone: "better" },
    },
    "more of it is worse": {
      now: 300,
      then: 100,
      less: true,
      want: { now: 300, then: 100, by: 200, ratio: 3, tone: "worse" },
    },
    "a change within a tenth has no tone": {
      now: 105,
      then: 100,
      less: true,
      want: { now: 105, then: 100, by: 5, ratio: 1.05, tone: undefined },
    },
    "rows are neither better nor worse": {
      now: 10,
      then: 1000,
      want: { now: 10, then: 1000, by: -990, ratio: 0.01, tone: undefined },
    },
    "from nothing there is no ratio": {
      now: 8,
      then: 0,
      less: true,
      want: { now: 8, then: 0, by: 8, ratio: undefined, tone: "worse" },
    },
    "a number one plan lacks is not compared": { now: 8, want: { now: 8, then: undefined } },
  };
  for (const [name, tc] of Object.entries(cases)) {
    it(name, () => {
      expect(changeOf(tc.now, tc.then, tc.less)).toEqual(tc.want);
    });
  }
});

describe("changeText", () => {
  const cases: Record<string, { now?: number; then?: number; want: string }> = {
    "less, by its part": { now: 2100, then: 3741.2, want: "−1,641.20 ms (−44%)" },
    "more, by its part": { now: 148, then: 100, want: "+48.00 ms (+48%)" },
    "twice or more, as a factor": { now: 310, then: 100, want: "+210.00 ms (×3.1)" },
    "ten times or more, as a whole factor": { now: 1234, then: 100, want: "+1,134.00 ms (×12)" },
    "a change too small for a percent is still one": {
      now: 1000.01,
      then: 1000,
      want: "+0.01 ms (+1%)",
    },
    "from nothing": { now: 5, then: 0, want: "+5.00 ms" },
    "the same": { now: 5, then: 5, want: "no change" },
    "only in this plan": { now: 5, want: "not in the other plan" },
    "only in the other": { then: 5, want: "was 5.00 ms" },
    "in neither": { want: "" },
  };
  for (const [name, tc] of Object.entries(cases)) {
    it(name, () => {
      expect(changeText(changeOf(tc.now, tc.then), formatMillis)).toBe(tc.want);
    });
  }
});

describe("what a step is compared by", () => {
  const [step] = stepsOf(
    planOf(
      node("Seq Scan", {
        actualRows: 7,
        estimatedRows: 70,
        measures: [{ name: "Read", unit: PlanUnit.BYTES, value: 8192, total: 16384 }],
      }),
    ),
  );
  it("is its rows where both plans ran, else its estimate", () => {
    expect([rowsOf(step, true), rowsOf(step, false), rowsOf(undefined, true)]).toEqual([
      7,
      70,
      undefined,
    ]);
  });

  it("is what it read itself", () => {
    expect([readsOf(step), readsOf(undefined), readsOf(stepsOf(planOf(node("Sort")))[0])]).toEqual([
      8192,
      undefined,
      undefined,
    ]);
  });
});
