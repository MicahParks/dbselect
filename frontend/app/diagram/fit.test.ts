import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ConstraintKind } from "~/gen/dbselect/v1/catalog_pb";
import { SchemaDiagramSchema } from "~/gen/dbselect/v1/diagram_pb";
import {
  addColumn,
  addKey,
  addTable,
  type DesignedKey,
  dropColumn,
  dropKey,
  dropTable,
  editColumn,
  idOf,
  renameTable,
  stagedCount,
  tableCascade,
  unstaged,
} from "./design";
import { designed, freeName, nameError, problemsOf, rowId, typesDiffer, withoutDone } from "./fit";

const live = create(SchemaDiagramSchema, {
  tables: [
    { name: "customers", columns: [{ name: "id", dataType: "bigint", primaryKey: true }] },
    {
      name: "orders",
      columns: [
        { name: "id", dataType: "bigint", primaryKey: true },
        { name: "customer_id", dataType: "bigint" },
        { name: "total", dataType: "numeric" },
      ],
    },
  ],
  foreignKeys: [
    {
      name: "orders_customer",
      table: "orders",
      columns: ["customer_id"],
      referencedTable: "customers",
      referencedColumns: ["id"],
    },
  ],
});
const without = (...names: string[]) =>
  create(SchemaDiagramSchema, {
    ...live,
    tables: live.tables.filter((t) => !names.includes(t.name)),
    foreignKeys: [],
  });
const column = (id: number, name: string, dataType = "bigint") => ({
  id,
  name,
  dataType,
  nullable: true,
  defaultValue: "",
  key: false,
});
const stored = {
  name: "total",
  dataType: "numeric",
  nullable: true,
  defaultValue: "",
  comment: "",
};
const key = (id: number, from: string, to: string, ...columns: string[]): DesignedKey => ({
  id,
  name: "",
  kind: ConstraintKind.FOREIGN_KEY,
  columns: [from],
  referencedSchema: "shop",
  referencedTable: to,
  referencedColumns: columns,
  onDelete: "",
  check: "",
});
const books = { id: 1, name: "books", columns: [column(2, "customer_id")], keys: [], at: { x: 0, y: 0 } }; // prettier-ignore
const none = { constraints: [], indexes: [] };

describe("problemsOf", () => {
  const says = (s: typeof unstaged, now = live) =>
    problemsOf(s, "shop", now).map((p) => `${p.misfit ? "misfit" : "unfinished"}: ${p.message}`);

  it("finds nothing in changes that fit", () => {
    let s = addTable(unstaged, books);
    s = addKey(s, idOf(books), key(3, "customer_id", "customers", "id"));
    s = addKey(s, "customers", key(4, "id", "books", "customer_id"));
    s = editColumn(s, "shop", "orders", stored, { ...stored, name: "sum" });
    expect(says(s)).toEqual([]);
  });

  it("names what the database dropped or made since, and takes each back alone", () => {
    let s = addTable(unstaged, { ...books, name: "orders" });
    s = addKey(s, idOf(books), key(3, "customer_id", "customers", "id"));
    s = addColumn(s, "customers", column(5, "id"));
    s = editColumn(s, "shop", "orders", { ...stored, name: "gone" }, { ...stored, name: "sum" });
    expect(says(s)).toEqual([
      "misfit: A table named orders now exists.",
      "misfit: customers.id now exists in the database.",
      "misfit: orders.gone was dropped in the database.",
    ]);
    expect(says(s, without("customers"))).toEqual([
      "misfit: A table named orders now exists.",
      "misfit: customers, which this key references, is gone.",
      "misfit: customers was dropped in the database.",
      "misfit: orders.gone was dropped in the database.",
    ]);
    const left = problemsOf(s, "shop", live).reduce((next, p) => p.remove?.(next) ?? next, s);
    expect(stagedCount(left)).toBe(0);
  });

  it("names what a key can no longer reference or stand on", () => {
    let s = addKey(unstaged, "orders", key(3, "total", "customers", "code"));
    expect(says(s)).toEqual(["misfit: customers.code, which this key references, is gone."]);
    s = addKey(unstaged, "orders", key(3, "seller_id", "customers", "id"));
    expect(says(s)).toEqual(["misfit: orders.seller_id, which this key names, is gone."]);
  });

  it("says what is not finished, which is no misfit", () => {
    let s = addTable(unstaged, { ...books, columns: [] });
    s = addColumn(s, "orders", column(4, "note", ""));
    s = addKey(s, "orders", key(5, "total", "customers"));
    expect(says(s)).toEqual([
      "unfinished: books needs a column.",
      "unfinished: orders.note needs a type.",
      "unfinished: customers has no primary key. Pick the columns this key references.",
    ]);
  });

  it("holds nothing to a diagram of the first tables alone, or to none", () => {
    const s = addKey(unstaged, "orders", key(3, "customer_id", "far", "id"));
    expect(says(s, create(SchemaDiagramSchema, { ...live, truncated: true }))).toEqual([]);
    expect(problemsOf(s, "shop", undefined)).toEqual([]);
  });
});

