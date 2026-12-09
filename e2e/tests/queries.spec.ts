import { expect, type Page, test } from "@playwright/test";

import { savedConnectionName, savedSQLiteName } from "../playwright.config";
import { configFile } from "./config";
import { connectSaved, expectAccessible, flip, sidebarView, toast, typeSql } from "./helpers";

interface SavedQuery {
  id: string;
  name: string;
  connection?: string;
  sql: string;
}

function savedQueries(): SavedQuery[] {
  return (configFile().savedQueries as SavedQuery[] | undefined) ?? [];
}

/** forgetQueries deletes the saved queries a rerun of the spec would otherwise find already there. */
async function forgetQueries(page: Page) {
  for (const { id } of savedQueries()) {
    await page.request.post("/dbselect.v1.SavedQueryService/DeleteSavedQuery", { data: { id } });
  }
}

function tabs(page: Page) {
  return page.getByRole("navigation", { name: "Open tabs" }).getByRole("link");
}

function queries(page: Page) {
  return page.getByRole("navigation", { name: "Queries" });
}

/** more opens the query toolbar's More menu, where what is seldom wanted waits: Save as…, the shortcuts. */
async function more(page: Page) {
  await page.locator(".query-toolbar").getByRole("button", { name: "More" }).click();
}

async function rowMenu(page: Page, name: string, item: string) {
  await queries(page)
    .getByRole("button", { name: `Saved query ${name}` })
    .click();
  await page.getByRole("menuitem", { name: item }).click();
}

test("a query is saved from its tab, kept, saved as another, renamed, and deleted", async ({
  page,
}) => {
  await forgetQueries(page);
  await connectSaved(page, savedSQLiteName);
  // The saved queries are the sidebar's Saved view, which stays the one shown from here on.
  await sidebarView(page, "Saved");
  await expect(queries(page)).toHaveCount(0);
  const save = page.locator(".query-toolbar").getByRole("button", { name: "Save", exact: true });

  await typeSql(page, page, "SELECT 1 AS one");
  // Completion's list stays open over the page otherwise.
  await page.keyboard.press("Escape");
  await save.click();
  const dialog = page.locator('wa-dialog[open][label="Save query"]');
  await expect(dialog.getByRole("switch", { name: "Every connection" })).not.toBeChecked();
  await expectAccessible(page, "the Save query dialog");
  await dialog.getByRole("textbox", { name: "Name" }).fill("Ones");
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Saved Ones")).toBeVisible();
  await expect(tabs(page)).toHaveText(["Ones"]);
  await expect(queries(page).getByRole("link", { name: "Ones" })).toBeVisible();
  expect(savedQueries()).toMatchObject([
    { name: "Ones", connection: savedSQLiteName, sql: "SELECT 1 AS one" },
  ]);

  // The tab is marked while its text is not what was saved, and Ctrl+S keeps it.
  await expect(save).toBeDisabled();
  await page.locator(".cm-content").click();
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.insertText(" -- edited");
  await expect(tabs(page).first()).toHaveAccessibleName(/Unsaved changes/);
  await page.keyboard.press("ControlOrMeta+s");
  await expect(tabs(page).first()).not.toHaveAccessibleName(/Unsaved changes/);
  await expect.poll(() => savedQueries()[0]?.sql).toBe("SELECT 1 AS one -- edited");

  // Save as links the tab to the new query, offered on every connection.
  await more(page);
  await page.getByRole("menuitem", { name: "Save as…" }).click();
  await expect(dialog.getByRole("textbox", { name: "Name" })).toHaveValue("Ones (copy)");
  await dialog.getByRole("textbox", { name: "Name" }).fill("Everywhere");
  await flip(page, "Every connection");
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(tabs(page)).toHaveText(["Everywhere"]);
  await expect(queries(page).getByRole("link")).toHaveText([/^Everywhere\s*all\s*$/, /^Ones\s*$/]);
  expect(savedQueries().find((q) => q.name === "Everywhere")?.connection).toBeUndefined();

  // A row opens its query in the tab linked to it, once.
  await queries(page).getByRole("link", { name: "Ones" }).click();
  await expect(tabs(page)).toHaveText(["Everywhere", "Ones"]);
  await expect(page.locator(".cm-content")).toHaveText("SELECT 1 AS one -- edited");
  await queries(page).getByRole("link", { name: "Everywhere" }).click();
  await queries(page).getByRole("link", { name: "Ones" }).click();
  await expect(tabs(page)).toHaveCount(2);

  // A rename names its tab; a delete unlinks it, and the tab keeps its text.
  await rowMenu(page, "Ones", "Rename…");
  const rename = page.locator('wa-dialog[open][label="Rename saved query"]');
  await rename.getByRole("textbox", { name: "Name" }).fill("Kept ones");
  await rename.getByRole("button", { name: "Rename" }).click();
  await expect(tabs(page)).toHaveText(["Everywhere", "Kept ones"]);
  await rowMenu(page, "Kept ones", "Delete…");
  await page
    .locator('wa-dialog[open][label="Delete Kept ones"]')
    .getByRole("button", { name: "Delete" })
    .click();
  await expect(toast(page, "Deleted Kept ones")).toBeVisible();
  await expect(queries(page).getByRole("link")).toHaveText([/^Everywhere\s*all\s*$/]);
  await expect(tabs(page)).toHaveText(["Everywhere", "Kept ones"]);
  await more(page);
  await expect(page.getByRole("menuitem", { name: "Keyboard shortcuts" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Save as…" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(save).toBeEnabled();
  expect(savedQueries().map((q) => q.name)).toEqual(["Everywhere"]);

  // Another connection lists the query of every connection alone.
  await connectSaved(page, savedConnectionName);
  await expect(queries(page).getByRole("link")).toHaveText([/^Everywhere\s*all\s*$/]);
  await forgetQueries(page);
});
