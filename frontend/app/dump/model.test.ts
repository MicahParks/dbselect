import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { type Dump, DumpSchema, DumpState, DumpTableState } from "~/gen/dbselect/v1/dump_pb";
import {
  awaitedBy,
  barren,
  isAwaited,
  missingWords,
  partialWhy,
  percentOf,
  sqliteLacks,
  standingOf,
  unfinished,
  waitingFor,
} from "./model";
import { tableToAsk } from "./search";

const { WHOLE, READING, NOT_REACHED, CUT, MISSING, NO_ROWS } = DumpTableState;

function dumpOf(state: DumpState, tables: [string, DumpTableState][], more?: Partial<Dump>): Dump {
  return create(DumpSchema, {
    path: "/backups/shop.sql",
    state,
    size: 1000n,
    readBytes: 412n,
    tables: tables.map(([name, at]) => ({ schema: "public", name, state: at })),
    ...more,
  } as Parameters<typeof create<typeof DumpSchema>>[1]);
}

const midway: [string, DumpTableState][] = [
  ["customers", WHOLE],
  ["orders", READING],
  ["invoices", NOT_REACHED],
];

describe("a dump being read", () => {
  const dump = dumpOf(DumpState.READING, midway);

  it("is never read whole before its end", () => {
    expect(percentOf(dump)).toBe(41);
    expect(percentOf(dumpOf(DumpState.READING, [], { readBytes: 1000n }))).toBe(99);
    expect(percentOf(dumpOf(DumpState.WHOLE, []))).toBe(100);
    expect(unfinished(dump)).toContain("41%");
    expect(unfinished(dumpOf(DumpState.WHOLE, []))).toBe("");
  });

  it("is waited for by what names a table it has not come to the end of", () => {
    expect(dump.tables.map((t) => isAwaited(dump, t))).toEqual([false, true, true]);
    const sql = `SELECT 'invoices' FROM public.customers JOIN "Orders" USING (id) -- invoices`;
    expect(awaitedBy(dump, sql)).toEqual(["orders"]);
    expect(waitingFor(dump, ["orders", "invoices"])).toBe(
      "Waiting for orders and invoices to be read whole… 41% of the file",
    );
  });

  it("leaves the table it was stopped in, and those after it, where they are", () => {
    const stopped = dumpOf(DumpState.STOPPED, midway);
    expect(stopped.tables.map((t) => standingOf(stopped, t))).toEqual([
      "whole",
      "stopped",
      "unreached",
    ]);
    expect(stopped.tables.map((t) => isAwaited(stopped, t))).toEqual([false, false, false]);
    expect(barren(stopped, stopped.tables[2]!)).toContain("41%");
  });
});

describe("a dump cut short", () => {
  it.each<[string, [string, DumpTableState][], string]>([
    [
      "in a table",
      [
        ["orders", CUT],
        ["a", MISSING],
        ["b", MISSING],
      ],
      "orders is missing rows and 2 tables after it have none.",
    ],
    ["in its last table", [["orders", CUT]], "orders is missing rows."],
    [
      "between two",
      [
        ["orders", WHOLE],
        ["a", MISSING],
      ],
      "1 table has none.",
    ],
  ])("%s", (_, tables, words) => {
    expect(missingWords(dumpOf(DumpState.CUT, tables))).toBe(words);
  });

  it("names the tables whose own files are cut short or not there", () => {
    const dump = dumpOf(DumpState.CUT, [
      ["customers", WHOLE],
      ["orders", CUT],
      ["lines", CUT],
      ["invoices", MISSING],
    ]);
    dump.tables[1]!.error = "its file 1.dat ends early";
    dump.tables[3]!.error = "its file 3.dat is not in the dump";
    expect(missingWords(dump)).toBe("2 tables are missing rows and 1 table has no rows.");
    expect(barren(dump, dump.tables[3]!)).toBe(
      "invoices has no rows here: its file 3.dat is not in the dump.",
    );
  });

  it("answers for the tables read whole alone, and its search says so of the others", () => {
    const dump = dumpOf(DumpState.CUT, [
      ["customers", WHOLE],
      ["empty", NO_ROWS],
      ["orders", CUT],
      ["invoices", MISSING],
    ]);
    expect(dump.tables.map((t) => partialWhy(dump, t) !== "")).toEqual([false, false, true, true]);
    const done = new Set<string>();
    const asked: string[] = [];
    for (let next = tableToAsk(dump, done); next; next = tableToAsk(dump, done)) {
      asked.push(next.name);
      done.add(JSON.stringify([next.schema, next.name]));
    }
    expect(asked).toEqual(["customers", "orders", "invoices"]);
  });
});

describe("sqliteLacks", () => {
  it.each([
    ["SQL logic error: no such function: now (1)", "now()"],
    ['unrecognized token: ":"', "::type casts"],
    ["no such column: total", ""],
  ])("of %s", (message, lacks) => {
    expect(sqliteLacks(message)).toBe(lacks);
  });
});
