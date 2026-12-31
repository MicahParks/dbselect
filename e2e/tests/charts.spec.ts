import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

import { expect, test, type Page } from "@playwright/test";

import { databaseURL, savedConnectionName } from "../playwright.config";
import { configFile, forget, keyringFile, more } from "./config";
import {
  connectSaved,
  copiedImage,
  downloaded,
  expectAccessible,
  exportChart,
  openFold,
  openTable,
  pixels,
  pngOf,
  runQuery,
  exportedSize,
  sidebarView,
  surface,
  toast,
} from "./helpers";
import { callTool } from "./mcp";

const rpc = "/dbselect.v1.";

interface SavedChart {
  id: string;
  title: string;
  connection: string;
  sql: string;
  type: string;
  x: string;
  y: string[];
}

function savedCharts(): SavedChart[] {
  return (configFile().charts as SavedChart[] | undefined) ?? [];
}

interface SavedDashboard {
  id: string;
  title: string;
  connection: string;
  refresh?: string;
  tiles: { chart: string; size?: string }[];
}

function savedDashboards(): SavedDashboard[] {
  return (configFile().dashboards as SavedDashboard[] | undefined) ?? [];
}

/** tiles are the titles of a dashboard's tiles, in the order shown, each with its size. */
function tiles(page: Page) {
  return page
    .locator("article.tile")
    .evaluateAll((els) => els.map((el) => `${el.getAttribute("aria-label")} ${el.dataset.size}`));
}

/** tileMenu picks an item of a tile's menu, and of its submenu when one is named. */
async function tileMenu(page: Page, title: string, item: string, sub?: string) {
  const tile = page.getByRole("article", { name: title });
  await tile.getByRole("button", { name: `Tile of ${title}` }).click();
  await tile.getByRole("menuitem", { name: item }).click();
  if (sub) {
    await tile.getByRole("menuitemcheckbox", { name: sub }).click();
  }
}

/** toolbarMore picks an item under More, at the end of a chart's or a dashboard's toolbar. */
async function toolbarMore(page: Page, toolbar: "Chart" | "Dashboard", item: string) {
  await page
    .getByRole("toolbar", { name: toolbar })
    .getByRole("button", { name: "More", exact: true })
    .click();
  await page.getByRole("menuitem", { name: item }).click();
}

/** deleteShown deletes the chart or the dashboard whose tab is shown, from its toolbar's More, and confirms. */
async function deleteShown(page: Page, toolbar: "Chart" | "Dashboard") {
  await toolbarMore(page, toolbar, "Delete");
  await page
    .locator("wa-dialog[open]")
    .getByRole("button", { name: "Delete", exact: true })
    .click();
}

/** chartMoreOptions opens the chart options' More options fold: each column's drawing, the axes, the reference lines. */
function chartMoreOptions(page: Page) {
  return openFold(page.locator("wa-details.chart-more"), "More options");
}

/** drawn is what the chart on the page was given to draw: the canvas itself says nothing a spec can read. */
function drawn(page: Page) {
  return page.locator("wa-chart").evaluate((el) => {
    const { type, data } = (
      el as unknown as {
        config: {
          type: string;
          data: { labels: string[]; datasets: { label: string; data: unknown[] }[] };
        };
      }
    ).config;
    return {
      type,
      labels: data.labels,
      datasets: data.datasets.map((d) => ({ label: d.label, data: d.data })),
    };
  });
}

/** createByMCP makes a chart as an AI client does, through the MCP server's create_chart. */
async function createByMCP(
  page: Page,
  args: Record<string, unknown>,
): Promise<{ id: string; where: string; rows: unknown[] }> {
  const response = await callTool(page, "create_chart", args);
  const { result } = await response.json();
  expect(result.isError, JSON.stringify(result.content)).toBeFalsy();
  return result.structuredContent;
}

/** settings are the parts of what the chart on the page was given that the advanced keys set. */
function settings(page: Page) {
  return page.locator("wa-chart").evaluate((el) => {
    interface Config {
      type: string;
      data: { labels: unknown[]; datasets: Record<string, unknown>[] };
      options: {
        scales?: Record<string, { type?: string; min?: number; position?: string }>;
        plugins: {
          legend: { display: boolean; position?: string };
          annotation: { annotations: { type: string; scaleID?: string; value?: number }[] };
        };
      };
    }
    const { type, data, options } = (el as unknown as { config: Config }).config;
    return {
      type,
      datasets: data.datasets.map((d) => ({
        label: d.label,
        type: d.type ?? type,
        axis: d.yAxisID ?? "y",
        fill: d.fill,
        stepped: d.stepped ?? false,
      })),
      scales: Object.fromEntries(
        Object.entries(options.scales ?? {}).map(([id, scale]) => [
          id,
          { type: scale.type ?? "", min: scale.min, position: scale.position },
        ]),
      ),
      legend: options.plugins.legend.position,
      annotations: options.plugins.annotation.annotations.map((a) => a.type),
      xLabel: (el as unknown as { xLabel: string }).xLabel,
    };
  });
}

