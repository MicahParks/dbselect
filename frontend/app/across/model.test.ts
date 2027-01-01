import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { AcrossSourceSchema, SourceReadSchema } from "~/gen/dbselect/v1/across_pb";
import { RelationSchema, SchemaSchema } from "~/gen/dbselect/v1/catalog_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  anyOf,
  exampleOf,
  expects,
  howOf,
  askedAt,
  large,
  largeWords,
  listedOf,
  named,
  namespaceOf,
  roughly,
  tableOf,
  tableParts,
  totalsOf,
  unquoted,
  written,
} from "./model";

const source = (name: string, sqlName: string, defaultSchema = "public", open = true) =>
  create(AcrossSourceSchema, {
    name,
    sqlName,
    defaultSchema,
    engine: Engine.POSTGRESQL,
    connectionId: open ? `id-${name}` : "",
  });

const relation = (name: string, ...columns: string[]) => create(RelationSchema, { name, columns });

const schema = (name: string, ...relations: ReturnType<typeof relation>[]) =>
  create(SchemaSchema, { name, relations });

const shop = source("Shop (prod)", "shop_prod");
const billing = source("billing", "billing", "billing");
const listed = listedOf(
  [shop, billing, source("closed", "closed", "public", false)],
  [
    schema(
      "Shop (prod)",
      relation("customers", "id", "name", "country"),
      relation("audit.events", "id", "at"),
    ),
    schema("billing", relation("invoices", "id", "customer_id", "total")),
  ],
);

describe("names", () => {
  it("splits a table of another schema at its first point", () => {
    expect(tableParts("orders")).toEqual(["orders"]);
    expect(tableParts("sales.orders")).toEqual(["sales", "orders"]);
    expect(tableParts("2024.orders")).toEqual(["2024.orders"]);
    expect(tableParts("orders.")).toEqual(["orders."]);
  });

  it("writes a table after its connection, in quotes only where it must be", () => {
    expect(written("shop_prod", "customers")).toBe("shop_prod.customers");
    expect(written("shop_prod", "sales.orders")).toBe("shop_prod.sales.orders");
    expect(written('"Shop EU"', "order lines")).toBe('"Shop EU"."order lines"');
    expect(written("billing", "order")).toBe('billing."order"');
  });

  it("reads a quoted name as it is written in a statement", () => {
    expect(unquoted('"Shop ""EU"""')).toBe('Shop "EU"');
    expect(unquoted("billing")).toBe("billing");
  });
});

describe("listedOf", () => {
  it("puts each open connection beside the tables its saved name holds", () => {
    expect(listed.map((l) => [l.source.sqlName, l.relations.map((r) => r.name)])).toEqual([
      ["shop_prod", ["customers", "audit.events"]],
      ["billing", ["invoices"]],
    ]);
  });

  it("completes a connection's tables under its name in SQL, another schema's under its own", () => {
    expect(namespaceOf(listed)).toEqual({
      shop_prod: { customers: ["id", "name", "country"], audit: { events: ["id", "at"] } },
      billing: { invoices: ["id", "customer_id", "total"] },
    });
  });
});

describe("exampleOf", () => {
  it("joins two connections' tables where one holds the other's id", () => {
    expect(exampleOf(listed)).toEqual({
      joins: true,
      sql: [
        "SELECT c.name, i.total",
        "FROM shop_prod.customers c",
        "JOIN billing.invoices i ON i.customer_id = c.id",
        "LIMIT 100",
      ].join("\n"),
    });
  });

  it("reads one table where no two join", () => {
    expect(exampleOf(listed.slice(0, 1))).toEqual({
      joins: false,
      sql: "SELECT *\nFROM shop_prod.customers\nLIMIT 100",
    });
  });

  it("has nothing to show without a table", () => {
    expect(exampleOf([])).toBeUndefined();
  });
});

const read = (init: Parameters<typeof create<typeof SourceReadSchema>>[1]) =>
  create(SourceReadSchema, init);

