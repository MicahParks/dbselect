import mssql from "mssql";

import { customers, referenced, uuidTables, e2eTables } from "./shared";

/**
 * seedSQLServer makes the same tables in SQL Server's dbo, on a pool of its own: mssql.connect hands every caller one
 * global pool, which would seed one server for each version.
 */
export async function seedSQLServer(url: string) {
  const u = new URL(url);
  const pool = await new mssql.ConnectionPool({
    server: u.hostname,
    port: Number(u.port),
    user: decodeURIComponent(u.username),
    password: decodeURIComponent(u.password),
    database: u.searchParams.get("database") ?? "dbselect",
    options: { encrypt: true, trustServerCertificate: true },
  }).connect();
  const nstring = (s: string | null) => (s === null ? "NULL" : `N'${s.replaceAll("'", "''")}'`);
  try {
    for (const statement of [
      `DROP TABLE IF EXISTS ${[...uuidTables, ...e2eTables].join(", ")}`,
      `CREATE TABLE e2e_customers (
        id INT IDENTITY PRIMARY KEY,
        name NVARCHAR(50) NOT NULL,
        email NVARCHAR(100) UNIQUE,
        note NVARCHAR(100),
        active BIT NOT NULL DEFAULT 1
      )`,
      "INSERT INTO e2e_customers (name, email, note, active) VALUES " +
        customers
          .map(
            (c) =>
              `(${nstring(c.name)}, ${nstring(c.email)}, ${nstring(c.note)}, ${c.active ? 1 : 0})`,
          )
          .join(", "),
      "CREATE TABLE e2e_editable (id INT IDENTITY PRIMARY KEY, label NVARCHAR(50) NOT NULL, qty INT)",
      "INSERT INTO e2e_editable (label, qty) VALUES (N'alpha', 1), (N'beta', 2)",
      // No primary key: an edit finds a row by the unique key.
      "CREATE TABLE e2e_keyless (label NVARCHAR(50) NOT NULL UNIQUE, qty INT)",
      "INSERT INTO e2e_keyless VALUES (N'alpha', 1), (N'beta', 2)",
      "CREATE TABLE e2e_imports (id INT IDENTITY PRIMARY KEY, label NVARCHAR(50) NOT NULL UNIQUE, qty INT)",
      "CREATE TABLE e2e_shaped (id INT IDENTITY PRIMARY KEY, label NVARCHAR(50) NOT NULL, qty INT, legacy NVARCHAR(20))",
      "CREATE TABLE e2e_triggered (id INT PRIMARY KEY)",
      ...referenced,
      "CREATE TABLE e2e_uuids (id BINARY(16) NOT NULL PRIMARY KEY, label NVARCHAR(50) NOT NULL)",
      "CREATE TABLE e2e_uuid_kids (id INT PRIMARY KEY, uuid_id BINARY(16) NOT NULL REFERENCES e2e_uuids (id))",
      "INSERT INTO e2e_uuids VALUES (CAST(NEWID() AS BINARY(16)), N'alpha'), (CAST(NEWID() AS BINARY(16)), N'beta')",
      "INSERT INTO e2e_uuid_kids SELECT 1, id FROM e2e_uuids WHERE label = N'beta' UNION ALL SELECT 2, id FROM e2e_uuids WHERE label = N'beta'",
    ]) {
      await pool.request().batch(statement);
    }
  } finally {
    await pool.close();
  }
}
