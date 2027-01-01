import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  ColumnDetailsSchema,
  ConstraintKind,
  ConstraintSchema,
  IndexSchema,
  type RelationDetails,
  RelationDetailsSchema,
} from "~/gen/dbselect/v1/catalog_pb";
import { type DiagramForeignKey, DiagramForeignKeySchema } from "~/gen/dbselect/v1/diagram_pb";
import {
  addColumn,
  addKey,
  addTable,
  afterSent,
  columnCascade,
  type DesignedKey,
  type DesignedTable,
  dropColumn,
  dropKey,
  dropTable,
  editColumn,
  editKey,
  editNewColumn,
  idOf,
  keepColumn,
  keepTable,
  nameOf,
  newKeys,
  planOf,
  removeKey,
  removeNewColumn,
  removeTable,
  renameTable,
  setPrimaryKey,
  type Staged,
  stagedCount,
  stagedDrops,
  stagedParts,
  tableCascade,
  unstaged,
} from "./design";

const column = (id: number, name: string, dataType = "integer", key = false) => ({
  id,
  name,
  dataType,
  nullable: !key,
  defaultValue: "",
  key,
});

function made(id: number, name: string, ...columns: string[]): DesignedTable {
  return {
    id,
    name,
    columns: [column(id * 10, "id", "integer", true)].concat(
      columns.map((c, i) => column(id * 10 + i + 1, c)),
    ),
    keys: [],
    at: { x: 0, y: 0 },
  };
}

const references = (id: number, from: string, to: string, column = "id"): DesignedKey => ({
  id,
  name: "",
  kind: ConstraintKind.FOREIGN_KEY,
  columns: [from],
  referencedSchema: "shop",
  referencedTable: to,
  referencedColumns: [column],
  onDelete: "",
  check: "",
});

const live = (name: string, table: string, from: string, to: string): DiagramForeignKey =>
  create(DiagramForeignKeySchema, {
    name,
    table,
    columns: [from],
    referencedTable: to,
    referencedColumns: ["id"],
  });

const stored = (name: string) => ({
  name,
  dataType: "integer",
  nullable: true,
  defaultValue: "",
  comment: "",
});

/** orders is a table the database has: a key to customers, a check and an index over its columns. */
const orders: RelationDetails = create(RelationDetailsSchema, {
  schema: "shop",
  name: "orders",
  columns: ["id", "customer_id", "total"].map((name) =>
    create(ColumnDetailsSchema, { name, dataType: "integer" }),
  ),
  primaryKey: ["id"],
  constraints: [
    create(ConstraintSchema, { name: "orders_pkey", kind: ConstraintKind.PRIMARY_KEY, columns: ["id"] }), // prettier-ignore
    create(ConstraintSchema, { name: "orders_customer", kind: ConstraintKind.FOREIGN_KEY, columns: ["customer_id"] }), // prettier-ignore
  ],
  indexes: [
    create(IndexSchema, { name: "orders_pkey", columns: ["id"] }),
    create(IndexSchema, { name: "orders_total", columns: ["customer_id", "total"] }),
  ],
});
const keys = [
  live("orders_customer", "orders", "customer_id", "customers"),
  live("lines_order", "lines", "order_id", "orders"),
];

/** cases are the changes a plan holds, each as its case, its table, and what it changes of it. */
function cases(s: Staged, held: DiagramForeignKey[] = keys): string[] {
  return planOf(s, held).changes.map(({ change }) => {
    if (change?.case === "createTable") {
      const { name, table, then } = change.value;
      const to = then?.map((c) =>
        c.change?.case === "addConstraint" ? c.change.value.referencedTable : "",
      );
      return `create ${name} (${table?.columns?.map((c) => c.name).join(", ")}) ${to?.join(" ")}`.trim();
    }
    if (change?.case === "alterTable") {
      return `alter ${change.value.name} ${change.value.changes?.map((c) => c.change?.case).join(" ")}`;
    }
    return `drop ${change?.value as string}`;
  });
}

