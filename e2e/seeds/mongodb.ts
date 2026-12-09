import { execFile } from "node:child_process";
import { join } from "node:path";
import { promisify } from "node:util";

import { customers } from "./shared";

/**
 * seedMongoDB fills the e2e database on the compose replica set by the mongosh its image ships, since the app's
 * console takes the same commands: the customers, every tenth without a note, keyed by number for their order; two
 * documents to edit; and a document to import beside, whose label a unique index keeps unique, so the import's
 * fields are its.
 */
export async function seedMongoDB(url: string) {
  const u = new URL(url);
  const docs = customers.map((c, i) => {
    const note = c.note === null ? {} : { note: c.note };
    return { _id: i + 1, name: c.name, email: c.email, ...note, active: c.active };
  });
  const script = [
    "db.e2e_customers.drop()",
    "db.e2e_editable.drop()",
    "db.e2e_imports.drop()",
    `db.e2e_customers.insertMany(${JSON.stringify(docs)})`,
    `db.e2e_editable.insertMany([{_id: 1, label: "alpha", qty: 1}, {_id: 2, label: "beta", qty: 2}])`,
    `db.e2e_imports.insertOne({label: "seeded", qty: 0})`,
    `db.e2e_imports.createIndex({label: 1}, {unique: true})`,
  ].join(";\n");
  await promisify(execFile)("docker", [
    "compose",
    "-f",
    join(import.meta.dirname, "..", "..", "docker-compose.yml"),
    "exec",
    "-T",
    "mongodb",
    "mongosh",
    "--quiet",
    "--port",
    u.port,
    "-u",
    decodeURIComponent(u.username),
    "-p",
    decodeURIComponent(u.password),
    "--authenticationDatabase",
    "admin",
    u.pathname.slice(1),
    "--eval",
    script,
  ]);
}
