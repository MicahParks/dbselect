import { describe, expect, it } from "vitest";

import { ConstraintKind } from "~/gen/dbselect/v1/catalog_pb";
import { tableId } from "./store";
import {
  columnNames,
  replacesKeys,
  replacesPrograms,
  structureCount,
  structureDrops,
  StructureStore,
  tableChanges,
  type ColumnSpec,
  type StoredColumn,
} from "./structure";

const table = tableId("shop", "orders");
const qty: ColumnSpec = { name: "qty", dataType: "int", nullable: true, defaultValue: "" };
const stored: StoredColumn = { ...qty, comment: "" };
const key = {
  name: "",
  kind: ConstraintKind.UNIQUE,
  columns: ["quantity"],
  referencedSchema: "",
  referencedTable: "",
  referencedColumns: [],
  onDelete: "",
  check: "",
};

describe("StructureStore", () => {
  it("keeps only what changes of a column, and nothing once it is as the table has it", () => {
    const store = new StructureStore();
    store.editColumn(table, "qty", stored, { ...stored, name: "quantity", nullable: false });
    expect(store.changes(table).columns.get("qty")).toEqual({
      rename: "quantity",
      nullable: false,
    });
    store.editColumn(table, "qty", stored, { ...stored, dataType: "bigint" });
    expect(store.changes(table).columns.get("qty")).toEqual({ dataType: "bigint" });
    store.editColumn(table, "qty", stored, stored);
    expect(structureCount(store.changes(table))).toBe(0);
    expect(store.changedTables()).toEqual([]);
  });

  it("drops a column in place of its edits, and restores it whole", () => {
    const store = new StructureStore();
    store.editColumn(table, "qty", stored, { ...stored, dataType: "bigint" });
    store.dropColumn(table, "qty");
    expect(store.changes(table).columns.get("qty")).toEqual({ dropped: true });
    expect(structureDrops(store.changes(table))).toEqual(["column qty"]);
    store.restoreColumn(table, "qty");
    expect(structureCount(store.changes(table))).toBe(0);
  });

  it("holds what is new apart, by ids of its own", () => {
    const store = new StructureStore();
    store.addColumn(table, { ...qty, name: "note", dataType: "text" });
    store.addColumn(table, { ...qty, name: "total" });
    const [note, total] = store.changes(table).newColumns;
    store.updateNewColumn(table, total!.id, { ...qty, name: "sum", dataType: "numeric(10,2)" });
    expect(store.changes(table).newColumns.map((c) => `${c.name} ${c.dataType}`)).toEqual([
      "note text",
      "sum numeric(10,2)",
    ]);
    store.settle(table, `add-column:${note!.id}`);
    expect(store.changes(table).newColumns.map((c) => c.name)).toEqual(["sum"]);
  });

  it("takes a table's rename back at its own name", () => {
    const store = new StructureStore();
    store.renameTable(table, "orders", "sales");
    expect(store.changes(table).rename).toBe("sales");
    store.renameTable(table, "orders", "orders");
    expect(structureCount(store.changes(table))).toBe(0);
  });
});

describe("an apply under way", () => {
  it("takes out what it sent, and keeps what was staged or staged again as it ran", () => {
    const store = new StructureStore();
    store.editColumn(table, "qty", stored, { ...stored, name: "quantity" });
    store.addColumn(table, { ...qty, name: "note" });
    store.setComment(table, "", "first");
    const sent = tableChanges(store.changes(table));
    store.editColumn(table, "qty", stored, { ...stored, name: "quantity", dataType: "bigint" });
    store.setComment(table, "", "second");
    const to = tableId("shop", "purchases");
    store.applied(table, sent, to);
    expect(store.changedTables()).toEqual([to]);
    expect(tableChanges(store.changes(to)).map((p) => p.change.change)).toEqual([
      { case: "alterColumn", value: { name: "quantity", dataType: "bigint" } },
      { case: "setComment", value: "second" },
    ]);
  });
  it("keeps a sequence's setting set again as it ran", () => {
    const store = new StructureStore();
    const was = {
      increment: "1",
      minValue: "",
      maxValue: "",
      cache: "1",
      cycle: false,
      restartWith: "",
    };
    store.editSequence(table, was, { ...was, increment: "2", cache: "5" });
    const sent = store.changes(table).sequence!;
    store.editSequence(table, was, { ...was, increment: "3", cache: "5" });
    store.sequenceApplied(table, sent);
    expect(store.changes(table).sequence).toEqual({ increment: "3" });
    store.sequenceApplied(table, { increment: "3" });
    expect(store.changedTables()).toEqual([]);
  });
});

