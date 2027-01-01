import { writeFileSync } from "node:fs";

import { expect, test, type Page } from "@playwright/test";

import { savedConnectionName } from "../playwright.config";
import { configFile, currentSettings, managed, putSettings } from "./config";
import { connectSaved, expectAccessible, sidebarView, toast } from "./helpers";

interface FiledChart {
  id: string;
  title: string;
  sql: string;
  byAI?: boolean;
}

const orders = "SELECT n AS day, n * 3 AS orders\nFROM generate_series(1, 7) AS n\nORDER BY n";
const refunds = "SELECT n AS day, n AS refunds FROM generate_series(1, 7) AS n ORDER BY n";
const visits = "SELECT n AS day, n * 9 AS visits FROM generate_series(1, 7) AS n ORDER BY n";

const chart = (id: string, title: string, sql: string, y: string) => ({
  id,
  title,
  connection: savedConnectionName,
  sql,
  type: "bar",
  x: "day",
  y: [y],
  created: "2026-11-14T12:00:00Z",
});

const filed = (id: string) =>
  ((configFile().charts ?? []) as FiledChart[]).find((c) => c.id === id);

/** keep writes charts and a dashboard into the config file, as dbSelect 1.2.0 left them there. */
async function keep(page: Page, charts: object[], dashboards: object[] = []) {
  writeFileSync(managed().config, JSON.stringify({ ...configFile(), charts, dashboards }));
  // The app takes up a file changed by hand as it next saves it.
  await putSettings(page, await currentSettings(page));
}

/**
 * holdNothing answers a chart's run as a database does that cannot hold a statement to reading, until its author is
 * known. failing are those its AI login, which there then is one of, may not read.
 */
async function holdNothing(page: Page, failing: string[] = []) {
  await page.route("**/dbselect.v1.ChartService/RunChart", async (route) => {
    const { id } = route.request().postDataJSON() as { id: string };
    if (filed(id)?.byAI === false) {
      return route.continue();
    }
    const asLogin = failing.includes(id);
    return route.fulfill({
      status: 400,
      json: {
        code: "failed_precondition",
        message: asLogin
          ? "The SELECT permission was denied on the object 'visits', database 'shop', schema 'dbo'."
          : "this chart was saved before dbSelect 1.3.0",
        // as_ai_login, the message's one field, true or false.
        details: [{ type: "dbselect.v1.ChartUnclaimed", value: asLogin ? "CAE" : "CAA" }],
      },
    });
  });
}

/** connected opens the saved connection, and is the open one's id. */
async function connected(page: Page): Promise<string> {
  await connectSaved(page, savedConnectionName);
  return new URL(page.url()).pathname.split("/")[2] ?? "";
}

/** looks checks what is shown in both schemes, at a desk's width and a phone's. */
async function looks(page: Page, what: string, within?: string) {
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme });
    for (const width of [390, 1280]) {
      await page.setViewportSize({ width, height: 800 });
      await expectAccessible(page, `${what}, ${colorScheme}, ${width} wide`, within);
      const shots = process.env.DBSELECT_SHOTS;
      if (shots) {
        const name = `${what} ${colorScheme} ${width}`.toLowerCase().replace(/\W+/g, "-");
        await page.screenshot({ path: `${shots}/${name}.png` });
      }
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
      ).toBeLessThanOrEqual(0);
    }
  }
}

test.afterEach(async ({ page }) => keep(page, []));

test("a chart from before its author was kept waits, and is claimed once", async ({ page }) => {
  await keep(page, [chart("0d01", "Orders", orders, "orders")]);
  await holdNothing(page);
  const id = await connected(page);
  await page.goto(`/c/${id}/chart/0d01`);

  const asked = page.getByRole("region", { name: "Whose statement this is" });
  await expect(asked.getByRole("heading", { name: "Is this statement yours?" })).toBeVisible();
  await expect(asked.getByRole("region", { name: "The statement to run" })).toHaveText(orders);
  const mine = asked.getByRole("button", { name: "It's mine" });
  // A click that was on its way to something else is no answer.
  await mine.click({ force: true });
  expect(filed("0d01")?.byAI).toBeUndefined();
  await looks(page, "A chart that waits");

  await mine.click();
  await expect(page.locator("wa-chart")).toBeVisible();
  await expect(asked).toHaveCount(0);
  expect(filed("0d01")?.byAI).toBe(false);
  await page.reload();
  await expect(page.locator("wa-chart")).toBeVisible();
});