/** openBoard saves charts of id by name on a dashboard, connects, and opens the dashboard's tab. */
async function openBoard(
  page: Page,
  title: string,
  charts: { title: string; sql: string; size?: string }[],
) {
  const connection = savedConnectionName;
  const spec = { type: "CHART_TYPE_BAR", x: "name", y: ["id"] };
  const tiles = [];
  for (const { size, ...chart } of charts) {
    const created = await page.request.post(`${rpc}ChartService/CreateChart`, {
      data: { chart: { ...chart, connection, spec, saved: true } },
    });
    tiles.push({ chartId: (await created.json()).chart.id as string, size });
  }
  await page.request.post(`${rpc}DashboardService/CreateDashboard`, {
    data: { dashboard: { title, connection, tiles, saved: true } },
  });
  await connectSaved(page, connection);
  await sidebarView(page, "Saved");
  await page
    .getByRole("navigation", { name: "Dashboards" })
    .getByRole("link", { name: title })
    .click();
  await page.waitForURL(/\/dashboard\/[0-9a-f]+$/);
}

/** listed is what a list RPC that takes nothing answers in field, read as the browser reads it, by a GET. */
async function listed(page: Page, method: string, field: string): Promise<{ id: string }[]> {
  const response = await page.request.get(
    `${rpc}${method}?connect=v1&encoding=json&message=%7B%7D`,
  );
  return (await response.json())[field] ?? [];
}

/** reset leaves the server with no chart or dashboard, and the saved connection off for AI clients. */
async function reset(page: Page) {
  for (const { id } of await listed(page, "DashboardService/ListDashboards", "dashboards")) {
    await page.request.post(`${rpc}DashboardService/DeleteDashboard`, { data: { id } });
  }
  for (const { id } of await listed(page, "ChartService/ListCharts", "charts")) {
    await page.request.post(`${rpc}ChartService/DeleteChart`, { data: { id } });
  }
  await setAccess(page, "MCP_ACCESS_UNSPECIFIED");
}

async function setAccess(page: Page, mcpAccess: string) {
  const got = await page.request.post(`${rpc}ConfigService/GetSavedConnection`, {
    data: { name: savedConnectionName },
  });
  const { connection } = await got.json();
  await page.request.post(`${rpc}ConfigService/UpdateSavedConnection`, {
    data: { name: savedConnectionName, connection: { ...connection, mcpAccess } },
  });
}

test.beforeEach(async ({ page }) => {
  await reset(page);
});
test.afterEach(async ({ page }) => {
  await reset(page);
});

