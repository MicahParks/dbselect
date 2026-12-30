import { describe, expect, it } from "vitest";

import { sourceTable } from "./source";

describe("sourceTable", () => {
  const cases: Record<string, { sql: string; dialect?: string; want?: string }> = {
    "every column": { sql: "SELECT * FROM orders", want: "orders" },
    "a schema, a condition, and an order": {
      sql: "select id, total from shop.orders where total > 5 order by id desc limit 10;",
      want: "shop.orders",
    },
    "quoted names, kept as written": {
      sql: 'SELECT "Id", o."Total" FROM "Shop"."Order Items" AS o',
      want: '"Shop"."Order Items"',
    },
    "an alias's every column": { sql: "SELECT o.* FROM orders o", want: "orders" },
    "names the dialect counts among its words": {
      sql: "SELECT name, type, status FROM events",
      want: "events",
    },
    "a comment that names another table": {
      sql: "-- FROM other\nSELECT id /* FROM b, c */ FROM orders",
      want: "orders",
    },
    "a string that holds a word": {
      sql: "SELECT id FROM orders WHERE note = 'a UNION b'",
      want: "orders",
    },
    "a condition with a subquery": {
      sql: "SELECT id FROM orders WHERE id IN (SELECT id FROM a JOIN b ON true)",
      want: "orders",
    },
    "distinct rows": { sql: "SELECT DISTINCT status FROM orders", want: "orders" },
    "SQL Server's TOP, brackets, and hint": {
      sql: "SELECT TOP (10) [Id] FROM [dbo].[Order Items] WITH (NOLOCK)",
      dialect: "MSSQL",
      want: "[dbo].[Order Items]",
    },
    "MySQL's backticks": {
      sql: "SELECT `id` FROM `shop`.`orders` LIMIT 5",
      dialect: "MySQL",
      want: "`shop`.`orders`",
    },
    "ClickHouse's backticks and FINAL": {
      sql: "SELECT `id` FROM `shop`.`orders` FINAL",
      dialect: "ClickHouse",
      want: "`shop`.`orders`",
    },
    "an expression": { sql: "SELECT id, total * 2 FROM orders" },
    "a count": { sql: "SELECT count(*) FROM orders" },
    "a column renamed": { sql: "SELECT id AS order_id FROM orders" },
    "a column renamed with no AS": { sql: "SELECT id order_id FROM orders" },
    "a constant": { sql: "SELECT 1 FROM orders" },
    "a join": { sql: "SELECT id FROM orders JOIN customers ON true" },
    "a join after an alias": { sql: "SELECT o.id FROM orders o LEFT JOIN customers c ON true" },
    "two tables": { sql: "SELECT id FROM orders, customers" },
    "a subquery": { sql: "SELECT id FROM (SELECT id FROM orders) o" },
    "a function's rows": { sql: "SELECT * FROM generate_series(1, 2)" },
    "a group": { sql: "SELECT status FROM orders GROUP BY status" },
    "a union": { sql: "SELECT id FROM orders UNION SELECT id FROM old_orders" },
    "a union after a condition": {
      sql: "SELECT id FROM orders WHERE id > 1 UNION ALL SELECT id FROM old_orders",
    },
    "a CTE": { sql: "WITH o AS (SELECT 1) SELECT * FROM o" },
    "a write that returns": { sql: "INSERT INTO orders VALUES (1) RETURNING id" },
    "two statements": { sql: "SELECT id FROM orders; SELECT id FROM customers" },
    "no table": { sql: "SELECT id" },
    nothing: { sql: "" },
  };
  for (const [name, { sql, dialect = "PostgreSQL", want }] of Object.entries(cases)) {
    it(name, () => {
      expect(sourceTable(sql, dialect)).toBe(want);
    });
  }
});
