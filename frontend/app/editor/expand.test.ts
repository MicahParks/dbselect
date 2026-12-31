import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { SchemaSchema } from "~/gen/dbselect/v1/catalog_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { sqlDialect } from "./dialects";
import {
  expandStar,
  joinOffers,
  joinSchemas,
  knownFrom,
  laidOut,
  unknownIn,
  type ForeignKey,
  type Known,
} from "./expand";
import { joinAt, starAt } from "./resolve";
import { statementAt, statementsOf, tokensOf } from "./tokens";

const schemas = [
  create(SchemaSchema, {
    name: "public",
    relations: [
      { name: "orders", columns: ["id", "customer_id", "placed at", "order", "Total"] },
      { name: "customers", columns: ["id", "name"] },
      { name: "order_items", columns: ["order_id", "line", "sku"] },
      { name: "shipments", columns: ["order_id", "line", "at"] },
      { name: "staff", columns: ["id", "boss_id"] },
      { name: "prices", columns: ["id", "amount", "valid_to"], starOmits: ["valid_to"] },
      { name: "Mixed", columns: ["id"] },
      { name: "empty", columns: [] },
    ],
  }),
  create(SchemaSchema, {
    name: "crm",
    relations: [
      { name: "notes", columns: ["id", "customer_id"] },
      { name: "orders", columns: ["other"] },
    ],
  }),
];

const key = (
  name: string,
  from: [string, string, string[]],
  to: [string, string, string[]],
): ForeignKey => ({
  name,
  schema: from[0],
  table: from[1],
  columns: from[2],
  refSchema: to[0],
  refTable: to[1],
  refColumns: to[2],
});

const keys = [
  key("fk_orders_customer", ["public", "orders", ["customer_id"]], ["public", "customers", ["id"]]),
  key("fk_items_order", ["public", "order_items", ["order_id"]], ["public", "orders", ["id"]]),
  key(
    "fk_shipments_item",
    ["public", "shipments", ["order_id", "line"]],
    ["public", "order_items", ["order_id", "line"]],
  ),
  key("fk_staff_boss", ["public", "staff", ["boss_id"]], ["public", "staff", ["id"]]),
  key("fk_notes_customer", ["crm", "notes", ["customer_id"]], ["public", "customers", ["id"]]),
];

function read(engine: Engine, dialect: string, marked: string, defaultSchema = "public") {
  const pos = marked.indexOf("^");
  const sql = marked.replace("^", "");
  const slice = (from: number, to: number) => sql.slice(from, to);
  const tokens = tokensOf(sqlDialect(dialect).language.parser.parse(sql), slice, 0, sql.length);
  const statements = statementsOf(tokens, slice, sql.length);
  const known: Known = knownFrom({ engine, defaultSchema, schemas }, statements);
  return { known, tokens: statementAt(statements, pos)?.tokens ?? [], pos };
}

function columns(
  marked: string,
  engine = Engine.POSTGRESQL,
  dialect = "PostgreSQL",
  schema?: string,
) {
  const { known, tokens, pos } = read(engine, dialect, marked, schema);
  const star = starAt(tokens, pos);
  return star && expandStar(known, star)?.columns.join(", ");
}

const ORDERS = 'id, customer_id, "placed at", "order", "Total"';

describe("expandStar", () => {
  it.each<[string, string, string | undefined]>([
    ["in the table's order, quoted where needed", "SELECT *^ FROM orders", ORDERS],
    ["a name in another case", "SELECT *^ FROM ORDERS", ORDERS],
    ["a quoted name in another case is another's", 'SELECT *^ FROM "ORDERS"', undefined],
    ["a bare name folds", "SELECT *^ FROM Mixed", undefined],
    ["a quoted one does not", 'SELECT *^ FROM "Mixed"', "id"],
    ["a schema's", "SELECT *^ FROM crm.orders", "other"],
    ["the star's own qualifier", "SELECT c.*^ FROM customers c", "c.id, c.name"],
    [
      "each after its alias or name",
      "SELECT *^ FROM customers c JOIN order_items ON true",
      "c.id, c.name, order_items.order_id, order_items.line, order_items.sku",
    ],
    ["one of several", "SELECT c.*^, 1 FROM orders o, customers c", "c.id, c.name"],
    ["a table not known", "SELECT *^ FROM customers, nowhere", undefined],
    ["a table whose columns are not known", "SELECT *^ FROM empty", undefined],
    ["what a star leaves out", "SELECT *^ FROM prices", "id, amount"],
    ["a CTE of a table's name", "WITH orders AS (SELECT 1) SELECT *^ FROM orders", undefined],
    ["a search path set before", "SET search_path = crm; SELECT *^ FROM orders", undefined],
    [
      "a schema's name after a search path",
      "SET search_path = crm; SELECT *^ FROM crm.orders",
      "other",
    ],
    [
      "a temporary table's name",
      "CREATE TEMP TABLE orders (a int); SELECT *^ FROM orders",
      undefined,
    ],
  ])("%s", (_, sql, want) => {
    expect(columns(sql)).toEqual(want);
  });

  it("quotes as each engine does", () => {
    const sql = "SELECT *^ FROM public.orders";
    const with_ = (open: string, close = open) =>
      `id, customer_id, ${open}placed at${close}, ${open}order${close}, Total`;
    expect(columns(sql, Engine.MYSQL, "MySQL")).toBe(with_("`"));
    expect(columns(sql, Engine.SQLSERVER, "MSSQL")).toBe(with_("[", "]"));
    expect(columns(sql, Engine.SQLITE, "SQLite")).toBe(with_('"'));
    expect(columns(sql, Engine.CLICKHOUSE, "ClickHouse")).toBe(with_("`"));
  });

  it("folds up on Oracle, where a small letter needs its quotes", () => {
    expect(columns('SELECT *^ FROM "public"."customers"', Engine.ORACLE, "PLSQL")).toBe(
      '"id", "name"',
    );
    expect(columns("SELECT *^ FROM public.customers", Engine.ORACLE, "PLSQL")).toBeUndefined();
  });

  it("takes a name in any case where the engine does", () => {
    expect(columns("SELECT *^ FROM CUSTOMERS", Engine.MYSQL, "MySQL")).toBe("id, name");
    expect(columns("SELECT *^ FROM CUSTOMERS", Engine.CLICKHOUSE, "ClickHouse")).toBeUndefined();
  });

  it("is not sure of a name two of SQLite's schemas have", () => {
    expect(columns("SELECT *^ FROM orders", Engine.SQLITE, "SQLite")).toBeUndefined();
    expect(columns("SELECT *^ FROM customers", Engine.SQLITE, "SQLite")).toBe("id, name");
  });

  it("offers nothing after USE, nor where the catalog has not every column", () => {
    expect(columns("USE crm; SELECT *^ FROM orders", Engine.MYSQL, "MySQL")).toBeUndefined();
    expect(columns('SELECT *^ FROM "customers"', Engine.DYNAMODB, "PartiQL")).toBeUndefined();
  });

  it("names the table that is not known", () => {
    const { known, tokens, pos } = read(
      Engine.POSTGRESQL,
      "PostgreSQL",
      "WITH recent AS (SELECT 1) SELECT *^ FROM orders, recent",
    );
    expect(unknownIn(known, starAt(tokens, pos)!)).toBe("recent");
  });
});

