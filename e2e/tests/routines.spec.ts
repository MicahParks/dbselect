import { expect, type Page, test } from "@playwright/test";

import { connect, expectAccessible, openSchema, postgres, toast, typeOut } from "./helpers";

// A routine opened from the tree, run from its form, and saved, on PostgreSQL, in a schema of the spec's own.
const setup = [
  "DROP SCHEMA IF EXISTS e2e_routines CASCADE",
  "CREATE SCHEMA e2e_routines",
  "CREATE TABLE e2e_routines.log (note text)",
  "CREATE FUNCTION e2e_routines.add_it(a int, b int DEFAULT 10) RETURNS int LANGUAGE sql AS $$ SELECT a + b $$",
  "CREATE FUNCTION e2e_routines.add_it(a text) RETURNS text LANGUAGE sql AS $$ SELECT a || '!' $$",
  "GRANT EXECUTE ON FUNCTION e2e_routines.add_it(int, int) TO pg_monitor",
  `CREATE PROCEDURE e2e_routines.write_it(note text, INOUT total numeric, OUT n bigint) LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO e2e_routines.log VALUES (note);
  RAISE NOTICE 'wrote %', note;
  total := total * 2;
  SELECT count(*) INTO n FROM e2e_routines.log;
END $$`,
  "CREATE FUNCTION e2e_routines.rows_of(n int) RETURNS TABLE (i int, t text) LANGUAGE sql AS $$ SELECT g, 'row ' || g FROM generate_series(1, n) g $$",
];

test.describe.configure({ mode: "serial" });

test.beforeEach(async () => {
  await postgres(...setup);
});

test.afterAll(async () => {
  await postgres("DROP SCHEMA IF EXISTS e2e_routines CASCADE");
});

const pane = ".routine-pane";

/** accessible holds a screen to axe in both schemes. */
async function accessible(page: Page, what: string, within = pane) {
  for (const colorScheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme });
    await expectAccessible(page, `${what}, ${colorScheme}`, within);
  }
}

async function openRoutine(page: Page, name: string, args: string) {
  const schema = await openSchema(page, "e2e_routines");
  const item = schema.locator("wa-tree-item[data-routine]", { hasText: `${name}(${args}` });
  // The tree takes a click on an item it has only just been given as focus alone, a time in a few hundred.
  await expect(async () => {
    if (!(await item.isVisible())) {
      await schema.getByText("Functions", { exact: true }).click();
    }
    await item.click({ timeout: 2_000 });
    await page.waitForURL(/\/r\/e2e_routines\//, { timeout: 2_000 });
  }).toPass();
  await expect(page.locator(".routine-pane .cm-content")).toContainText(name);
}

const tool = (page: Page, name: string) =>
  page.getByRole("toolbar", { name: "Routine" }).getByRole("button", { name, exact: true });
const dialog = (page: Page) => page.locator("wa-dialog[open]");

test("opens a function, runs it from its form, and saves a change of its signature", async ({
  page,
}) => {
  const remote: string[] = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (/^(https?|wss?):$/.test(url.protocol) && url.hostname !== "localhost") {
      remote.push(url.href);
    }
  });
  await connect(page);
  await openRoutine(page, "add_it", "a integer, b integer");
  await expect(page.getByText("(a integer, b integer) → integer")).toBeVisible();
  await accessible(page, "a routine's tab");
  await accessible(page, "it in the tree", 'wa-tree-item[data-routine][aria-selected="true"]');

  // Nothing runs while an argument waits for a value; b has a default, and is left to it.
  await tool(page, "Run").click();
  await expect(page.getByText("Give a value, or choose NULL.")).toBeVisible();
  await page.getByRole("textbox", { name: "a value" }).fill("1");
  await expect(page.getByLabel("The call", { exact: true })).toContainText(`"add_it"(1)`);
  await page.keyboard.press("Enter");
  const output = page.getByRole("tabpanel", { name: "Output" });
  await expect(output.locator("dd")).toHaveText("11");
  await accessible(page, "a routine's output");

  // A source the database refuses changes nothing, and is marked where it is wrong.
  const editor = page.locator(".routine-pane .cm-content");
  const source = (parameters: string, body: string) =>
    `CREATE OR REPLACE FUNCTION e2e_routines.add_it(${parameters}) RETURNS integer LANGUAGE sql AS $$ ${body} $$`;
  await typeOut(page, editor, source("a integer, b integer", "SELEKT 1"));
  await page.keyboard.press("Control+s");
  await expect(page.getByText("Nothing was saved")).toBeVisible();
  await expect(page.getByRole("button", { name: "Go to line 1" })).toBeVisible();
  await accessible(page, "a refused save");

  // A new signature drops the old function: the grant on it is given back.
  await typeOut(
    page,
    editor,
    source("a integer, b integer DEFAULT 10, c integer DEFAULT 5", "SELECT a + b + c"),
  );
  await tool(page, "Save").click();
  await expect(dialog(page).getByLabel("What will run")).toContainText(
    `DROP FUNCTION "e2e_routines"."add_it"(integer, integer)`,
  );
  await expect(dialog(page).getByLabel("What will run")).toContainText(`TO "pg_monitor"`);
  await accessible(page, "a routine's save", "wa-dialog[open]");
  await dialog(page).getByRole("button", { name: "Drop and save" }).click();
  await expect(toast(page, "Saved e2e_routines.add_it(integer, integer)")).toBeVisible();
  await expect(page.getByText("c integer) → integer")).toBeVisible();
  await expect(page).toHaveURL(/add_it\(integer%2C%20integer%2C%20integer\)/);
  const [row] = await postgres(
    "SELECT count(*)::int AS n, bool_or(has_function_privilege('pg_monitor', p.oid, 'EXECUTE')) AS granted FROM pg_proc p WHERE p.pronamespace = 'e2e_routines'::regnamespace AND p.proname = 'add_it'",
  );
  expect(row).toEqual({ n: 2, granted: true });

  // Closing the tab over what was typed asks first.
  await typeOut(page, editor, "-- not yet");
  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  await tabs.getByRole("button", { name: "Close add_it(integer, integer, integer)" }).click();
  await expect(dialog(page).getByRole("button", { name: "Discard edits" })).toBeVisible();
  await dialog(page).getByRole("button", { name: "Cancel" }).click();
  await expect(editor).toContainText("-- not yet");
  expect(remote).toEqual([]);
});

