import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { StagedKind, StagedRowSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import { CellClass } from "~/gen/dbselect/v1/result_pb";
import {
  cellAbsent,
  cellClass,
  cellEdited,
  cellUnset,
  cellValue,
  rowState,
  setCell,
  type GridRow,
} from "~/grid/cells";
import {
  commitRequest,
  insertId,
  isSent,
  keyId,
  movedKey,
  keyOf,
  overlay,
  pendingCount,
  pendingSteps,
  PendingStore,
  rowKeyId,
  undoneIds,
  type Key,
} from "./pending";
import { applyEach, Refused, tableId } from "./store";

const table = tableId("shop", "orders");
const key = (id: string): Key => ({ columns: ["id"], cells: [{ text: id, isNull: false }] });

describe("PendingStore", () => {
  it("merges the edits of one row, and takes an edit back at its original value", () => {
    const store = new PendingStore();
    store.setCell(table, key("7"), "status", "shipped", "pending");
    store.setCell(table, key("7"), "note", null, "fragile");
    store.setCell(table, key("8"), "status", "pending", "pending");
    expect(pendingCount(store.changes(table))).toBe(1);
    expect(commitRequest(store.changes(table)).updates).toEqual([
      {
        key: key("7"),
        changes: [
          { column: "status", value: { text: "shipped", isNull: false } },
          { column: "note", value: { text: "", isNull: true } },
        ],
      },
    ]);

    store.setCell(table, key("7"), "status", "pending", "pending");
    store.setCell(table, key("7"), "note", "fragile", "fragile");
    expect(pendingCount(store.changes(table))).toBe(0);
    expect(store.changedTables()).toEqual([]);
  });

  it("unsets a field, which its original absence takes back, and draws it absent", () => {
    const store = new PendingStore();
    store.setCell(table, key("7"), "note", undefined, "fragile");
    store.setCell(table, key("8"), "note", undefined, undefined);
    expect(commitRequest(store.changes(table)).updates).toEqual([
      {
        key: key("7"),
        changes: [{ column: "note", value: { text: "", isNull: false, absent: true } }],
      },
    ]);
    const rows = overlay(
      [{ __i: 0, __key: keyId(key("7")), c0: "7", c1: "fragile" }],
      ["id", "note"],
      store.changes(table),
    );
    expect(rows[0]).not.toHaveProperty("c1");
    expect(cellAbsent(rows[0]!, 1)).toBe(true);
    expect(cellValue(rows[0]!, 1)).toBeUndefined();
  });

  it("draws an edited value as one whose text says all of it", () => {
    const store = new PendingStore();
    store.setCell(table, key("7"), "note", "43", "42");
    const row: GridRow = { __i: 0, __key: keyId(key("7")), c0: "7" };
    setCell(row, 1, "42", CellClass.TEXT);
    const [edited] = overlay([row], ["id", "note"], store.changes(table));
    expect([cellClass(row, 1), cellClass(edited!, 1)]).toEqual([CellClass.TEXT, undefined]);
  });

  it("drops a row's edits when it is deleted, and reverts a row or one cell", () => {
    const store = new PendingStore();
    store.setCell(table, key("7"), "status", "shipped", "pending");
    store.delete(table, [key("7"), key("8")]);
    expect(commitRequest(store.changes(table))).toEqual({
      deletes: [key("7"), key("8")],
      updates: [],
      inserts: [],
      undoes: [],
    });

    store.revertRow(table, keyId(key("7")));
    expect([...store.changes(table).deletes.keys()]).toEqual([keyId(key("8"))]);
    expect(store.changes(table).updates.size).toBe(0);

    store.setCell(table, key("9"), "status", "shipped", "pending");
    store.setCell(table, key("9"), "note", "x", null);
    store.revertCell(table, keyId(key("9")), "status");
    expect(commitRequest(store.changes(table)).updates[0]?.changes.map((c) => c.column)).toEqual([
      "note",
    ]);
    store.revertCell(table, keyId(key("9")), "note");
    expect(store.changes(table).updates.size).toBe(0);
  });

  it("holds new rows apart, edits one, and removes one", () => {
    const store = new PendingStore();
    store.insert(table, new Map([["status", "new"]]));
    store.insert(table, new Map());
    const [first, second] = store.changes(table).inserts;
    store.setInsertCell(table, first!.id, "total", "9.99");
    store.setInsertCell(table, first!.id, "status", null);
    expect(commitRequest(store.changes(table)).inserts).toEqual([
      {
        values: [
          { column: "status", value: { text: "", isNull: true } },
          { column: "total", value: { text: "9.99", isNull: false } },
        ],
      },
      { values: [] },
    ]);
    store.removeInserts(table, [first!.id]);
    expect(store.changes(table).inserts).toEqual([second]);
  });

  it("keeps each table's changes apart, tells its listeners, and hands out a new snapshot per change", () => {
    const store = new PendingStore();
    const other = tableId("shop", "items");
    let told = 0;
    const stop = store.subscribe(() => told++);
    const before = store.changes(table);
    store.delete(table, [key("1")]);
    store.insert(other, new Map());
    expect(store.changes(table)).not.toBe(before);
    expect(store.changes(table)).toBe(store.changes(table));
    expect(store.changedTables()).toEqual([table, other]);
    store.discard(table);
    expect(store.changedTables()).toEqual([other]);
    expect(told).toBe(3);
    stop();
    store.discard(other);
    expect(told).toBe(3);
  });
});

describe("one change at a time", () => {
  const staged = () => {
    const store = new PendingStore();
    store.insert(table, new Map([["status", "new"]]));
    store.setCell(table, key("7"), "status", "shipped", "pending");
    store.delete(table, [key("8"), key("9")]);
    return store;
  };

  it("splits the changes into requests of one, in the order a commit runs them", () => {
    const steps = pendingSteps(staged().changes(table));
    expect(steps.map((s) => s.row ?? s.insert)).toEqual([
      keyId(key("8")),
      keyId(key("9")),
      keyId(key("7")),
      1,
    ]);
    expect(steps.map((s) => s.request)).toEqual([
      { deletes: [key("8")], updates: [], inserts: [], undoes: [] },
      { deletes: [key("9")], updates: [], inserts: [], undoes: [] },
      {
        deletes: [],
        updates: [
          {
            key: key("7"),
            changes: [{ column: "status", value: { text: "shipped", isNull: false } }],
          },
        ],
        inserts: [],
        undoes: [],
      },
      {
        deletes: [],
        updates: [],
        inserts: [{ values: [{ column: "status", value: { text: "new", isNull: false } }] }],
        undoes: [],
      },
    ]);
  });

  it("settles each change as it is committed, and stops at a refusal with the rest still pending", async () => {
    const store = staged();
    const steps = pendingSteps(store.changes(table));
    const sent: number[] = [];
    const refusal = new Error("duplicate key");
    const applying = applyEach(
      steps,
      async (step) => {
        sent.push(steps.indexOf(step));
        if (sent.length === 3) {
          throw refusal;
        }
      },
      (step) => store.settle(table, step),
    );
    const refused = await applying.catch((e: unknown) => e);
    expect(refused).toBeInstanceOf(Refused);
    const { applied, of, error } = refused as Refused;
    expect([applied, of, error]).toEqual([2, 4, refusal]);
    expect(sent).toEqual([0, 1, 2]);
    expect(pendingSteps(store.changes(table)).map((s) => s.request)).toEqual(
      steps.slice(2).map((s) => s.request),
    );

    const rest = pendingSteps(store.changes(table));
    expect(
      await applyEach(
        rest,
        async () => {},
        (step) => store.settle(table, step),
      ),
    ).toBe(2);
    expect(pendingCount(store.changes(table))).toBe(0);
    expect(store.changedTables()).toEqual([]);
  });
});

describe("a commit under way", () => {
  it("takes out what it sent, and keeps what was staged on other rows as it ran", async () => {
    const store = new PendingStore();
    store.setCell(table, key("7"), "status", "shipped", "pending");
    store.delete(table, [key("8")]);
    store.insert(table, new Map([["id", "10"]]));
    const sent = store.changes(table);
    await store.send(table, sent, async () => {
      const [drawn] = overlay([{ __i: 0, __key: keyId(key("7")) }], [], sent);
      expect(isSent(store.sent(table), drawn!)).toBe(true);
      expect(isSent(store.sent(table), { __i: 1, __key: keyId(key("9")) })).toBe(false);
      await Promise.resolve();
      store.setCell(table, key("9"), "status", "lost", "done");
      store.insert(table, new Map([["id", "11"]]));
      store.committed(table, sent);
    });
    const c = store.changes(table);
    expect([...c.updates.keys()]).toEqual([keyId(key("9"))]);
    expect(c.deletes.size).toBe(0);
    expect(c.inserts.map((i) => i.values.get("id"))).toEqual(["11"]);
    expect(isSent(store.sent(table), { __i: 0, __key: keyId(key("7")) })).toBe(false);
  });
  it("lets the rows go when it is refused", async () => {
    const store = new PendingStore();
    store.delete(table, [key("8")]);
    const sent = store.changes(table);
    const refused = store.send(table, sent, () => Promise.reject(new Error("no")));
    expect(store.sent(table)).toBe(sent);
    await expect(refused).rejects.toThrow("no");
    expect(pendingCount(store.sent(table))).toBe(0);
    expect(store.changes(table)).toBe(sent);
  });
});

describe("movedKey", () => {
  it("names the columns of a change whose key is the table's no more", () => {
    const store = new PendingStore();
    store.insert(table, new Map([["id", "1"]]));
    expect(movedKey(store.changes(table), ["code"])).toBeUndefined();
    store.setCell(table, key("7"), "status", "shipped", "pending");
    expect(movedKey(store.changes(table), ["id"])).toBeUndefined();
    store.delete(table, [{ ...key("7"), columns: ["code"] }]);
    expect(movedKey(store.changes(table), ["id"])).toEqual(["code"]);
    expect(movedKey(store.changes(table), [])).toEqual(["code"]);
    expect(pendingCount(store.changes(table))).toBe(2 + 1);
  });
});

describe("overlay", () => {
  const columns = ["id", "status", "total"];
  const rows: GridRow[] = [
    { __i: 25, __key: keyId(key("7")), c0: "7", c1: "pending", c2: "40.00" },
    { __i: 26, __key: keyId(key("8")), c0: "8", c1: "pending", c2: null },
    { __i: 27, __key: keyId(key("9")), c0: "9", c1: "done", c2: "1.00" },
  ];

  it("leaves a page alone, its rows holding the keys they were read with", () => {
    const store = new PendingStore();
    const drawn = overlay(rows, columns, store.changes(table));
    expect(drawn).toEqual(rows);
    expect(drawn.map(keyOf)).toEqual([key("7"), key("8"), key("9")]);
  });

  it("never finds a row by its cells, nor by a key of another column", () => {
    const store = new PendingStore();
    store.delete(table, [{ ...key("7"), columns: ["code"] }]);
    store.setCell(table, key("8"), "status", "shipped", "pending");
    const moved = rows.map(({ __key, c0, c1, c2, __i }) => ({ __i, __key, c1: c0, c0: c1, c2 }));
    expect(
      overlay(moved as GridRow[], ["status", "id", "total"], store.changes(table)).map((row) => [
        rowState(row),
        row.c0,
        row.c1,
      ]),
    ).toEqual([
      ["", "pending", "7"],
      ["edited", "shipped", "8"],
      ["", "done", "9"],
    ]);
  });

  it("draws the new rows first, the edits over their cells, and the deletes in place", () => {
    const store = new PendingStore();
    store.setCell(table, key("7"), "id", "70", "7");
    store.setCell(table, key("7"), "total", null, "40.00");
    store.delete(table, [key("8")]);
    store.insert(table, new Map([["status", "new"]]));
    const drawn = overlay(rows, columns, store.changes(table));

    expect(drawn.map(rowState)).toEqual(["inserted", "edited", "deleted", ""]);
    const [inserted, edited, deleted] = drawn;
    expect(insertId(inserted!)).toBe(store.changes(table).inserts[0]!.id);
    expect([inserted!.c1, cellUnset(inserted!, 0), cellUnset(inserted!, 1)]).toEqual([
      "new",
      true,
      false,
    ]);
    expect([edited!.c0, edited!.c2, edited!.__i]).toEqual(["70", null, 25]);
    expect([cellEdited(edited!, 0), cellEdited(edited!, 1), cellEdited(edited!, 2)]).toEqual([
      true,
      false,
      true,
    ]);
    expect(rowKeyId(edited!)).toBe(keyId(key("7")));
    expect([deleted!.c1, rowKeyId(deleted!)]).toEqual(["pending", keyId(key("8"))]);
  });

  it("finds a row by a composite key, a NULL apart from the text", () => {
    const both = (text: string | null): Key => ({
      columns: ["id", "total"],
      cells: [
        { text: "8", isNull: false },
        { text: text ?? "", isNull: text === null },
      ],
    });
    const store = new PendingStore();
    store.delete(table, [both(null)]);
    const keyed = ["", null].map((text, i) => ({ __i: i, __key: keyId(both(text)) }));
    expect(overlay(keyed, columns, store.changes(table)).map(rowState)).toEqual(["", "deleted"]);
  });
});

describe("an undo", () => {
  const staged = (
    row: number,
    kind: StagedKind,
    id: string,
    values: Record<string, string | null>,
  ) =>
    create(StagedRowSchema, {
      row,
      kind,
      key: { columns: ["id"], cells: [{ text: id }] },
      values: Object.entries(values).map(([column, value]) => ({
        column,
        value: { text: value ?? "", isNull: value === null },
      })),
    });
  const rows = [
    staged(0, StagedKind.INSERT, "2", { id: "2", note: null }),
    staged(1, StagedKind.UPDATE, "1", { status: "old", note: "long" }),
    staged(2, StagedKind.DELETE, "9", {}),
  ];

  it("stages changes that name the commit's rows, not their values", () => {
    const store = new PendingStore();
    expect(store.stageUndo(table, "u", rows)).toEqual([]);
    expect(pendingCount(store.changes(table))).toBe(3);
    expect([...undoneIds(store.changes(table))]).toEqual(["u"]);
    expect(commitRequest(store.changes(table))).toEqual({
      deletes: [],
      updates: [],
      inserts: [],
      undoes: [
        { undoId: "u", row: 2, columns: [] },
        { undoId: "u", row: 1, columns: ["status", "note"] },
        { undoId: "u", row: 0, columns: [] },
      ],
    });
  });

  it("sends a value set since as the customer's own, and no column taken out", () => {
    const store = new PendingStore();
    store.stageUndo(table, "u", rows);
    store.setCell(table, key("1"), "status", "mine", "new");
    store.setCell(table, key("1"), "note", "now", "now");
    const [insert] = store.changes(table).inserts;
    store.setInsertCell(table, insert!.id, "note", "mine");
    expect(commitRequest(store.changes(table))).toEqual({
      deletes: [],
      updates: [
        { key: key("1"), changes: [{ column: "status", value: { text: "mine", isNull: false } }] },
        { key: key("2"), changes: [{ column: "note", value: { text: "mine", isNull: false } }] },
      ],
      inserts: [],
      undoes: [
        { undoId: "u", row: 2, columns: [] },
        { undoId: "u", row: 0, columns: [] },
      ],
    });
    // A column left to its default gets its old value back, since the row is one that was there.
    store.setInsertCell(table, insert!.id, "note", undefined);
    expect(store.changes(table).inserts[0]?.values.get("note")).toBeNull();
  });

  it("leaves out a row that has a change pending, and changes nothing of it", () => {
    const store = new PendingStore();
    store.setCell(table, key("1"), "status", "mine", "new");
    store.delete(table, [key("9")]);
    expect(store.stageUndo(table, "u", rows)).toEqual([key("1"), key("9")]);
    expect(store.stageUndo(table, "u", rows)).toEqual([key("2"), key("1"), key("9")]);
    expect(commitRequest(store.changes(table))).toEqual({
      deletes: [key("9")],
      updates: [
        { key: key("1"), changes: [{ column: "status", value: { text: "mine", isNull: false } }] },
      ],
      inserts: [],
      undoes: [{ undoId: "u", row: 0, columns: [] }],
    });
  });
});
