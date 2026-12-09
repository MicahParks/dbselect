import { rmSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";

import { customers, referenced } from "./shared";

/** seedSQLite makes the same tables in a new file. joined holds a date in text no driver should reshape. */
export function seedSQLite(file: string) {
  rmSync(file, { force: true });
  const db = new DatabaseSync(file);
  try {
    db.exec(`CREATE TABLE e2e_customers (
      id INTEGER PRIMARY KEY,
      name TEXT NOT NULL,
      email TEXT UNIQUE,
      note TEXT,
      active BOOLEAN NOT NULL DEFAULT 1,
      joined DATETIME
    )`);
    const insert = db.prepare(
      "INSERT INTO e2e_customers (name, email, note, active, joined) VALUES (?, ?, ?, ?, '2024-01-15 10:30:00')",
    );
    for (const c of customers) {
      insert.run(c.name, c.email, c.note, c.active ? 1 : 0);
    }
    db.exec("CREATE TABLE e2e_editable (id INTEGER PRIMARY KEY, label TEXT NOT NULL, qty INTEGER)");
    db.exec("INSERT INTO e2e_editable (label, qty) VALUES ('alpha', 1), ('beta', 2)");
    // No key at all: an edit finds a row by its row id.
    db.exec("CREATE TABLE e2e_keyless (label TEXT NOT NULL, qty INTEGER)");
    db.exec("INSERT INTO e2e_keyless VALUES ('alpha', 1), ('beta', 2)");
    db.exec(
      "CREATE TABLE e2e_imports (id INTEGER PRIMARY KEY, label TEXT NOT NULL UNIQUE, qty INTEGER)",
    );
    db.exec(
      "CREATE TABLE e2e_shaped (id INTEGER PRIMARY KEY, label TEXT NOT NULL, qty INTEGER, legacy TEXT)",
    );
    db.exec("CREATE TABLE e2e_triggered (id INTEGER PRIMARY KEY)");
    for (const statement of [
      ...referenced,
      "CREATE TABLE e2e_uuids (id BLOB NOT NULL PRIMARY KEY, label TEXT NOT NULL)",
      "CREATE TABLE e2e_uuid_kids (id INTEGER PRIMARY KEY, uuid_id BLOB NOT NULL REFERENCES e2e_uuids (id))",
      "INSERT INTO e2e_uuids VALUES (randomblob(16), 'alpha'), (randomblob(16), 'beta')",
      "INSERT INTO e2e_uuid_kids SELECT 1, id FROM e2e_uuids WHERE label = 'beta' UNION ALL SELECT 2, id FROM e2e_uuids WHERE label = 'beta'",
    ]) {
      db.exec(statement);
    }
  } finally {
    db.close();
  }
}
