import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ResultSetSchema } from "~/gen/dbselect/v1/result_pb";
import { keyOf } from "./pending";
import { keyIndexes, placesIn, tableRows } from "./read-rows";

const result = (columns: string[], ...rows: string[][]) =>
  create(ResultSetSchema, {
    columns: columns.map((name) => ({ name })),
    rows: rows.map((cells) => ({ cells: cells.map((text) => ({ text })) })),
  });

describe("keyIndexes", () => {
  it("finds each key column, and puts one that is not a column after the columns", () => {
    expect(keyIndexes(["a", "b", "c"], ["c", "a"])).toEqual([2, 0]);
    expect(keyIndexes(["v"], ["rowid"])).toEqual([1]);
  });
});

describe("placesIn", () => {
  it("finds a name's place, the nth of one that is twice, and none of one that is not there", () => {
    expect(placesIn(["b", "a", "new", "a"], ["a", "a", "b"])).toEqual([2, 0, undefined, 1]);
  });
});

describe("tableRows", () => {
  it("puts each cell under the column of its name, and keys a row by the cells sent for its key", () => {
    // A column was put first after the table was described: id is where code is thought to be.
    const rows = tableRows(
      result(["added", "id", "code"], ["x", "7", "70"]),
      50,
      ["id", "code"],
      ["id"],
      1,
    );
    expect(rows).toEqual([
      { __i: 50, __key: rows[0]!.__id, __id: rows[0]!.__id, c0: "7", c1: "70" },
    ]);
    expect(keyOf(rows[0]!)).toEqual({ columns: ["id"], cells: [{ text: "7", isNull: false }] });
  });
  it("keys a row by what is sent past its columns, which is no cell of it", () => {
    const [row] = tableRows(result(["v"], ["a", "12"]), 0, ["v"], ["rowid"], 1);
    expect([row!.c0, row!.c1]).toEqual(["a", undefined]);
    expect(keyOf(row!)).toEqual({ columns: ["rowid"], cells: [{ text: "12", isNull: false }] });
  });
  it("has no key for a row read without one, and names it apart from every other read", () => {
    const read = (n: number) => tableRows(result(["v"], ["a"], ["b"]), 0, ["v"], ["hidden"], n);
    expect(read(1).map(keyOf)).toEqual([undefined, undefined]);
    expect(new Set([...read(1), ...read(2)].map((r) => r.__id)).size).toBe(4);
  });
  it("names two rows of one key apart", () => {
    const ids = tableRows(result(["id"], ["7"], ["7"]), 0, ["id"], ["id"], 1).map((r) => r.__id);
    expect(new Set(ids).size).toBe(2);
  });
});
