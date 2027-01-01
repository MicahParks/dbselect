import { expect, type Page } from "@playwright/test";

import { openDialog, openFiles, pick, savedCard } from "./helpers";

// What the specs of dumps, backups, and other files do alike.

export const range = (page: Page) => page.locator(".pager-range");
export const cell = (page: Page, text: string) =>
  page.getByRole("gridcell", { name: text, exact: true });
export const section = (page: Page, name: string) =>
  page.getByRole("region", { name, exact: true });
export const tile = (page: Page, name: string) =>
  page.locator(".fact-tile").filter({ has: page.getByText(name, { exact: true }) });

/** openDump opens a dump or a backup by its path and waits for its first tab to say what it is. */
export async function openDump(page: Page, path: string, name: string) {
  await page.goto("/connect");
  await openFiles(page, [path]);
  await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
  // A dialog on its way out keeps the focus, and what is typed with it.
  await expect(openDialog(page, "Open files")).toHaveCount(0);
  await expect(page.getByRole("heading", { name, level: 1 })).toBeVisible();
}

/** compareWithLive compares the open table with one of a schema in a live connection, whose path is live. */
export async function compareWithLive(page: Page, live: string, schema: string) {
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Compare with a table…/ }).click();
  await page.getByRole("combobox", { name: "Target connection" }).click();
  await page.locator(`wa-option[value="${live.split("/").pop()}"]:visible`).click();
  await expect(page).toHaveURL(new RegExp(`${live}/compare`));
  await pick(page, "Target schema", schema);
  await page.getByRole("button", { name: "Compare 1 table" }).click();
}

/** deleteSaved deletes a saved connection from its card's menu. */
export async function deleteSaved(page: Page, name: string) {
  const card = savedCard(page, name);
  await page.goto("/connect");
  await card.getByRole("button", { name: `More for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Delete" }).click();
  await expect(card).toHaveCount(0);
}
