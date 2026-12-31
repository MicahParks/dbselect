import { rmSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";

import { expect, test } from "@playwright/test";

import {
  chooseEngine,
  connect,
  connectionMenu,
  connectOnce,
  openDialog,
  openSchema,
  pick,
  postgres,
  toast,
  withSchemas,
} from "./helpers";

test("SQLite's tables are converted to PostgreSQL once confirmed, a value too long decided, every row proved, and what was made dropped again", async ({
  page,
}, testInfo) => {
  const file = testInfo.outputPath("shop.db");
  rmSync(file, { force: true });
  const db = new DatabaseSync(file);
  db.exec(`
    CREATE TABLE authors (id INTEGER PRIMARY KEY AUTOINCREMENT, name VARCHAR(8) NOT NULL);
    CREATE TABLE books (
      id INTEGER PRIMARY KEY,
      author_id INTEGER NOT NULL REFERENCES authors (id),
      title TEXT NOT NULL,
      price NUMERIC(8,2)
    );
    INSERT INTO authors (name) VALUES ('Ada'), ('Grace'), ('Margaret Hamilton');
    INSERT INTO books VALUES (1, 1, 'Notes', 12.5), (2, 2, 'Compilers', 30), (3, 3, 'Apollo', NULL);`);
  db.close();
  await withSchemas("", async (_, target) => {
    await page.goto("/connect/new");
    await chooseEngine(page, "SQLite");
    await page.getByRole("textbox", { name: "Database file" }).fill(file);
    await connectOnce(page);
    await connect(page, { confirmWrites: true });
    await connectionMenu(page, "Convert a database…");
    await page.waitForURL(/\/convert/);
    await pick(page, "Source connection", /shop\.db/);
    await pick(page, "Target schema", target);
    await pick(page, "Source schema", "main");

    const tables = page.getByRole("list", { name: "Tables to convert" });
    await expect(tables.getByRole("checkbox", { name: /^Convert / })).toHaveCount(2);
    const bar = page.getByRole("region", { name: "What is converted" });
    await expect(bar).toContainText("2 tables to convert");

    // Nothing is written until the values are read, and what they say is decided.
    await bar.getByRole("button", { name: "Check the values" }).click();
    await bar.getByRole("button", { name: "1 to decide" }).click();
    const plan = page.getByRole("group", { name: "Plan of authors" });
    await expect(plan).toContainText("the longest is 17 characters");
    await expect(bar.getByRole("button", { name: "Convert 2 tables" })).toBeDisabled();
    await page.getByRole("combobox", { name: /^What becomes of them/ }).click();
    await page.getByRole("option", { name: "Cut them to fit", exact: true }).click();
    const made = () => postgres(`SELECT to_regclass('${target}.authors')::text AS made`);
    await bar.getByRole("button", { name: "Convert 2 tables" }).click();
    const ask = openDialog(page, `Convert 2 tables into dbselect @ localhost.${target}`);
    await expect(ask).toContainText("CREATE TABLE");
    await ask.getByRole("button", { name: "Cancel" }).click();
    await expect(ask).toHaveCount(0);
    expect(await made()).toEqual([{ made: null }]);

    await bar.getByRole("button", { name: "Convert 2 tables" }).click();
    await ask.getByRole("button", { name: "Convert" }).click();
    await expect(page.getByRole("heading", { name: "Every row arrived" })).toBeVisible();
    await expect(page.getByRole("table", { name: "What was converted" })).toContainText("equal");

    // The foreign key and the identity came along, and the next author is numbered past those copied.
    expect(
      await postgres(
        `INSERT INTO ${target}.authors (name) VALUES ('Lin')`,
        `SELECT a.id::int, a.name, b.title FROM ${target}.authors a LEFT JOIN ${target}.books b ON b.author_id = a.id ORDER BY a.id`,
      ),
    ).toEqual([
      { id: 1, name: "Ada", title: "Notes" },
      { id: 2, name: "Grace", title: "Compilers" },
      { id: 3, name: "Margaret", title: "Apollo" },
      { id: 4, name: "Lin", title: null },
    ]);
    // The schema was empty as the page drew it, and its branch opens all the same.
    const branch = await openSchema(page, target);
    await expect(branch.getByText("authors", { exact: true })).toBeVisible();

    await page.getByRole("button", { name: /^More/ }).click();
    await page.getByRole("menuitem", { name: "Drop the tables this made…" }).click();
    const drop = openDialog(page, `Drop 2 tables from dbselect @ localhost.${target}`);
    await drop.getByRole("button", { name: "Drop 2 tables" }).click();
    await expect(toast(page, "Dropped 2 tables from ")).toBeVisible();
    expect(await made()).toEqual([{ made: null }]);
  });
});