describe("a new table", () => {
  const [authors, books] = [made(1, "authors", "name"), made(2, "books", "author_id")];
  const two = addKey(
    addTable(addTable(unstaged, authors), books),
    idOf(books),
    references(3, "author_id", "authors"),
  );

  it("is made with its columns, its primary key, and its keys after it", () => {
    expect(cases(two)).toEqual([
      "create authors (id, name)",
      "create books (id, author_id) authors",
    ]);
    expect(planOf(two, []).changes[0]?.change?.value).toMatchObject({
      table: { primaryKey: ["id"] },
    });
    expect(stagedCount(two)).toBe(3);
    expect(stagedParts(two)).toBe("2 new tables · 1 key");
  });

  it("carries its new name, and a column's, to the keys that name them", () => {
    let s = renameTable(two, "shop", idOf(authors), "writers");
    s = editNewColumn(s, "shop", idOf(authors), 10, { name: "writer_id" });
    s = editNewColumn(s, "shop", idOf(books), 21, { name: "written_by" });
    expect(newKeys(s, idOf(books))).toEqual([
      { ...references(3, "written_by", "writers"), referencedColumns: ["writer_id"] },
    ]);
    expect(nameOf(s, idOf(authors))).toBe("writers");
  });

  it("takes the keys to it with it, and a column the keys that name it", () => {
    expect(newKeys(removeTable(two, "shop", idOf(authors)), idOf(books))).toEqual([]);
    expect(newKeys(removeNewColumn(two, "shop", idOf(books), 21), idOf(books))).toEqual([]);
    expect(newKeys(removeNewColumn(two, "shop", idOf(authors), 10), idOf(books))).toEqual([]);
    expect(newKeys(removeNewColumn(two, "shop", idOf(authors), 11), idOf(books))).toHaveLength(1);
  });

  it("holds a key's own edits, and lets go of it", () => {
    const s = editKey(two, idOf(books), 3, { onDelete: "CASCADE", name: "books_author" });
    expect(newKeys(s, idOf(books))[0]).toMatchObject({ onDelete: "CASCADE", name: "books_author" });
    expect(stagedCount(removeKey(s, idOf(books), 3))).toBe(2);
  });
});

describe("a table the database has", () => {
  it("carries a column's new name to new keys, and keeps its own old name in them", () => {
    let s = addKey(unstaged, "lines", references(1, "order_id", "orders"));
    s = addKey(s, "orders", references(2, "customer_id", "customers"));
    s = editColumn(s, "shop", "orders", stored("id"), stored("order_no"));
    s = editColumn(s, "shop", "orders", stored("customer_id"), stored("buyer"));
    s = renameTable(s, "shop", "orders", "sales");
    expect(newKeys(s, "lines")[0]).toMatchObject({
      referencedTable: "orders",
      referencedColumns: ["order_no"],
    });
    expect(newKeys(s, "orders")[0]?.columns).toEqual(["buyer"]);
    expect(nameOf(s, "orders")).toBe("sales");
    s = editColumn(s, "shop", "orders", stored("customer_id"), stored("customer_id"));
    expect(newKeys(s, "orders")[0]?.columns).toEqual(["customer_id"]);
    expect(renameTable(s, "shop", "orders", "orders").changes.get("orders")?.rename).toBe("");
  });

  it("drops a column with the keys and indexes that name it, by name, and keeps them with it", () => {
    const cascade = columnCascade(orders, "customer_id", keys);
    expect(cascade).toMatchObject({
      constraints: [{ table: "orders", name: "orders_customer" }],
      indexes: ["orders_total"],
    });
    const s = dropColumn(unstaged, "shop", "orders", "customer_id", cascade);
    expect(stagedDrops(s)).toEqual([
      "column customer_id of orders",
      "constraint orders_customer of orders",
      "index orders_total of orders",
    ]);
    expect(keepColumn(s, "orders", "customer_id", cascade).changes.size).toBe(0);
  });

  it("drops a column with other tables' keys to it", () => {
    const cascade = columnCascade(orders, "id", keys);
    expect(cascade.constraints.map((c) => `${c.table}.${c.name}`)).toEqual([
      "orders.orders_pkey",
      "lines.lines_order",
    ]);
    // The key's own index goes with the key, and is no drop of its own.
    expect(cascade.indexes).toEqual([]);
  });

  it("is dropped with the keys to it and nothing left staged on it, and kept with them", () => {
    let s = addColumn(unstaged, "orders", column(1, "note", "text"));
    s = addKey(s, "lines", references(2, "order_id", "orders"));
    const cascade = tableCascade("orders", keys);
    s = dropTable(s, "shop", "orders", cascade);
    expect(cases(s)).toEqual(["alter lines dropConstraint", "drop orders"]);
    expect(stagedDrops(s)).toEqual(["table orders", "constraint lines_order of lines"]);
    expect(stagedCount(keepTable(s, "orders", cascade))).toBe(0);
  });

  it("changes its primary key by dropping the one it has, and takes that back", () => {
    let s = setPrimaryKey(unstaged, orders, ["id", "customer_id"], 1);
    expect(s.changes.get("orders")?.droppedConstraints.has("orders_pkey")).toBe(true);
    expect(newKeys(s, "orders").map((k) => k.columns)).toEqual([["id", "customer_id"]]);
    s = setPrimaryKey(s, orders, ["customer_id"], 2);
    expect(newKeys(s, "orders")).toHaveLength(1);
    expect(stagedCount(setPrimaryKey(s, orders, ["id"], 3))).toBe(0);
  });
});

