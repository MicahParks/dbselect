import { describe, expect, it } from "vitest";

import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { columnFilters, sortKeys } from "./filters";

const columns = [
  { name: "id", category: TypeCategory.NUMBER },
  { name: "name", category: TypeCategory.TEXT },
  { name: "at", category: TypeCategory.DATETIME },
  { name: "status", category: TypeCategory.ENUM },
];

describe("sortKeys", () => {
  it("maps grid column ids to column names", () => {
    const keys = sortKeys(
      [
        { id: "c1", desc: true },
        { id: "c9", desc: false },
      ],
      columns,
    );
    expect(keys.map((k) => [k.column, k.descending])).toEqual([["name", true]]);
  });
});

describe("columnFilters", () => {
  it("maps each filter type and skips empties", () => {
    const filters = columnFilters(
      [
        { id: "c0", value: [1, ""] },
        { id: "c1", value: "av" },
        { id: "c2", value: ["2026-01-01", undefined] },
        { id: "c3", value: ["paid", "shipped"] },
        { id: "c1", value: "" },
        { id: "c0", value: ["", ""] },
      ],
      columns,
    );
    expect(filters.map((f) => [f.column, f.match.case])).toEqual([
      ["id", "numberRange"],
      ["name", "contains"],
      ["at", "dateRange"],
      ["status", "in"],
    ]);
    expect(filters[0]!.match.value).toMatchObject({ min: "1", max: "" });
    expect(filters[3]!.match.value).toMatchObject({ values: ["paid", "shipped"] });
  });
});
