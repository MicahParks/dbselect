import { writeFileSync } from "node:fs";

import { expect, test } from "@playwright/test";

import { savedSQLiteName } from "../playwright.config";
import {
  answerLicense,
  appMenu,
  askReporting,
  connect,
  connectSaved,
  connectionMenu,
  openDialog,
  openFiles,
  openSupport,
  openTable,
  pendingBar,
  runQuery,
  serverActivity,
  stageEdit,
  toast,
  toolDialog,
  unfold,
} from "./helpers";
import { standIn } from "./stand-in";

const localHosts = ["localhost", "127.0.0.1", "[::1]"];

test("requests nothing from another host", async ({ page }, testInfo) => {
  const site = standIn("app");
  const remote: string[] = [];
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (/^(https?|wss?):$/.test(url.protocol) && !localHosts.includes(url.hostname)) {
      remote.push(url.href);
      return route.abort();
    }
    return route.continue();
  });
  // license.spec.ts saves a key on this server as it runs: the chooser, and its Buy button, show under a free license.
  await answerLicense(page, { state: "LICENSE_STATE_NONCOMMERCIAL" });

  await connect(page);
  await runQuery(page, "SELECT id, name, active FROM e2e.customers ORDER BY id LIMIT 3");
  await expect(page.getByText("SELECT 3")).toBeVisible();
  await page.getByRole("radio", { name: "Chart" }).click();
  await expect(page.locator("wa-chart canvas")).toBeVisible();
  await page.waitForLoadState("networkidle");

  await openTable(page, "e2e", "customers");
  await expect(page.getByText("customer_001")).toBeVisible();
  await stageEdit(page, "customer_001", "renamed");
  await pendingBar(page).getByRole("button", { name: "SQL" }).click();
  await expect(pendingBar(page).getByLabel("Statements of the pending changes")).toContainText(
    "UPDATE",
  );
  await pendingBar(page).getByRole("button", { name: "Discard" }).click();
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Discard" }).click();
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.getByRole("heading", { name: /Columns/ })).toBeVisible();

  await serverActivity(page);
  await page.waitForLoadState("networkidle");
  await connectionMenu(page, "Generate test data…");
  await expect(page.getByRole("heading", { name: /^Test data for / })).toBeVisible();
  await page.waitForLoadState("networkidle");
  await connectionMenu(page, "Scheduled jobs");
  await expect(page.getByRole("heading", { name: "No scheduled jobs here" })).toBeVisible();

  await connectSaved(page, savedSQLiteName);
  await openTable(page, "main", "e2e_customers");
  await expect(page.getByText("customer_001")).toBeVisible();
  await page.waitForLoadState("networkidle");

  const file = testInfo.outputPath("offline.csv");
  writeFileSync(file, "id,name\n1,from a file\n");
  await page.goto("/connect");
  await openFiles(page, [file]);
  await expect(page.getByText("from a file")).toBeVisible();
  await page.getByRole("tab", { name: "Problems" }).click();
  await expect(page.getByText("No problems found")).toBeVisible();
  await page.waitForLoadState("networkidle");
  await connectSaved(page, savedSQLiteName);

  // What a saved connection's menu adds: a compare before its source is picked, and the two dialogs that look
  // for the database's own tools.
  await connectionMenu(page, "Compare schemas…");
  await expect(page.getByRole("heading", { name: "Pick the source schema" })).toBeVisible();
  await connectionMenu(page, "Convert a database…");
  await expect(page.getByRole("heading", { name: "Pick a source" })).toBeVisible();
  for (const item of ["Dump…", "Restore…"] as const) {
    const dialog = await toolDialog(page, item);
    await expect(dialog.getByRole("list", { name: "The database's tools" })).toBeVisible();
    await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(dialog).toHaveCount(0);
  }
  await page.waitForLoadState("networkidle");

  await appMenu(page, "AI writes");
  const writes = openDialog(page, "AI writes");
  await expect(writes.getByText("Nothing waiting")).toBeVisible();
  await writes.getByRole("tab", { name: "Decided" }).click();
  await page.keyboard.press("Escape");
  await expect(writes).toHaveCount(0);
  await page.waitForLoadState("networkidle");

  await askReporting(page);
  await page.goto("/connect");
  const asked = openDialog(page, "Crash reports, usage, and updates");
  await asked.getByText("Exactly what is sent").click();
  await expect(asked.getByText(/^Neither carries your license key/)).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(asked).toHaveCount(0);
  await page.unroute(/\/dbselect\.v1\.ReportingService\/GetReporting\b/);
  await page.waitForLoadState("networkidle");

  // The site's one call the app makes here is the binary's, of the message sent: the window makes none.
  const form = await openSupport(page, "Report a bug");
  await form.getByRole("textbox", { name: /^Title/ }).fill("Offline, but for this");
  await form.getByRole("textbox", { name: /^Text/ }).fill("Sent to the stand-in.");
  for (const fold of ["the app version", "the operating system", "the log"]) {
    await unfold(form, `Show ${fold}`);
    await expect(form.getByLabel(fold.replace(/^the/, "The"))).toBeVisible();
  }
  await form.getByRole("button", { name: "Send" }).click();
  await expect(toast(page, "Sent")).toBeVisible();
  await page.waitForLoadState("networkidle");

  await page.getByRole("button", { name: "License", exact: true }).click();
  const license = page.locator("wa-dialog[open]");
  for (const text of await license.locator("wa-details.license-text").all()) {
    await text.click();
    await expect(text.getByRole("heading", { name: "Acceptance" })).toBeVisible();
  }
  await license.getByRole("radio", { name: /^License key/ }).click();
  await expect(license.getByRole("link", { name: "Buy a license key" })).toHaveAttribute(
    "href",
    "https://dbselect.app/buy",
  );
  await page.waitForLoadState("networkidle");

  await page.goto("/connect/new");
  await expect(page.getByRole("heading", { name: "New connection" })).toBeVisible();
  await page.waitForLoadState("networkidle");

  await page.goto("/settings");
  await expect(page.getByRole("heading", { name: "General", exact: true })).toBeVisible();
  await page.waitForLoadState("networkidle");
  for (const link of ["Snippets", "AI clients", "Privacy", "Config file"]) {
    await page.getByRole("link", { name: link, exact: true }).click();
    await expect(page.getByRole("heading", { name: link, exact: true })).toBeVisible();
    await page.waitForLoadState("networkidle");
    if (link === "Privacy") {
      const sent = page.getByRole("list", { name: "Sent", exact: true });
      await sent.getByText("Show the JSON").first().click();
      await expect(sent.getByLabel(/^The JSON of /).first()).toBeVisible();
    }
  }
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export" }).click();
  await download;
  await page.locator("wa-file-input input[type=file]").setInputFiles({
    name: "dbselect-config.json",
    mimeType: "application/json",
    buffer: Buffer.from(
      JSON.stringify({ connections: [{ name: "from-a-file", url: "postgres://h/d" }] }),
    ),
  });
  await expect(page.getByRole("checkbox", { name: /from-a-file/ })).toBeVisible();
  await page.waitForLoadState("networkidle");

  await page.goto("/docs/capabilities");
  await expect(page.getByRole("heading", { level: 1, name: "Capabilities" })).toBeVisible();
  // The layout listens for the key from its effect, which can run after the heading is drawn.
  const search = page.getByRole("combobox", { name: "Search the docs" });
  await expect(async () => {
    await page.keyboard.press("Control+k");
    await expect(search).toBeVisible({ timeout: 1000 });
  }).toPass();
  await search.fill("ssh");
  await expect(page.getByRole("option").first()).toBeVisible();
  await page.waitForLoadState("networkidle");

  expect(remote).toEqual([]);
  const taken = await site.received();
  expect(taken.map((r) => r.method)).toEqual(taken.map(() => "CreateSupportMessage"));
  expect(
    taken.map((r) => (r.request as { supportMessage: { title: string } }).supportMessage.title),
  ).toContain("Offline, but for this");
});
