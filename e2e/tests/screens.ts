// The places of the app's screens the e2e specs and the screenshot harness (../shots.ts) both reach, each found in
// one function so a screen that moves is followed once. Nothing here reads a run's state, so Node runs it outside
// the test runner: helpers.ts, which does, re-exports it for the specs.
import { expect, type Locator, type Page } from "@playwright/test";

/** openFold opens a fold by the words of its head, unless it is open already, and is the fold. */
export async function openFold(fold: Locator, head: string) {
  if ((await fold.getAttribute("open")) === null) {
    await fold.getByText(head, { exact: true }).click();
  }
  await expect(fold).toHaveAttribute("open");
  return fold;
}

/** moreOptions opens the connection form's More options fold, where what most connections never change waits. */
export async function moreOptions(page: Page) {
  await openFold(page.locator("wa-details.form-more"), "More options");
}

/** pickColor gives the connection form's Color one of the colors it suggests, by the color's name. */
export async function pickColor(page: Page, name: string) {
  const color = page.getByRole("group", { name: "Color" });
  await color.getByRole("button", { name: "Color", exact: true }).click();
  await color.getByRole("button", { name, exact: true }).click();
  await page.keyboard.press("Escape");
  await expect(color.getByText(name, { exact: true })).toBeVisible();
}

/** connectionSwitch is the connection's name in the workspace's top bar, which opens the connection's menu. */
export function connectionSwitch(page: Page) {
  return page.locator(".connection-switch");
}

/**
 * connectionMenu picks an item of the workspace's connection menu: Server activity, ER diagram, Disconnect, All
 * connections…, Read-only login for AI clients….
 */
export async function connectionMenu(page: Page, item: string | RegExp) {
  await connectionSwitch(page).click();
  await page.getByRole("menuitem", { name: item }).click();
}

/** serverActivity opens the server activity, its sessions and what each runs, from the connection's menu. */
export async function serverActivity(page: Page) {
  await connectionMenu(page, "Server activity");
  await page.waitForURL(/\/activity$/);
}

/** indexReport opens the index report from the connection's menu, which reads nothing until it is run. */
export async function indexReport(page: Page) {
  await connectionMenu(page, "Index report");
  await page.waitForURL(/\/index-report$/);
}

/** searchPalette opens the command palette from the keyboard and searches it for tables, queries, and actions. */
export async function searchPalette(page: Page, text: string) {
  await page.keyboard.press("ControlOrMeta+k");
  await page.getByRole("combobox", { name: "Search tables, queries, and actions" }).fill(text);
}

/** appMenu picks an item of the menu at the end of every screen's top bar: Settings, Docs, Report a bug. */
export async function appMenu(page: Page, item: string | RegExp) {
  await page.getByRole("button", { name: "Menu", exact: true }).click();
  await page.getByRole("menuitem", { name: item }).click();
}

/** sidebarView shows one of the workspace sidebar's two views. */
export async function sidebarView(page: Page, view: "Database" | "Saved") {
  await page.getByRole("tablist", { name: "Sidebar" }).getByRole("tab", { name: view }).click();
}

/** connectOnce presses the form's Connect once and lands in the workspace. */
export async function connectOnce(page: Page) {
  await page.getByRole("button", { name: "Connect once" }).click();
  await inWorkspace(page);
}

/** inWorkspace waits for a connection's workspace, which opens on a query tab. */
async function inWorkspace(page: Page) {
  await page.waitForURL(/\/c\/[0-9a-f]+/);
  await expect(page.getByRole("link", { name: /Query \d+/ })).toBeVisible();
}

/**
 * flip turns a switch or a checkbox over from the keyboard: Web Awesome draws its own mark over the input. It waits for
 * the control to be enabled first, since a page that saves on each change disables its controls while a save is in
 * flight, and a key pressed then is lost.
 */
export async function flip(
  page: Page,
  name: string | RegExp,
  role: "switch" | "checkbox" = "switch",
) {
  const control = page.getByRole(role, { name });
  await control.waitFor();
  await expect(control).toBeEnabled();
  await control.press("Space");
}