describe("tableChanges", () => {
  const store = new StructureStore();
  store.addIndex(table, { name: "", columns: ["quantity", "note"], unique: false });
  store.addConstraint(table, key);
  store.addColumn(table, { ...qty, name: "note", dataType: "text" });
  store.renameTable(table, "orders", "sales");
  store.editColumn(table, "qty", stored, { ...stored, name: "quantity", nullable: false });
  store.editColumn(table, "status", { ...stored, name: "status" }, { ...stored, name: "state" });
  store.dropColumn(table, "legacy");
  store.dropIndex(table, "orders_legacy_idx");
  store.dropConstraint(table, "orders_legacy_key", ConstraintKind.UNIQUE);
  const changes = store.changes(table);

  it("counts each thing changed once, and names what is dropped", () => {
    expect(structureCount(changes)).toBe(9);
    expect(structureDrops(changes)).toEqual([
      "column legacy",
      "constraint orders_legacy_key",
      "index orders_legacy_idx",
    ]);
  });

  it("names the columns as the changes leave them", () => {
    expect(columnNames(["id", "qty", "status", "legacy"], changes)).toEqual([
      "id",
      "quantity",
      "state",
      "note",
    ]);
  });

  it("orders them so each finds what it names", () => {
    expect(tableChanges(changes).map((planned) => planned.change.change)).toEqual([
      { case: "dropConstraint", value: { name: "orders_legacy_key", kind: ConstraintKind.UNIQUE } },
      { case: "dropIndex", value: "orders_legacy_idx" },
      { case: "dropColumn", value: "legacy" },
      { case: "alterColumn", value: { name: "qty", nullable: false } },
      { case: "renameColumn", value: { name: "qty", newName: "quantity" } },
      { case: "renameColumn", value: { name: "status", newName: "state" } },
      {
        case: "addColumn",
        value: { name: "note", dataType: "text", nullable: true, defaultValue: "" },
      },
      { case: "addConstraint", value: key },
      { case: "addIndex", value: { name: "", columns: ["quantity", "note"], unique: false } },
      { case: "renameTable", value: "sales" },
    ]);
  });

  it("settles each change alone, down to nothing", () => {
    const settling = new StructureStore();
    settling.editColumn(table, "qty", stored, { ...stored, name: "quantity", nullable: false });
    settling.dropIndex(table, "i");
    settling.dropConstraint(table, "k", ConstraintKind.CHECK);
    settling.dropColumn(table, "legacy");
    settling.addIndex(table, { name: "", columns: ["a"], unique: true });
    settling.addConstraint(table, key);
    settling.renameTable(table, "orders", "sales");

    settling.settle(table, "alter-column:qty");
    expect(settling.changes(table).columns.get("qty")).toEqual({ rename: "quantity" });
    const left = tableChanges(settling.changes(table));
    expect(left).toHaveLength(7);
    for (const planned of left) {
      settling.settle(table, planned.key);
    }
    expect(structureCount(settling.changes(table))).toBe(0);
  });
});

describe("replacesKeys", () => {
  const index = { name: "i", columns: ["a"], unique: false };
  it.each<[string, (store: StructureStore) => void, boolean]>([
    ["a key dropped", (s) => s.dropConstraint(table, "k", ConstraintKind.CHECK), false],
    ["a key added", (s) => s.addConstraint(table, key), false],
    [
      "a key dropped and one added",
      (s) => {
        s.dropConstraint(table, "k", ConstraintKind.CHECK);
        s.addConstraint(table, key);
      },
      true,
    ],
    [
      "an index dropped and one added",
      (s) => {
        s.dropIndex(table, "i");
        s.addIndex(table, index);
      },
      true,
    ],
  ])("%s", (_, stage, want) => {
    const store = new StructureStore();
    stage(store);
    expect(replacesKeys(store.changes(table))).toBe(want);
  });
});

describe("replacesPrograms", () => {
  it("is a trigger's new statement and a view's new query, and no trigger that is dropped", () => {
    const store = new StructureStore();
    store.dropTrigger(table, "t");
    expect(replacesPrograms(store.changes(table))).toBe(false);
    const was = { definition: "CREATE TRIGGER u", enabled: true };
    store.editTrigger(table, "u", was, { ...was, enabled: false });
    expect(replacesPrograms(store.changes(table))).toBe(false);
    store.editTrigger(table, "u", was, { ...was, definition: "CREATE TRIGGER u2" });
    expect(replacesPrograms(store.changes(table))).toBe(true);
    const view = new StructureStore();
    view.setViewQuery(table, "SELECT 1", "SELECT 2");
    expect(replacesPrograms(view.changes(table))).toBe(true);
  });
});