describe("withoutDone", () => {
  it("takes off the drops of what is already gone, and counts them", () => {
    let s = dropTable(unstaged, "shop", "customers", tableCascade("customers", live.foreignKeys));
    s = dropColumn(s, "shop", "orders", "old", none);
    expect(withoutDone(s, live)).toMatchObject({ done: 1 });
    const { staged, done } = withoutDone(s, without("customers"));
    expect(done).toBe(3);
    expect(stagedCount(staged)).toBe(0);
  });
});

describe("designed", () => {
  it("draws every column, each table and column with its mark", () => {
    let s = addTable(unstaged, books);
    s = addKey(s, idOf(books), key(3, "customer_id", "customers", "id"));
    s = addColumn(s, "orders", column(5, "note", "text"));
    s = editColumn(s, "shop", "orders", stored, { ...stored, name: "sum", dataType: "bigint" });
    s = dropColumn(s, "shop", "orders", "customer_id", none);
    s = dropKey(s, "orders", "orders_customer", ConstraintKind.FOREIGN_KEY);
    s = renameTable(s, "shop", "orders", "sales");
    const { tables, keys } = designed(live, s, "shop", []);
    expect(tables.map((t) => [t.id, t.name, t.mark])).toEqual([
      ["customers", "customers", undefined],
      ["orders", "sales", "changed"],
      [idOf(books), "books", "new"],
    ]);
    expect(tables[1]?.columns.map((c) => [c.id, c.name, c.dataType, c.mark])).toEqual([
      ["id", "id", "bigint", undefined],
      ["customer_id", "customer_id", "bigint", "dropped"],
      ["total", "sum", "bigint", "changed"],
      [rowId({ id: 5 }), "note", "text", "new"],
    ]);
    expect(keys.map((k) => [k.table, k.referencedTable, k.mark])).toEqual([
      ["orders", "customers", "dropped"],
      [idOf(books), "customers", "new"],
    ]);
    expect(tables[2]?.columns[0]).toMatchObject({ foreign: true, primaryKey: false });
  });
});

describe("a name", () => {
  it("is refused empty or taken, and a new one made free", () => {
    expect(nameError(" ", [], "shop", "table")).toBe("A table needs a name.");
    expect(nameError("orders ", ["orders"], "shop", "table")).toBe(
      "shop already has a table named orders.",
    );
    expect(nameError("books", ["orders"], "shop", "table")).toBe("");
    expect(freeName("new_table", new Set(["new_table", "new_table_2"]))).toBe("new_table_3");
  });
});

describe("typesDiffer", () => {
  it("holds two types to each other whatever they are called, sized, or counted up by", () => {
    expect(typesDiffer("integer", "bigint")).toBe(true);
    expect(typesDiffer("text", "uuid")).toBe(true);
    expect(typesDiffer("int", "integer GENERATED ALWAYS AS IDENTITY")).toBe(false);
    expect(typesDiffer("varchar(40)", "character varying(80)")).toBe(false);
    expect(typesDiffer("INT IDENTITY(1,1)", "int")).toBe(false);
    expect(typesDiffer("", "int")).toBe(false);
  });
});