test("a result is drawn as a chart, saved to the config file, changed, and deleted", async ({
  page,
}) => {
  await connectSaved(page, savedConnectionName);
  await sidebarView(page, "Saved");
  await expect(page.getByRole("navigation", { name: "Charts" })).toHaveCount(0);
  const sql =
    "SELECT active::text AS active, count(*) AS customers, min(id) AS first_id FROM e2e.customers GROUP BY active ORDER BY active";
  await runQuery(page, sql);
  await expect(page.getByText("SELECT 2")).toBeVisible();

  await page.getByRole("radio", { name: "Chart" }).click();
  await expect(page.locator("wa-chart canvas")).toBeVisible();
  expect(await drawn(page)).toEqual({
    type: "bar",
    labels: ["false", "true"],
    datasets: [
      { label: "customers", data: [40, 80] },
      { label: "first_id", data: [3, 1] },
    ],
  });

  // A pie takes one column of numbers, so the second is let go.
  await page.getByRole("combobox", { name: "Chart", exact: true }).click();
  await page.getByRole("option", { name: "Pie" }).click();
  await expect
    .poll(() => drawn(page))
    .toMatchObject({ type: "pie", datasets: [{ label: "customers", data: [40, 80] }] });

  await page.getByRole("radio", { name: "Grid" }).click();
  await expect(page.getByRole("gridcell", { name: "80" })).toBeVisible();
  await page.getByRole("radio", { name: "Chart" }).click();
  await expect.poll(() => drawn(page)).toMatchObject({ type: "pie" });

  await page.getByRole("button", { name: "Save chart" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog.getByRole("textbox", { name: "Title" })).toHaveValue("customers by active");
  await dialog.getByRole("textbox", { name: "Title" }).fill("Active customers");
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved Active customers")).toBeVisible();
  await page.waitForURL(/\/chart\/[0-9a-f]+$/);
  expect(savedCharts()).toMatchObject([
    {
      title: "Active customers",
      connection: savedConnectionName,
      sql,
      type: "pie",
      x: "active",
      y: ["customers"],
    },
  ]);

  // The chart's own tab runs the statement again and draws it; the sidebar lists it, with nothing to say.
  await expect(page.locator("wa-chart canvas")).toBeVisible();
  expect(await drawn(page)).toMatchObject({ type: "pie", labels: ["false", "true"] });
  const charts = page.getByRole("navigation", { name: "Charts" });
  await expect(charts.getByRole("link", { name: "Active customers" })).toBeVisible();
  await expect(charts.getByText("unsaved")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Save changes" })).toBeDisabled();
  await expectAccessible(page, "a chart's tab");

  await page.getByRole("combobox", { name: "Chart", exact: true }).click();
  await page.getByRole("option", { name: "Bar" }).click();
  await page.getByRole("textbox", { name: "Chart title" }).fill("Customers, active or not");
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(toast(page, "Saved Customers, active or not")).toBeVisible();
  expect(savedCharts()).toMatchObject([{ title: "Customers, active or not", type: "bar" }]);
  await expect(page.getByRole("link", { name: "Customers, active or not" }).first()).toBeVisible();

  // The chart's tab shows its rows too, and its statement.
  await page.getByRole("tab", { name: "Grid" }).click();
  await expect(page.getByRole("gridcell", { name: "80" })).toBeVisible();
  await page.getByRole("tab", { name: "Statement" }).click();
  await expect(page.getByRole("region", { name: "The chart's statement" })).toHaveText(sql);

  // It is there after a reload, from the file, and opens from the sidebar.
  await page.reload();
  await page
    .getByRole("navigation", { name: "Charts" })
    .getByRole("link", { name: "Customers, active or not" })
    .click();
  await expect.poll(() => drawn(page)).toMatchObject({ type: "bar" });

  await deleteShown(page, "Chart");
  await expect(toast(page, "Deleted Customers, active or not")).toBeVisible();
  expect(savedCharts()).toEqual([]);
  await expect(page.getByRole("navigation", { name: "Charts" })).toHaveCount(0);
});

test("a chart exports as a PNG twice its size, on a light, dark, or transparent backdrop, and copies as one", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await connectSaved(page, savedConnectionName);
  await runQuery(
    page,
    "SELECT active::text AS active, count(*) AS customers FROM e2e.customers GROUP BY active ORDER BY active",
  );
  await page.getByRole("radio", { name: "Chart" }).click();
  await expect(page.locator("wa-chart canvas")).toBeVisible();
  const doubled = await exportedSize(page);

  // Each backdrop is drawn in its own scheme, whichever the page shows: the corner is its surface, or nothing.
  const backdrops = {
    Light: await surface(page, "light"),
    Dark: await surface(page, "dark"),
    Transparent: [0, 0, 0, 0],
  };
  expect(backdrops.Light).not.toEqual(backdrops.Dark);
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const [backdrop, corner] of Object.entries(backdrops)) {
      const download = page.waitForEvent("download");
      await exportChart(page, "Download PNG", backdrop);
      const file = await downloaded(download);
      expect(file.name).toBe("statement-1.png");
      expect(pngOf(file.bytes), `${backdrop} from ${scheme}`).toEqual(doubled);
      const read = await pixels(page, file.bytes);
      expect(read.corner, `${backdrop} from ${scheme}`).toEqual(corner);
      expect(read.drawn, `${backdrop} from ${scheme}`).toBeGreaterThan(0.01);
    }
  }
  await page.emulateMedia({ colorScheme: null });

  await exportChart(page, "Copy image", "Dark");
  await expect(toast(page, "Copied the chart as an image")).toBeVisible();
  expect(await copiedImage(page)).toEqual({ types: ["image/png"], ...doubled });

  // A chart's tab exports under its title, made safe for a file's name.
  await page.getByRole("button", { name: "Save chart" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await dialog.getByRole("textbox", { name: "Title" }).fill("Active/inactive customers");
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await page.waitForURL(/\/chart\/[0-9a-f]+$/);
  await expect(page.locator("wa-chart canvas")).toBeVisible();
  const download = page.waitForEvent("download");
  await exportChart(page, "Download PNG", "Transparent");
  const file = await downloaded(download);
  expect(file.name).toBe("Active-inactive customers.png");
  expect(pngOf(file.bytes)).toEqual(await exportedSize(page));
  await page.getByRole("tab", { name: "Grid" }).click();
  await expect(page.getByRole("button", { name: "Export" })).toHaveCount(0);
});

test("a chart an AI client makes appears in the sidebar, where its answer says, and is kept only once saved", async ({
  page,
}) => {
  await setAccess(page, "MCP_ACCESS_READ_ONLY");
  await connectSaved(page, savedConnectionName);
  await sidebarView(page, "Saved");
  await expect(page.getByRole("navigation", { name: "Charts" })).toHaveCount(0);

  const made = await createByMCP(page, {
    connection: savedConnectionName,
    title: "Customers by id",
    sql: "SELECT name, id FROM e2e.customers ORDER BY id LIMIT 4",
    type: "line",
    x: "name",
    y: ["id"],
  });
  expect(made.where).toBe(
    `"Customers by id" is ready in dbSelect: find it under Charts in the sidebar's Saved view, where you can keep it or discard it.`,
  );
  expect(made.rows).toHaveLength(4);
  expect(savedCharts()).toEqual([]);

  // The screen learns of it by asking, with no one touching the page.
  const link = page
    .getByRole("navigation", { name: "Charts" })
    .getByRole("link", { name: /Customers by id/ });
  await expect(link).toBeVisible({ timeout: 15_000 });
  await expect(link.getByText("unsaved")).toBeVisible();

  await link.click();
  await page.waitForURL(new RegExp(`/c/[0-9a-f]+/chart/${made.id}$`));
  await expect(page.locator("wa-chart canvas")).toBeVisible();
  expect(await drawn(page)).toEqual({
    type: "line",
    labels: ["customer_001", "customer_002", "customer_003", "customer_004"],
    datasets: [{ label: "id", data: [1, 2, 3, 4] }],
  });
  await expect(page.getByText("kept in memory")).toBeVisible();

  await page.getByRole("button", { name: "Save chart" }).click();
  await expect(toast(page, "Saved Customers by id")).toBeVisible();
  expect(savedCharts()).toMatchObject([{ id: made.id, title: "Customers by id", type: "line" }]);
  await expect(page.getByText("kept in memory")).toHaveCount(0);
});

test("a dashboard an AI client makes gathers its charts, is arranged and saved, and lets go of a chart deleted", async ({
  page,
}) => {
  // A fake clock, so a refresh is seen to run the tiles again without waiting for it.
  await page.clock.install();
  await setAccess(page, "MCP_ACCESS_READ_ONLY");
  await connectSaved(page, savedConnectionName);
  await sidebarView(page, "Saved");
  await expect(page.getByRole("navigation", { name: "Dashboards" })).toHaveCount(0);

  const response = await callTool(page, "create_dashboard", {
    connection: savedConnectionName,
    title: "Customers board",
  });
  const board = (await response.json()).result.structuredContent;
  expect(board.where).toBe(
    `"Customers board" is ready in dbSelect: find it under Dashboards in the sidebar's Saved view, where you can keep it or discard it.`,
  );
  const byId = await createByMCP(page, {
    connection: savedConnectionName,
    title: "Customers by id",
    sql: "SELECT name, id FROM e2e.customers ORDER BY id LIMIT 4",
    type: "line",
    x: "name",
    y: ["id"],
    dashboard_id: board.id,
  });
  expect(byId.where).toContain('on the dashboard "Customers board" under Dashboards');
  const active = await createByMCP(page, {
    connection: savedConnectionName,
    title: "Active customers",
    sql: "SELECT active::text AS active, count(*) AS customers FROM e2e.customers GROUP BY active ORDER BY active",
    type: "bar",
    x: "active",
    y: ["customers"],
    dashboard_id: board.id,
  });
  expect(savedDashboards()).toEqual([]);

  // The sidebar learns of it by asking; its tab draws each chart from its own run.
  const link = page
    .getByRole("navigation", { name: "Dashboards" })
    .getByRole("link", { name: /Customers board/ });
  await expect(link).toBeVisible({ timeout: 15_000 });
  await expect(link.getByText("unsaved")).toBeVisible();
  await link.click();
  await page.waitForURL(new RegExp(`/c/[0-9a-f]+/dashboard/${board.id}$`));
  await expect(page.locator("article.tile wa-chart canvas")).toHaveCount(2);
  expect(await tiles(page)).toEqual(["Customers by id small", "Active customers small"]);
  await expect(page.getByText("kept in memory")).toBeVisible();
  await expectAccessible(page, "a dashboard's tab");

  await tileMenu(page, "Customers by id", "Size", "Wide");
  await tileMenu(page, "Active customers", "Move earlier");
  await expect.poll(() => tiles(page)).toEqual(["Active customers small", "Customers by id wide"]);
  await page
    .locator("article.tile")
    .nth(1)
    .locator(".tile-grip")
    .dragTo(page.locator("article.tile").nth(0));
  await expect.poll(() => tiles(page)).toEqual(["Customers by id wide", "Active customers small"]);
  await page.getByRole("button", { name: "Refresh off" }).click();
  await page.getByRole("menuitemcheckbox", { name: "Every 30 seconds" }).click();
  await expect(page.getByRole("button", { name: "Refresh every 30 seconds" })).toBeVisible();
  const rerun = page.waitForRequest((r) => r.url().includes("ChartService/RunChart"));
  await page.clock.fastForward("00:31");
  await rerun;

  // Saving it keeps its unsaved charts in the same write.
  await page.getByRole("button", { name: "Save dashboard" }).click();
  await expect(toast(page, "Saved Customers board")).toBeVisible();
  expect(savedDashboards()).toEqual([
    {
      id: board.id,
      title: "Customers board",
      connection: savedConnectionName,
      refresh: "30s",
      tiles: [{ chart: byId.id, size: "wide" }, { chart: active.id }],
      created: expect.any(String),
    },
  ]);
  expect(savedCharts().map((c) => c.id)).toEqual([byId.id, active.id]);
  await expect(page.getByText("kept in memory")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Save changes" })).toBeDisabled();

  // A chart deleted from its tab leaves the dashboard in the same save.
  await page.reload();
  await page.getByRole("link", { name: "Active customers" }).first().click();
  await page.waitForURL(new RegExp(`/chart/${active.id}$`));
  await deleteShown(page, "Chart");
  await expect(toast(page, "Deleted Active customers")).toBeVisible();
  expect(savedDashboards()[0]?.tiles).toEqual([{ chart: byId.id, size: "wide" }]);
  await page
    .getByRole("navigation", { name: "Dashboards" })
    .getByRole("link", { name: "Customers board" })
    .click();
  await expect(page.locator("article.tile")).toHaveCount(1);

  await deleteShown(page, "Dashboard");
  await expect(toast(page, "Deleted Customers board")).toBeVisible();
  expect(savedDashboards()).toEqual([]);
  expect(savedCharts().map((c) => c.id)).toEqual([byId.id]);
  await expect(page.getByRole("navigation", { name: "Dashboards" })).toHaveCount(0);
});

test("a chart's tab puts it on a new dashboard, saved with it", async ({ page }) => {
  await setAccess(page, "MCP_ACCESS_READ_ONLY");
  const made = await createByMCP(page, {
    connection: savedConnectionName,
    title: "Customers by id",
    sql: "SELECT name, id FROM e2e.customers ORDER BY id LIMIT 4",
    type: "line",
    x: "name",
    y: ["id"],
  });
  await connectSaved(page, savedConnectionName);
  await sidebarView(page, "Saved");
  await page
    .getByRole("navigation", { name: "Charts" })
    .getByRole("link", { name: /Customers by id/ })
    .click();
  await expect(page.locator("wa-chart canvas")).toBeVisible();

  await page.getByRole("button", { name: "Add to dashboard" }).click();
  await page.getByRole("menuitem", { name: "New dashboard…" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog.getByText("which is saved with it")).toBeVisible();
  await dialog.getByRole("textbox", { name: "Title" }).fill("Ids");
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved Ids")).toBeVisible();
  await page.waitForURL(/\/dashboard\/[0-9a-f]+$/);
  expect(savedDashboards()).toMatchObject([
    { title: "Ids", connection: savedConnectionName, tiles: [{ chart: made.id }] },
  ]);
  expect(savedCharts()).toMatchObject([{ id: made.id }]);
  await expect(page.locator("article.tile wa-chart canvas")).toHaveCount(1);
  await page.getByRole("button", { name: "Add chart" }).click();
  await expect(
    page.getByRole("menuitem", { name: `Every chart of ${savedConnectionName} is on it` }),
  ).toBeDisabled();
});

test("a dashboard exports as one HTML file that opens offline in both schemes, with the numbers shown and nothing else unless ticked", async ({
  page,
  browser,
}, testInfo) => {
  const title = "Customers & orders";
  await openBoard(page, title, [
    {
      title: 'Customers <b>by "id"</b>',
      sql: "SELECT name, id, 'unseen-' || id AS secret FROM e2e.customers ORDER BY id LIMIT 4",
      size: "TILE_SIZE_WIDE",
    },
    { title: "Orders lost", sql: "SELECT name, id FROM e2e.nowhere" },
    { title: "No customers", sql: "SELECT name, id FROM e2e.customers LIMIT 0" },
  ]);
  await expect(page.locator("article.tile wa-chart canvas")).toHaveCount(1);
  await expect(page.getByText("The chart's statement failed")).toBeVisible();

  /** save exports the dashboard with the boxes named ticked, and returns the file. */
  const save = async (name: string, ...ticked: string[]) => {
    await page.getByRole("button", { name: "Export as HTML…" }).click();
    const dialog = page.locator("wa-dialog[open]");
    await expect(dialog).toContainText("Anyone who has the file can read everything in it.");
    await expect(dialog.getByRole("listitem").filter({ hasText: /^\d/ })).toHaveText([
      "3 charts",
      "2 read",
      "1 failed",
    ]);
    await expect(dialog.getByRole("checkbox", { name: "The SQL of each chart" })).toBeFocused();
    for (const colorScheme of ["light", "dark", null] as const) {
      await page.emulateMedia({ colorScheme });
      await expectAccessible(page, `a dashboard's export in ${colorScheme}`);
    }
    for (const box of ticked) {
      const input = dialog.getByRole("checkbox", { name: box });
      await expect(input).not.toBeChecked();
      await input.press("Space");
    }
    const download = page.waitForEvent("download");
    await dialog.getByRole("button", { name: "Export", exact: true }).click();
    const file = await download;
    expect(file.suggestedFilename()).toBe("Customers & orders.html");
    await expect(dialog).toHaveCount(0);
    const path = testInfo.outputPath(name);
    await file.saveAs(path);
    return { path, html: readFileSync(path, "utf8") };
  };
  let runs = 0;
  page.on("request", (r) => {
    runs += r.url().includes("ChartService/RunChart") ? 1 : 0;
  });
  const { path, html } = await save("dashboard.html");
  expect(runs, "an export runs no statement").toBe(0);
  for (const kept of ["SELECT", "nowhere", "unseen-", savedConnectionName, "does not exist"]) {
    expect(html, `the file holds ${kept}`).not.toContain(kept);
  }

  const ink: number[] = [];
  for (const colorScheme of ["light", "dark"] as const) {
    const context = await browser.newContext({ offline: true, colorScheme });
    const file = await context.newPage();
    const asked: string[] = [];
    file.on("request", (r) => asked.push(r.url().slice(0, 40)));
    const complaints: string[] = [];
    file.on("console", (m) => complaints.push(m.text()));
    await file.goto(pathToFileURL(path).href);
    await expect(file).toHaveTitle(`${title} · dashboard`);
    await expect(file.getByRole("heading", { level: 1, name: title })).toBeVisible();
    await expect(file.getByRole("heading", { name: 'Customers <b>by "id"</b>' })).toBeVisible();
    await expect(file.getByRole("rowheader", { name: "customer_004" })).toBeVisible();
    await expect(file.getByRole("columnheader")).toHaveText(["name", "id"]);
    await expect(file.getByText("statement failed")).toBeVisible();
    await expect(file.getByText("returned no rows")).toBeVisible();

    const image = file.getByRole("img", { name: /^A bar chart of id by name, 4 points/ });
    await expect(image).toHaveCount(1);
    const source = await image.evaluate((el: HTMLImageElement) =>
      el.complete && el.naturalWidth > 0 ? el.currentSrc : "",
    );
    const png = Buffer.from(source.split(",")[1] ?? "", "base64");
    expect(pngOf(png)).toEqual({ width: 1920, height: 760 });
    // On the document's own ground. The left edge holds the axis's words alone, in the scheme's ink.
    const read = await pixels(page, png);
    expect(read.corner, colorScheme).toEqual([0, 0, 0, 0]);
    expect(read.drawn, colorScheme).toBeGreaterThan(0.01);
    ink.push((await pixels(page, png, { x: 0, y: 0, width: 50, height: 760 })).light);

    expect(asked.filter((url) => !/^(file|data):/.test(url))).toEqual([]);
    expect(complaints).toEqual([]);
    await expectAccessible(file, `an exported dashboard in ${colorScheme}`);
    await file.setViewportSize({ width: 390, height: 800 });
    await expectAccessible(file, `an exported dashboard on a phone in ${colorScheme}`);
    const across = await file.evaluate(() => document.documentElement.scrollWidth);
    expect(across, "the page never scrolls sideways").toBeLessThanOrEqual(390);
    await context.close();
  }
  expect(ink[0], "the light picture's ink is the darker").toBeLessThan(ink[1]!);

  const whole = await save("with-sql.html", "The SQL of each chart", "The connection's name");
  expect(whole.html).toContain("SELECT name, id FROM e2e.nowhere");
  expect(whole.html).toContain(savedConnectionName);
  expect(whole.html).not.toContain("does not exist");
});

test("a dashboard's export says which chart was still running, and writes no file once cancelled", async ({
  page,
}) => {
  // One chart's run never comes back, and an export waits until it is let go.
  let runs = 0;
  await page.route(/ChartService\/RunChart$/, async (route) => {
    if ((runs += 1) !== 2) {
      await route.continue();
    }
  });
  let release = () => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  let hold = true;
  await page.route(/DashboardService\/ExportDashboard$/, async (route) => {
    if (hold) {
      await held;
    }
    await route.continue().catch(() => {});
  });
  const sql = "SELECT name, id FROM e2e.customers ORDER BY id LIMIT 4";
  await openBoard(page, "Half read", [
    { title: "One", sql },
    { title: "Two", sql },
  ]);
  await expect(page.locator("article.tile wa-chart canvas")).toHaveCount(1);
  await page.getByRole("button", { name: "Export as HTML…" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog).toContainText("1 still running");
  await expect(dialog).toContainText("Waiting for 1 chart to finish running…");

  let downloads = 0;
  page.on("download", () => (downloads += 1));
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog).toContainText("Writing the file…");
  await page.keyboard.press("Escape");
  await expect(dialog.getByText("Writing the file…")).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(toast(page, "Export stopped. No file was written.")).toBeVisible();
  release();
  await expect(dialog).not.toContainText("Nothing was exported");
  expect(downloads).toBe(0);

  hold = false;
  const download = page.waitForEvent("download");
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  const html = (await downloaded(download)).bytes.toString();
  expect(html).toContain("1 of 2 charts has no numbers.");
  expect(html).toContain("This chart was still running");
});

test("an AI client's chart draws every setting, which More options and Advanced change and the file keeps", async ({
  page,
}) => {
  await setAccess(page, "MCP_ACCESS_READ_ONLY");
  const made = await createByMCP(page, {
    connection: savedConnectionName,
    title: "Customers over time",
    sql: "SELECT date '2026-11-02' + id * 2 AS day, id AS customers, id * 10 AS ids, name FROM e2e.customers ORDER BY id LIMIT 3",
    type: "bar",
    x: "day",
    y: ["customers", "ids"],
    columns: [
      {
        column: "ids",
        type: "line",
        right_axis: true,
        format: { style: "unit", unit: "megabyte" },
      },
    ],
    tooltip: ["name"],
    left_axis: { min: 0 },
    right_axis: { title: "Ids", log: true },
    references: [{ label: "Target", value: 2 }],
    legend: "bottom",
    line_shape: "stepped",
  });
  await page.goto(`/charts/${made.id}`);
  await expect(page.locator("wa-chart canvas")).toBeVisible();
  expect(await settings(page)).toEqual({
    type: "bar",
    datasets: [
      { label: "customers", type: "bar", axis: "y", stepped: false },
      { label: "ids", type: "line", axis: "y1", fill: false, stepped: true },
    ],
    // A date column across is spaced by time.
    scales: {
      // Bars on a time axis run half a step past their first label.
      x: { type: "time", min: new Date(2026, 10, 3).getTime() },
      y: { type: "", min: 0 },
      y1: { type: "logarithmic", position: "right" },
    },
    legend: "bottom",
    annotations: ["line"],
    xLabel: "day",
  });

  // More options draws a column another way and adds a band; Advanced titles the axis across.
  const fold = await chartMoreOptions(page);
  const drawAs = page
    .getByRole("group", { name: "ids" })
    .getByRole("combobox", { name: "Draw as" });
  await expect(drawAs).toBeVisible();
  // axe takes a label scrolled out of the workspace for a hidden one, and its field for unlabeled: the options
  // are scanned in a window tall enough to show all of them.
  const size = page.viewportSize()!;
  await page.setViewportSize({ width: size.width, height: 2000 });
  await expectAccessible(page, "a chart's More options");
  await page.setViewportSize(size);
  await drawAs.click();
  await page.getByRole("option", { name: "Area" }).click();
  await page.getByRole("button", { name: "Add a line" }).click();
  await page.getByRole("spinbutton", { name: "Band to" }).last().fill("3");
  await page.getByRole("spinbutton", { name: "Band to" }).last().press("Tab");
  // Shut, the fold says what it holds.
  await fold.getByText("More options", { exact: true }).click();
  await expect(fold).not.toHaveAttribute("open");
  await expect(fold.getByText("2 lines")).toBeVisible();
  await page.getByText("Advanced", { exact: true }).click();
  const advanced = page.getByRole("textbox", { name: "Advanced settings" });
  await advanced.fill('{"legend": "sideways"}');
  await expect(page.getByText("legend is one of top, bottom, left, right, none.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Save chart" })).toBeDisabled();
  await advanced.fill('{"legend": "right", "lineShape": "smooth", "xAxis": {"title": "Joined"}}');
  await expect
    .poll(() => settings(page))
    .toMatchObject({
      datasets: [{ type: "bar" }, { type: "line", fill: "origin" }],
      legend: "right",
      annotations: ["line", "box"],
      xLabel: "Joined",
    });

  await page.getByRole("button", { name: "Save chart" }).click();
  await expect(toast(page, "Saved Customers over time")).toBeVisible();
  expect(savedCharts()).toMatchObject([
    {
      id: made.id,
      columns: [
        {
          column: "ids",
          type: "area",
          rightAxis: true,
          format: { style: "unit", unit: "megabyte" },
        },
      ],
      tooltip: ["name"],
      xAxis: { title: "Joined" },
      leftAxis: { min: 0 },
      rightAxis: { log: true },
      references: [
        { label: "Target", value: 2 },
        { value: 0, to: 3 },
      ],
      legend: "right",
      lineShape: "smooth",
    },
  ]);
});

test("the tab of a chart deleted elsewhere closes, by the poll and before a reload draws it", async ({
  page,
}) => {
  const create = async (title: string): Promise<string> => {
    const created = await page.request.post(`${rpc}ChartService/CreateChart`, {
      data: {
        chart: {
          title,
          connection: savedConnectionName,
          sql: "SELECT name, id FROM e2e.customers ORDER BY id LIMIT 2",
          spec: { type: "CHART_TYPE_BAR", x: "name", y: ["id"] },
        },
      },
    });
    return (await created.json()).chart.id;
  };
  const remove = (id: string) =>
    page.request.post(`${rpc}ChartService/DeleteChart`, { data: { id } });
  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  const first = await create("Deleted while hidden");
  const second = await create("Deleted while away");

  await page.goto(`/charts/${first}`);
  await expect(tabs.getByRole("link", { name: "Deleted while hidden" })).toBeVisible();
  await page.goto(`/charts/${second}`);
  await expect(tabs.getByRole("link", { name: "Deleted while away" })).toBeVisible();

  await remove(first);
  await expect(tabs.getByRole("link", { name: "Deleted while hidden" })).toHaveCount(0, {
    timeout: 15_000,
  });
  await expect(tabs.getByRole("link", { name: "Deleted while away" })).toBeVisible();

  await openTable(page, "e2e", "customers");
  await remove(second);
  await page.reload();
  await expect(tabs.getByRole("link", { name: "e2e.customers" })).toBeVisible();
  await expect(tabs.getByRole("link", { name: "Deleted while away" })).toHaveCount(0);
});

test("a chart whose statement writes is refused when it is run", async ({ page }) => {
  // Saved by hand in the config's own shape: what a file edited by anyone, or an import, could hold.
  const created = await page.request.post(`${rpc}ChartService/CreateChart`, {
    data: {
      chart: {
        title: "A chart that writes",
        connection: savedConnectionName,
        sql: "DELETE FROM e2e.customers RETURNING name, id",
        spec: { type: "CHART_TYPE_BAR", x: "name", y: ["id"] },
        saved: true,
      },
    },
  });
  const { chart } = await created.json();
  await page.goto(`/charts/${chart.id}`);
  await expect(page.getByText("The chart's statement failed")).toBeVisible();
  await expect(page.getByText("read-only transaction")).toBeVisible();
  await expect(page.locator("wa-chart")).toHaveCount(0);

  await page.getByRole("button", { name: "See the statement" }).click();
  await expect(page.getByRole("tab", { name: "Statement" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await page.getByRole("button", { name: "Open in a query tab" }).click();
  await page.waitForURL(/\/q\//);
  await runQuery(page, "SELECT count(*) AS customers FROM e2e.customers");
  await expect(page.getByRole("gridcell", { name: "120" })).toBeVisible();
});

test("a saved connection's delete names its saved queries, dashboards, and charts, which go with it", async ({
  page,
}) => {
  const name = "kept-with";
  await forget(page, name);
  for (const { id } of await listed(page, "SavedQueryService/ListSavedQueries", "savedQueries")) {
    await page.request.post(`${rpc}SavedQueryService/DeleteSavedQuery`, { data: { id } });
  }
  await page.request.post(`${rpc}ConfigService/CreateSavedConnection`, {
    data: { connection: { name, url: databaseURL } },
  });
  const sql = "SELECT name, id FROM e2e.customers ORDER BY id LIMIT 2";
  const chart = async (title: string, saved: boolean): Promise<string> => {
    const spec = { type: "CHART_TYPE_BAR", x: "name", y: ["id"] };
    const created = await page.request.post(`${rpc}ChartService/CreateChart`, {
      data: { chart: { title, connection: name, sql, spec, saved } },
    });
    return (await created.json()).chart.id;
  };
  const kept = await chart("Kept", true);
  await chart("In memory", false);
  await page.request.post(`${rpc}DashboardService/CreateDashboard`, {
    data: {
      dashboard: { title: "Board", connection: name, tiles: [{ chartId: kept }], saved: true },
    },
  });
  const query = (savedQuery: object) =>
    page.request.post(`${rpc}SavedQueryService/CreateSavedQuery`, { data: { savedQuery } });
  await query({ name: "Its own", connection: name, sql });
  // A query of every connection is no connection's, and stays.
  const everywhere = (await (await query({ name: "Everywhere", sql })).json()).savedQuery.id;

  await page.goto("/connect");
  await more(page, name, "Delete");
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog).toContainText(
    `${name} leaves the config file, with its password. Its 1 saved query, 1 dashboard, and 2 charts go with it. A database it has open stays open.`,
  );
  await dialog.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(toast(page, `Deleted ${name}`)).toBeVisible();
  const file = configFile();
  expect(file.connections?.map((c) => c.name)).not.toContain(name);
  expect(keyringFile()).not.toHaveProperty(name);
  expect(file.savedQueries).toMatchObject([{ id: everywhere, name: "Everywhere" }]);
  expect(savedDashboards()).toEqual([]);
  expect(savedCharts()).toEqual([]);
  expect(await listed(page, "ChartService/ListCharts", "charts")).toEqual([]);
  await page.request.post(`${rpc}SavedQueryService/DeleteSavedQuery`, {
    data: { id: everywhere },
  });
});
