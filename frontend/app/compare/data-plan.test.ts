import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DataTableSchema, type DataTable } from "~/gen/dbselect/v1/data_compare_pb";
import {
  comparedColumns,
  compareSpecs,
  factsOf,
  isIncluded,
  listSpecs,
  narrowed,
  narrowOf,
  NO_RULE,
  notCompared,
  paired,
  pairName,
  pairsOf,
  rowsToRead,
  rulesOf,
  scoped,
  setIncluded,
  shownPairs,
  unpaired,
} from "./data-plan";

function table(init: MessageInitShape<typeof DataTableSchema>): DataTable {
  return create(DataTableSchema, { sourceRows: -1, targetRows: -1, ...init });
}

const plans = table({
  source: "plans",
  target: "plans",
  key: ["id"],
  sourceRows: 6,
  targetRows: 5,
  columns: [
    { source: "id", target: "id" },
    { source: "name", target: "name" },
    { source: "updated_at", target: "updated_at", reason: "left out", leftOut: true },
    { target: "legacy", reason: "the source has no such column" },
  ],
});
const settings = table({
  source: "settings",
  target: "settings",
  needsKey: true,
  reason: "the tables have no key both sides share: pick the columns that name one row",
});
const onlyTarget = table({ target: "audit", reason: "the source has no such table" });
const onlySource = table({ source: "Audit_v2", reason: "the target has no such table" });
const tables = [plans, settings, onlyTarget, onlySource];

describe("a pair's narrowing", () => {
  it("keeps a pair only while something narrows it", () => {
    const left = narrowed({}, plans, { leftOut: ["updated_at"] });
    expect(left.plans).toMatchObject({ source: "plans", byHand: false, leftOut: ["updated_at"] });
    expect(narrowed(left, plans, { leftOut: [] })).toEqual({});
    expect(narrowed({}, plans, { targetWhere: "id > 3" }).plans?.targetWhere).toBe("id > 3");
    expect(narrowOf({}, plans)).toMatchObject({ source: "plans", key: [], columns: [] });
  });

  it("pairs a table with one other alone, and lets a pair go back to its name", () => {
    const kept = narrowed({}, onlySource, { leftOut: ["x"] });
    const next = paired(narrowed(kept, plans, { key: ["name"] }), "audit", "Audit_v2");
    expect(next.audit).toMatchObject({ source: "Audit_v2", byHand: true, key: [] });
    expect(next.plans?.key).toEqual(["name"]);
    // The pair that held the source table by its own name gave it up.
    expect(paired(next, "plans", "Audit_v2").audit).toBeUndefined();
    expect(unpaired(next, "audit")).toEqual({ plans: next.plans });
  });

  it("asks a listing only for what changes how tables and columns pair", () => {
    const narrowing = narrowed(narrowed({}, plans, { targetWhere: "id > 3" }), settings, {
      key: ["name"],
    });
    expect(listSpecs(narrowing)).toEqual([
      {
        source: "settings",
        target: "settings",
        columns: [],
        leftOut: [],
        key: ["name"],
        wholeRows: false,
      },
    ]);
    expect(listSpecs(narrowed({}, plans, { sourceWhere: "true" }))).toEqual([]);
  });

  it("compares two files by whole rows, or their columns by rules", () => {
    const rules = {
      id: { ...NO_RULE, numbers: "1", trimSpace: true },
      name: { ...NO_RULE, numbers: " 0.5", seconds: "-1", ignoreCase: true },
      legacy: { ...NO_RULE, ignoreCase: true },
    };
    // A key is matched as it is written, and a column that is not compared has no rule to be compared by.
    expect(rulesOf(plans, { ...narrowOf({}, plans), rules })).toEqual([
      { target: "id", ignoreCase: false, trimSpace: true },
      { target: "name", numbersWithin: 0.5, ignoreCase: true, trimSpace: false },
    ]);
    const whole = narrowed({}, plans, { wholeRows: true, key: ["name"], rules });
    expect(rulesOf(plans, whole.plans!).some((r) => r.numbersWithin !== undefined)).toBe(false);
    expect(listSpecs(whole)).toMatchObject([{ wholeRows: true, key: [] }]);
    expect(factsOf(whole.plans!)).toEqual(["whole rows", "3 columns by a rule"]);
    expect(listSpecs(narrowed({}, plans, { rules }))).toEqual([]);
  });

  it("says what a shut fold holds", () => {
    expect(
      factsOf({
        ...narrowOf({}, plans),
        leftOut: ["updated_at"],
        key: ["code", "region"],
        columns: [{ source: "label", target: "name" }],
        sourceWhere: " active ",
        targetWhere: "  ",
      }),
    ).toEqual(["1 column left out", "key code, region", "1 column paired by hand", "source WHERE"]);
    expect(factsOf(narrowOf({}, plans))).toEqual([]);
  });
});

