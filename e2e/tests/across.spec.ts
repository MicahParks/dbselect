import { randomBytes } from "node:crypto";
import { mkdirSync, writeFileSync } from "node:fs";

import { expect, type Locator, type Page, test } from "@playwright/test";

import { savedConnectionName, savedSQLiteName } from "../playwright.config";
import {
  connectionMenu,
  connectionSwitch,
  connectSaved,
  expectAccessible,
  openDialog,
  openFiles,
  postgres,
  sidebarView,
  toast,
  typeSql,
} from "./helpers";

// The schema is this file's own, however many runs share the server.
const schema = `e2e_across_${randomBytes(3).toString("hex")}`;
const LARGE = 1_100_000;

test.beforeAll(async () => {
  await postgres(
    `CREATE SCHEMA ${schema}`,
    `CREATE TABLE ${schema}.orders (id int PRIMARY KEY, customer_id int NOT NULL, total numeric NOT NULL)`,
    `INSERT INTO ${schema}.orders SELECT i, (i % 5) + 1, i * 10 FROM generate_series(1, 40) i`,
    `CREATE TABLE ${schema}.events (id int, label text)`,
    `INSERT INTO ${schema}.events SELECT i, 'e' || (i % 7) FROM generate_series(1, ${LARGE}) i`,
    `ANALYZE ${schema}.events`,
    // Each row of the view takes a fifth of a second, so a read of it lasts until it is stopped.
    `CREATE VIEW ${schema}.slow AS SELECT i AS id, pg_sleep(0.2)::text AS nap FROM generate_series(1, 600) i`,
  );
});

test.afterAll(async () => {
  await postgres(`DROP SCHEMA IF EXISTS ${schema} CASCADE`);
});

const plain = "e2e_plain";
const sqlite = "e2e_sqlite";
const toolbar = (page: Page) => page.getByRole("toolbar", { name: "Query" });
const result = (page: Page) => page.getByRole("toolbar", { name: "Result" });
const sources = (page: Page) => page.getByRole("navigation", { name: "Connections" });
const saved = (page: Page) => page.getByRole("navigation", { name: "Queries", exact: true });
const plan = (page: Page) => page.getByRole("region", { name: "Plan" });
const reads = (page: Page) =>
  plan(page).getByRole("list", { name: "What each connection is asked" });
// A read lists under it what stays on this machine, so the steps are the list's own items.
const steps = (list: Locator) => list.locator(":scope > li");
const editor = (page: Page) =>
  page.locator(".query-pane").getByRole("textbox", { name: /editor$/ });

/** across opens both saved connections and then the query across them. */
async function across(page: Page) {
  await connectSaved(page, savedConnectionName);
  await connectSaved(page, savedSQLiteName);
  await connectionMenu(page, "Query across connections");
  await expect(connectionSwitch(page)).toContainText("Across connections");
}

async function run(page: Page, sql: string) {
  await typeSql(page, page, sql);
  await page.keyboard.press("ControlOrMeta+Enter");
}

