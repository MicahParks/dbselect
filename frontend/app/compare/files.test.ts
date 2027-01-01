import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DataTableSchema } from "~/gen/dbselect/v1/data_compare_pb";
import { compareTabId, comparisonOf } from "~/workspace/store";
import { dataCompare, placeOf } from "./data-store";
import { compareFiles, comparePair, sidesOf } from "./files";

/** held is what the compare at an address was set up with. */
function held(href: string) {
  const url = new URL(href, "http://localhost");
  const comparison = comparisonOf(url.search);
  const connectionId = url.pathname.split("/")[2]!;
  return dataCompare(placeOf(connectionId, compareTabId(comparison), comparison.table));
}

describe("a compare of one file", () => {
  it("is of the target's workspace, its pair set and open", () => {
    const href = comparePair(
      { connectionId: "pg", schema: "public", table: "orders" },
      { connectionId: "csv", schema: "main", table: "orders-2026" },
    );
    expect(href).toBe(
      "/c/pg/compare?source=csv&from=main&to=public&view=data&table=orders&with=orders-2026",
    );
    expect(held(href).snapshot()).toMatchObject({
      narrowing: { orders: { source: "orders-2026", byHand: true } },
      folds: ["orders"],
    });
  });

  it("keeps how a pair is compared until another file is picked", () => {
    const target = { connectionId: "pg", schema: "public", table: "kept" };
    const source = { connectionId: "csv", schema: "main", table: "a" };
    const store = held(comparePair(target, source));
    const { narrowing } = store.snapshot();
    store.set({ narrowing: { kept: { ...narrowing["kept"]!, key: ["id"] } }, folds: [] });
    comparePair(target, source);
    expect(store.snapshot().narrowing["kept"]?.key).toEqual(["id"]);
    comparePair(target, { ...source, table: "b" });
    expect(store.snapshot().narrowing["kept"]).toMatchObject({ source: "b", key: [] });
  });

  it("is with the first other file of its connection, or with one still to pick", () => {
    const href = compareFiles("csv", "a", ["a", "b", "c"]);
    expect(href).toBe("/c/csv/compare?from=main&to=main&view=data&table=b&with=a");
    expect(held(href).snapshot().narrowing["b"]?.source).toBe("a");
    expect(compareFiles("csv", "a", ["a"])).toBe("/c/csv/compare?from=main&to=main&view=data");
  });

  it("names its sides by their files, and by what they are where that is one name", () => {
    const pair = (source: string, target: string) => create(DataTableSchema, { source, target });
    const both = { source: true, target: true };
    expect(sidesOf(pair("a", "b"), both)).toEqual({ source: "a", target: "b" });
    expect(sidesOf(pair("a", "a"), both)).toEqual({ source: "the source", target: "the target" });
    expect(sidesOf(pair("a", "a"), { source: true, target: false }).target).toBe("the table");
  });
});
