import mysql from "mysql2/promise";

import { customers, referenced, uuidTables, e2eTables } from "./shared";

/** seedMySQL makes the tables the engines spec browses, edits, and imports into, on a MySQL or MariaDB server. */
export async function seedMySQL(url: string) {
  const connection = await mysql.createConnection(url.replace(/^mariadb:/, "mysql:"));
  try {
    await connection.query(`DROP TABLE IF EXISTS ${[...uuidTables, ...e2eTables].join(", ")}`);
    await connection.query(`CREATE TABLE e2e_customers (
      id INT AUTO_INCREMENT PRIMARY KEY,
      name VARCHAR(50) NOT NULL,
      email VARCHAR(100) UNIQUE,
      note VARCHAR(100),
      active BOOLEAN NOT NULL DEFAULT TRUE
    )`);
    const rows = customers.map((c) => [c.name, c.email, c.note, c.active]);
    await connection.query("INSERT INTO e2e_customers (name, email, note, active) VALUES ?", [
      rows,
    ]);
    await connection.query(
      "CREATE TABLE e2e_editable (id INT AUTO_INCREMENT PRIMARY KEY, label VARCHAR(50) NOT NULL, qty INT)",
    );
    await connection.query(
      "INSERT INTO e2e_editable (label, qty) VALUES ('alpha', 1), ('beta', 2)",
    );
    // No primary key: an edit finds a row by the unique key.
    await connection.query("CREATE TABLE e2e_keyless (label VARCHAR(50) NOT NULL UNIQUE, qty INT)");
    await connection.query("INSERT INTO e2e_keyless VALUES ('alpha', 1), ('beta', 2)");
    await connection.query(
      "CREATE TABLE e2e_imports (id INT AUTO_INCREMENT PRIMARY KEY, label VARCHAR(50) NOT NULL UNIQUE, qty INT)",
    );
    await connection.query(
      "CREATE TABLE e2e_shaped (id INT AUTO_INCREMENT PRIMARY KEY, label VARCHAR(50) NOT NULL, qty INT, legacy VARCHAR(20))",
    );
    await connection.query("CREATE TABLE e2e_triggered (id INT PRIMARY KEY)");
    for (const statement of [
      ...referenced,
      "CREATE TABLE e2e_uuids (id BINARY(16) NOT NULL PRIMARY KEY, label VARCHAR(50) NOT NULL)",
      "CREATE TABLE e2e_uuid_kids (id INT PRIMARY KEY, uuid_id BINARY(16) NOT NULL, FOREIGN KEY (uuid_id) REFERENCES e2e_uuids (id))",
      "INSERT INTO e2e_uuids VALUES (UNHEX(REPLACE(UUID(), '-', '')), 'alpha'), (UNHEX(REPLACE(UUID(), '-', '')), 'beta')",
      "INSERT INTO e2e_uuid_kids SELECT 1, id FROM e2e_uuids WHERE label = 'beta' UNION ALL SELECT 2, id FROM e2e_uuids WHERE label = 'beta'",
    ]) {
      await connection.query(statement);
    }
  } finally {
    await connection.end();
  }
}
