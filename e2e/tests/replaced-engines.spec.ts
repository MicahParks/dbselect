import { expect, type Page, test } from "@playwright/test";
import { createConnection, type RowDataPacket } from "mysql2/promise";

import { mariadbURL, mysqlURL, savedMariaDBName, savedMySQLName } from "../playwright.config";
import { connectSaved, openTable, structureBar, toast, typeSql } from "./helpers";

/** asRoot runs statements as the server's root, and answers the last one's rows. */
async function asRoot(at: string, ...statements: string[]) {
  const url = new URL(at);
  const connection = await createConnection({
    host: url.hostname,
    port: Number(url.port),
    user: "root",
    password: "dbselect",
    database: url.pathname.slice(1),
    // MySQL's own certificate, which nobody signed: without TLS the driver does not send root's password.
    ...(url.protocol === "mysql:" && { ssl: { rejectUnauthorized: false } }),
  });
  try {
    let rows: RowDataPacket[] = [];
    for (const sql of statements) {
      const [answer] = await connection.query(sql);
      rows = Array.isArray(answer) ? (answer as RowDataPacket[]) : [];
    }
    return rows;
  } finally {
    await connection.end();
  }
}

const servers = {
  MySQL: { url: mysqlURL, saved: savedMySQLName },
  MariaDB: { url: mariadbURL, saved: savedMariaDBName },
};

/** structure opens a relation's Structure tab. */
async function structure(page: Page, saved: string, name: string) {
  await connectSaved(page, saved);
  await openTable(page, "dbselect", name);
  await page.getByRole("tab", { name: "Structure" }).click();
  const bar = structureBar(page);
  return { bar, apply: () => bar.getByRole("button", { name: "Apply", exact: true }).click() };
}

for (const [engine, { url, saved }] of Object.entries(servers)) {
  const table = `e2e_kept_${process.pid}_${engine.toLowerCase()}`;
  const view = `${table}_v`;
  const made = [
    `DROP VIEW IF EXISTS ${view}`,
    `DROP TABLE IF EXISTS ${table}`,
    `CREATE TABLE ${table} (id INT PRIMARY KEY, qty INT, CONSTRAINT ${table}_qty CHECK (qty > 0))`,
    `CREATE DEFINER = 'dbselect'@'%' TRIGGER ${table}_trg BEFORE INSERT ON ${table} FOR EACH ROW SET NEW.qty = NEW.qty + 1`,
    `CREATE VIEW ${view} AS SELECT id FROM ${table}`,
  ];

  test(`${engine} keeps the old trigger and the old check when it refuses the new ones`, async ({
    page,
  }) => {
    await asRoot(url, ...made);
    try {
      const { bar, apply } = await structure(page, saved, table);
      const drawer = page.locator("wa-drawer[open]");
      const dialog = page.locator("wa-dialog[open]");
      const body = async () =>
        (
          await asRoot(
            url,
            `SELECT ACTION_STATEMENT AS body FROM information_schema.TRIGGERS WHERE TRIGGER_NAME = '${table}_trg'`,
          )
        ).map((row) => String(row["body"]));
      const edit = async (text: string) => {
        await page.getByRole("button", { name: `Edit trigger ${table}_trg` }).click();
        await expect(drawer.locator(".cm-content")).toContainText("SET NEW.qty");
        await typeSql(page, drawer, text);
        await drawer.getByRole("button", { name: "Save trigger" }).click();
        await expect(drawer).not.toBeVisible();
      };

      const start = `CREATE TRIGGER ${table}_trg BEFORE INSERT ON ${table} FOR EACH ROW SET NEW.`;
      await edit(`${start}gone = 1`);
      await apply();
      await expect(bar.getByRole("alert")).toContainText("Unknown column 'gone'");
      expect(await body()).toEqual(["SET NEW.qty = NEW.qty + 1"]);
      await bar.getByRole("button", { name: "Discard" }).click();
      await dialog.getByRole("button", { name: "Discard" }).click();
      await expect(bar).not.toBeVisible();

      await edit(`${start}qty = 7`);
      await apply();
      await expect(toast(page, "Applied 1 structure change")).toBeVisible();
      expect(await body()).toEqual(["SET NEW.qty = 7"]);

      await page.getByRole("button", { name: `Drop constraint ${table}_qty` }).click();
      await page.getByRole("button", { name: "Add key" }).click();
      await dialog.locator(".kind-tile-name").getByText("Check", { exact: true }).click();
      await dialog.getByRole("textbox", { name: "Condition" }).fill("gone > 1");
      await dialog.getByRole("textbox", { name: "Name" }).fill(`${table}_qty`);
      await dialog.getByRole("button", { name: /^Add/ }).click();
      await apply();
      await dialog.getByRole("button", { name: "Apply" }).click();
      await expect(bar.getByRole("alert")).toContainText("gone");
      const checks = await asRoot(
        url,
        `SELECT CHECK_CLAUSE AS clause FROM information_schema.CHECK_CONSTRAINTS WHERE CONSTRAINT_NAME = '${table}_qty'`,
      );
      expect(checks.map((row) => String(row["clause"]))).toEqual([
        expect.stringContaining("`qty` > 0"),
      ]);
    } finally {
      await asRoot(url, ...made.slice(0, 2));
    }
  });

  test(`${engine} says whose rights a view takes before its query is replaced`, async ({
    page,
  }) => {
    await asRoot(url, ...made);
    try {
      const { bar } = await structure(page, saved, view);
      await page.getByRole("button", { name: "Edit query" }).click();
      const drawer = page.locator("wa-drawer[open]");
      await typeSql(page, drawer, `SELECT id FROM ${table} WHERE id > 1`);
      await drawer.getByRole("button", { name: "Save query" }).click();
      await expect(drawer).not.toBeVisible();
      await expect(bar).toContainText(
        `The view ${view} is of root@%, a login that this one may not name: it will be of dbselect@%`,
      );
    } finally {
      await asRoot(url, ...made.slice(0, 2));
    }
  });
}
