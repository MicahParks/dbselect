import { expect, test, type Page } from "@playwright/test";

import { connect, expectAccessible, openDialog, postgres, typeOut, typeSql } from "./helpers";

const results = (page: Page) => page.getByRole("region", { name: "Results" });
const tab = (page: Page, name: string | RegExp) =>
  results(page).getByRole("tablist", { name: "Statements" }).getByRole("tab", { name });
const strip = (page: Page) => page.getByRole("group", { name: "Parameters" });

async function runAll(page: Page, script: string) {
  await typeSql(page, page, script);
  await page.keyboard.press("ControlOrMeta+Shift+Enter");
}

/** A script as people keep them for psql: settings, variables, the rows under a COPY, and commands that describe. */
const script = `\\set ON_ERROR_STOP on
\\set schema e2e_script
\\echo Building :schema
\\timing on
DROP SCHEMA IF EXISTS :"schema" CASCADE;
CREATE SCHEMA :"schema";
CREATE TABLE e2e_script.parts (
    id integer PRIMARY KEY, -- \\d is text here
    name text NOT NULL,
    note text DEFAULT 'a \\d too'
);
COPY e2e_script.parts (id, name) FROM stdin;
1\tbolt; M4
2\t\\N nut
\\.
\\dt :schema.*
\\d e2e_script.parts
SELECT name FROM e2e_script.parts WHERE id = :part;
`;

// The tests run beside each other, so each has its own schema and drops no other's.
let schema = "";
test.afterEach(async () => {
  if (schema) {
    await postgres(`DROP SCHEMA IF EXISTS ${schema} CASCADE`);
  }
  schema = "";
});

test("a psql script runs as it is, its commands beside its statements", async ({ page }) => {
  schema = "e2e_script";
  await connect(page);
  await runAll(page, script);
  // The one variable the script leaves out is asked for, and nothing has run.
  await expect(strip(page).getByRole("status")).toContainText("Nothing ran.");
  await expect(strip(page).getByRole("textbox")).toHaveCount(1);
  const part = strip(page).getByRole("textbox", { name: "Value of :part" });
  await part.fill("1");
  await part.press("Enter");

  await expect(tab(page, "4 COPY 2")).toBeVisible();
  await tab(page, "5 \\dt").click();
  await expect(results(page).getByRole("gridcell", { name: "parts", exact: true })).toBeVisible();
  await tab(page, "6.1 3 rows").click();
  await expect(results(page).getByRole("gridcell", { name: "'a \\d too'::text" })).toBeVisible();
  await tab(page, "6.2").click();
  await expect(results(page).getByRole("gridcell", { name: "PRIMARY KEY (id)" })).toBeVisible();
  await tab(page, /^7 /).click();
  await expect(results(page).getByRole("gridcell", { name: "bolt; M4" })).toBeVisible();

  await tab(page, "Messages").click();
  const messages = results(page).getByRole("listitem");
  await expect(messages).toHaveCount(4);
  await expect(messages.filter({ hasText: "\\echo" })).toContainText("Building e2e_script");
  await expect(messages.filter({ hasText: "\\echo" })).toContainText("line 3");
  await expect(messages.filter({ hasText: "\\timing" })).toContainText(
    "every result shows its time",
  );
  await expectAccessible(page, "a script's messages");
});

test("a script that holds a file's command runs nothing, and says which", async ({ page }) => {
  schema = "e2e_refused";
  await connect(page);
  await runAll(page, "CREATE SCHEMA e2e_refused;\n\\i more.sql\n\\! ls\n");
  const failure = results(page).getByRole("alert").or(results(page).locator(".error-callout"));
  await expect(failure.first()).toContainText("Nothing ran");
  await expect(failure.first()).toContainText("\\i");
  await expect(failure.first()).toContainText("Line 3: \\!");
  await results(page).getByRole("button", { name: "Go to line 2, column 1" }).click();
  await expect(page.getByRole("textbox", { name: "SQL editor" })).toBeFocused();
  expect(await postgres("SELECT 1 FROM pg_namespace WHERE nspname = 'e2e_refused'")).toEqual([]);

  // Text that only looks like a command is the statement's.
  await runAll(page, "SELECT '\\d' AS a,\n$$\n\\! ls\n$$ AS b");
  await expect(results(page).getByRole("gridcell", { name: "\\d", exact: true })).toBeVisible();
});

test("a script's writes are confirmed, and its commands ask nothing", async ({ page }) => {
  schema = "e2e_confirmed";
  await connect(page, { confirmWrites: true });
  await runAll(page, "\\conninfo\n\\echo hi");
  await expect(tab(page, "1 \\conninfo")).toBeVisible();
  await runAll(page, "\\dn\nCREATE SCHEMA e2e_confirmed;\nSELECT 1;");
  const dialog = openDialog(page, "Run 1 statement that may write");
  await expect(dialog).toContainText("CREATE SCHEMA e2e_confirmed");
  await expect(dialog).not.toContainText("\\dn");
  await dialog.getByRole("button", { name: "Run it" }).click();
  await expect(tab(page, "2 CREATE SCHEMA")).toBeVisible();
});

test("a backslash at a line's start completes psql's commands, each with its help", async ({
  page,
}) => {
  await connect(page);
  const editor = page.getByRole("textbox", { name: "SQL editor" });
  await typeOut(page, editor, "\\d");
  const list = page.getByRole("listbox");
  await expect(list.getByRole("option", { name: /^\\dt / })).toContainText("tables");
  await page.keyboard.type("t");
  await page.keyboard.press("Enter");
  await expect(editor).toHaveText("\\dt");
  await typeOut(page, editor, "SELECT \\");
  await expect(list).toHaveCount(0);
});