describe("reads", () => {
  it("says how a table's rows come", () => {
    expect(howOf(read({}))).toBe("once");
    expect(howOf(read({ byKeys: true }))).toBe("keys");
    expect(howOf(read({ whole: true }))).toBe("whole");
  });

  it("says an estimate as a person would", () => {
    expect(roughly(32.4)).toBe("32");
    expect(roughly(0.2)).toBe("1");
    expect(roughly(4200)).toBe("4,200");
    expect(roughly(48_210)).toBe("48,000");
    expect(roughly(1_297_152)).toBe("1.3 million");
  });

  it("says of a read by keys how large its table is, and nothing where no one knows", () => {
    expect(expects(read({ estimatedRows: 32.4 }))).toBe("about 32 rows");
    expect(expects(read({ estimatedRows: 1_297_152, byKeys: true }))).toBe(
      "of about 1.3 million rows",
    );
    expect(expects(read({ estimatedRows: -1 }))).toBe("");
  });

  it("marks a table whose rows are held in memory past the line", () => {
    expect(large(read({ estimatedRows: 1_297_152, whole: true }))).toBe(true);
    expect(large(read({ estimatedRows: 1_297_152, byKeys: true }))).toBe(false);
    expect(large(read({ estimatedRows: 900, whole: true }))).toBe(false);
  });

  it("names a read's table by its connection's name in SQL", () => {
    const sources = [shop, billing];
    expect(
      tableOf(
        read({ connectionId: "id-Shop (prod)", schema: "public", table: "customers" }),
        sources,
      ),
    ).toBe("shop_prod.customers");
    expect(
      tableOf(read({ connection: "Shop (prod)", schema: "audit", table: "events" }), sources),
    ).toBe("shop_prod.audit.events");
  });

  it("sums what came", () => {
    const reads = [
      read({ connectionId: "a", rows: 3n, bytes: 100n, times: 1n }),
      read({ connectionId: "b", rows: 40n, bytes: 900n, times: 2n }),
      read({ connectionId: "b", rows: 1n, bytes: 0n, times: 1n }),
    ];
    expect(totalsOf(reads)).toEqual({
      tables: 3,
      connections: 2,
      rows: 44n,
      bytes: 1000n,
      times: 4n,
    });
  });
});

describe("largeWords", () => {
  const invoices = read({
    connection: "Billing (prod)",
    schema: "billing",
    table: "invoices",
    estimatedRows: 1_297_152,
    whole: true,
    kept: ["No index finds its rows by status, so it is read once and kept in memory."],
  });
  const prod = source("Billing (prod)", "billing_prod", "billing");

  it("names the table as the statement does, its size, and the columns to filter by", () => {
    expect(
      largeWords(
        {
          reads: [read({ connection: "shop", table: "customers" }), invoices],
          table: "Billing (prod).invoices",
          rows: 1_297_152,
          filterBy: ["id", "issued_on"],
        },
        [prod],
      ),
    ).toEqual({
      table: "billing_prod.invoices",
      size: "about 1.3 million rows",
      held: true,
      why: invoices.kept,
      filter: "To read fewer, add a condition on its id or issued_on to WHERE.",
    });
  });

  it("says so where the database tells no size, and keeps the server's name for a table it lists no read of", () => {
    expect(largeWords({ reads: [], table: "shop.v_all", rows: -1, filterBy: [] }, [])).toEqual({
      table: "shop.v_all",
      size: "more than 1,000,000 rows",
      held: false,
      why: [],
      filter: "To read fewer, add a condition on one of its columns to WHERE.",
    });
  });

  it("passes the read by keys of a table held in memory later", () => {
    const first = read({ connection: "Billing (prod)", table: "invoices", byKeys: true });
    expect(askedAt({ reads: [first, invoices], table: "Billing (prod).invoices" })).toBe(1);
  });

  it("joins a choice", () => {
    expect(anyOf(["a"])).toBe("a");
    expect(anyOf(["a", "b", "c"])).toBe("a, b, or c");
  });
});

describe("named", () => {
  const others = [billing, source("Shop (staging)", "shop_staging")];
  const taken = new Set(["public", "customers"]);

  it("finds another connection named before a point", () => {
    const sql = "SELECT * FROM customers c JOIN billing.invoices i ON i.customer_id = c.id";
    expect(named(sql, others, taken).map((s) => s.sqlName)).toEqual(["billing"]);
  });

  it("finds one by its saved name in quotes", () => {
    expect(
      named('SELECT * FROM "Shop (staging)".customers', others, taken).map((s) => s.sqlName),
    ).toEqual(["shop_staging"]);
  });

  it("leaves a schema, a table, and an alias of the statement's own alone", () => {
    expect(named("SELECT billing.total FROM invoices billing", others, taken)).toEqual([]);
    expect(named("SELECT * FROM public.customers", others, taken)).toEqual([]);
    expect(named("SELECT * FROM billing.invoices", others, new Set(["billing"]))).toEqual([]);
  });

  it("reads nothing in text and comments", () => {
    expect(
      named("SELECT 'billing.invoices' -- billing.invoices\nFROM customers", others, taken),
    ).toEqual([]);
  });
});
