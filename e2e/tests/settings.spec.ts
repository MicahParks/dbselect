import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

import { expect, type Page, test } from "@playwright/test";

import {
  databaseURL,
  managedConfigPath,
  savedConnectionName,
  savedSQLiteName,
  toolsDir,
} from "../playwright.config";
import { configFile, currentSettings, forget, keyringFile, putSettings } from "./config";
import {
  advancedSettings,
  appMenu,
  connectSaved,
  databaseTools,
  expectAccessible,
  openDialog,
  openTable,
  pagerRange,
  runQuery,
  searchPalette,
  settingsFold,
  toast,
  toastGone,
  toolDialog,
} from "./helpers";

/** bar is the General page's bar: Save, what is unsaved, and under More the way back to the defaults. */
function bar(page: Page) {
  return page.getByRole("toolbar", { name: "Save General" });
}

// Each test puts back the settings it found, so one that fails partway leaves the specs after it none of its own.
let found: Record<string, unknown>;
test.beforeEach(async ({ page }) => {
  found = await currentSettings(page);
});
test.afterEach(async ({ page }) => {
  await putSettings(page, found);
});

test("a limit applies as it is saved, and goes back to its default", async ({ page }) => {
  await page.goto("/settings");
  await expect(page.getByText(managedConfigPath)).toBeVisible();
  await expect(page.getByText(/^dbSelect \d+\.\d+\.\d+, released /)).toBeVisible();
  const rows = page.getByRole("spinbutton", { name: "Rows per page" });
  const save = page.getByRole("button", { name: "Save", exact: true });
  const toDefault = page.getByRole("button", { name: "Reset Rows per page to 25" });
  await expect(rows).toHaveValue("25");
  await expect(save).toBeDisabled();
  await expect(bar(page)).toContainText("Everything is saved");
  await expect(toDefault).toHaveCount(0);

  // What is typed and not saved is counted in the bar, and a value off its default has its way back beside it.
  await rows.fill("10");
  await page.getByRole("textbox", { name: "Request timeout" }).fill("90s");
  await expect(bar(page)).toContainText("2 unsaved");
  await expect(toDefault).toBeVisible();
  await save.click();
  await expect(toast(page, "Settings saved")).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Request timeout" })).toHaveValue("1m30s");
  await expect(save).toBeDisabled();
  await expect(bar(page)).toContainText("Everything is saved");
  await expect(toDefault).toBeVisible();
  expect(configFile()).toMatchObject({ defaultPageSize: 10, queryTimeout: "1m30s" });

  await connectSaved(page, savedSQLiteName);
  await openTable(page, "main", "e2e_customers");
  await expect(page.getByText("customer_010")).toBeVisible();
  await expect(page.getByText("customer_011")).toHaveCount(0);

  // A value that cannot be read is said under its own field, which takes the keyboard, and nothing is sent.
  await appMenu(page, "Settings");
  const connectTimeout = page.getByRole("textbox", { name: "Connect timeout" });
  await connectTimeout.fill("soon");
  await save.click();
  await expect(
    page.getByText("Connect timeout must be a duration such as 30s, 5m, or 1h."),
  ).toBeVisible();
  await expect(bar(page)).toContainText("1 problem");
  await expect(connectTimeout).toBeFocused();

  // So is one the config file's rules refuse.
  const poolSize = page.getByRole("spinbutton", { name: "Connections per database" });
  await poolSize.fill("0");
  await connectTimeout.fill("10s");
  await save.click();
  await expect(page.getByText("poolSize must be at least 1, got 0")).toBeVisible();
  await expect(poolSize).toBeFocused();

  // Leaving with something unsaved asks first.
  await page.getByRole("link", { name: "Privacy", exact: true }).click();
  const leaving = openDialog(page, "Leave without saving?");
  await expect(leaving).toContainText("1 change to General is not saved");
  await leaving.getByRole("button", { name: "Cancel" }).click();
  await expect(leaving).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "General", exact: true })).toBeVisible();

  await bar(page).getByRole("button", { name: "More", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Reset to defaults/ }).click();
  await expect(rows).toHaveValue("25");
  await expect(toDefault).toHaveCount(0);
  await toastGone(page, "Settings saved");
  await save.click();
  await expect(toast(page, "Settings saved")).toBeVisible();
  expect(configFile()).not.toHaveProperty("defaultPageSize");
  expect(configFile()).not.toHaveProperty("queryTimeout");
});