describe("the order of drops", () => {
  const dropped = (...tables: string[]): Staged => ({ ...unstaged, dropped: new Set(tables) });

  it("drops a table after those that reference it", () => {
    expect(cases(dropped("customers", "orders", "lines"))).toEqual([
      "drop lines",
      "drop orders",
      "drop customers",
    ]);
  });

  it("cuts keys that go round before it drops their tables", () => {
    const round = [live("a_b", "a", "b_id", "b"), live("b_a", "b", "a_id", "a")];
    expect(cases(dropped("a", "b"), round)).toEqual(["alter b dropConstraint", "drop a", "drop b"]);
  });
});

describe("afterSent", () => {
  it("leaves what was not applied, a made table's keys as changes to it", () => {
    let s = addTable(unstaged, made(1, "books", "author_id"));
    s = addKey(s, idOf({ id: 1 }), references(2, "author_id", "authors"));
    s = addColumn(s, "orders", column(3, "note", "text"));
    s = dropKey(s, "orders", "orders_customer", ConstraintKind.FOREIGN_KEY);
    s = dropTable(s, "shop", "lines", tableCascade("lines", keys));
    const { parts } = planOf(s, keys);
    expect(parts.map((p) => p.of)).toEqual(["table", "key", "change", "change", "drop"]);
    // The server dropped the key first and made the table, and the next was refused.
    const left = afterSent(s, s, [parts[2]!, parts[0]!]);
    expect(left.created).toEqual([]);
    expect(cases(left)).toEqual([
      "alter orders addColumn",
      "alter books addConstraint",
      "drop lines",
    ]);
    expect(stagedCount(afterSent(s, s, parts))).toBe(0);
  });
  it("keeps what a Structure tab staged while the plan ran, under the names it left", () => {
    let s = addColumn(unstaged, "orders", column(3, "note", "text"));
    s = renameTable(s, "shop", "orders", "purchases");
    const { parts } = planOf(s, keys);
    const now = addColumn(s, "orders", column(4, "late", "text"));
    const left = afterSent(now, s, parts);
    expect([...left.changes.keys()]).toEqual(["purchases"]);
    expect(left.changes.get("purchases")!.newColumns.map((c) => c.name)).toEqual(["late"]);
    expect(stagedCount(afterSent(s, s, parts))).toBe(0);
  });
});
