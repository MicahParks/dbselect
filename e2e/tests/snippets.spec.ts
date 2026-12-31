import { readFileSync } from "node:fs";

import { expect, type Page, test } from "@playwright/test";

import { configFile, currentSettings, putSettings } from "./config";
import { expectAccessible, flip, openDialog, searchPalette, toast, typeSql } from "./helpers";

// Each test puts back what it found: the settings, and no snippet.
let found: Record<string, unknown>;
test.beforeEach(async ({ page }) => {
  found = await currentSettings(page);
});
test.afterEach(async ({ page }) => {
  await putSettings(page, found);
  for (const { id } of await listed(page)) {
    await page.request.post("/dbselect.v1.SnippetService/DeleteSnippet", { data: { id } });
  }
});

async function listed(page: Page): Promise<{ id: string; letters: string }[]> {
  const response = await page.request.post("/dbselect.v1.SnippetService/ListSnippets", {
    data: {},
  });
  return (await response.json()).snippets ?? [];
}

async function write(page: Page, snippet: Record<string, unknown>) {
  const response = await page.request.post("/dbselect.v1.SnippetService/CreateSnippet", {
    data: { snippet },
  });
  expect(response.ok(), await response.text()).toBe(true);
}

const drawer = (page: Page) => page.locator("wa-drawer[open]");
const row = (page: Page, letters: string) =>
  page.locator(".setting").filter({ has: page.getByText(letters, { exact: true }) });