test("a query keeps the rows the setting says, a page of them at a time", async ({ page }) => {
  await putSettings(page, { ...found, maxQueryRows: 10500 });
  await connectSaved(page, savedConnectionName);
  await runQuery(page, "SELECT n, 10500 - n AS back FROM generate_series(1, 20000) AS n");
  const result = page.getByRole("toolbar", { name: "Result" });
  await expect(result).toContainText("10,500+ rows");
  await expect(result.getByRole("button", { name: "first 10,500 shown" })).toBeVisible();
  await expect(pagerRange(page)).toHaveText("1–10,000 of 10,500");

  // A sort orders every row kept, a number by its value, and the pages follow it.
  const rows = page.getByRole("grid").getByRole("row");
  await page.getByRole("columnheader", { name: /^back/ }).click();
  await expect(rows.nth(1).getByRole("gridcell", { name: "10,500", exact: true })).toBeVisible();
  await expect(rows.nth(3).getByRole("gridcell", { name: "10,498", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Next page" }).click();
  await expect(pagerRange(page)).toHaveText("10,001–10,500 of 10,500");
  await expect(rows.nth(1).getByRole("gridcell", { name: "500", exact: true })).toBeVisible();
  await expectAccessible(page, "a result of several pages");

  // An export is every row kept, in the order shown, not the page.
  await result.getByRole("button", { name: "Export" }).click();
  const downloaded = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: "Download CSV" }).click();
  const lines = readFileSync(await (await downloaded).path(), "utf8").split("\r\n");
  expect(lines).toHaveLength(10502);
  expect(lines.slice(0, 3)).toEqual(["n,back", "10500,0", "10499,1"]);
  expect(lines[10500]).toBe("1,10499");

  // The palette counts them all too.
  await searchPalette(page, "Count all");
  await expect(page.getByRole("option", { name: /^Count all/ })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await page.keyboard.press("Enter");
  await expect(result).toContainText("20,000 rows");
  await expect(result).toContainText("SELECT 20000");
  await expect(result.getByText("first 10,500 shown")).toBeVisible();
});

test("a start-only setting is saved and waits for a restart", async ({ page }) => {
  await page.goto("/settings");
  await advancedSettings(page);
  const restart = page.getByText("Restart dbSelect to apply what was saved.");
  const sweep = page.getByRole("textbox", { name: "Session sweep interval" });
  const save = page.getByRole("button", { name: "Save", exact: true });
  const running = await sweep.inputValue();
  await expect(restart).toHaveCount(0);

  await sweep.fill("2m");
  await save.click();
  await expect(restart).toBeVisible();
  await expect(page.getByText("restart to apply")).toBeVisible();
  expect(configFile()).toMatchObject({ sessionSweepInterval: "2m" });
  await page.getByRole("link", { name: "AI clients", exact: true }).click();
  await expect(page.getByRole("heading", { name: "AI clients", exact: true })).toBeVisible();
  await expect(restart).toBeVisible();

  // The fold opens by itself on a page that holds something of its own in it.
  await page.getByRole("link", { name: "General", exact: true }).click();
  await expect(settingsFold(page, "Advanced timeouts")).toHaveAttribute("open");
  await sweep.fill(running);
  await save.click();
  await expect(restart).toHaveCount(0);
});

test("a database tool's path is saved, said to be no program where it is none, and given back to the search", async ({
  page,
}) => {
  const shim = join(toolsDir, "pg_dump");
  await page.goto("/settings");
  const tools = await databaseTools(page);
  const path = tools.getByRole("textbox", { name: "pg_dump path", exact: true });
  const save = page.getByRole("button", { name: "Save", exact: true });
  await expect(path).toHaveValue("");

  // A path in the search's place: the tool is found there, with its version.
  await path.fill(shim);
  await expect(bar(page)).toContainText("1 unsaved");
  await save.click();
  await expect(toast(page, "Settings saved")).toBeVisible();
  expect(configFile()).toMatchObject({ toolPaths: { pg_dump: shim } });
  await expect(tools).toContainText(/The path saved here, version \d+/);

  // A path that is no program is kept as it was typed, and the tool is said to be one that cannot run.
  await toastGone(page, "Settings saved");
  await path.fill("/nowhere/pg_dump");
  await save.click();
  await expect(toast(page, "Settings saved")).toBeVisible();
  await expect(tools.getByText("cannot run", { exact: true })).toBeVisible();

  // The Dump dialog says what is wrong with it, and leads back here.
  await connectSaved(page, savedConnectionName);
  const dialog = await toolDialog(page, "Dump…");
  await expect(dialog.getByRole("list", { name: "The database's tools" })).toContainText(
    /pg_dump\s*cannot run/,
  );
  await dialog.getByRole("link", { name: "Database tools in the settings" }).click();
  await page.waitForURL(/\/settings#database-tools$/);
  const linked = settingsFold(page, "Database tools");
  await expect(linked).toHaveAttribute("open");
  await expect(linked.getByRole("textbox", { name: "pg_dump path", exact: true })).toBeInViewport();

  await linked.getByRole("button", { name: "Use the pg_dump one dbSelect finds" }).click();
  await save.click();
  await expect(toast(page, "Settings saved")).toBeVisible();
  expect(configFile().toolPaths ?? {}).not.toHaveProperty("pg_dump");
});

test("AI clients' dump folder is saved as it is applied, and until one is set the page says the dump tool is refused", async ({
  page,
}, testInfo) => {
  const dir = testInfo.outputPath("dumps");
  mkdirSync(dir, { recursive: true });
  await page.goto("/settings/mcp");
  const folder = page.getByRole("textbox", { name: "Dump folder" });
  await expect(folder).toHaveValue("");
  await expect(page.getByText("dump tool refused", { exact: true })).toBeVisible();
  await expect(page.getByText("Until a folder is set, the dump tool is refused.")).toBeVisible();

  await folder.fill(dir);
  await folder.press("Enter");
  await expect(toast(page, `AI clients' dumps go in ${dir}`)).toBeVisible();
  expect(configFile()).toMatchObject({ mcpDumpFolder: dir });
  await expect(page.getByText("dump tool allowed", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Reset Dump folder to none" }).click();
  await folder.press("Enter");
  await expect(toast(page, "AI clients' dump tool is off: it has no folder")).toBeVisible();
  expect(configFile().mcpDumpFolder ?? "").toBe("");
  await expect(page.getByText("dump tool refused", { exact: true })).toBeVisible();
});

test("the passwords in the config file move to the keyring, and their connections still open", async ({
  page,
}) => {
  await forget(page, "in-the-file");
  const target = new URL(databaseURL);
  await page.request.post("/dbselect.v1.ConfigService/CreateSavedConnection", {
    data: {
      connection: {
        name: "in-the-file",
        fields: {
          engine: "ENGINE_POSTGRESQL",
          server: {
            host: target.hostname,
            port: Number(target.port),
            database: target.pathname.slice(1),
            username: target.username,
            password: target.password,
          },
        },
      },
    },
  });
  const inFile = () =>
    (configFile().connections ?? []).filter(
      (c) => "password" in c || new URL(String(c.url ?? "x:")).password !== "",
    ).length;
  const before = inFile();
  expect(before).toBeGreaterThan(0);

  await page.goto("/settings");
  await page.getByRole("link", { name: "Config file", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Passwords" })).toBeVisible();
  await expect(page.getByText(`${before} in the file`, { exact: true })).toBeVisible();
  await expect(
    page.getByText(
      before === 1
        ? "The config file keeps 1 password, in plain text."
        : `The config file keeps ${before} passwords, in plain text.`,
    ),
  ).toBeVisible();
  await page.getByRole("button", { name: "Move them to the system keyring" }).click();
  await expect(
    toast(page, before === 1 ? "Moved 1 password" : `Moved ${before} passwords`),
  ).toBeVisible();
  await expect(page.getByText("The config file keeps no password.")).toBeVisible();
  await expect(page.getByText("none in the file", { exact: true })).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Move them to the system keyring" }),
  ).toBeDisabled();
  expect(inFile()).toBe(0);
  expect(configFile().connections).toContainEqual(
    expect.objectContaining({ name: "in-the-file", passwordStore: "keyring" }),
  );
  expect(keyringFile()).toMatchObject({
    "in-the-file": target.password,
    [savedConnectionName]: databaseURL,
  });

  await connectSaved(page, "in-the-file");
  await connectSaved(page, savedConnectionName);
});
