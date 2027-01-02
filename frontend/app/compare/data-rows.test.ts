import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  DataDifferenceSchema,
  DataTableSchema,
  type DataDifference,
} from "~/gen/dbselect/v1/data_compare_pb";
import { isLong, keyPlaces, keyText, rowNumber, shownPlaces, valueText } from "./data-rows";

const table = create(DataTableSchema, {
  source: "plans",
  target: "plans",
  key: ["region", "id"],
  columns: [
    { source: "id", target: "id" },
    { source: "legacy", target: "", reason: "the target has no such column" },
    { source: "name", target: "name" },
    { source: "region", target: "region" },
    { source: "price", target: "price" },
    { source: "note", target: "note", reason: "left out", leftOut: true },
  ],
});

function difference(values: (string | null)[], changed: number[] = []): DataDifference {
  const side = values.map((text) => (text === null ? { null: true } : { text }));
  return create(DataDifferenceSchema, { id: "1", source: side, target: side, changed });
}

describe("keyPlaces", () => {
  it("finds the key among the columns compared, in the key's order", () => {
    expect(keyPlaces(table)).toEqual([2, 0]);
  });
});

describe("keyText", () => {
  it("names a row by each column of its key", () => {
    expect(keyText(table, difference(["7", "Pro", "eu", "9.00"]), "update")).toBe(
      "region = eu, id = 7",
    );
  });

  it("reads a row only the target has from the target", () => {
    const d = create(DataDifferenceSchema, {
      target: [{ text: "8" }, { text: "Old" }, { null: true }, { text: "1" }],
    });
    expect(keyText(table, d, "delete")).toBe("region = NULL, id = 8");
  });

  it("names a row whose key changes by both", () => {
    const d = create(DataDifferenceSchema, {
      source: [{ text: "7" }, { text: "Pro" }, { text: "EU" }, { text: "1" }],
      target: [{ text: "7" }, { text: "Pro" }, { text: "eu" }, { text: "1" }],
      changed: [2],
    });
    expect(keyText(table, d, "update")).toBe("region = eu → EU, id = 7");
  });
});

describe("rowNumber", () => {
  it("names a file's row by its place, in both files where it moved", () => {
    const at = (sourceNumber: bigint, targetNumber: bigint) =>
      rowNumber(create(DataDifferenceSchema, { sourceNumber, targetNumber }));
    expect([at(0n, 0n), at(1200n, 0n), at(3n, 3n), at(4n, 3n)]).toEqual([
      "",
      "1,200",
      "3",
      "3 → 4",
    ]);
    const whole = create(DataTableSchema, { source: "a", target: "b" });
    const d = create(DataDifferenceSchema, { sourceNumber: 9n });
    expect(keyText(whole, d, "insert")).toBe("row 9");
  });
});

describe("valueText", () => {
  it("tells NULL from empty text", () => {
    expect(valueText(difference([null]).source[0])).toBe("NULL");
    expect(valueText(difference([""]).source[0])).toBe("");
    expect(valueText(undefined)).toBe("NULL");
  });
});

describe("shownPlaces", () => {
  const rows = [
    difference(["7", "Pro", "eu", "9.00"], [3]),
    difference(["8", "Max", "eu", "19.00"], [3]),
  ];

  it("lists rows that differ under the columns that differ in one of them", () => {
    expect(shownPlaces(table, "update", rows, false)).toEqual([3]);
  });

  it("lists every column but the key when asked, and for rows one side lacks", () => {
    expect(shownPlaces(table, "update", rows, true)).toEqual([1, 3]);
    expect(shownPlaces(table, "insert", rows, false)).toEqual([1, 3]);
    expect(shownPlaces(table, "delete", [], false)).toEqual([1, 3]);
  });
});

describe("isLong", () => {
  const long = "x".repeat(401);

  it("finds a long value on either side of a row that differs", () => {
    const d = create(DataDifferenceSchema, {
      source: [{ text: "7" }, { text: "short" }],
      target: [{ text: "7" }, { text: long }],
      changed: [1],
    });
    expect([isLong(d, "update", 0), isLong(d, "update", 1)]).toEqual([false, true]);
  });

  it("reads the one side a row is on, and a NULL as nothing", () => {
    const d = create(DataDifferenceSchema, {
      source: [{ text: long }, { null: true }],
      target: [{ text: "8" }, { text: long }],
    });
    expect([isLong(d, "insert", 0), isLong(d, "insert", 1)]).toEqual([true, false]);
    expect([isLong(d, "delete", 0), isLong(d, "delete", 1)]).toEqual([false, true]);
  });
});
