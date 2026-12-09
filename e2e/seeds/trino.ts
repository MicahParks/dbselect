import { customers, e2eTables } from "./shared";

/**
 * trino runs one statement on the server a trino:// URL names, over Trino's own HTTP protocol: the statement is
 * posted, and its next page fetched until there is none.
 */
async function trino(url: URL, statement: string) {
  const headers = {
    "X-Trino-User": decodeURIComponent(url.username),
    "X-Trino-Catalog": url.pathname.split("/")[1] ?? "",
  };
  let response = await fetch(`http://${url.host}/v1/statement`, {
    method: "POST",
    headers,
    body: statement,
  });
  for (;;) {
    if (!response.ok) {
      throw new Error(`${statement}: ${response.status} ${await response.text()}`);
    }
    const page = (await response.json()) as { nextUri?: string; error?: { message: string } };
    if (page.error) {
      throw new Error(`${statement}: ${page.error.message}`);
    }
    if (!page.nextUri) {
      return;
    }
    response = await fetch(page.nextUri, { headers });
  }
}

/** quoted is a value as a string literal of Trino's SQL, or NULL. */
function quoted(value: string | null): string {
  return value === null ? "NULL" : `'${value.replaceAll("'", "''")}'`;
}

/**
 * seedTrino makes the tables Trino's specs browse and reshape in a schema of the Hive catalog. Trino has no keys
 * to edit by and imports nothing, so it has no tables for those: its spec sees Import disabled on the customers.
 */
export async function seedTrino(raw: string) {
  const url = new URL(raw);
  const schema = url.pathname.split("/")[2] ?? "e2e";
  // A restarted server's Hive catalog, in a tmpfs, has no schema, and DROP TABLE IF EXISTS refuses one that is not.
  await trino(url, `CREATE SCHEMA IF NOT EXISTS ${schema}`);
  for (const table of e2eTables) {
    await trino(url, `DROP TABLE IF EXISTS ${schema}.${table}`);
  }
  await trino(
    url,
    `CREATE TABLE ${schema}.e2e_customers (id integer, name varchar, email varchar, note varchar, active boolean)`,
  );
  const rows = customers.map(
    (c, i) =>
      `(${i + 1}, ${quoted(c.name)}, ${quoted(c.email)}, ${quoted(c.note)}, ${String(c.active)})`,
  );
  await trino(url, `INSERT INTO ${schema}.e2e_customers VALUES ${rows.join(", ")}`);
  await trino(
    url,
    `CREATE TABLE ${schema}.e2e_shaped (id integer, label varchar, qty integer, legacy varchar)`,
  );
}