/** savedCard is the connect screen's card of the saved connection with exactly this name. */
export function savedCard(page: Page, name: string) {
  return page
    .locator("article.connection-card")
    .filter({ has: page.getByRole("heading", { name, exact: true }) });
}

/** connectSaved opens a saved connection from its card and lands in the workspace. */
export async function connectSaved(page: Page, name: string) {
  await page.goto("/connect");
  await savedCard(page, name).getByRole("button", { name: "Connect", exact: true }).click();
  await inWorkspace(page);
}

/** chooseEngine picks an engine on the connection form. */
export async function chooseEngine(page: Page, name: string) {
  await page.getByRole("radiogroup", { name: "Engine" }).getByText(name, { exact: true }).click();
}

/** pagerRange is the pager's words for the rows its page holds and how many there are, as "26–50 of 120". */
export function pagerRange(page: Page) {
  return page.locator(".pager-range");
}

/** pendingBar is the bar under a table's rows that holds its pending changes. */
export function pendingBar(page: Page) {
  return page.getByRole("region", { name: "Pending changes" });
}

/** structureBar is the bar under a table's structure that holds its pending changes. */
export function structureBar(page: Page) {
  return page.getByRole("region", { name: "Pending structure changes" });
}

/**
 * structureMenu opens More at the end of the Structure tab's toolbar, where what is seldom done to a table waits
 * as menu items: Rename table…, and Drop table….
 */
export async function structureMenu(page: Page) {
  await page
    .getByRole("toolbar", { name: "Structure" })
    .getByRole("button", { name: "More" })
    .click();
}

/**
 * openSchema opens a schema's branch of the catalog sidebar, and is its item. A click toggles a schema, and the
 * catalog shows a database's only schema expanded already, so it is clicked only while closed: a click that closed
 * it left the table's item visible only while the branch animated shut, which a loaded machine missed. A schema is
 * found by its label, not by the count of tables beside each branch, which Redis's schema 1 reads as too.
 */
export async function openSchema(page: Page, schema: string) {
  const nav = page.getByRole("navigation", { name: "Database catalog" });
  const named = page.getByText(schema, { exact: true }).and(page.locator(".catalog-schema"));
  const label = nav.locator(named).first();
  const schemaItem = nav.locator("wa-tree-item", { has: named }).first();
  await label.waitFor();
  await expect(schemaItem).toHaveAttribute("aria-expanded", /^(true|false)$/);
  if ((await schemaItem.getAttribute("aria-expanded")) === "false") {
    await label.click();
  }
  return schemaItem;
}

/**
 * openTable opens a table from the catalog sidebar, found in its schema's branch, since each of Redis's schemas
 * holds a table named keys.
 */
export async function openTable(page: Page, schema: string, table: string) {
  const schemaItem = await openSchema(page, schema);
  // A schema draws its tables as it opens, and the tree takes a click on one it has only just been given as
  // focus alone, a time in a few hundred: the click is made again until the tab opens.
  await expect(async () => {
    await schemaItem.getByText(table, { exact: true }).first().click();
    await page.waitForURL(new RegExp(`/t/${schema}/${table}`), { timeout: 2_000 });
  }).toPass();
  // The tab draws once the relation is described: on Oracle Free, cold, eight dictionary queries parsed one after
  // another on its two CPU threads, which took longer than an expect's five seconds.
  await expect(page.getByRole("tab", { name: "Rows" })).toBeVisible({ timeout: 20_000 });
}

/**
 * settled waits for what is arriving to arrive: a tab fades in and a note slides in, and axe measures text at
 * the contrast it has then. What moves for as long as something waits, a busy bar's stripes, never ends. A page that
 * watches for something keeps a request open, so its network is never idle and is not waited for.
 */
export async function settled(page: Page, watching = false) {
  if (!watching) await page.waitForLoadState("networkidle");
  await page.waitForFunction(() =>
    document
      .getAnimations()
      .every(
        (a) => a.playState !== "running" || a.effect?.getComputedTiming().iterations === Infinity,
      ),
  );
}

