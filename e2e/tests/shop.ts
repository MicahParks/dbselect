import { randomBytes } from "node:crypto";

import { postgres } from "./helpers";

/**
 * withShop makes a schema of a test's own in the compose PostgreSQL, S in the statements given: orders, what the
 * database records using it, two views one over the other, and a routine that only its source says uses it.
 */
export async function withShop(more: string, body: (schema: string) => Promise<void>) {
  const schema = `dep_${randomBytes(4).toString("hex")}`;
  const statements = `
    CREATE SCHEMA S;
    CREATE TABLE S.orders (
      id integer PRIMARY KEY,
      placed_on date NOT NULL,
      status text NOT NULL,
      total numeric(10,2) NOT NULL CHECK (total >= 0),
      memo text
    );
    CREATE INDEX orders_status ON S.orders (status);
    CREATE TABLE S.invoices (id integer PRIMARY KEY, order_id integer NOT NULL REFERENCES S.orders (id));
    CREATE VIEW S.order_totals AS
      SELECT placed_on, sum(total) AS total FROM S.orders GROUP BY placed_on;
    CREATE VIEW S.monthly_report AS
      SELECT date_trunc('month', placed_on) AS month, sum(total) AS total FROM S.order_totals GROUP BY 1;
    CREATE FUNCTION S.report_memos() RETURNS text LANGUAGE plpgsql AS $$
      BEGIN RETURN (SELECT string_agg(memo, ', ') FROM S.orders); END $$;
    ${more}`;
  await postgres(statements.replaceAll(/\bS\b/g, schema));
  try {
    await body(schema);
  } finally {
    await postgres(`DROP SCHEMA IF EXISTS ${schema} CASCADE`);
  }
}
