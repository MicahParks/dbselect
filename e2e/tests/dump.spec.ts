import { randomBytes } from "node:crypto";
import { existsSync, readFileSync, rmSync } from "node:fs";

import { expect, type Locator, type Page, test } from "@playwright/test";

import { savedConnectionName, savedReadOnlyName, savedSQLiteName } from "../playwright.config";
import {
  connect,
  connectionSwitch,
  connectSaved,
  expectAccessible,
  flip,
  openTable,
  postgres,
  toolDialog,
} from "./helpers";

/** run presses the dialog's action and waits for its tool to stop: what the run came to is then on screen. */
async function run(dialog: Locator, action: "Dump" | "Restore") {
  await dialog.getByRole("button", { name: action, exact: true }).click();
  await expect(dialog.getByRole("group", { name: "Outcome" })).toBeVisible({ timeout: 60_000 });
}

/** close closes a dialog whose tool has stopped. */
async function close(page: Page) {
  await page.keyboard.press("Escape");
  await expect(page.locator("wa-dialog.tool-dialog[open]")).toHaveCount(0);
}

test("PostgreSQL's own tools dump a table to a file that is never replaced, and restore it from the file", async ({
  page,
}, testInfo) => {
  const table = `dumped_${randomBytes(4).toString("hex")}`;
  const file = testInfo.outputPath("table.sql");
  rmSync(file, { force: true });
  await postgres(
    `CREATE TABLE e2e.${table} (id integer PRIMARY KEY, label text NOT NULL);
     INSERT INTO e2e.${table} VALUES (1, 'kept one'), (2, 'kept two'), (3, 'kept three')`,
  );
  try {
    await connectSaved(page, savedConnectionName);
    await openTable(page, "e2e", table);

    // A table's own Dump starts on the table.
    await page.getByRole("button", { name: "Table actions" }).click();
    await page.getByRole("menuitem", { name: /^Dump…/ }).click();
    const dialog = page.locator("wa-dialog.tool-dialog[open]");
    await expect(dialog).toHaveAttribute("label", "Dump dbselect");
    await expect(dialog.getByRole("radio", { name: "Tables" })).toBeChecked();
    await expect(dialog.getByRole("combobox", { name: "Tables to dump" })).toBeVisible();
    await expect(dialog.getByRole("list", { name: "The database's tools" })).toContainText(
      "pg_dump",
    );
    await expect(dialog.getByText("Name the file to dump to.")).toBeVisible();
    // Scanned from its top: axe counts a label scrolled out of the dialog as hidden.
    await expectAccessible(page, "the Dump dialog");
    await dialog.getByRole("radio", { name: /^Plain SQL/ }).click();
    // No GRANT in the file: another spec's login may hold one on the table now and be gone at the restore.
    await flip(page, "Leave out privileges", "checkbox");
    await dialog.getByRole("textbox", { name: /^File/ }).fill(file);
    await run(dialog, "Dump");
    await expect(dialog.getByText(/^Dumped dbselect/)).toBeVisible();
    await expect(dialog).toContainText(file);
    // The command line is the tool's as it ran, with no password in it; its messages are beside it.
    const command = dialog.getByLabel("Command line");
    await expect(command).toContainText("pg_dump");
    await expect(command).toContainText(table);
    await expect(command).toContainText("--no-privileges");
    await expect(command).not.toContainText("PGPASSWORD");
    await expect(dialog.getByRole("log")).toContainText("pg_dump:");
    await expectAccessible(page, "a dump that is done");
    const dumped = readFileSync(file, "utf8");
    expect(dumped).toContain(`CREATE TABLE e2e.${table}`);
    expect(dumped).toContain("kept three");
    await close(page);

    // A path that is typed never replaces a file: the second dump is refused, and the file is as it was.
    const again = await toolDialog(page, "Dump…");
    await again.getByRole("textbox", { name: /^File/ }).fill(file);
    await run(again, "Dump");
    await expect(again.getByRole("alert")).toContainText("already exists");
    expect(readFileSync(file, "utf8")).toBe(dumped);
    await again.getByRole("button", { name: "Back to the options" }).click();
    await expect(again.getByRole("textbox", { name: /^File/ })).toHaveValue(file);
    await again.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(page.locator("wa-dialog.tool-dialog[open]")).toHaveCount(0);

    // Restored from the file, the table is back with its rows.
    await postgres(`DROP TABLE e2e.${table}`);
    const restore = await toolDialog(page, "Restore…");
    await expect(restore).toHaveAttribute("label", "Restore into dbselect");
    await expect(restore.getByText("Restores into")).toBeVisible();
    await restore.getByRole("textbox", { name: /^File/ }).fill(file);
    // The file's name says its format.
    await expect(restore.getByRole("radio", { name: /^Plain SQL/ })).toBeChecked();
    await expectAccessible(page, "the Restore dialog");
    await run(restore, "Restore");
    await expect(restore.getByText(/^Restored into dbselect/)).toBeVisible();
    await expect(restore.getByLabel("Command line")).toContainText("psql");
    expect(await postgres(`SELECT count(*)::int AS rows FROM e2e.${table}`)).toEqual([{ rows: 3 }]);
    await close(page);
  } finally {
    await postgres(`DROP TABLE IF EXISTS e2e.${table}`);
  }
});

test("SQLite's own shell dumps the whole file, and a restore it refuses is said in its words", async ({
  page,
}, testInfo) => {
  const file = testInfo.outputPath("whole.sql");
  rmSync(file, { force: true });
  await connectSaved(page, savedSQLiteName);
  const dialog = await toolDialog(page, "Dump…");
  // SQLite's shell dumps the file or chosen tables: it has no schemas to choose.
  await expect(dialog.getByRole("radio", { name: "Whole database" })).toBeChecked();
  await expect(dialog.getByRole("radio", { name: "Schemas" })).toHaveCount(0);
  await dialog.getByRole("textbox", { name: /^File/ }).fill(file);
  await run(dialog, "Dump");
  await expect(dialog.getByText(/^Dumped /)).toBeVisible();
  await expect(dialog.getByLabel("Command line")).toContainText("sqlite3");
  expect(existsSync(file) && readFileSync(file, "utf8")).toContain("customer_001");
  await close(page);

  // The file makes tables the database already has, so the shell stops at its first statement and keeps nothing.
  const restore = await toolDialog(page, "Restore…");
  await restore.getByRole("textbox", { name: /^File/ }).fill(file);
  await run(restore, "Restore");
  await expect(restore.getByRole("alert")).toContainText(/already exists/);
  await expect(restore.getByRole("button", { name: "Back to the options" })).toBeVisible();
  await close(page);
  await openTable(page, "main", "e2e_customers");
  await expect(page.getByText("customer_001")).toBeVisible();
});

test("a connection that is not saved has no dump, and a read-only session no restore, each saying why", async ({
  page,
}) => {
  const item = (name: RegExp) => page.getByRole("menuitem", { name });
  await connect(page);
  await connectionSwitch(page).click();
  await expect(item(/^Dump…/)).toBeDisabled();
  await expect(item(/^Dump…/)).toContainText("Save the connection to dump it.");
  await expect(item(/^Restore…/)).toContainText("Save the connection to restore into it.");
  await page.keyboard.press("Escape");

  await connectSaved(page, savedReadOnlyName);
  await connectionSwitch(page).click();
  await expect(item(/^Dump…/)).toBeEnabled();
  await expect(item(/^Restore…/)).toBeDisabled();
  await expect(item(/^Restore…/)).toContainText("This session is read-only.");
});