/**
 * importRefused checks that a table's Import is disabled, in a window wide enough that Import keeps its place on
 * the rows toolbar: at Playwright's 1280 an estimated count beside the pager moves it under More.
 */
export async function importRefused(page: Page) {
  await page.setViewportSize({ width: 1600, height: 720 });
  await expect(page.getByRole("button", { name: "Import", exact: true }).first()).toBeDisabled();
}

/** toast is the notice that confirms something happened. */
export function toast(page: Page, text: string) {
  return page.locator("wa-toast-item").filter({ hasText: text });
}

/** committed is what says a table's changes were committed: the strip under its rows, or a toast without an undo. */
export function committed(page: Page, count: number) {
  return page
    .locator("wa-toast-item, .changes-bar-done")
    .filter({ hasText: `Committed ${count} ${count === 1 ? "change" : "changes"}` });
}

/**
 * openDialog is the open dialog of this title: its wa-dialog, since its content is slotted, not inside the dialog
 * element a role locator finds in its shadow root.
 */
export function openDialog(page: Page, title: string) {
  return page.locator(`wa-dialog[open][label="${title}"]`);
}

/** settingsFold is a fold of the General settings page, by its name: Advanced timeouts, Database tools. */
export function settingsFold(page: Page, title: "Advanced timeouts" | "Database tools") {
  return page.locator("wa-details.settings-fold").filter({ hasText: title });
}

/**
 * openSettingsFold opens a fold of the General settings page, which is shut while everything it holds is at its
 * default and open by itself otherwise.
 */
function openSettingsFold(page: Page, title: Parameters<typeof settingsFold>[1]) {
  return openFold(settingsFold(page, title), title);
}

/** advancedSettings opens the General settings page's Advanced timeouts fold. */
export async function advancedSettings(page: Page) {
  await openSettingsFold(page, "Advanced timeouts");
}

/**
 * databaseTools opens the General settings page's Database tools fold, once the tools are listed in it, and is
 * the fold.
 */
export async function databaseTools(page: Page) {
  const fold = await openSettingsFold(page, "Database tools");
  await expect(fold.getByRole("textbox").first()).toBeVisible();
  return fold;
}

/**
 * toolDialog opens the Dump or the Restore dialog from the connection's menu, and is the dialog: its wa-dialog,
 * whose title names the database.
 */
export async function toolDialog(page: Page, item: "Dump…" | "Restore…") {
  await connectionMenu(page, new RegExp(`^${item}`));
  const dialog = page.locator("wa-dialog.tool-dialog[open]");
  await expect(dialog.getByRole("textbox", { name: /^File/ })).toBeVisible();
  return dialog;
}

/** checkedChanges is the bar under a compare's differences: what the ticked ones come to, and Apply. */
export function checkedChanges(page: Page) {
  return page.getByRole("region", { name: "Checked changes" });
}

/**
 * runQuery replaces the text of the query tab's editor, named SQL editor, Command editor, or MongoDB editor by
 * the engine, and runs all of it with the keyboard shortcut.
 */
export async function runQuery(page: Page, sql: string) {
  const editor = page.locator(".query-pane").getByRole("textbox", { name: /editor$/ });
  await editor.click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.press("Delete");
  await page.keyboard.insertText(sql);
  await page.keyboard.press("ControlOrMeta+Shift+Enter");
}

/** openFiles opens data files by their paths, from the connect screen or an open connection. */
export async function openFiles(page: Page, paths: string[]) {
  const dialog = openDialog(page, "Open files");
  const field = dialog.getByRole("textbox", { name: "Paths" });
  // The key is heard once the screen has started, which nothing on it shows.
  await expect(async () => {
    await page.keyboard.press("ControlOrMeta+o");
    await expect(field).toBeVisible({ timeout: 1_000 });
  }).toPass();
  await field.fill(paths.join("\n"));
  await dialog.getByRole("button", { name: "Open", exact: true }).click();
}