test("joins PostgreSQL, a SQLite file, and a CSV by their names, with what each is asked before and after", async ({
  page,
}, testInfo) => {
  const folder = testInfo.outputPath("files");
  mkdirSync(folder, { recursive: true });
  writeFileSync(`${folder}/refunds.csv`, "order_id,amount\n1,5\n2,7\n11,9\n");
  await connectSaved(page, savedConnectionName);
  await connectSaved(page, savedSQLiteName);
  await openFiles(page, [`${folder}/refunds.csv`]);
  await expect(page.getByRole("treeitem", { name: "refunds" })).toBeVisible();
  await connectionMenu(page, "Query across connections");
  await expect(connectionSwitch(page)).toContainText("Across connections");

  // Before anything is written the results teach, with a statement over these connections.
  await expect(
    page.getByRole("heading", { name: "One statement, several connections" }),
  ).toBeVisible();
  await expect(plan(page)).toContainText("What each connection is asked shows here as you write.");
  await expectAccessible(page, "the empty query across connections");

  // Each open connection stands under its name in SQL, and a table picked there is written with it.
  await expect(sources(page).getByRole("treeitem", { name: new RegExp(plain) })).toBeVisible();
  await expect(sources(page).getByRole("treeitem", { name: new RegExp(sqlite) })).toBeVisible();
  await page.getByRole("searchbox", { name: "Filter tables" }).fill("refunds");
  await sources(page).getByRole("treeitem", { name: "refunds", exact: true }).click();
  await expect(editor(page)).toContainText(/\.refunds$/);
  const files = (await editor(page).innerText()).trim();
  await page.getByRole("searchbox", { name: "Filter tables" }).fill(schema);
  await expect(sources(page).getByRole("treeitem", { name: `${schema}.orders` })).toBeVisible();

  await typeSql(
    page,
    page,
    `SELECT c.name, o.total, r.amount
FROM ${sqlite}.e2e_customers c
JOIN ${plain}.${schema}.orders o ON o.customer_id = c.id
JOIN ${files} r ON r.order_id = o.id
WHERE o.id < 20
ORDER BY o.id`,
  );
  await expect(plan(page)).toContainText("3 tables of 3 connections");
  await expect(steps(reads(page))).toHaveCount(4);
  await expect(reads(page)).toContainText(`${plain}.${schema}.orders`);
  await expect(reads(page).getByLabel(`Sent to ${savedConnectionName}`)).toContainText(
    `FROM "${schema}"."orders"`,
  );
  await expect(reads(page)).toContainText("no statement is sent");
  await expect(reads(page)).toContainText("dbSelect joins the rows on this machine.");
  await expectAccessible(page, "the plan of a query across connections");

  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(result(page)).toContainText("3 rows");
  await expect(page.getByRole("gridcell", { name: "customer_003" })).toBeVisible();
  await result(page)
    .getByRole("button", { name: /3 connections/ })
    .click();
  const sent = page.locator(`wa-drawer[open][label="What each connection was sent"]`);
  await expect(
    steps(sent.getByRole("list", { name: "What each connection is asked" })),
  ).toHaveCount(4);
  await expect(sent).toContainText("3 connections");
  await expect(sent.getByLabel(`Sent to ${savedSQLiteName}`)).toContainText("e2e_customers");
  await expectAccessible(page, "what each connection was sent");
  await page.keyboard.press("Escape");
  await expect(sent).toHaveCount(0);

  // The plan folds to one line, and stays folded.
  await plan(page).getByRole("button", { name: "Plan" }).click();
  await expect(reads(page)).toHaveCount(0);
  await expect(plan(page)).toContainText("3 tables of 3 connections");
  await plan(page).getByRole("button", { name: "Plan" }).click();
  await expect(reads(page)).toBeVisible();

  await page.emulateMedia({ colorScheme: "dark" });
  await expectAccessible(page, "a query across connections in the dark scheme");
  await page.setViewportSize({ width: 390, height: 780 });
  await expect(reads(page)).toBeVisible();
  await expectAccessible(page, "a query across connections on a phone, dark");
  await page.emulateMedia({ colorScheme: "light" });
  await expectAccessible(page, "a query across connections on a phone");
  await page.getByRole("button", { name: "Sidebar" }).click();
  await expect(sources(page)).toBeVisible();
  await expectAccessible(page, "the connections of a query across them on a phone");
});

test("asks before a large table is read, and runs it once told to", async ({ page }) => {
  await across(page);
  const sql = `SELECT count(*) AS n
FROM ${sqlite}.e2e_customers c
JOIN ${plain}.${schema}.events e ON lower(e.label) = lower(c.name)
WHERE c.id < 3`;
  await typeSql(page, page, sql);
  await expect(plan(page)).toContainText("asks first");
  await expect(plan(page).getByRole("note")).toContainText(
    new RegExp(
      `About \\d\\.\\d million rows of ${plain}\\.${schema}\\.events are read and held in memory\\.`,
    ),
  );
  await expect(reads(page)).toContainText("in memory");

  await page.keyboard.press("ControlOrMeta+Enter");
  const question = openDialog(page, "Read a large table?");
  await expect(question).toContainText(`${plain}.${schema}.events`);
  await expect(question).toContainText(/about \d\.\d million rows/);
  await expect(question).toContainText("Nothing has run yet.");
  await expect(question).toContainText("To read fewer, add a condition on");
  await expectAccessible(page, "the question before a large read");
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(question).toHaveCount(0);
  await expect(
    page.getByRole("heading", { name: "One statement, several connections" }),
  ).toBeVisible();

  await page.keyboard.press("ControlOrMeta+Enter");
  await openDialog(page, "Read a large table?").getByRole("button", { name: "Run anyway" }).click();
  await expect(result(page)).toContainText("1 row", { timeout: 60_000 });
  await expect(page.getByRole("gridcell", { name: "0", exact: true })).toBeVisible();
});