describe("the pairs of a listing", () => {
  it("names a pair by its table, or by both where they differ", () => {
    const cases: Record<string, { table: DataTable; want: string }> = {
      "one name": { table: plans, want: "plans" },
      "the target alone": { table: onlyTarget, want: "audit" },
      "the source alone": { table: onlySource, want: "Audit_v2" },
      "two names": { table: table({ source: "Plans", target: "plans" }), want: "Plans → plans" },
    };
    for (const [name, { table: t, want }] of Object.entries(cases)) {
      expect(pairName(t), name).toBe(want);
    }
  });

  it("compares what can be compared, but for a table paired with itself", () => {
    const pairs = pairsOf(tables, false);
    expect(pairs.map((p) => p.id)).toEqual(["plans", "settings", "audit", "source Audit_v2"]);
    expect(pairs.map((p) => isIncluded(p, {}))).toEqual([true, false, false, false]);
    expect(isIncluded(pairs[0]!, { plans: false })).toBe(false);
    // Turned on by hand, a pair with a reason is still not compared.
    expect(isIncluded(pairs[1]!, { settings: true })).toBe(false);
    expect(pairsOf(tables, true)[0]!.why).toMatch(/one table on both sides/);
    expect(pairsOf([table({ source: "plans_old", target: "plans" })], true)[0]!.why).toBe("");
  });

  it("turns on and off only what can be compared, and only what is listed", () => {
    const pairs = pairsOf(tables, false);
    expect(setIncluded(pairs, { other: true }, false)).toEqual({ other: true, plans: false });
    expect(setIncluded(shownPairs(pairs, "sett"), {}, true)).toEqual({});
  });

  it("filters by either table's name, whatever its case", () => {
    const pairs = pairsOf(tables, false);
    expect(shownPairs(pairs, "AUDIT").map((p) => p.id)).toEqual(["audit", "source Audit_v2"]);
    expect(shownPairs(pairs, "  ")).toHaveLength(4);
    expect(shownPairs(pairs, "plans x")).toEqual([]);
  });

  it("narrows to one table of the target", () => {
    expect(scoped(tables, undefined)).toHaveLength(4);
    expect(scoped(tables, "plans")).toEqual([plans]);
    expect(scoped(tables, "gone")).toEqual([]);
    // A name of another case is found where one table alone has it, and its own table is before it.
    const upper = table({ source: "PLANS", target: "PLANS" });
    expect(scoped(tables, "Plans")).toEqual([plans]);
    expect(scoped([...tables, upper], "PLANS")).toEqual([upper]);
    expect(scoped([...tables, upper], "Plans")).toEqual([]);
  });

  it("asks a compare for the pairs included, each with its narrowing", () => {
    const other = table({ source: "Regions", target: "regions", key: ["code"] });
    const pairs = pairsOf([plans, settings, other], false);
    const narrowing = narrowed({}, plans, {
      leftOut: ["updated_at"],
      sourceWhere: " id < 100 ",
      columns: [{ source: "label", target: "name" }],
    });
    expect(compareSpecs(pairs, narrowing, {})).toEqual([
      {
        source: "plans",
        target: "plans",
        columns: [{ source: "label", target: "name" }],
        leftOut: ["updated_at"],
        key: [],
        wholeRows: false,
        rules: [],
        sourceWhere: "id < 100",
        targetWhere: "",
        overwriteChanged: false,
      },
      {
        source: "Regions",
        target: "regions",
        columns: [],
        leftOut: [],
        key: [],
        wholeRows: false,
        rules: [],
        sourceWhere: "",
        targetWhere: "",
        overwriteChanged: false,
      },
    ]);
    expect(compareSpecs(pairs, narrowing, { plans: false, regions: false })).toEqual([]);
  });

  it("adds up the planners' estimates, and says nothing where there is none", () => {
    expect(rowsToRead([plans, settings])).toBe(11);
    expect(rowsToRead([settings, onlyTarget])).toBeUndefined();
  });

  it("tells the columns compared from those left out and those that cannot be", () => {
    expect(comparedColumns(plans).map((c) => c.target)).toEqual(["id", "name"]);
    expect(notCompared(plans).map((c) => c.target)).toEqual(["legacy"]);
  });
});