test("a chart that failed as the AI login says so, and is claimed there", async ({ page }) => {
  await keep(page, [chart("0d03", "Visits", visits, "visits")]);
  await holdNothing(page, ["0d03"]);
  const id = await connected(page);
  await page.goto(`/c/${id}/chart/0d03`);

  await expect(page.getByRole("alert")).toContainText("SELECT permission was denied");
  const asked = page.getByRole("region", { name: "Whose statement this is" });
  await expect(asked).toContainText("it ran as the connection's AI login");
  await expect(asked.getByRole("region", { name: "The statement to run" })).toHaveText(visits);
  await looks(page, "A chart that failed as the AI login");

  // What changed behind the window is not what was seen.
  await keep(page, [chart("0d03", "Visits", visits.replace("n * 9", "n * 8"), "visits")]);
  await asked.getByRole("button", { name: "It's mine" }).click();
  await expect(asked.getByRole("region", { name: "The statement to run" })).toContainText("n * 8");
  expect(filed("0d03")?.byAI).toBeUndefined();

  await asked.getByRole("button", { name: "It's mine" }).click();
  await expect(page.locator("wa-chart")).toBeVisible();
  expect(filed("0d03")?.byAI).toBe(false);
});

test("a chart drawn as the AI login says whose rows they are", async ({ page }) => {
  await keep(
    page,
    [chart("0d01", "Orders", orders, "orders")],
    [
      {
        id: "b001",
        title: "Morning",
        connection: savedConnectionName,
        tiles: [{ chart: "0d01" }],
      },
    ],
  );
  await page.route("**/dbselect.v1.ChartService/RunChart", async (route) => {
    const answer = await route.fetch();
    const json = (await answer.json()) as object;
    return route.fulfill({
      response: answer,
      json: filed("0d01")?.byAI === undefined ? { ...json, asAiLogin: true } : json,
    });
  });
  const id = await connected(page);
  await page.goto(`/c/${id}/dashboard/b001`);
  await expect(page.locator("wa-chart")).toBeVisible();
  await expect(page.getByText("only what the connection's AI login may read")).toBeVisible();

  await page.goto(`/c/${id}/chart/0d01`);
  await expect(page.locator("wa-chart")).toBeVisible();
  const said = page.getByText("These are the rows the connection's AI login may read");
  await expect(said).toBeVisible();
  await looks(page, "A chart drawn as the AI login");
  await page.getByRole("button", { name: "See the statement" }).click();
  await page.getByRole("button", { name: "It's mine" }).click();
  await expect(said).toHaveCount(0);
  expect(filed("0d01")?.byAI).toBe(false);
});

test("a save of a statement that was replaced behind the window makes it nobody's", async ({
  page,
}) => {
  await keep(page, [chart("0d01", "Orders", orders, "orders")]);
  const id = await connected(page);
  await page.goto(`/c/${id}/chart/0d01`);
  await expect(page.locator("wa-chart")).toBeVisible();
  // Another window, or an import, writes the customer's own in its place.
  await keep(page, [{ ...chart("0d01", "Orders", refunds, "refunds"), byAI: false }]);
  await page.getByRole("textbox", { name: "Chart title" }).fill("Renamed");
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(toast(page, "Saved Renamed")).toBeVisible();
  expect(filed("0d01")?.sql).toBe(orders);
  expect(filed("0d01")?.byAI).toBeUndefined();
});