test("Cancel stops the read on every connection", async ({ page }) => {
  await across(page);
  await run(
    page,
    `SELECT count(*) FROM ${plain}.${schema}.slow s JOIN ${sqlite}.e2e_customers c ON c.id = s.id`,
  );
  const asked = () =>
    postgres(
      `SELECT count(*)::int AS n FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%"${schema}"."slow"%' AND pid <> pg_backend_pid()`,
    );
  await expect.poll(async () => (await asked())[0]!.n).toBe(1);
  await expect(page.getByRole("list", { name: "What each connection is asked" })).toContainText(
    `${plain}.${schema}.slow`,
  );
  await toolbar(page).getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByRole("heading", { name: "Cancelled" })).toBeVisible();
  await expect.poll(async () => (await asked())[0]!.n).toBe(0);
});

test("a saved query across connections is offered there and on no connection of its own", async ({
  page,
}) => {
  const name = `across ${randomBytes(3).toString("hex")}`;
  await across(page);
  await typeSql(page, page, `SELECT count(*) FROM ${sqlite}.e2e_customers`);
  await page.keyboard.press("ControlOrMeta+s");
  const dialog = openDialog(page, "Save query");
  await expect(dialog).toContainText("Offered wherever a query across connections is written.");
  await dialog.getByRole("textbox", { name: "Name" }).fill(name);
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, `Saved ${name}`)).toBeVisible();
  try {
    await sidebarView(page, "Saved");
    await expect(saved(page).getByRole("link", { name, exact: true })).toBeVisible();
    await connectionSwitch(page).click();
    await page.getByRole("menuitemcheckbox", { name: savedSQLiteName }).click();
    await expect(connectionSwitch(page)).toContainText(savedSQLiteName);
    await sidebarView(page, "Saved");
    const panel = page.getByRole("tabpanel", { name: "Saved" });
    await expect(panel).toBeVisible();
    await expect(panel.getByRole("link", { name })).toHaveCount(0);
  } finally {
    const listed = await page.request.post("/dbselect.v1.SavedQueryService/ListSavedQueries", {
      data: {},
    });
    const { savedQueries = [] } = (await listed.json()) as {
      savedQueries?: { id: string; name: string }[];
    };
    for (const { id } of savedQueries.filter((q) => q.name === name)) {
      await page.request.post("/dbselect.v1.SavedQueryService/DeleteSavedQuery", { data: { id } });
    }
  }
});

test("a saved connection that is not open opens from the plan, and a connection's own tab points here", async ({
  page,
}) => {
  await connectSaved(page, savedConnectionName);

  // A statement of this connection's tab that names another connection is shown where both are read.
  await connectSaved(page, savedSQLiteName);
  await connectionSwitch(page).click();
  await page.getByRole("menuitemcheckbox", { name: savedConnectionName }).click();
  await expect(connectionSwitch(page)).toContainText(savedConnectionName);
  // Completion opens after a name, over the note: the statement ends where nothing is offered.
  const sql = `SELECT count(*) AS n FROM ${sqlite}.e2e_customers c JOIN ${plain}.${schema}.orders o ON o.customer_id = c.id;`;
  await typeSql(page, page, sql);
  const hint = page.getByRole("note").filter({ hasText: "another open connection" });
  await expect(hint).toContainText(sqlite);
  await hint.getByRole("button", { name: "Query across connections" }).click();
  await expect(connectionSwitch(page)).toContainText("Across connections");
  await expect(editor(page)).toContainText(`${sqlite}.e2e_customers`);
  await expect(plan(page)).toContainText("2 tables of 2 connections");

  // Once the file is closed the plan says so, and opens it again.
  await connectionSwitch(page).click();
  await page.getByRole("menuitemcheckbox", { name: savedSQLiteName }).click();
  await expect(connectionSwitch(page)).toContainText(savedSQLiteName);
  await connectionMenu(page, "Disconnect");
  await page.goto("/connect");
  await page.getByRole("button", { name: "Query across connections" }).click();
  await expect(connectionSwitch(page)).toContainText("Across connections");
  await expect(
    sources(page).getByRole("button", { name: `Open ${savedSQLiteName}` }),
  ).toBeVisible();
  await typeSql(page, page, sql);
  await expect(plan(page)).toContainText(`${savedSQLiteName} is not open`);
  await page.keyboard.press("ControlOrMeta+Enter");
  const refusal = page.getByRole("alert").filter({ hasText: "Nothing ran" });
  await expect(refusal).toContainText(savedSQLiteName);
  await refusal.getByRole("button", { name: `Open ${savedSQLiteName}` }).click();
  await expect(result(page)).toContainText("1 row");
  await expect(page.getByRole("gridcell", { name: "40", exact: true })).toBeVisible();
  await expect(plan(page)).toContainText("2 tables of 2 connections");
});