describe("objects", () => {
  const was = { definition: "CREATE TRIGGER audit AFTER INSERT ON orders", enabled: true };

  it("plans triggers after the columns, then a view's query and the comments, a column's by its new name", () => {
    const store = new StructureStore();
    store.renameTable(table, "orders", "sales");
    store.setComment(table, "old", "the orders");
    store.editColumn(table, "qty", stored, { ...stored, name: "quantity", comment: "how many" });
    store.addTrigger(table, "CREATE TRIGGER fresh AFTER UPDATE ON orders");
    store.editTrigger(table, "audit", was, {
      definition: was.definition + " FOR EACH ROW",
      enabled: false,
    });
    store.dropTrigger(table, "stale");
    store.setViewQuery(table, "SELECT 1", "SELECT 2");
    const planned = tableChanges(store.changes(table)).map((p) => p.change.change);
    expect(planned).toEqual([
      { case: "dropTrigger", value: "stale" },
      { case: "renameColumn", value: { name: "qty", newName: "quantity" } },
      {
        case: "replaceTrigger",
        value: { name: "audit", definition: was.definition + " FOR EACH ROW" },
      },
      { case: "addTrigger", value: "CREATE TRIGGER fresh AFTER UPDATE ON orders" },
      { case: "setTriggerEnabled", value: { name: "audit", enabled: false } },
      { case: "setViewQuery", value: "SELECT 2" },
      { case: "setComment", value: "the orders" },
      { case: "setColumnComment", value: { name: "quantity", comment: "how many" } },
      { case: "renameTable", value: "sales" },
    ]);
    expect(structureDrops(store.changes(table))).toEqual(["trigger stale"]);
    for (const p of tableChanges(store.changes(table))) {
      store.settle(table, p.key);
    }
    expect(structureCount(store.changes(table))).toBe(0);
  });

  it("takes an edit back when it is given back as it was", () => {
    const store = new StructureStore();
    store.setComment(table, "old", "old");
    store.setViewQuery(table, "SELECT 1", " SELECT 1 ");
    store.editTrigger(table, "audit", was, was);
    expect(structureCount(store.changes(table))).toBe(0);
    store.editTrigger(table, "audit", was, { ...was, enabled: false });
    store.settle(table, "replace-trigger:audit");
    expect(store.changes(table).triggers.get("audit")).toEqual({ enabled: false });
  });

  it("turns a disabled trigger off again once its statement has made it anew", () => {
    const store = new StructureStore();
    const off = { ...was, enabled: false };
    const now = { definition: "CREATE TRIGGER audit AFTER UPDATE ON orders", enabled: false };
    store.editTrigger(table, "audit", off, now);
    expect(tableChanges(store.changes(table)).map((p) => p.change.change)).toEqual([
      { case: "replaceTrigger", value: { name: "audit", definition: now.definition } },
      { case: "setTriggerEnabled", value: { name: "audit", enabled: false } },
    ]);
    store.editTrigger(table, "audit", off, { ...now, enabled: true });
    expect(tableChanges(store.changes(table)).map((p) => p.change.change)).toEqual([
      { case: "replaceTrigger", value: { name: "audit", definition: now.definition } },
      { case: "setTriggerEnabled", value: { name: "audit", enabled: true } },
    ]);
    store.editTrigger(table, "audit", off, now);
    store.settle(table, "replace-trigger:audit");
    expect(structureCount(store.changes(table))).toBe(0);
  });

  it("keeps a sequence's settings that differ, and a next value given", () => {
    const store = new StructureStore();
    const settings = {
      increment: "1",
      minValue: "1",
      maxValue: "100",
      cache: "1",
      cycle: false,
      restartWith: "",
    };
    store.editSequence(table, settings, { ...settings, increment: "5", cycle: true });
    expect(store.changes(table).sequence).toEqual({ increment: "5", cycle: true });
    store.editSequence(table, settings, { ...settings, restartWith: "40" });
    expect(store.changes(table).sequence).toEqual({ restartWith: "40" });
    store.editSequence(table, settings, settings);
    expect(structureCount(store.changes(table))).toBe(0);
  });
});
