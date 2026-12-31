import { existsSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

import { expect, type Page, test } from "@playwright/test";

import { savedSQLiteName } from "../playwright.config";
import { configFile } from "./config";
import { connectSaved, expectAccessible, runQuery, sidebarView, toast, typeSql } from "./helpers";

/** call calls a procedure of the managed server, and answers what it returned. */
async function call(page: Page, procedure: string, data: object = {}) {
  const response = await page.request.post(`/dbselect.v1.${procedure}`, { data });
  expect(response.ok(), `${procedure}: ${await response.text()}`).toBe(true);
  return response.json();
}

/** forgetWork leaves the server with no folder and nothing saved, for a rerun and for the specs after this one. */
async function forgetWork(page: Page) {
  await call(page, "FolderService/SetFolder");
  await call(page, "FolderService/SetConnectionKind", { connection: savedSQLiteName });
  const { savedQueries = [] } = await call(page, "SavedQueryService/ListSavedQueries");
  for (const { id } of savedQueries) await call(page, "SavedQueryService/DeleteSavedQuery", { id });
  const { dashboards = [] } = await call(page, "DashboardService/ListDashboards");
  for (const { id } of dashboards) await call(page, "DashboardService/DeleteDashboard", { id });
  const { charts = [] } = await call(page, "ChartService/ListCharts");
  for (const { id } of charts) await call(page, "ChartService/DeleteChart", { id });
}

test.beforeEach(({ page }) => forgetWork(page));
test.afterEach(({ page }) => forgetWork(page));

const list = (page: Page, name: string) => page.getByRole("navigation", { name, exact: true });
const tabs = (page: Page) => page.getByRole("navigation", { name: "Open tabs" }).getByRole("link");
const saveButton = (page: Page) =>
  page.locator(".query-toolbar").getByRole("button", { name: "Save", exact: true });

/** ASKED is past the 5 seconds between a screen's own readings of the folder. */
const ASKED = { timeout: 12_000 };

/** readAgain reads the folder at once, as a screen does by itself within 5 seconds. */
async function readAgain(page: Page) {
  await page.getByRole("button", { name: "Read the folder again" }).click();
}

/** tabsKept waits until the browser keeps the open tabs, as it does a moment after they change, and answers the page. */
async function tabsKept(page: Page, title: string): Promise<string> {
  await expect
    .poll(() => page.evaluate(() => JSON.stringify(Object.values(localStorage))))
    .toContain(title);
  return page.url();
}

test("saved work is moved into a folder, follows its files, and is moved back", async ({
  page,
}) => {
  const root = test.info().outputPath("work");
  const file = (path: string) => join(root, path);
  const text = (path: string) => readFileSync(file(path), "utf8");
  await call(page, "SavedQueryService/CreateSavedQuery", {
    savedQuery: { name: "Scores: all", connection: savedSQLiteName, sql: "SELECT 1 AS one" },
  });
  await call(page, "SavedQueryService/CreateSavedQuery", {
    savedQuery: { name: "Now", sql: "SELECT 2 AS two" },
  });
  const { chart } = await call(page, "ChartService/CreateChart", {
    chart: {
      title: "Ones",
      connection: savedSQLiteName,
      sql: "SELECT 'a' AS x, 1 AS y",
      spec: { type: "CHART_TYPE_BAR", x: "x", y: ["y"] },
      saved: true,
    },
  });
  await call(page, "DashboardService/CreateDashboard", {
    dashboard: {
      title: "Board",
      connection: savedSQLiteName,
      tiles: [{ chartId: chart.id }],
      saved: true,
    },
  });
  await connectSaved(page, savedSQLiteName);
  await sidebarView(page, "Saved");
  await list(page, "Queries").getByRole("link", { name: "Scores: all" }).click();
  await expect(tabs(page)).toHaveText(["Query 1", "Scores: all"]);
  await expect(page).toHaveURL(/\/q\/s-/);
  const workspace = await tabsKept(page, "Scores: all");

  // A folder that is not there is made only when asked.
  await page.goto("/settings/folder");
  await expect(page.getByRole("heading", { name: "Folder", exact: true })).toBeVisible();
  await page.getByRole("textbox", { name: "Folder" }).fill(root);
  await page.getByRole("button", { name: "Apply the folder" }).click();
  await expect(page.getByText(`There is no folder at ${root}.`)).toBeVisible();
  expect(existsSync(root)).toBe(false);
  await page.getByRole("button", { name: "Create it" }).click();
  await expect(page.getByText("No query, chart, or dashboard is in it yet.")).toBeVisible();
  expect(configFile().savedFolder).toBe(root);

  // The files are shown before any is written, and the connection's own need a word in place of its name.
  const table = page.getByRole("table");
  await expect(table.getByRole("row")).toHaveCount(5);
  await expect(table.getByRole("row", { name: /Scores: all/ })).toContainText(
    "queries/scores-all.sql",
  );
  await expectAccessible(page, "the Folder settings with something to move");
  const move = page.getByRole("button", { name: "Move 4 into the folder" });
  await expect(move).toBeDisabled();
  await page
    .getByRole("textbox", { name: `Files of ${savedSQLiteName} are for the kind` })
    .fill("scores");
  await move.click();
  await expect(page.getByText("Moved 4 items.")).toBeVisible();
  expect(text("queries/scores-all.sql")).toBe(
    "-- dbselect: 1\n-- name: Scores: all\n-- engine: sqlite\n-- kind: scores\n\nSELECT 1 AS one\n",
  );
  expect(text("queries/now.sql")).toBe("-- dbselect: 1\n-- name: Now\n\nSELECT 2 AS two\n");
  expect(JSON.parse(text("dashboards/board.json"))).toMatchObject({
    dbselect: 1,
    title: "Board",
    kind: "scores",
    tiles: [{ chart: "ones" }],
  });
  expect(text("charts/ones.json")).not.toContain(savedSQLiteName);
  expect(configFile()).not.toHaveProperty("savedQueries.0");
  expect(configFile()).not.toHaveProperty("charts.0");

  // The tab it was open in follows it into the folder, and then follows the file.
  await page.goto(workspace);
  await expect(list(page, "Queries").getByRole("link")).toHaveText([/^Now/, /^Scores: all/]);
  await expect(tabs(page)).toHaveText(["Query 1", "Scores: all"]);
  const head = "-- dbselect: 1\n-- name: Scores\n-- owner: ana\n\n";
  writeFileSync(file("queries/scores-all.sql"), `${head}SELECT 10 AS ten\n`);
  await expect(page.locator(".cm-content")).toHaveText("SELECT 10 AS ten", ASKED);
  await expect(toast(page, "scores-all.sql changed on disk and was read again.")).toBeVisible();
  await expect(tabs(page)).toHaveText(["Query 1", "Scores"]);

  // Edited in both places, neither is lost: a save asks, and keeps what it does not know in the head.
  await typeSql(page, page, "SELECT 11 AS mine");
  await page.keyboard.press("Escape");
  writeFileSync(file("queries/scores-all.sql"), `${head}SELECT 12 AS theirs\n`);
  await readAgain(page);
  await expect(page.getByText("changed on disk while you were editing it")).toBeVisible();
  await expect(page.locator(".cm-content")).toHaveText("SELECT 11 AS mine");
  await saveButton(page).click();
  const overwrite = page.locator('wa-dialog[open][label="Overwrite scores-all.sql?"]');
  await overwrite.getByRole("button", { name: "Cancel" }).click();
  expect(text("queries/scores-all.sql")).toContain("SELECT 12 AS theirs");
  await page.getByRole("button", { name: "Keep mine" }).click();
  await saveButton(page).click();
  await expect.poll(() => text("queries/scores-all.sql")).toBe(`${head}SELECT 11 AS mine\n`);

  // Git's marks open as text, run nothing, and are saved only once they are gone.
  const conflict = `${head}<<<<<<< HEAD\nSELECT 1\n=======\nSELECT 2\n>>>>>>> main\n`;
  writeFileSync(file("queries/scores-all.sql"), conflict);
  await readAgain(page);
  await expect(page.getByText("This file has Git's conflict marks.")).toBeVisible();
  await expect(
    page.locator(".query-toolbar").getByRole("button", { name: "Run", exact: true }),
  ).toBeDisabled();
  await expect(list(page, "Queries").getByText("conflict")).toBeVisible();
  await typeSql(page, page, `${head}SELECT 3 AS three`);
  await page.keyboard.press("Escape");
  await saveButton(page).click();
  await expect.poll(() => text("queries/scores-all.sql")).toBe(`${head}SELECT 3 AS three\n`);
  await expect(page.locator(".cm-content")).toHaveText("SELECT 3 AS three");

  // A chart runs as it is opened, and one whose statement a file changed waits to be asked.
  await list(page, "Charts").getByRole("link", { name: "Ones" }).click();
  await expect(page.locator(".pane-facts")).toContainText("1 row in");
  writeFileSync(
    file("charts/ones.json"),
    text("charts/ones.json").replace("1 AS y", "1 AS y UNION ALL SELECT 'b', 2"),
  );
  await readAgain(page);
  await expect(page.getByText("The chart's statement changed on disk")).toBeVisible();
  await page.getByRole("button", { name: "Run it" }).click();
  await expect(page.locator(".pane-facts")).toContainText("2 rows in");

  // A file deleted outside unlinks its tab, which keeps its text.
  await tabs(page).filter({ hasText: "Scores" }).click();
  rmSync(file("queries/scores-all.sql"));
  await readAgain(page);
  await expect(page.getByText("is no longer in the folder")).toBeVisible();
  await expect(page.locator(".cm-content")).toHaveText("SELECT 3 AS three");

  await page.goto("/settings/folder");
  await page.getByRole("button", { name: "Move back into the config file…" }).click();
  await page
    .locator('wa-dialog[open][label="Move back into the config file"]')
    .getByRole("button", { name: "Move back" })
    .click();
  await expect(page.getByText("not used")).toBeVisible();
  expect(configFile()).not.toHaveProperty("savedFolder");
  expect(configFile()).toMatchObject({
    savedQueries: [{ name: "Now", sql: "SELECT 2 AS two" }],
    charts: [{ title: "Ones", connection: savedSQLiteName }],
    dashboards: [{ title: "Board", connection: savedSQLiteName }],
  });
  expect(existsSync(file("queries/now.sql"))).toBe(true);
});

test("what is saved with a folder set is a file, and a folder that is gone says so", async ({
  page,
}) => {
  const root = test.info().outputPath("work");
  const put = (path: string, text: string) => {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), text);
  };
  put("queries/billing/by-hand.sql", "SELECT 5 AS five\n");
  put("queries/shop.sql", "-- dbselect: 1\n-- name: Orders\n-- kind: shop\n\nSELECT 6\n");
  put("charts/broken.json", '{\n  "dbselect": 1,,\n}\n');
  await call(page, "FolderService/SetFolder", { path: root });

  await connectSaved(page, savedSQLiteName);
  await sidebarView(page, "Saved");
  const queries = list(page, "Queries");
  await expect(queries.getByRole("button", { name: /^billing/ })).toBeVisible();
  await queries.getByRole("button", { name: /^Other kinds/ }).click();
  await expect(queries.getByRole("link", { name: /Orders/ })).toBeVisible();
  await expectAccessible(page, "the sidebar's lists of a folder");

  // The name is any, and the file's name what every system can hold.
  await typeSql(page, page, "SELECT 7 AS seven");
  await page.keyboard.press("Escape");
  await saveButton(page).click();
  const dialog = page.locator('wa-dialog[open][label="Save query"]');
  await dialog.getByRole("textbox", { name: "Name" }).fill("By hand");
  await dialog.getByRole("combobox", { name: "Folder" }).fill("billing");
  await expect(dialog.getByText("by-hand.sql is already there.")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Save", exact: true })).toBeDisabled();
  await dialog.getByRole("textbox", { name: "Name" }).fill("Q3: revenue/costs");
  await expect(dialog.getByText("q3-revenue-costs.sql")).toBeVisible();
  await expectAccessible(page, "the Save query dialog with a folder");
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(tabs(page)).toHaveText(["Q3: revenue/costs"]);
  expect(readFileSync(join(root, "queries/billing/q3-revenue-costs.sql"), "utf8")).toBe(
    "-- dbselect: 1\n-- name: Q3: revenue/costs\n-- engine: sqlite\n\nSELECT 7 AS seven\n",
  );
  expect(configFile()).not.toHaveProperty("savedQueries.0");

  // A rename takes the file along, and the tab with it.
  await queries.getByRole("button", { name: "Saved query Q3: revenue/costs" }).click();
  await page.getByRole("menuitem", { name: "Rename…" }).click();
  const rename = page.locator('wa-dialog[open][label="Rename saved query"]');
  await rename.getByRole("textbox", { name: "Name" }).fill("Costs");
  await rename.getByRole("button", { name: "Rename" }).click();
  await expect(tabs(page)).toHaveText(["Costs"]);
  await expect.poll(() => existsSync(join(root, "queries/billing/costs.sql"))).toBe(true);
  expect(existsSync(join(root, "queries/billing/q3-revenue-costs.sql"))).toBe(false);

  // Settings names the file to mend, and gives a kind no connection has to one.
  await runQuery(page, "SELECT 7 AS seven");
  const workspace = await tabsKept(page, "queries/billing/costs.sql");
  await page.goto("/settings/folder");
  await expect(
    page.getByRole("region", { name: "Files to mend" }).getByText("charts/broken.json"),
  ).toBeVisible();
  await page.getByRole("combobox", { name: "Use shop for" }).click();
  await page.getByRole("option", { name: savedSQLiteName }).click();
  await expect(toast(page, `${savedSQLiteName} is of the kind shop`)).toBeVisible();
  await expect(page.getByRole("heading", { name: "Kinds with no connection" })).toHaveCount(0);

  // A folder that is not there takes nothing with it: the tab stays linked, and nothing is saved elsewhere.
  await page.goto(workspace);
  await expect(tabs(page)).toHaveText(["Costs"]);
  renameSync(root, `${root}-away`);
  await readAgain(page);
  await expect(page.getByText("folder missing")).toBeVisible();
  await expect(tabs(page)).toHaveText(["Costs"]);
  await expect(saveButton(page)).toBeDisabled();
  await expectAccessible(page, "the workspace of a missing folder");
  renameSync(`${root}-away`, root);
  await readAgain(page);
  await expect(page.getByText("folder missing")).toHaveCount(0);
  await expect(queries.getByRole("link", { name: "Costs" })).toBeVisible();
});