describe("laidOut", () => {
  it("keeps a short list on its line, and lines a long one up under its first", () => {
    expect(laidOut(["a", "b"], "SELECT ")).toBe("a, b");
    const long = Array.from({ length: 12 }, (_, i) => `column_${i}`);
    expect(laidOut(long, "\tSELECT ").split("\n")[1]).toBe("\t       column_1,");
  });
});

function joins(marked: string, engine = Engine.POSTGRESQL, dialect = "PostgreSQL") {
  const { known, tokens, pos } = read(engine, dialect, marked);
  const joining = joinAt(tokens, pos);
  return joining ? joinOffers(known, joining, keys).map((o) => o.text) : [];
}

describe("joinOffers", () => {
  it.each<[string, string, string[]]>([
    [
      "both ways",
      "SELECT * FROM orders JOIN ^",
      [
        "customers ON customers.id = orders.customer_id",
        "order_items ON order_items.order_id = orders.id",
      ],
    ],
    [
      "with an alias where every table has one",
      "SELECT * FROM orders o JOIN ^",
      ["customers c ON c.id = o.customer_id", "order_items oi ON oi.order_id = o.id"],
    ],
    [
      "an alias that does not clash",
      "SELECT * FROM orders c JOIN ^",
      ["customers c2 ON c2.id = c.customer_id", "order_items oi ON oi.order_id = c.id"],
    ],
    [
      "without one where a table has none",
      "SELECT * FROM orders o JOIN order_items ON true JOIN cu^",
      [
        "shipments ON shipments.order_id = order_items.order_id AND shipments.line = order_items.line",
        "customers ON customers.id = o.customer_id",
        "orders ON orders.id = order_items.order_id",
        "order_items oi ON oi.order_id = o.id",
      ],
    ],
    [
      "a table with itself",
      "SELECT * FROM staff JOIN ^",
      ["staff s ON s.id = staff.boss_id", "staff s ON s.boss_id = staff.id"],
    ],
    [
      "another schema's, with its schema",
      "SELECT * FROM customers c JOIN ^",
      ["orders o ON o.customer_id = c.id", "crm.notes n ON n.customer_id = c.id"],
    ],
    [
      "after ON, the condition alone",
      "SELECT * FROM orders o JOIN customers x ON ^",
      ["x.id = o.customer_id"],
    ],
    ["after ON, no key between them", "SELECT * FROM orders o JOIN staff s ON ^", []],
    [
      "beside a table that is not known",
      "SELECT * FROM (SELECT 1) x, customers c JOIN order^",
      ["orders o ON o.customer_id = c.id", "crm.notes n ON n.customer_id = c.id"],
    ],
    ["from a CTE", "WITH orders AS (SELECT 1) SELECT * FROM orders JOIN ^", []],
  ])("%s", (_, sql, want) => {
    expect(joins(sql)).toEqual(want);
  });

  it("says the key and its columns", () => {
    const { known, tokens, pos } = read(
      Engine.POSTGRESQL,
      "PostgreSQL",
      "SELECT 1 FROM shipments JOIN ^",
    );
    expect(joinOffers(known, joinAt(tokens, pos)!, keys)).toEqual([
      {
        text: "order_items ON order_items.order_id = shipments.order_id AND order_items.line = shipments.line",
        key: "fk_shipments_item",
        pairs: "shipments.order_id → order_items.order_id, shipments.line → order_items.line",
        again: false,
      },
    ]);
    expect(joinSchemas(known, joinAt(tokens, pos)!)).toEqual(["public"]);
  });

  it("offers at most twenty", () => {
    const many = Array.from({ length: 30 }, (_, i) =>
      key(`fk_${i}`, ["public", "shipments", [`c${i}`]], ["public", "orders", ["id"]]),
    );
    const { known, tokens, pos } = read(
      Engine.POSTGRESQL,
      "PostgreSQL",
      "SELECT 1 FROM orders JOIN ^",
    );
    expect(joinOffers(known, joinAt(tokens, pos)!, many)).toHaveLength(20);
  });
});
