import { expect, test } from "@playwright/test";

import {
  addColumn,
  advancedSettings,
  answerLicense,
  askReporting,
  connect,
  connectionSwitch,
  discardPending,
  expectAccessible,
  flip,
  lockChain,
  moreOptions,
  openDialog,
  pickColor,
  openSupport,
  openTable,
  pendingBar,
  runQuery,
  serverActivity,
  stageEdit,
  structureBar,
} from "./helpers";

// Each settings page is named in the list as its own heading names it.
const settingsPages = ["General", "AI clients", "Privacy", "Config file"];

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`in the ${colorScheme} scheme`, () => {
    test.use({ colorScheme });

    test("the connect screen and the license dialog", async ({ page }) => {
      await page.goto("/connect");
      await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
      await expectAccessible(page, "the connect screen");

      await page.getByRole("button", { name: "License", exact: true }).click();
      await expect(page.getByRole("dialog")).toBeVisible();
      await expectAccessible(page, "the license dialog");

      // A license's text scrolls inside its fold.
      const text = page.locator("wa-dialog[open] wa-details.license-text").first();
      await text.click();
      await expect(text.getByRole("heading", { name: "Acceptance" })).toBeVisible();
      await expectAccessible(page, "a license's text");
    });

    test("the license dialog's key card and its Buy button", async ({ page }) => {
      await answerLicense(page, { state: "LICENSE_STATE_NONCOMMERCIAL" });
      await page.goto("/connect");
      await page.getByRole("button", { name: "License", exact: true }).click();
      const dialog = page.locator("wa-dialog[open]");
      await dialog.getByRole("radio", { name: /^License key/ }).click();
      await expect(dialog.getByRole("link", { name: "Buy a license key" })).toBeVisible();
      await expectAccessible(page, "the license dialog with License key chosen");
    });

    test("the reporting screen and the support form", async ({ page }) => {
      await askReporting(page);
      await page.goto("/connect");
      const asked = openDialog(page, "Crash reports, usage, and updates");
      await asked.getByText("Exactly what is sent").click();
      await expect(asked.getByText(/^Neither carries your license key/)).toBeVisible();
      await expectAccessible(page, "the reporting screen");
      await page.keyboard.press("Escape");
      await expect(asked).toHaveCount(0);

      const form = await openSupport(page, "Report a bug");
      await form.getByText("Show the log").click();
      await expect(form.getByLabel("The log")).toBeVisible();
      await expectAccessible(page, "the support form");
    });

    test("the docs, their capability table, and their search", async ({ page }) => {
      await page.goto("/docs/capabilities");
      await expect(page.getByRole("heading", { level: 1, name: "Capabilities" })).toBeVisible();
      await expectAccessible(page, "the capabilities page");

      await page.goto("/docs/ai-clients");
      await expect(page.getByRole("heading", { level: 1, name: "AI clients" })).toBeVisible();
      await expectAccessible(page, "a docs page whose code scrolls sideways");

      await page.goto("/docs/sql-editor");
      await expect(page.getByRole("heading", { level: 1, name: "SQL editor" })).toBeVisible();
      await expectAccessible(page, "a docs page");

      await page.keyboard.press("Control+k");
      await page.getByRole("combobox", { name: "Search the docs" }).fill("commit");
      await expect(page.getByRole("option").first()).toBeVisible();
      await expectAccessible(page, "the docs' search");
    });

    test("the connection form", async ({ page }) => {
      await page.goto("/connect/new");
      await expect(page.getByRole("heading", { name: "New connection" })).toBeVisible();
      await expectAccessible(page, "the connection form");

      await page.goto("/connect");
      await page
        .getByRole("button", { name: /^More for / })
        .first()
        .click();
      await expect(page.getByRole("menuitem", { name: "Duplicate" })).toBeVisible();
      await expectAccessible(page, "a saved connection's menu");
    });

    test("a connection's color and its confirm before a write", async ({ page }) => {
      await page.goto("/connect/new");
      await moreOptions(page);
      await flip(page, "Confirm writes");
      await pickColor(page, "Yellow");
      await expectAccessible(page, "the connection form's color and Confirm writes");

      // A color is read under black or under white: one of each.
      for (const color of ["Yellow", "Red"]) {
        await connect(page, { confirmWrites: true, color });
        await connectionSwitch(page).click();
        await expect(page.getByRole("menuitem", { name: "Disconnect" })).toBeVisible();
        await expectAccessible(page, `the top bar and the open connections in ${color}`);
        await page.keyboard.press("Escape");
        await expect(page.getByRole("menuitem", { name: "Disconnect" })).toBeHidden();
      }

      await runQuery(page, "DELETE FROM e2e.scratch WHERE false");
      const ask = openDialog(page, "Run 1 statement that may write");
      await expect(ask.getByRole("button", { name: "Run it" })).toBeVisible();
      await expectAccessible(page, "the confirm before a write");
      await ask.getByRole("button", { name: "Cancel" }).click();
      await expect(ask).toHaveCount(0);
    });

    test("the settings pages and an import's choices", async ({ page }) => {
      await page.goto("/settings");
      for (const name of settingsPages) {
        await page.getByRole("link", { name, exact: true }).click();
        await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
        if (name === "General") {
          // The fold of what is seldom changed is scanned open, with something typed and not saved.
          await advancedSettings(page);
          await page.getByRole("textbox", { name: "Shutdown timeout" }).fill("soon");
          await page.getByRole("button", { name: "Save", exact: true }).click();
          await expect(page.getByText(/^Shutdown timeout must be a duration/)).toBeVisible();
        }
        await expectAccessible(page, `the ${name} settings`);
        if (name === "General") {
          await page.getByRole("button", { name: "Discard", exact: true }).click();
        }
      }

      // Reading a file changes nothing, so this is safe on the server every spec shares.
      await page.locator("wa-file-input input[type=file]").setInputFiles({
        name: "dbselect-config.json",
        mimeType: "application/json",
        buffer: Buffer.from(
          JSON.stringify({
            poolSize: 2,
            connections: [{ name: "from-a-file", url: "postgres://h/d" }],
          }),
        ),
      });
      await expect(page.getByRole("checkbox", { name: /from-a-file/ })).toBeVisible();
      await expectAccessible(page, "an import's choices");
    });

    // The workspace's scans are two tests, since a tier is as long as its longest test: eleven scans in one
    // took 30 s alone and 47 s on a busy machine (2026-11-27).
    test("a query's results, a table's rows, and a value in the cell viewer", async ({ page }) => {
      test.slow();
      await connect(page);
      await runQuery(page, "SELECT id, name, active FROM e2e.customers ORDER BY id LIMIT 3");
      await expect(page.getByText("SELECT 3")).toBeVisible();
      await expectAccessible(page, "a query's results");

      await page.getByRole("radio", { name: "Chart" }).click();
      await expect(page.locator("wa-chart canvas")).toBeVisible();
      await expectAccessible(page, "a result's chart");

      await openTable(page, "e2e", "customers");
      await expect(page.getByText("customer_001")).toBeVisible();
      await expectAccessible(page, "a table's rows");

      // Pending changes, which nothing here commits: an edited cell, a deleted row, a new row, and their SQL.
      await stageEdit(page, "customer_001", "renamed");
      await page.getByText("customer_002", { exact: true }).click({ button: "right" });
      await page.getByRole("menuitem", { name: "Delete row" }).click();
      await page.getByRole("button", { name: "Insert", exact: true }).click();
      await page.getByRole("button", { name: "Insert row" }).click();
      const bar = pendingBar(page);
      await bar.getByRole("button", { name: "SQL" }).click();
      await expect(bar.getByLabel("Statements of the pending changes")).toContainText(
        "DELETE FROM",
      );
      await expectAccessible(page, "a table's pending changes");
      await discardPending(page, bar);

      // A file's columns and first rows, which nothing here imports.
      await page.getByRole("button", { name: "Import", exact: true }).click();
      const dialog = page.locator("wa-dialog[open]");
      await dialog.locator("wa-file-input input[type=file]").setInputFiles({
        name: "customers.csv",
        mimeType: "text/csv",
        buffer: Buffer.from("name,email,note\nscanned,scanned@example.com,\n"),
      });
      await expect(dialog.getByRole("cell", { name: "scanned@example.com" }).last()).toBeVisible();
      await expectAccessible(page, "the import dialog");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).not.toBeVisible();

      // A JSON value read and then edited into one that is not JSON, which nothing here saves.
      await openTable(page, "e2e", "documents");
      await page
        .getByRole("row")
        .filter({ hasText: "to-read" })
        .getByText("9007199254740993")
        .click();
      const viewer = page.locator("wa-drawer.cell-viewer");
      const value = viewer.getByRole("textbox", { name: "doc" });
      await expect(value).toContainText('"id": 9007199254740993,');
      await expectAccessible(page, "a JSON value in the cell viewer");
      await viewer.getByRole("button", { name: "Edit" }).click();
      await value.click();
      await page.keyboard.press("ControlOrMeta+End");
      await page.keyboard.press("Backspace");
      await expect(viewer.getByText(/^Line 1, column/)).toBeVisible();
      await expectAccessible(page, "a JSON value being edited");
      await viewer.getByRole("button", { name: "Cancel" }).click();
      await page.keyboard.press("Escape");
      await expect(viewer).not.toBeVisible();
    });

    test("a table's structure, a new table, and the activity view", async ({ page }) => {
      test.slow();
      await connect(page);
      const dialog = page.locator("wa-dialog[open]");
      await openTable(page, "e2e", "customers");
      await page.getByRole("tab", { name: "Structure" }).click();
      await expect(page.getByRole("heading", { name: /Columns/ })).toBeVisible();
      await expectAccessible(page, "a table's structure");

      // Pending structure changes, which nothing here applies, and the forms that make them.
      await addColumn(page, "extra", "text");
      await page.getByRole("button", { name: "Drop column note" }).click();
      const structure = structureBar(page);
      await structure.getByRole("button", { name: "SQL" }).click();
      await expect(
        structure.getByLabel("Statements of the pending structure changes"),
      ).toContainText("DROP COLUMN");
      await expectAccessible(page, "a table's pending structure changes");
      await page.getByRole("button", { name: "Edit column name" }).click();
      await expect(
        page.locator("wa-drawer[open]").getByRole("textbox", { name: "Type" }),
      ).toBeVisible();
      await expectAccessible(page, "the column drawer");
      await page.locator("wa-drawer[open]").getByRole("button", { name: "Cancel" }).click();
      await page.getByRole("button", { name: "Add key" }).click();
      await expect(dialog.getByRole("radiogroup", { name: "Kind" })).toBeVisible();
      await expectAccessible(page, "the key dialog");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await discardPending(page, structure);
      await page.getByRole("button", { name: "New table" }).click();
      await dialog.getByRole("textbox", { name: "Table name" }).fill("scanned");
      await expect(dialog.getByLabel("Statement")).toContainText("CREATE TABLE");
      await expectAccessible(page, "the new table dialog");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).not.toBeVisible();

      // The view is scanned with a lock chain in it, so a waiter's links and a blocker's count are too.
      const chain = await lockChain();
      try {
        await serverActivity(page);
        await expect(
          page.getByRole("button", { name: `Show session ${chain.waiter}` }),
        ).toBeVisible();
        // Refreshing is paused so no row changes under axe.
        await page.getByRole("button", { name: "Pause auto-refresh" }).click();
        await expectAccessible(page, "the activity view");
      } finally {
        await chain.release();
      }
    });
  });
}
