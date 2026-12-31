import { create } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";

import { RelationDetailsSchema } from "~/gen/dbselect/v1/catalog_pb";
import { tableId } from "~/table/store";
import { StructureStore } from "~/table/structure";
import { addColumn, addTable, idOf, nameOf, renameTable, stagedCount } from "./design";
import { DesignStore } from "./design-store";

const orders = create(RelationDetailsSchema, { schema: "shop", name: "orders", comment: "first" });
const note = (id: number) => ({
  id,
  name: "note",
  dataType: "text",
  nullable: true,
  defaultValue: "",
  key: false,
});

function stores() {
  const structure = new StructureStore();
  const store = new DesignStore(structure);
  const table = { id: store.nextId(), name: "books", columns: [], keys: [], at: { x: 0, y: 0 } };
  const books = idOf(table);
  const adds = () =>
    store.act("shop", { label: "table books", table: books }, (s) => addTable(s, table));
  const notes = () =>
    store.act("shop", { label: "column orders.note", table: "orders", relations: [orders] }, (s) =>
      addColumn(s, "orders", note(store.nextId())),
    );
  const count = () => stagedCount(store.design("shop").staged);
  return { structure, store, books, adds, notes, count };
}

describe("DesignStore", () => {
  it("shares a table's changes with its Structure tab, and holds new tables itself", () => {
    const { structure, store, adds, notes, count } = stores();
    adds();
    notes();
    expect(structure.changes(tableId("shop", "orders")).newColumns).toHaveLength(1);
    expect(store.readOf("shop", "orders")).toBe(orders);
    expect(store.tableCount()).toBe(1);
    expect(count()).toBe(2);
    // Another schema's diagram has none of it.
    expect(stagedCount(store.design("app").staged)).toBe(0);
  });

  it("undoes and redoes a step at a time, and a new step ends what could be redone", () => {
    const { structure, store, adds, notes, count } = stores();
    adds();
    notes();
    expect(store.undo("shop")?.label).toBe("column orders.note");
    expect(structure.changedTables()).toEqual([]);
    expect(store.design("shop").undo?.label).toBe("table books");
    expect(store.redo("shop")?.label).toBe("column orders.note");
    expect(count()).toBe(2);
    store.undo("shop");
    store.undo("shop");
    expect(count()).toBe(0);
    expect(store.undo("shop")).toBeUndefined();
    notes();
    expect(store.design("shop").redo).toBeUndefined();
  });

  it("makes one step of what is typed in a field, until it is left", () => {
    const { store, books, adds } = stores();
    adds();
    const type = (name: string) =>
      store.act("shop", { label: `name ${name}`, table: books, field: "name" }, (s) =>
        renameTable(s, "shop", books, name),
      );
    type("b");
    type("bo");
    store.typed("shop");
    type("boo");
    store.undo("shop");
    expect(nameOf(store.design("shop").staged, books)).toBe("bo");
    store.undo("shop");
    expect(nameOf(store.design("shop").staged, books)).toBe("books");
  });

  it("starts its steps again when a Structure tab changes a table it stages on", () => {
    const { structure, store, adds, notes, count } = stores();
    adds();
    notes();
    structure.dropIndex(tableId("shop", "orders"), "orders_total");
    expect(count()).toBe(3);
    expect(store.design("shop").undo).toBeUndefined();
    structure.discard(tableId("shop", "orders"));
    expect(count()).toBe(1);
    expect(store.readOf("shop", "orders")).toBeUndefined();
  });

  it("reads a table its Structure tab changed before it counts it", () => {
    const { structure, store, count } = stores();
    structure.dropColumn(tableId("shop", "orders"), "total");
    expect(store.untracked("shop")).toEqual(["orders"]);
    expect(count()).toBe(0);
    store.track("shop", [orders]);
    expect(store.untracked("shop")).toEqual([]);
    expect(count()).toBe(1);
  });

  it("counts what waits on a table an Apply just made, and takes that table as read later", () => {
    const { store, notes, count } = stores();
    notes();
    const { staged } = store.design("shop");
    store.discard("shop");
    store.settle("shop", staged);
    expect(count()).toBe(1);
    expect(store.untracked("shop")).toEqual([]);
    expect(store.readOf("shop", "orders")).toEqual(
      create(RelationDetailsSchema, { name: "orders" }),
    );
    const waits = store.design("shop").staged;
    store.track("shop", [orders]);
    expect(store.readOf("shop", "orders")).toBe(orders);
    expect(store.design("shop").staged).toBe(waits);
  });

  it("stages against a table as it was first read, and against a new reading once nothing waits on it", () => {
    const { store, notes } = stores();
    notes();
    const later = create(RelationDetailsSchema, { ...orders, comment: "later" });
    const again = () =>
      store.act("shop", { label: "again", table: "orders", relations: [later] }, (s) =>
        addColumn(s, "orders", { ...note(store.nextId()), name: "more" }),
      );
    again();
    expect(store.readOf("shop", "orders")?.comment).toBe("first");
    store.discard("shop");
    again();
    expect(store.readOf("shop", "orders")?.comment).toBe("later");
  });

  it("gives a screen the same value until something changes", () => {
    const { store, adds } = stores();
    adds();
    const listener = vi.fn();
    store.subscribe(listener);
    expect(store.design("shop")).toBe(store.design("shop"));
    adds();
    expect(listener).toHaveBeenCalled();
  });
});
