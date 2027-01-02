import { expect, test, type Page } from "@playwright/test";

import { databaseURL } from "../playwright.config";
import {
  committed,
  connect,
  connectOnce,
  connectionSwitch,
  openDialog,
  openSchema,
  openTable,
  pendingBar,
  postgres,
  postgresIn,
  runQuery,
} from "./helpers";

// A change reaches the row and the database it was made on, whatever has moved since. Each test has a schema of its
// own, in the database of the compose PostgreSQL and where one names it in the server's own, postgres.

const refresh = (page: Page) => page.getByRole("button", { name: "Refresh rows" }).click();
const rowOf = (page: Page, text: string) => page.getByRole("row").filter({ hasText: text });

/** reload reads the rows again under a drawer, which covers the toolbar: Refresh is in the palette too. */
const reload = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>("wa-data-grid")]
      .filter((grid) => grid.offsetParent)
      .forEach((grid) => (grid as HTMLElement & { reload: () => void }).reload()),
  );

/** statements are what a commit of the pending changes runs. */
async function statements(page: Page) {
  await pendingBar(page).getByRole("button", { name: "SQL", exact: true }).click();
  return pendingBar(page).locator(".changes-sql");
}

test("a row is changed by its own key after its table's columns have moved", async ({ page }) => {
  const schema = "e2e_moved";
  await postgres(
    `DROP SCHEMA IF EXISTS ${schema} CASCADE; CREATE SCHEMA ${schema}`,
    `CREATE TABLE ${schema}.tickets (old_ref int, id int PRIMARY KEY, assignee int, title text)`,
    `INSERT INTO ${schema}.tickets VALUES (901, 1, 2, 'Refund Ann'), (902, 2, 3, 'Ship Bob'), (903, 3, 1, 'Call Cy')`,
  );
  await connect(page);
  await openTable(page, schema, "tickets");
  await expect(page.getByText("Refund Ann")).toBeVisible();
  await postgres(`ALTER TABLE ${schema}.tickets DROP COLUMN old_ref`);
  await refresh(page);
  await expect(page.getByRole("columnheader", { name: "old_ref" })).toHaveCount(0);

  await page.getByText("Refund Ann").click({ button: "right" });
  await page.getByRole("menuitem", { name: "Delete row" }).click();
  await expect(await statements(page)).toHaveText(
    `DELETE FROM "${schema}"."tickets" WHERE "id" = 1;`,
  );
  await pendingBar(page).getByRole("button", { name: "Commit", exact: true }).click();
  await expect(committed(page, 1)).toBeVisible();
  expect(await postgres(`SELECT title FROM ${schema}.tickets ORDER BY id`)).toEqual([
    { title: "Ship Bob" },
    { title: "Call Cy" },
  ]);

  // The key itself moves: what was staged by the old one is kept, and never committed.
  await page.getByText("Ship Bob").click({ button: "right" });
  await page.getByRole("menuitem", { name: "Delete row" }).click();
  await postgres(
    `ALTER TABLE ${schema}.tickets DROP CONSTRAINT tickets_pkey, ADD PRIMARY KEY (assignee)`,
  );
  await pendingBar(page).getByRole("button", { name: "Commit", exact: true }).click();
  await expect(
    pendingBar(page)
      .getByRole("alert")
      .getByText(/by id, and the table's key is now assignee/),
  ).toBeVisible();
  await expect(
    pendingBar(page).getByRole("button", { name: "Commit", exact: true }),
  ).toBeDisabled();
  expect(await postgres(`SELECT count(*)::int AS n FROM ${schema}.tickets`)).toEqual([{ n: 2 }]);
  await postgres(`DROP SCHEMA ${schema} CASCADE`);
});

test("a tick and an open value stay with their row when the rows move", async ({ page }) => {
  const schema = "e2e_ticks";
  await postgres(
    `DROP SCHEMA IF EXISTS ${schema} CASCADE; CREATE SCHEMA ${schema}`,
    `CREATE TABLE ${schema}.staff (id int PRIMARY KEY, name text)`,
    `INSERT INTO ${schema}.staff SELECT i, 'name' || i FROM generate_series(1, 9) i`,
  );
  await connect(page);
  await openTable(page, schema, "staff");
  await rowOf(page, "name3").locator("wa-checkbox").click();
  await page.getByText("name5", { exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "Edit value…" }).click();
  const drawer = page.locator("wa-drawer.cell-viewer");
  await drawer.getByRole("textbox").fill("RENAMED FIVE");

  await postgres(`DELETE FROM ${schema}.staff WHERE id = 1`);
  await reload(page);
  await expect(page.getByText("name1", { exact: true })).toHaveCount(0);
  await drawer.getByRole("button", { name: "Save" }).click();
  await expect(rowOf(page, "name3")).toHaveAttribute("aria-selected", "true");
  await page.getByRole("button", { name: "Delete 1", exact: true }).click();
  const sql = await statements(page);
  await expect(sql).toContainText(`DELETE FROM "${schema}"."staff" WHERE "id" = 3;`);
  await expect(sql).toContainText(`SET "name" = 'RENAMED FIVE' WHERE "id" = 5;`);
  await postgres(`DROP SCHEMA ${schema} CASCADE`);
});

test("what is typed for a new row stays as the table's columns are read again", async ({
  page,
}) => {
  const schema = "e2e_typed";
  await postgres(
    `DROP SCHEMA IF EXISTS ${schema} CASCADE; CREATE SCHEMA ${schema}`,
    `CREATE TABLE ${schema}.staff (id int PRIMARY KEY, name text, team text DEFAULT 'none')`,
    `INSERT INTO ${schema}.staff VALUES (1, 'Ann')`,
  );
  await connect(page);
  await openTable(page, schema, "staff");
  await expect(page.getByText("Ann", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Insert", exact: true }).click();
  const insert = page.locator("wa-drawer").filter({ hasText: `Insert into ${schema}.staff` });
  await insert.getByRole("textbox", { name: "id value" }).fill("2");
  await insert.getByRole("textbox", { name: "name value" }).fill("Typed");

  await postgres(`ALTER TABLE ${schema}.staff ADD COLUMN note text DEFAULT 'noted'`);
  await reload(page);
  await expect(insert.getByRole("textbox", { name: "note value" })).toBeVisible();
  await expect(insert.getByRole("textbox", { name: "name value" })).toHaveValue("Typed");
  await insert.getByRole("button", { name: "Insert row" }).click();
  await expect(await statements(page)).toContainText(
    `INSERT INTO "${schema}"."staff" ("id", "name") VALUES (2, 'Typed');`,
  );
  await postgres(`DROP SCHEMA ${schema} CASCADE`);
});

/** connectTo opens a database of the compose PostgreSQL by its name. */
async function connectTo(page: Page, database: string) {
  const url = new URL(databaseURL);
  url.pathname = `/${database}`;
  await page.goto("/connect/new");
  await page.getByRole("tab", { name: "URL" }).click();
  await page.getByLabel("Connection URL").fill(url.href);
  await connectOnce(page);
}

test("a question about a write goes with the connection it was asked on", async ({ page }) => {
  await connectTo(page, "postgres");
  await connect(page, { confirmWrites: true });
  await runQuery(page, "CREATE TABLE public.e2e_asked_elsewhere (id int)");
  const asked = openDialog(page, "Run 1 statement that may write");
  await expect(asked.getByText("e2e_asked_elsewhere")).toBeVisible();
  await page.keyboard.press("ControlOrMeta+k");
  await page.keyboard.type("postgres @ localhost");
  await page.keyboard.press("Enter");
  await expect(connectionSwitch(page)).toContainText("postgres");
  await expect(asked).toHaveCount(0);
});

test("what a routine returned is shown on its own connection alone", async ({ page }) => {
  const schema = "e2e_twice";
  const made = (answer: string) => [
    `DROP SCHEMA IF EXISTS ${schema} CASCADE; CREATE SCHEMA ${schema}`,
    `CREATE FUNCTION ${schema}.answer() RETURNS text LANGUAGE sql AS $$ SELECT '${answer}' $$`,
  ];
  await postgres(...made("from here"));
  await postgresIn("postgres", ...made("from there"));
  const open = async () => {
    const item = (await openSchema(page, schema)).locator("wa-tree-item[data-routine]");
    await expect(async () => {
      if (!(await item.isVisible())) {
        await (await openSchema(page, schema)).getByText("Functions", { exact: true }).click();
      }
      await item.click({ timeout: 2_000 });
      await page.waitForURL(new RegExp(`/r/${schema}/`), { timeout: 2_000 });
    }).toPass();
  };
  await connect(page);
  await open();
  await page.getByRole("toolbar", { name: "Routine" }).getByRole("button", { name: "Run" }).click();
  const returned = page.locator(".routine-output-value");
  await expect(returned).toHaveText("from here");
  await connectTo(page, "postgres");
  await open();
  await expect(page.locator(".routine-pane .cm-content")).toContainText("from there");
  await expect(returned).toHaveCount(0);
  for (const database of ["postgres", new URL(databaseURL).pathname.slice(1)]) {
    await postgresIn(database, `DROP SCHEMA ${schema} CASCADE`);
  }
});