test("a snippet is written, edited, and deleted", async ({ page }) => {
  await page.goto("/settings/snippets");
  await expect(page.getByText(/^You have written none\./)).toBeVisible();

  // The keyboard is in the first field, and Save says why it is off.
  await page.getByRole("button", { name: "New snippet" }).click();
  await expect(page.getByRole("dialog", { name: "New snippet" })).toBeVisible();
  const letters = drawer(page).getByRole("textbox", { name: "Letters" });
  const save = drawer(page).getByRole("button", { name: "Save snippet" });
  await expect(letters).toBeFocused();
  await expect(save).toBeDisabled();
  await expect(drawer(page).getByText("Give it letters.")).toBeVisible();
  await letters.fill("big one");
  await expect(drawer(page).getByText("Letters, digits, and _ only, with no space.")).toBeVisible();
  await letters.fill("select");
  await expect(drawer(page).getByText(/^select is a keyword/)).toBeVisible();
  await letters.fill("big");
  await expect(drawer(page).getByText("Write the query.")).toBeVisible();
  await drawer(page).getByRole("textbox", { name: "Name" }).fill("Big orders");
  await typeSql(page, drawer(page), "SELECT ${columns}\nFROM e2e.orders\nWHERE total > ${1000};");
  await expectAccessible(page, "the snippet's drawer");
  await drawer(page).getByRole("combobox", { name: "Only on" }).click();
  await page.getByRole("option", { name: "PostgreSQL" }).click();
  await page.keyboard.press("Escape");
  await save.click();
  await expect(toast(page, "Saved the snippet big")).toBeVisible();
  await expect(drawer(page)).toHaveCount(0);
  await expect(row(page, "big")).toContainText("Big orders");
  await expect(row(page, "big")).toContainText("SELECT ${columns} …");
  await expect(row(page, "big")).toContainText("PostgreSQL only");
  expect(configFile().snippets).toEqual([
    {
      id: expect.stringMatching(/^\w+$/),
      letters: "big",
      name: "Big orders",
      engines: ["postgresql"],
      sql: "SELECT ${columns}\nFROM e2e.orders\nWHERE total > ${1000};",
    },
  ]);

  // An edit left unsaved is asked about; one saved from the query's own shortcut keeps the snippet's id.
  await page.getByRole("button", { name: "Edit big" }).click();
  await expect(page.getByRole("dialog", { name: "Edit big" })).toBeVisible();
  await expect(letters).toHaveValue("big");
  await letters.fill("huge");
  await drawer(page).getByRole("button", { name: "Cancel" }).click();
  const ask = openDialog(page, "Discard this snippet's edits?");
  await ask.getByRole("button", { name: "Cancel" }).click();
  await expect(ask).toHaveCount(0);
  await expect(letters).toHaveValue("huge");
  const [before] = configFile().snippets as { id: string }[];
  await drawer(page).locator(".cm-content").click();
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(toast(page, "Saved the snippet huge")).toBeVisible();
  await expect(row(page, "huge")).toContainText("Big orders");
  expect(configFile().snippets).toMatchObject([{ id: before!.id, letters: "huge" }]);

  // Closed with nothing typed, the drawer goes without asking, and the button that opened it has the keyboard.
  await page.getByRole("button", { name: "Edit huge" }).click();
  await expect(letters).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(drawer(page)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Edit huge" })).toBeFocused();

  await page.getByRole("button", { name: "Delete huge" }).click();
  const sure = openDialog(page, "Delete the snippet huge?");
  await expect(sure.getByRole("button", { name: "Cancel" })).toBeFocused();
  await sure.getByRole("button", { name: "Delete snippet" }).click();
  await expect(toast(page, "Deleted the snippet huge")).toBeVisible();
  await expect(page.getByText(/^You have written none\./)).toBeVisible();
  expect(configFile().snippets).toBeUndefined();
});

test("two snippets cannot have the same letters", async ({ page }) => {
  await write(page, { letters: "Big", sql: "SELECT 1" });
  await page.goto("/settings");
  await expect(page.getByRole("heading", { name: "General", exact: true })).toBeVisible();
  await searchPalette(page, "snippets");
  await page.getByRole("option", { name: /Settings: Snippets/ }).click();
  await expect(row(page, "Big")).toBeVisible();
  await page.getByRole("button", { name: "New snippet" }).click();
  await typeSql(page, drawer(page), "SELECT 2");
  const letters = drawer(page).getByRole("textbox", { name: "Letters" });
  const save = drawer(page).getByRole("button", { name: "Save snippet" });
  await letters.fill("big");
  await expect(drawer(page).getByText("Big is already one of yours.")).toBeVisible();
  await expect(save).toBeDisabled();
  await letters.fill("late");
  await expect(save).toBeEnabled();

  // One written elsewhere since the list was read: the server refuses, and the drawer keeps what was typed.
  await write(page, { letters: "late", sql: "SELECT 3" });
  await save.click();
  await expect(drawer(page).getByText("The snippet was not saved")).toBeVisible();
  await expect(drawer(page).locator(".cm-content")).toHaveText("SELECT 2");
  await letters.fill("later");
  await save.click();
  await expect(toast(page, "Saved the snippet later")).toBeVisible();
  expect((await listed(page)).map((s) => s.letters)).toEqual(["Big", "late", "later"]);
});

test("a built-in snippet is turned off, and one is copied and replaced", async ({ page }) => {
  await page.goto("/settings/snippets");
  const upd = page.getByRole("switch", { name: "On for upd" });
  await expect(upd).toBeChecked();
  await flip(page, "On for upd");
  await expect(upd).not.toBeChecked();
  await expect.poll(() => configFile().snippetsOff).toEqual(["upd"]);
  await page.reload();
  await expect(upd).not.toBeChecked();
  await flip(page, "On for upd");
  await expect(upd).toBeChecked();
  await expect.poll(() => configFile().snippetsOff).toBeUndefined();

  await page.getByRole("button", { name: "Copy sel to yours" }).click();
  await expect(drawer(page).getByText("This replaces the built-in sel.")).toBeVisible();
  await typeSql(page, drawer(page), "SELECT ${columns} FROM ${table};");
  await drawer(page).getByRole("button", { name: "Save snippet" }).click();
  await expect(toast(page, "Saved the snippet sel")).toBeVisible();
  await expect(page.getByText("replaced by yours")).toBeVisible();
  const sel = page.getByRole("switch", { name: "On for sel" });
  await expect(sel).not.toBeChecked();
  await expect(sel).toBeDisabled();
});

test("the SQL editor's helpers are turned off on the General page", async ({ page }) => {
  await page.goto("/settings");
  const names = {
    completeSnippets: "Snippets",
    completeStar: "Expand * to columns",
    completeJoins: "Joins from foreign keys",
    confirmNoWhere: "Ask before an UPDATE or DELETE with no WHERE",
  };
  const save = page.getByRole("button", { name: "Save", exact: true });
  for (const name of Object.values(names)) {
    await expect(page.getByRole("switch", { name, exact: true })).toBeChecked();
    await flip(page, name);
  }
  await expect(page.getByRole("toolbar", { name: "Save General" })).toContainText("4 unsaved");
  await save.click();
  await expect(toast(page, "Settings saved")).toBeVisible();
  const off = Object.fromEntries(Object.keys(names).map((key) => [key, false]));
  expect(configFile()).toMatchObject(off);

  await page.getByRole("button", { name: "Reset Snippets to on" }).click();
  await expect(page.getByRole("switch", { name: "Snippets", exact: true })).toBeChecked();
  await save.click();
  await expect.poll(() => configFile()).not.toHaveProperty("completeSnippets");
  expect(configFile()).toHaveProperty("confirmNoWhere", false);
});

test("snippets are exported and imported by their own switch", async ({ page }) => {
  await write(page, { letters: "big", sql: "SELECT 1" });
  await page.goto("/settings/transfer");
  const include = page.getByRole("switch", { name: "Include snippets" });
  await expect(include).toBeChecked();
  await expect(page.getByText(/will hold .*your snippets/)).toBeVisible();
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export" }).click();
  const json = readFileSync(await (await download).path(), "utf8");
  expect(JSON.parse(json).snippets).toMatchObject([{ letters: "big", sql: "SELECT 1" }]);
  await flip(page, "Include snippets");
  await expect(page.getByText(/will hold .*your snippets/)).toHaveCount(0);

  // The file's snippet takes the place of one with its letters, in any case.
  for (const { id } of await listed(page)) {
    await page.request.post("/dbselect.v1.SnippetService/DeleteSnippet", { data: { id } });
  }
  await write(page, { letters: "BIG", sql: "SELECT 2" });
  await page.locator("wa-file-input input[type=file]").setInputFiles({
    name: "snippets.json",
    mimeType: "application/json",
    buffer: Buffer.from(JSON.stringify({ snippets: JSON.parse(json).snippets })),
  });
  await expect(page.getByRole("checkbox", { name: /^Its 1 snippet/ })).toBeChecked();
  await page.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported 0 connections, its snippets")).toBeVisible();
  expect(configFile().snippets).toMatchObject([{ letters: "big", sql: "SELECT 1" }]);
});
