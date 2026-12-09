import { createClient } from "@clickhouse/client";

import { clickhouseHTTP } from "../playwright.config";
import { customers, e2eTables } from "./shared";

/**
 * seedClickHouse makes the tables ClickHouse's specs browse, import into, and reshape, through its HTTP interface
 * as the native URL's login. It has no keys to edit by or foreign keys to cascade through.
 */
export async function seedClickHouse(url: string) {
  const u = new URL(url);
  const client = createClient({
    url: clickhouseHTTP,
    username: decodeURIComponent(u.username),
    password: decodeURIComponent(u.password),
    database: u.pathname.slice(1),
  });
  try {
    for (const table of e2eTables) {
      await client.command({ query: `DROP TABLE IF EXISTS ${table}` });
    }
    await client.command({
      query: `CREATE TABLE e2e_customers (
        id UInt32,
        name String,
        email Nullable(String),
        note Nullable(String),
        active Bool DEFAULT true
      ) ENGINE = MergeTree ORDER BY id`,
    });
    await client.insert({
      table: "e2e_customers",
      values: customers.map((c, i) => ({ id: i + 1, ...c })),
      format: "JSONEachRow",
    });
    await client.command({
      query:
        "CREATE TABLE e2e_imports (id UInt32 DEFAULT 0, label String, qty Nullable(Int32)) ENGINE = MergeTree ORDER BY tuple()",
    });
    await client.command({
      query:
        "CREATE TABLE e2e_shaped (id UInt32, label String, qty Nullable(Int32), legacy Nullable(String)) ENGINE = MergeTree ORDER BY id",
    });
    await client.command({
      query:
        "CREATE TABLE e2e_appended (label String, qty Nullable(Int32)) ENGINE = MergeTree ORDER BY label",
    });
    await client.command({ query: "INSERT INTO e2e_appended VALUES ('alpha', 1), ('beta', 2)" });
    // Two versions of row 1 in two parts, which a stopped merge keeps apart until FINAL reads them.
    await client.command({
      query:
        "CREATE TABLE e2e_replaced (id UInt32, label String, day Date) ENGINE = ReplacingMergeTree PARTITION BY toYYYYMM(day) ORDER BY id TTL day + INTERVAL 100 YEAR",
    });
    await client.command({ query: "SYSTEM STOP MERGES e2e_replaced" });
    await client.command({
      query: "INSERT INTO e2e_replaced VALUES (1, 'old', '2026-10-01'), (2, 'other', '2026-11-02')",
    });
    await client.command({ query: "INSERT INTO e2e_replaced VALUES (1, 'new', '2026-10-01')" });
  } finally {
    await client.close();
  }
}