test("says what uses a function before it is dropped to be saved, and draws its graph", async ({
  page,
}) => {
  await postgres(
    "CREATE FUNCTION e2e_routines.label(n int) RETURNS text LANGUAGE sql AS $$ SELECT 'n' || n $$",
    "CREATE FUNCTION e2e_routines.shout() RETURNS text LANGUAGE plpgsql AS $$ BEGIN RETURN upper(e2e_routines.label(1)); END $$",
  );
  await connect(page);
  await openRoutine(page, "label", "n integer");
  const editor = page.locator(".routine-pane .cm-content");
  await typeOut(
    page,
    editor,
    "CREATE OR REPLACE FUNCTION e2e_routines.label(n integer, m integer DEFAULT 0) RETURNS text LANGUAGE sql AS $$ SELECT 'n' || n + m $$",
  );
  await tool(page, "Save").click();
  // PostgreSQL records nothing of a body written as text, and drops what it calls: the dialog names the caller.
  await expect(dialog(page).getByRole("list", { name: "Left broken" })).toContainText("shout");
  await expect(dialog(page).getByText(/^It is made again in the same save/)).toBeVisible();
  await accessible(page, "a routine's save that leaves a caller to check", "wa-dialog[open]");
  await dialog(page).getByRole("button", { name: "Cancel" }).click();
  await expect(dialog(page)).toHaveCount(0);

  await tool(page, "More").click();
  await page.getByRole("menuitem", { name: "Dependency graph" }).click();
  await page.waitForURL(/\/uses\/\d+\/e2e_routines\/label\//);
  const graph = page.getByRole("group", {
    name: "What uses function e2e_routines.label(), and what it uses",
  });
  await expect(graph.locator('.dg-node[data-name="function e2e_routines.shout()"]')).toBeVisible();
  await expect(graph.locator(".dg-named .dg-edge-label")).toHaveText("named");
});

test("shows a procedure's outputs and messages, and a function's rows", async ({ page }) => {
  await connect(page);
  await openRoutine(page, "write_it", "IN note text");
  await page.getByRole("textbox", { name: "note value" }).fill("it's bound");
  await page.getByRole("textbox", { name: "total value" }).fill("2.5");
  await tool(page, "Run").click();
  const output = page.getByRole("tabpanel", { name: "Output" });
  await expect(output.locator(".fact-tile", { hasText: "total" }).locator("dd")).toHaveText("5.0");
  await expect(output.locator(".fact-tile", { hasText: "bigint" }).locator("dd")).toHaveText("1");
  await page.getByRole("tab", { name: "Messages" }).click();
  await expect(page.getByRole("list", { name: "Messages" })).toHaveText("wrote it's bound");

  await page.keyboard.press("Control+k");
  await page.getByRole("combobox", { name: "Search" }).fill("rows_of");
  await page.getByRole("option", { name: /e2e_routines\.rows_of/ }).click();
  // Until the search has closed, it holds the focus.
  await expect(page.locator("dialog[open], wa-dialog[open]")).toHaveCount(0);
  await page.getByRole("textbox", { name: "n value" }).fill("3");
  await tool(page, "Run").click();
  await expect(page.getByRole("tab", { name: "1 3 rows" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(page.getByText("row 3", { exact: true })).toBeVisible();
});

test("asks before a run on a connection that confirms writes, and reads alone on one that is read-only", async ({
  page,
}) => {
  await connect(page, { confirmWrites: true });
  await openRoutine(page, "write_it", "IN note text");
  const fill = async () => {
    await page.getByRole("textbox", { name: "note value" }).fill("asked");
    await page.getByRole("textbox", { name: "total value" }).fill("1");
    await tool(page, "Run").click();
  };
  const logged = async () => (await postgres("SELECT count(*)::int AS n FROM e2e_routines.log"))[0];
  await fill();
  await expect(dialog(page).getByLabel("What will run")).toContainText("'asked'");
  expect(await logged()).toEqual({ n: 0 });
  await dialog(page).getByRole("button", { name: "Cancel" }).click();
  await tool(page, "Run").click();
  await dialog(page).getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.getByRole("tabpanel", { name: "Output" }).getByText("CALL")).toBeVisible();
  expect(await logged()).toEqual({ n: 1 });

  await connect(page, { readOnly: true });
  await openRoutine(page, "write_it", "IN note text");
  await expect(tool(page, "Save")).toBeDisabled();
  await fill();
  await expect(page.getByText("write_it failed")).toBeVisible();
  await expect(page.getByText(/read-only transaction/)).toBeVisible();
  expect(await logged()).toEqual({ n: 1 });
});
