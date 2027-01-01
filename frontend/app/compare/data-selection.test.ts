import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DataDifferenceKind, DataTableResultSchema } from "~/gen/dbselect/v1/data_compare_pb";
import { CompareDataResponseSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import { begun, reduceRun, type Run } from "./data-run";
import {
  checkedIn,
  checkedOf,
  countOfKind,
  kindNamed,
  kindOf,
  kindTicked,
  pickOf,
  rowChecked,
  rowsOf,
  selectionsOf,
  setKind,
  setTables,
  tableTicked,
  toggleRow,
  unsyncable,
  withheld,
  type Selection,
} from "./data-selection";

// A compare of five tables: one of each kind of row, one of many updates, one refused, one that takes no insert,
// and one that cannot be synced at all.
const run: Run = reduceRun(begun([], 0), {
  type: "events",
  events: [
    {
      case: "started" as const,
      value: {
        compareId: "c1",
        tables: [
          { source: "plans", target: "plans" },
          { source: "big", target: "big" },
          { source: "regions", target: "regions" },
          { source: "ids", target: "ids", noInsertReason: "its identity is GENERATED ALWAYS" },
          { source: "logs", target: "logs", noSyncReason: "its engine holds no transaction" },
        ],
      },
    },
    {
      case: "result" as const,
      value: { table: 0, same: 2n, inserts: 3n, updates: 2n, deletes: 1n },
    },
    { case: "result" as const, value: { table: 1, same: 57000n, updates: 3000n } },
    { case: "result" as const, value: { table: 2, error: "refused" } },
    { case: "result" as const, value: { table: 3, inserts: 4n, updates: 1n } },
    { case: "result" as const, value: { table: 4, inserts: 4n, deletes: 2n } },
  ].map((event) => create(CompareDataResponseSchema, { event })),
});

describe("what starts checked", () => {
  it("checks inserts and updates, never deletes, and nothing that cannot be written", () => {
    expect(checkedIn({}, run)).toEqual({
      insert: 3,
      update: 3003,
      delete: 0,
      tables: [0, 1, 3],
      deleteTables: [],
    });
    expect(rowsOf(checkedIn({}, run))).toBe(3006);
    expect(tableTicked({}, run, 0)).toBe("some");
    expect(tableTicked({}, run, 1)).toBe("all");
    expect(tableTicked({}, run, 4)).toBe("off");
    expect(kindTicked({}, run, 0, "delete")).toBe("none");
    expect(kindTicked({}, run, 1, "insert")).toBe("off");
    expect(kindTicked({}, run, 3, "insert")).toBe("off");
    expect(unsyncable(run.tables[3], "insert")).toMatch(/GENERATED ALWAYS/);
    expect(unsyncable(run.tables[3], "update")).toBe("");
    expect(unsyncable(run.tables[4], "delete")).toMatch(/no transaction/);
    const repeats = create(DataTableResultSchema, { updates: 1n, noSyncReason: "a key repeats" });
    expect(unsyncable(run.tables[0], "update", repeats)).toBe("a key repeats");
    const refused = { ...run, results: [repeats] };
    expect(checkedIn({}, refused).tables).toEqual([]);
    expect(tableTicked({}, refused, 0)).toBe("off");
  });
});

describe("a file that does not prove its rows", () => {
  const first = { table: 0, same: 2n, inserts: 3n, updates: 2n, deletes: 1n, unproven: true };
  const unproven: Run = {
    ...run,
    results: [create(DataTableResultSchema, first), ...run.results.slice(1)],
  };

  it("starts with nothing of it checked, and the others as ever", () => {
    const start = withheld({}, unproven);
    expect(checkedIn(start, unproven)).toMatchObject({ insert: 0, update: 3001, delete: 0 });
    expect(tableTicked(start, unproven, 0)).toBe("none");
  });

  it("leaves what was checked of it since", () => {
    const checked = setKind(withheld({}, unproven), 0, "update", true);
    expect(withheld(checked, unproven)).toBe(checked);
    expect(checkedIn(checked, unproven)).toMatchObject({ insert: 0, update: 3003, delete: 0 });
  });
});

describe("checking", () => {
  it("checks every table without its deletes unless they are asked for", () => {
    const none = setTables({}, [0, 1], false);
    expect(rowsOf(checkedIn(none, run))).toBe(1);
    const safe = setTables(setKind(none, 0, "delete", false), [0, 1], true);
    expect(checkedIn(safe, run)).toMatchObject({ insert: 3, update: 3003, delete: 0 });
    const kept = setTables(setKind({}, 0, "delete", true), [0], true);
    expect(checkedIn(kept, run).delete).toBe(1);
    const asked = setTables(none, [0, 1], true, true);
    expect(checkedIn(asked, run)).toMatchObject({ delete: 1, deleteTables: [0] });
    expect(tableTicked(asked, run, 0)).toBe("all");
  });

  it("leaves out a row of a kind that is checked, and names a row of one that is not", () => {
    let selection: Selection = toggleRow({}, 0, "insert", "a", 3);
    expect(kindTicked(selection, run, 0, "insert")).toBe("some");
    expect(rowChecked(pickOf(selection, 0).insert, "a")).toBe(false);
    expect(rowChecked(pickOf(selection, 0).insert, "b")).toBe(true);
    expect(checkedOf(pickOf(selection, 0).insert, 3)).toBe(2);
    selection = toggleRow(selection, 0, "insert", "a", 3);
    expect(pickOf(selection, 0).insert).toEqual({ all: true, rows: [] });

    selection = toggleRow(selection, 0, "delete", "z", 1);
    // The one delete there is, named, is every delete.
    expect(pickOf(selection, 0).delete).toEqual({ all: true, rows: [] });
    selection = toggleRow(setKind(selection, 0, "update", false), 0, "update", "u1", 2);
    expect(pickOf(selection, 0).update).toEqual({ all: false, rows: ["u1"] });
    expect(kindTicked(selection, run, 0, "update")).toBe("some");
    // Every row of a checked kind left out is the kind unchecked.
    selection = toggleRow(toggleRow({}, 0, "update", "u1", 2), 0, "update", "u2", 2);
    expect(pickOf(selection, 0).update).toEqual({ all: false, rows: [] });
  });
});

describe("what is sent", () => {
  const { INSERT, UPDATE, DELETE } = DataDifferenceKind;

  it("sends each table with a row checked, its kinds, and the rows left out", () => {
    const selection = toggleRow(setKind({}, 0, "delete", true), 0, "insert", "a", 3);
    expect(selectionsOf(selection, run)).toEqual([
      {
        table: 0,
        kinds: [
          { kind: INSERT, all: true, ids: ["a"], rows: 2n },
          { kind: UPDATE, all: true, ids: [], rows: 2n },
          { kind: DELETE, all: true, ids: [], rows: 1n },
        ],
      },
      { table: 1, kinds: [{ kind: UPDATE, all: true, ids: [], rows: 3000n }] },
      { table: 3, kinds: [{ kind: UPDATE, all: true, ids: [], rows: 1n }] },
    ]);
  });

  it("sends the rows checked one by one from none, and no other of their kind", () => {
    const selection = toggleRow(setTables({}, [0, 1, 3], false), 1, "update", "u2", 3000);
    expect(selectionsOf(selection, run)).toEqual([
      { table: 1, kinds: [{ kind: UPDATE, all: false, ids: ["u2"], rows: 1n }] },
    ]);
  });

  it("sends nothing of a table refused, or of one with nothing checked", () => {
    expect(selectionsOf(setTables({}, [0, 1, 2, 3, 4], false), run)).toEqual([]);
  });
});

describe("kinds", () => {
  it("counts a table's rows of each kind, and names a kind both ways", () => {
    expect(countOfKind(run.results[0], "insert")).toBe(3);
    expect(countOfKind(run.results[0], "delete")).toBe(1);
    expect(countOfKind(undefined, "update")).toBe(0);
    expect(kindOf("delete")).toBe(DataDifferenceKind.DELETE);
    expect(kindOf("repeated")).toBe(DataDifferenceKind.REPEATED);
    expect(kindNamed(DataDifferenceKind.INSERT)).toBe("insert");
    expect(kindNamed(DataDifferenceKind.UNSPECIFIED)).toBe("update");
  });
});