test("a dashboard's charts are claimed together, each beside its statement", async ({ page }) => {
  await keep(
    page,
    [
      chart("0d01", "Orders", orders, "orders"),
      chart("0d02", "Refunds", refunds, "refunds"),
      chart("0d03", "Visits", visits, "visits"),
      { ...chart("0d04", "Mine", orders, "orders"), byAI: false },
    ],
    [
      {
        id: "b001",
        title: "Morning",
        connection: savedConnectionName,
        tiles: ["0d01", "0d02", "0d03", "0d04"].map((c) => ({ chart: c })),
      },
    ],
  );
  await holdNothing(page, ["0d03"]);
  const id = await connected(page);
  await page.goto(`/c/${id}/dashboard/b001`);

  const tile = (name: string) => page.getByRole("article", { name });
  await expect(tile("Mine").locator("wa-chart")).toBeVisible();
  await expect(tile("Orders")).toContainText("Is its statement yours?");
  await expect(tile("Visits")).toContainText("The statement failed as the connection's AI login");
  await expect(page.getByText("3 charts here were saved before dbSelect noted")).toBeVisible();
  await looks(page, "A dashboard that waits");

  await tile("Orders").getByRole("button", { name: "See the statement…" }).click();
  const dialog = page.locator("wa-dialog[open]");
  for (const [name, sql] of [
    ["Orders", orders],
    ["Refunds", refunds],
    ["Visits", visits],
  ] as const) {
    await expect(dialog.getByRole("region", { name: `The statement of ${name}` })).toHaveText(sql);
    await expect(dialog.getByRole("checkbox", { name })).not.toBeChecked();
  }
  await expect(dialog.getByRole("button", { name: "None checked" })).toBeDisabled();
  await looks(page, "The dialog of a dashboard's statements", "wa-dialog[open]");

  await dialog.getByRole("checkbox", { name: "Refunds" }).press("Space");
  await dialog.getByRole("button", { name: "1 statement is mine" }).click();
  await expect(toast(page, "1 chart now runs as your login")).toBeVisible();
  await expect(tile("Refunds").locator("wa-chart")).toBeVisible();
  expect(filed("0d01")?.byAI).toBeUndefined();
  expect(filed("0d02")?.byAI).toBe(false);

  await page.getByRole("button", { name: "See their statements…" }).click();
  await dialog.getByRole("button", { name: "Check all 2" }).click();
  await dialog.getByRole("button", { name: "2 statements are mine" }).click();
  await expect(tile("Orders").locator("wa-chart")).toBeVisible();
  await expect(tile("Visits").locator("wa-chart")).toBeVisible();
  await expect(page.getByText("saved before dbSelect noted")).toHaveCount(0);
  expect([filed("0d01")?.byAI, filed("0d03")?.byAI]).toEqual([false, false]);
});

test("a database that holds a statement to reading asks nothing of an old chart", async ({
  page,
}) => {
  await keep(page, [chart("0d01", "Orders", orders, "orders")]);
  const id = await connected(page);
  await page.goto(`/c/${id}/chart/0d01`);
  await expect(page.locator("wa-chart")).toBeVisible();
  await page.getByRole("tab", { name: "Statement" }).click();
  await expect(page.getByRole("button", { name: "It's mine" })).toHaveCount(0);
  await expect(page.getByText("Written by")).toHaveCount(0);
  expect(filed("0d01")?.byAI).toBeUndefined();
});

test("the top bar says an AI client's queries are refused, and makes a login", async ({ page }) => {
  await keep(page, []);
  const service = "/dbselect.v1.ConfigService/";
  const entry = async () =>
    (
      await (
        await page.request.post(`${service}GetSavedConnection`, {
          data: { name: savedConnectionName },
        })
      ).json()
    ).connection;
  const was = await entry();
  const put = (connection: object) =>
    page.request.post(`${service}UpdateSavedConnection`, {
      data: { name: savedConnectionName, connection },
    });
  await put({ ...was, mcpAccess: "MCP_ACCESS_READ_ONLY" });
  try {
    await page.route("**/dbselect.v1.DbSelectService/CheckAiReadOnly**", (route) =>
      route.fulfill({
        json: {
          refused: true,
          server: "takes no XA transaction, as a Galera cluster takes none",
          login: "it has INSERT on `shop`.*",
        },
      }),
    );
    await connected(page);
    await sidebarView(page, "Saved");
    const chip = page.getByRole("button", { name: "AI read-only: refused" });
    await expect(chip).toBeVisible();
    await looks(page, "The top bar of a login that may write");
    await chip.click();
    const dialog = page.locator("wa-dialog[open]");
    await expect(dialog.getByRole("textbox", { name: "Login" })).toBeVisible();
    await expect(dialog).toContainText("This one can do more: it has INSERT on `shop`.*.");
    await looks(page, "The dialog of a login that may write", "wa-dialog[open]");
  } finally {
    await put(was);
  }
});
