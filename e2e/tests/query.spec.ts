import { existsSync, mkdirSync, readFileSync } from "node:fs";
import { dirname } from "node:path";

import { expect, test, type Page } from "@playwright/test";
import { strFromU8, unzipSync } from "fflate";

import {
  connect,
  expectAccessible,
  openDialog,
  openSchema,
  postgres,
  runQuery,
  searchPalette,
  toast,
  typeOut,
  typeSql,
} from "./helpers";

test.beforeEach(async ({ page }) => {
  await connect(page);
});

test("runs a SELECT and shows typed results", async ({ page }) => {
  await runQuery(page, "SELECT id, name, active FROM e2e.customers ORDER BY id LIMIT 3");
  await expect(page.getByText("3 rows", { exact: false })).toBeVisible();
  await expect(page.getByText("customer_001")).toBeVisible();
  await expect(page.getByText("SELECT 3")).toBeVisible();
});

test("completes a table of another schema with its schema, and its columns after an alias", async ({
  page,
}) => {
  // The names complete from the catalog, which has arrived once the sidebar draws its schemas.
  await openSchema(page, "e2e");
  const editor = page.getByRole("textbox", { name: "SQL editor" });
  const list = page.locator(".cm-tooltip-autocomplete");
  await typeOut(page, editor, "SELECT * FROM custom");
  await list
    .getByRole("option")
    .filter({ has: page.locator(".cm-completionLabel", { hasText: /^customers$/ }) })
    .filter({ has: page.locator(".cm-completionDetail", { hasText: /^e2e$/ }) })
    .click();
  await expect(editor).toHaveText('SELECT * FROM "e2e"."customers"');

  await page.keyboard.type(" c WHERE c.na");
  // A click, not Enter: the list takes no key for its first moments, and Enter would then be a new line.
  await list.getByRole("option", { name: "name", exact: true }).click();
  await page.keyboard.type(" = 'customer_007'");
  await expect(editor).toHaveText(
    `SELECT * FROM "e2e"."customers" c WHERE c.name = 'customer_007'`,
  );
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(page.getByRole("gridcell", { name: "customer_007" })).toBeVisible();
});

const helperList = (page: Page) => page.locator(".cm-tooltip-autocomplete");
const sqlEditor = (page: Page) => page.getByRole("textbox", { name: "SQL editor" });

test("a snippet's letters become its query, filled in from place to place", async ({ page }) => {
  const editor = sqlEditor(page);
  const bar = page.locator(".query-toolbar");
  await typeOut(page, editor, "ssf");
  const offer = helperList(page).getByRole("option", { name: /^ssf/ });
  await expect(offer).toContainText("snippet · Select the first rows");
  await expect(offer).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Tab");
  await expect(editor).toHaveText("SELECT * FROM table LIMIT 100;");
  await expect(bar.getByText("Tab next place · Esc done")).toBeVisible();

  // What is typed fills the first place, and Tab goes on to the next, then to the end.
  await page.keyboard.type("e2e.customers");
  await page.keyboard.press("Tab");
  await page.keyboard.type("7");
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(page.getByText("7 rows", { exact: false })).toBeVisible();
  await page.keyboard.press("Tab");
  await expect(bar.getByText("Tab next place · Esc done")).toBeHidden();
  await page.keyboard.type(" -- end");
  await expect(editor).toHaveText("SELECT * FROM e2e.customers LIMIT 7; -- end");

  // Letters that are a word of a statement stay one, and a place named twice is typed once.
  await typeOut(page, editor, "SELECT 1 AS cnt");
  await page.keyboard.press("Tab");
  await expect(editor).toHaveText(/^\s*SELECT 1 AS cnt$/);
  await typeOut(page, editor, "cte");
  await page.keyboard.press("Tab");
  await page.keyboard.type("recent");
  await expect(editor).toContainText("WITH recent AS (");
  await expect(editor).toContainText("SELECT * FROM recent;");

  // The palette writes one as well, and the selection is kept as one of the customer's own.
  await typeOut(page, editor, "SELECT 'kept'");
  await page.keyboard.press("ControlOrMeta+a");
  await bar.getByRole("button", { name: "More" }).click();
  await page.getByRole("menuitem", { name: /^Save selection as snippet/ }).click();
  const drawer = page.locator("wa-drawer[open]");
  await drawer.getByRole("textbox", { name: "Letters" }).fill("kp");
  await drawer.getByRole("button", { name: "Save snippet" }).click();
  await expect(toast(page, "Saved the snippet kp")).toBeVisible();
  await expect(page.locator(".snippet-form")).toHaveCount(0);
  await expect(editor).toBeFocused();
  await typeOut(page, editor, "kp");
  await page.keyboard.press("Tab");
  await expect(editor).toHaveText("SELECT 'kept'");
  const { snippets } = await (
    await page.request.post("/dbselect.v1.SnippetService/ListSnippets", { data: {} })
  ).json();
  for (const { id } of snippets) {
    await page.request.post("/dbselect.v1.SnippetService/DeleteSnippet", { data: { id } });
  }
});

test("a * becomes its tables' columns, and only where every table is known", async ({ page }) => {
  await openSchema(page, "e2e");
  const editor = sqlEditor(page);
  const offer = helperList(page).getByRole("option", { name: /^Expand \* to columns/ });
  /** toStar puts the cursor right after the first * of a text that is typed at the document's start. */
  const toStar = async (sql: string) => {
    await typeSql(page, page, sql);
    await page.keyboard.press("ControlOrMeta+Home");
    for (let i = 0; i <= sql.indexOf("*"); i++) await page.keyboard.press("ArrowRight");
  };

  await toStar("SELECT * FROM e2e.editable");
  await expect(offer).toContainText("3 columns of editable");
  await expect(helperList(page).getByRole("option")).toHaveCount(1);
  // Escape shuts it until the cursor has been elsewhere.
  await page.keyboard.press("Escape");
  await expect(offer).toHaveCount(0);
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("ArrowRight");
  await offer.click();
  await expect(editor).toHaveText("SELECT id, label, qty FROM e2e.editable");
  await page.keyboard.press("ControlOrMeta+z");
  await expect(editor).toHaveText("SELECT * FROM e2e.editable");

  await toStar("SELECT * FROM e2e.editable e JOIN e2e.dependents ON true");
  await offer.click();
  await expect(editor).toHaveText(
    "SELECT e.id, e.label, e.qty, dependents.id, dependents.editable_id FROM e2e.editable e JOIN e2e.dependents ON true",
  );

  // Of a query's own columns nothing is offered, and asked for, it says whose are not known.
  await toStar("SELECT * FROM recent, (SELECT 1) x");
  await page.keyboard.press("ControlOrMeta+Space");
  await searchPalette(page, "Expand *");
  await page.getByRole("option", { name: /Expand \* to columns/ }).click();
  await expect(
    toast(page, "The columns of recent are not known here, so * was left as it is."),
  ).toBeVisible();
  await expect(editor).toHaveText("SELECT * FROM recent, (SELECT 1) x");
});

test("a JOIN is written whole from a foreign key, and its ON alone", async ({ page }) => {
  await openSchema(page, "e2e");
  const editor = sqlEditor(page);
  await typeOut(page, editor, "SELECT * FROM e2e.dependents d JOIN ");
  const offer = helperList(page).getByRole("option", { name: /^e2e\.editable e ON/ });
  await expect(offer).toContainText("foreign key · dependents_editable_id_fkey");
  await offer.click();
  await expect(editor).toHaveText(
    "SELECT * FROM e2e.dependents d JOIN e2e.editable e ON e.id = d.editable_id",
  );

  // The other way, from the table the key refers to.
  await typeOut(page, editor, "SELECT * FROM e2e.editable JOIN e2e.dependents ON ");
  await helperList(page)
    .getByRole("option", { name: /^dependents\.editable_id = editable\.id/ })
    .click();
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(page.getByText(/^SELECT \d+$/)).toBeVisible();

  // Beside a query's own name there is no key to offer.
  await typeOut(page, editor, "WITH dependents AS (SELECT 1) SELECT * FROM dependents JOIN edi");
  await expect(helperList(page).getByRole("option").first()).toBeVisible();
  await expect(helperList(page).getByText(/foreign key/)).toHaveCount(0);
});

test("a DELETE or an UPDATE with no WHERE is marked, and asked about before it runs", async ({
  page,
}) => {
  const editor = sqlEditor(page);
  const bar = page.locator(".query-toolbar");
  await postgres("DROP TABLE IF EXISTS e2e.whole", "CREATE TABLE e2e.whole AS SELECT 1 AS id");

  await typeSql(page, page, "DELETE FROM e2e.whole");
  await expect(page.locator(".cm-no-where")).toHaveText("DELETE");
  await expect(bar.getByRole("button", { name: "no WHERE" })).toBeVisible();
  await page.locator(".cm-no-where").hover();
  await expect(page.locator(".cm-no-where-says")).toHaveText(
    "No WHERE: this deletes every row of e2e.whole.",
  );

  // Cancel runs nothing, and the keyboard is on it and then in the editor again.
  await page.keyboard.press("ControlOrMeta+Enter");
  const dialog = openDialog(page, "Delete every row of e2e.whole?");
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  await expect(dialog.getByText("It is committed as it runs.")).toBeVisible();
  await expectAccessible(page, "the question over a DELETE with no WHERE");
  await page.keyboard.press("Enter");
  await expect(dialog).toHaveCount(0);
  await expect(editor).toBeFocused();
  expect(await postgres("SELECT count(*)::int AS n FROM e2e.whole")).toEqual([{ n: 1 }]);

  // A transaction can take it back, and the question says so.
  await runQuery(page, "BEGIN");
  await expect(bar.getByText("Transaction open")).toBeVisible();
  await runQuery(page, "UPDATE e2e.whole SET id = 2");
  const update = openDialog(page, "Update every row of e2e.whole?");
  await expect(update.getByText(/so Rollback undoes it\.$/)).toBeVisible();
  await update.getByRole("button", { name: "Update every row" }).click();
  await expect(page.getByText("UPDATE 1", { exact: true })).toBeVisible();
  await bar.getByRole("button", { name: "Rollback" }).click();
  await expect(bar.getByText("Transaction open")).toBeHidden();

  // With a WHERE there is no mark and no question.
  await runQuery(page, "DELETE FROM e2e.whole WHERE id = 9");
  await expect(page.getByText("DELETE 0", { exact: true })).toBeVisible();
  await expect(page.locator(".cm-no-where")).toHaveCount(0);

  // Where writes are confirmed anyway there is one dialog, with the warning in it.
  await connect(page, { confirmWrites: true });
  await runQuery(page, "DELETE FROM e2e.whole");
  const confirm = openDialog(page, "Run 1 statement that may write");
  await expect(
    confirm.getByText(/has no WHERE: it deletes every row of e2e\.whole\.$/),
  ).toBeVisible();
  await confirm.getByRole("button", { name: "Run it" }).click();
  await expect(page.getByText("DELETE 1", { exact: true })).toBeVisible();
  await expect(openDialog(page, "Delete every row of e2e.whole?")).toHaveCount(0);
  await postgres("DROP TABLE e2e.whole");
});

test("shows command tags for writes", async ({ page }) => {
  await runQuery(page, "INSERT INTO e2e.scratch VALUES (1), (2)");
  await expect(page.getByText("INSERT 0 2")).toBeVisible();
  await expect(page.getByText("2 rows affected")).toBeVisible();
});

test("a connection that confirms writes shows the statements that may write, and runs them only once confirmed", async ({
  page,
}) => {
  await connect(page, { confirmWrites: true });
  await expect(page.locator("header").getByText("confirm writes", { exact: true })).toBeVisible();

  // A run of reads is not asked about.
  await runQuery(page, "SELECT 41 + 1 AS answer");
  await expect(page.getByRole("gridcell", { name: "42" })).toBeVisible();

  // Nothing of a run with a write in it runs before the answer, the read before the write included.
  await runQuery(
    page,
    "SELECT 'unasked' AS read;\nUPDATE e2e.scratch SET id = id WHERE false;\nDELETE FROM e2e.scratch WHERE false;",
  );
  const several = openDialog(page, "Run 2 statements that may write");
  await expect(
    several.getByRole("list", { name: "What will run" }).getByRole("listitem"),
  ).toHaveText([
    "UPDATE e2e.scratch SET id = id WHERE false",
    "DELETE FROM e2e.scratch WHERE false",
  ]);
  await several.getByRole("button", { name: "Cancel" }).click();
  await expect(several).toHaveCount(0);
  await expect(page.getByRole("gridcell", { name: "42" })).toBeVisible();

  await page.getByRole("button", { name: "Run all" }).click();
  await several.getByRole("button", { name: "Run them" }).click();
  await expect(page.getByText("3 statements in")).toBeVisible();
  await expect(page.getByRole("tab", { name: /UPDATE 0/ })).toBeVisible();
  await expect(page.getByRole("tab", { name: /DELETE 0/ })).toBeVisible();

  // One statement is asked about as one.
  await runQuery(page, "DELETE FROM e2e.scratch WHERE false");
  const one = openDialog(page, "Run 1 statement that may write");
  await one.getByRole("button", { name: "Run it" }).click();
  await expect(page.getByText("0 rows affected")).toBeVisible();
});

test("runs multiple statements into result tabs", async ({ page }) => {
  await runQuery(page, "SELECT 1 AS a; SELECT 2 AS b;");
  await expect(page.getByRole("tab", { name: /SELECT 1/ })).toHaveCount(2);
  await expect(page.getByText("2 statements in")).toBeVisible();
});

test("stops a read at the rows kept, and counts every row when asked", async ({ page }) => {
  await runQuery(page, "SELECT 1 AS one;\nSELECT n FROM generate_series(1, 10050) AS n;");
  await page.getByRole("tab", { name: "10,000+ rows" }).click();
  const result = page.getByRole("toolbar", { name: "Result" });
  await expect(result).toContainText("10,000+ rows");
  await expect(result).not.toContainText("SELECT 10050");

  // The chip's menu runs that statement again, alone and to its end, in the results' place.
  await result.getByRole("button", { name: "first 10,000 shown" }).click();
  const countAll = page.getByRole("menuitem", { name: /^Count all/ });
  const exportAll = page.getByRole("menuitem", { name: /^Export all rows to file…/ });
  await expect(countAll).toBeVisible();
  await expect(exportAll).toBeVisible();
  await expectAccessible(page, "a result read to the rows kept, its chip's menu open");
  await countAll.click();
  await expect(result).toContainText("10,050 rows");
  await expect(result).toContainText("SELECT 10050");
  await expect(page.getByRole("tab", { name: /rows|SELECT/ })).toHaveCount(0);
  // Counted, the chip offers no second count, and still every row to a file.
  await result.getByRole("button", { name: "first 10,000 shown" }).click();
  await expect(exportAll).toBeVisible();
  await expect(countAll).toHaveCount(0);
  await exportAll.click();
  const dialog = openDialog(page, EXPORT_ALL);
  await expect(dialog.getByLabel("What runs again")).toHaveText(
    "SELECT n FROM generate_series(1, 10050) AS n",
  );
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(page.locator(".query-pane").getByRole("textbox", { name: /editor$/ })).toContainText(
    "SELECT 1 AS one;",
  );
});

test("runs the statement at the cursor, and every statement with Run all", async ({ page }) => {
  const editor = page.getByRole("textbox", { name: "SQL editor" });
  await editor.click();
  await page.keyboard.insertText(
    "SELECT 1 AS first;\nSELECT 'cursor' AS second;\n\nSELECT 3 AS third;",
  );
  await page.keyboard.press("ControlOrMeta+Home");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(page.getByRole("gridcell", { name: "cursor" })).toBeVisible();
  await expect(page.getByRole("columnheader", { name: /^first/ })).toHaveCount(0);
  await expect(page.locator(".query-status")).not.toContainText("statements");

  await page.keyboard.press("ArrowDown");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.getByRole("gridcell", { name: "cursor" })).toBeVisible();

  await page.getByRole("button", { name: "Run all" }).click();
  await expect(page.getByText("3 statements in")).toBeVisible();
});

test("surfaces PostgreSQL errors with the code", async ({ page }) => {
  await runQuery(page, "SELEC oops");
  await expect(page.getByText(/syntax error/)).toBeVisible();
  await expect(page.getByText("42601")).toBeVisible();
  await expect(page.locator(".cm-error-mark")).toBeVisible();
});

test("says where a statement failed, and goes back there", async ({ page }) => {
  await runQuery(page, "SELECT 1;\nSELECT id,\n       nam\nFROM e2e.customers;");
  // The run stops at the statement that failed, whose tab is the one shown.
  await expect(page.getByRole("tab", { name: "2 failed" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(page.getByText("Statement 2 failed")).toBeVisible();
  await expect(page.locator(".cm-error-mark")).toHaveText("nam");
  const editor = page.getByRole("textbox", { name: "SQL editor" });
  await editor.click();
  await page.keyboard.press("ControlOrMeta+Home");
  await page.getByRole("button", { name: "Go to line 3, column 8" }).click();
  await expect(editor).toBeFocused();
  await page.keyboard.insertText("e");
  await expect(editor.locator(".cm-line").nth(2)).toHaveText("       enam");
});

test("formats the SQL from the button and the keyboard, as one step to undo", async ({ page }) => {
  const editor = page.getByRole("textbox", { name: "SQL editor" });
  const lines = editor.locator(".cm-line");
  await editor.click();
  await page.keyboard.insertText("select id, name from e2e.customers where id = 1");
  await page.getByRole("button", { name: "Format" }).click();
  await expect(lines).toHaveText([
    "SELECT",
    "id,",
    "name",
    "FROM",
    "e2e.customers",
    "WHERE",
    "id = 1",
  ]);
  await expect(editor).toBeFocused();
  await page.keyboard.press("ControlOrMeta+z");
  await expect(lines).toHaveText(["select id, name from e2e.customers where id = 1"]);

  // A selection is formatted alone.
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.insertText(";\nselect 2");
  await page.keyboard.press("Shift+Home");
  await page.keyboard.press("Shift+Alt+f");
  await expect(lines).toHaveText([
    "select id, name from e2e.customers where id = 1;",
    "SELECT",
    "2",
  ]);

  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.insertText("select 'unterminated");
  await page.keyboard.press("Shift+Alt+f");
  await expect(toast(page, "Not formatted. Parse error")).toBeVisible();
  await expect(lines).toHaveText(["select 'unterminated"]);
});

test("keeps query history across reloads", async ({ page }) => {
  const query = "SELECT 'history-marker'";
  await runQuery(page, query);
  await expect(page.getByText("history-marker").first()).toBeVisible();

  // The tab's text comes back with the page too, so it is replaced before the history gives the statement back.
  await page.reload();
  const editor = page.getByRole("textbox", { name: "SQL editor" });
  await editor.click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.insertText("SELECT 2");
  await page.keyboard.press("Escape");
  await expect(editor).not.toContainText("history-marker");
  await page.locator(".query-toolbar").getByRole("button", { name: "History" }).click();
  const history = page.locator('wa-drawer[open][label="Query history"]');
  await expect(history.getByRole("searchbox", { name: "Search history" })).toBeFocused();
  await history.getByText(query).click();
  await expect(editor).toContainText("history-marker");
  await expect(history).toHaveCount(0);
});

test("opens a cell in the viewer and copies rows", async ({ page }) => {
  await runQuery(page, "SELECT id, note FROM e2e.customers ORDER BY id LIMIT 2");
  await expect(page.getByText("2 rows", { exact: false })).toBeVisible();
  await page.getByText("note 1", { exact: true }).click();
  const drawer = page.locator("wa-drawer.cell-viewer");
  await expect(drawer).toHaveAttribute("open", "");
  await expect(drawer.getByText("Row 1 of 2")).toBeVisible();
  await expect(drawer.locator("pre")).toHaveText("note 1");
});

test("shows a result's JSON value in the editor, to read and fold and not to change", async ({
  page,
}) => {
  await runQuery(page, "SELECT doc FROM e2e.documents WHERE label = 'to-read'");
  await page.getByRole("gridcell").filter({ hasText: "9007199254740993" }).click();
  const drawer = page.locator("wa-drawer.cell-viewer");
  const value = drawer.getByRole("textbox", { name: "doc" });
  await expect(value).toHaveAttribute("aria-readonly", "true");
  await expect(value).toContainText('"id": 9007199254740993,');
  await expect(drawer.getByRole("button", { name: "Edit" })).toHaveCount(0);

  await drawer.getByTitle("Fold line").last().click();
  await expect(drawer.locator(".cm-foldPlaceholder")).toBeVisible();
  await expect(drawer.locator(".cm-line")).toHaveCount(4);

  await drawer.getByRole("button", { name: "Compact" }).click();
  await expect(value).toHaveText('{"id":9007199254740993,"tags":["a","b"]}');
  await value.click();
  await page.keyboard.insertText("typed");
  await page.keyboard.press("Backspace");
  await expect(value).toHaveText('{"id":9007199254740993,"tags":["a","b"]}');
});

test("exports a result as CSV", async ({ page }) => {
  await runQuery(page, "SELECT id, name FROM e2e.customers ORDER BY id LIMIT 2");
  await expect(page.getByText("2 rows", { exact: false })).toBeVisible();
  await page.getByRole("button", { name: "Export" }).click();
  const downloadPromise = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: "Download CSV" }).click();
  const download = await downloadPromise;
  expect(download.suggestedFilename()).toBe("statement-1.csv");
});

const EXPORT_ALL = "Export all rows to file";

test("Export all rows to file… writes every row of a statement, past the rows the grid keeps, as the format asked", async ({
  page,
}, testInfo) => {
  const csv = testInfo.outputPath("rows.csv");
  const inserts = testInfo.outputPath("rows.sql");
  mkdirSync(dirname(csv), { recursive: true });
  await runQuery(
    page,
    "SELECT 1 AS skipped; SELECT i AS id, 'row ' || i AS name FROM generate_series(1, 25000) AS i",
  );
  await page.getByRole("tab", { name: /^2 / }).click();
  await expect(page.getByText("first 10,000 shown")).toBeVisible();
  const open = async () => {
    await page.getByRole("button", { name: "Export" }).click();
    await page.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
    await expect(
      openDialog(page, EXPORT_ALL).getByRole("textbox", { name: /^File/ }),
    ).toBeVisible();
  };

  await open();
  const dialog = openDialog(page, EXPORT_ALL);
  await expect(dialog.getByLabel("What runs again")).toHaveText(
    "SELECT i AS id, 'row ' || i AS name FROM generate_series(1, 25000) AS i",
  );
  const start = dialog.getByRole("button", { name: "Export", exact: true });
  await expect(start).toBeDisabled();
  await expect(dialog.getByText("Name the file to export to.")).toBeVisible();
  await expectAccessible(page, "the Export all rows dialog", "wa-dialog.tool-dialog[open]");
  await dialog.getByRole("textbox", { name: /^File/ }).fill(csv);
  await start.click();
  await expect(dialog.getByText("Exported 25,000 rows")).toBeVisible();
  await expect(dialog.getByText(csv)).toBeVisible();
  await expectAccessible(page, "the Export all rows dialog, done", "wa-dialog.tool-dialog[open]");
  const lines = readFileSync(csv, "utf8").split("\r\n");
  expect([lines.length, lines[0], lines[1], lines[25000], lines[25001]]).toEqual([
    25002,
    "id,name",
    "1,row 1",
    "25000,row 25000",
    "",
  ]);
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);

  // A path typed never replaces the file there, and the way back keeps the form.
  await open();
  await dialog.getByRole("textbox", { name: /^File/ }).fill(csv);
  await start.click();
  await expect(dialog.getByRole("alert")).toContainText("the file already exists");
  expect(readFileSync(csv, "utf8").length).toBe(lines.join("\r\n").length);
  await dialog.getByRole("button", { name: "Back to the options" }).click();

  // INSERT statements name the table typed, and the file's extension follows the format.
  await dialog.getByRole("radio", { name: /^SQL/ }).click();
  await expect(dialog.getByRole("textbox", { name: /^File/ })).toHaveValue(inserts);
  await dialog.getByRole("textbox", { name: /^Table name/ }).fill('"e2e"."copies"');
  await start.click();
  await expect(dialog.getByText("Exported 25,000 rows")).toBeVisible();
  const statements = readFileSync(inserts, "utf8").split("\n");
  expect([statements.length, statements[0]]).toEqual([
    25001,
    `INSERT INTO "e2e"."copies" ("id", "name") VALUES ('1', 'row 1');`,
  ]);
});

test("the palette exports the statement at the cursor, and Cancel stops it and keeps no file", async ({
  page,
}, testInfo) => {
  const file = testInfo.outputPath("endless.json");
  mkdirSync(dirname(file), { recursive: true });
  await typeSql(
    page,
    page.locator(".query-pane"),
    "SELECT 1 AS skipped; WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT i, pg_sleep(0.0002) FROM n",
  );
  await searchPalette(page, "Export all rows");
  await page.getByRole("option", { name: /^Export all rows to file…/ }).click();
  const dialog = openDialog(page, EXPORT_ALL);
  await expect(dialog.getByText("the statement at the cursor")).toBeVisible();
  await dialog.getByRole("radio", { name: /^JSON/ }).click();
  await dialog.getByRole("textbox", { name: /^File/ }).fill(file);
  // The check below waits for the network to be quiet, which no request that runs without end lets it be.
  await page.waitForLoadState("networkidle");
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog.getByText(/^[\d,]+ rows, .+ written\.$/)).toBeVisible();
  expect(existsSync(`${file}.part`)).toBe(true);
  await expectAccessible(
    page,
    "the Export all rows dialog, running",
    "wa-dialog.tool-dialog[open]",
  );
  // A run is stopped by Cancel alone: Escape leaves the dialog and the export as they are.
  await page.keyboard.press("Escape");
  await expect(dialog.getByRole("status")).toContainText("written.");
  await dialog.getByRole("button", { name: "Cancel the export" }).click();
  await expect(dialog.getByText(/^Cancelled after /)).toBeVisible();
  await expect(dialog.getByText("Nothing was kept")).toBeVisible();
  expect([existsSync(file), existsSync(`${file}.part`)]).toEqual([false, false]);
});

test("on a connection that confirms writes, Export all rows asks before it runs a statement that may write", async ({
  page,
}, testInfo) => {
  const file = testInfo.outputPath("written.csv");
  mkdirSync(dirname(file), { recursive: true });
  const write = "UPDATE e2e.scratch SET id = id WHERE false RETURNING id";
  await connect(page, { confirmWrites: true });
  await typeSql(page, page.locator(".query-pane"), write);
  await searchPalette(page, "Export all rows");
  await page.getByRole("option", { name: /^Export all rows to file…/ }).click();
  const dialog = openDialog(page, EXPORT_ALL);
  await dialog.getByRole("textbox", { name: /^File/ }).fill(file);
  await dialog.getByRole("button", { name: "Export", exact: true }).click();

  const ask = openDialog(page, "Export a statement that may write");
  await expect(ask.getByRole("list", { name: "What will run" }).getByRole("listitem")).toHaveText([
    write,
  ]);
  expect([existsSync(file), existsSync(`${file}.part`)]).toEqual([false, false]);
  await ask.getByRole("button", { name: "Export it" }).click();
  await expect(ask).toHaveCount(0);
  await expect(dialog.getByText("Exported 0 rows")).toBeVisible();
  expect(existsSync(file)).toBe(true);
});

test("exports a result as an Excel workbook, its numbers and dates typed", async ({ page }) => {
  await runQuery(
    page,
    "SELECT 7 AS n, 'x' AS t, DATE '2000-01-01' AS d, TIMESTAMP '2000-01-01 12:00:00' AS ts, NULL::text AS z",
  );
  await expect(page.getByText("1 row", { exact: false })).toBeVisible();
  await page.getByRole("button", { name: "Export" }).click();
  const downloaded = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: "Download Excel" }).click();
  const download = await downloaded;
  expect(download.suggestedFilename()).toBe("statement-1.xlsx");
  const sheet = strFromU8(
    unzipSync(readFileSync(await download.path()))["xl/worksheets/sheet1.xml"]!,
  );
  expect(sheet).toContain(
    '<row r="2"><c r="A2"><v>7</v></c>' +
      '<c r="B2" t="inlineStr"><is><t xml:space="preserve">x</t></is></c>' +
      '<c r="C2" s="2"><v>36526</v></c><c r="D2" s="3"><v>36526.5</v></c></row>',
  );
});

test("exports a result as INSERT statements and copies it as Markdown", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await runQuery(page, "SELECT id, name FROM e2e.customers ORDER BY id LIMIT 2");
  await expect(page.getByText("2 rows", { exact: false })).toBeVisible();
  const exportMenu = page.getByRole("button", { name: "Export" });

  await exportMenu.click();
  const downloaded = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: /^Download SQL/ }).click();
  const download = await downloaded;
  expect(download.suggestedFilename()).toBe("statement-1.sql");
  expect(readFileSync(await download.path(), "utf8")).toBe(
    `INSERT INTO e2e.customers ("id", "name") VALUES ('1', 'customer_001');\n` +
      `INSERT INTO e2e.customers ("id", "name") VALUES ('2', 'customer_002');\n`,
  );

  await exportMenu.click();
  await page.getByRole("menuitem", { name: /^Copy as Markdown/ }).click();
  await expect(toast(page, "Copied 2 rows as Markdown")).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
    "| id | name |\n| --- | --- |\n| 1 | customer_001 |\n| 2 | customer_002 |\n",
  );
});

test("holds a tab's transaction across runs, apart from other tabs, until it ends", async ({
  page,
}) => {
  const toolbar = page.locator(".query-toolbar");
  const first = page.getByRole("link", { name: /Query \d+/ }).first();
  await runQuery(page, "BEGIN");
  await expect(toolbar.getByText("Transaction open")).toBeVisible();
  await expect(first).toContainText("Transaction open");
  await runQuery(page, "INSERT INTO e2e.scratch VALUES (41)");
  await expect(page.getByText("INSERT 0 1")).toBeVisible();

  // Another tab runs on a connection of its own, which does not see the uncommitted row.
  await page.getByRole("button", { name: "New query" }).click();
  await runQuery(page, "SELECT id FROM e2e.scratch WHERE id = 41");
  await expect(page.getByText("SELECT 0")).toBeVisible();
  await expect(toolbar.getByText("Transaction open")).toBeHidden();

  await first.click();
  await toolbar.getByRole("button", { name: "Commit" }).click();
  await expect(toolbar.getByText("Transaction open")).toBeHidden();
  await runQuery(page, "SELECT id FROM e2e.scratch WHERE id = 41");
  await expect(page.getByText("SELECT 1")).toBeVisible();

  // Rolled back, the delete is not kept.
  await runQuery(page, "BEGIN; DELETE FROM e2e.scratch WHERE id = 41");
  await expect(page.getByText("DELETE 1").first()).toBeVisible();
  await toolbar.getByRole("button", { name: "Rollback" }).click();
  await expect(toolbar.getByText("Transaction open")).toBeHidden();
  await runQuery(page, "SELECT id FROM e2e.scratch WHERE id = 41");
  await expect(page.getByText("SELECT 1")).toBeVisible();
});

test("a failed transaction is only rolled back, and closing its tab asks first", async ({
  page,
}) => {
  const toolbar = page.locator(".query-toolbar");
  await runQuery(page, "BEGIN; SELEC oops");
  await expect(toolbar.getByText("Transaction failed")).toBeVisible();
  await expect(toolbar.getByRole("button", { name: "Commit" })).toHaveCount(0);

  const title = (await page.locator(".tab-title").first().textContent()) ?? "";
  await page.getByRole("button", { name: `Close ${title}` }).click();
  await expect(page.getByText("This tab's open transaction will be rolled back")).toBeVisible();
  await page.getByRole("button", { name: "Roll back and close" }).click();
  await expect(page.getByRole("link", { name: new RegExp(`^${title}\\b`) })).toHaveCount(0);
  await expect(toolbar.getByText("Transaction failed")).toBeHidden();
});

test("cancels a running query", async ({ page }) => {
  const toolbar = page.locator(".query-toolbar");
  await runQuery(page, "SELECT pg_sleep(30)");
  await expect(page.getByText("running…", { exact: true })).toBeVisible();
  // While it runs the results say that they wait, and Run cannot start another.
  await expect(page.getByRole("region", { name: "Results" })).toHaveAttribute("aria-busy", "true");
  await toolbar.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByText(/cancelled after/)).toBeVisible();
  await expect(page.getByRole("heading", { name: "Cancelled" })).toBeVisible();
  await expect(toolbar.getByRole("button", { name: "Cancel" })).toHaveCount(0);
});

test("explains a statement as a plan tree", async ({ page }) => {
  // Narrow enough that the tree's columns once ran past the pane.
  await page.setViewportSize({ width: 1120, height: 800 });
  const split = page.locator("wa-split-panel.query-split");
  const position = await split.getAttribute("position");
  await typeSql(page, page.locator(".query-pane"), "SELECT * FROM e2e.customers WHERE id < 10");
  await page.getByRole("button", { name: "Explain" }).click();
  await page.getByRole("menuitem", { name: "Explain analyze" }).click();
  await expect(page.getByText(/execution [\d.,]+ ms/)).toBeVisible();
  await expect(
    page
      .getByText("Seq Scan")
      .or(page.getByText("Index Scan"))
      .or(page.getByText("Bitmap Heap Scan"))
      .first(),
  ).toBeVisible();
  await expect(page.getByText("own time", { exact: true })).toBeInViewport({ ratio: 1 });
  // The Explain menu's popup repositions itself inside the panel: the divider stays.
  await expect(split).toHaveAttribute("position", position ?? "");
});

/** explainAnalyze runs a statement through the toolbar's Explain analyze and waits for its plan. */
async function explainAnalyze(page: Page, sql: string) {
  await typeSql(page, page.locator(".query-pane"), sql);
  await page.getByRole("button", { name: "Explain" }).click();
  await page.getByRole("menuitem", { name: "Explain analyze" }).click();
  const plan = page.locator(".plan-view");
  await expect(plan.getByText(/execution [\d.,]+ ms/)).toBeVisible();
  return plan;
}

test("draws a typed EXPLAIN as its plan, and one that names a format as rows", async ({ page }) => {
  await runQuery(page, "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM e2e.customers WHERE id < 10");
  const plan = page.locator(".plan-view");
  await expect(plan.getByRole("table", { name: "Plan" })).toBeVisible();
  await expect(plan.getByText(/execution [\d.,]+ ms/)).toBeVisible();
  // What a step read is a size, its own.
  await expect(plan.getByText(/^Read \d[\d.,]* (B|kB|MB)/).first()).toBeVisible();

  await runQuery(page, "EXPLAIN (FORMAT YAML) SELECT * FROM e2e.customers WHERE id < 10");
  await expect(page.getByRole("columnheader", { name: /^QUERY PLAN/ })).toBeVisible();
  await expect(plan).toHaveCount(0);
});

test("marks what a plan's steps warn of and counts them over the plan", async ({ page }) => {
  // The tab keeps its session, so the sort that follows has too little memory and writes to disk.
  await runQuery(page, "SET work_mem = '64kB'");
  await expect(page.getByText("SET", { exact: true }).first()).toBeVisible();
  const plan = await explainAnalyze(
    page,
    "SELECT g FROM generate_series(1, 20000) AS g ORDER BY g DESC",
  );
  // The function's rows went to a temporary file too, before the sort read them.
  await expect(plan.locator(".plan-summary").getByText("2 spills", { exact: true })).toBeVisible();
  const sort = plan.getByRole("row").filter({ hasText: "Sort Method" });
  await expect(sort.getByText("spill", { exact: true })).toBeVisible();
  await expect(sort.getByText(/^Disk \d/)).toBeVisible();
  // The numbers are grouped alike, the estimate beside what ran.
  await expect(sort.getByRole("cell", { name: "20,000", exact: true })).toHaveCount(2);
  await plan.getByText("What these numbers count").click();
  await expect(plan.getByText(/Own time leaves the children's out/)).toBeVisible();
});

test("shows a plan as a flame graph, zooms it, and walks it by keyboard", async ({ page }) => {
  // An order no index gives, so the plan is a limit over a sort over a scan.
  const plan = await explainAnalyze(page, "SELECT * FROM e2e.customers ORDER BY md5(name) LIMIT 5");
  await plan.getByRole("radio", { name: "Flame graph" }).click();
  const graph = plan.getByRole("tree", { name: "Flame graph of the plan" });
  const cells = graph.getByRole("treeitem");
  await expect(cells.first()).toHaveAccessibleName(/^Limit [\d.,]+ ms, /);
  await expect(plan.getByRole("list", { name: "The color scale" })).toContainText("50% or more");

  // The arrows walk from a step to the one that feeds it and back, and the step walked to is spelled out.
  await cells.first().focus();
  await page.keyboard.press("ArrowDown");
  await expect(cells.nth(1)).toBeFocused();
  await expect(cells.nth(1)).toHaveAccessibleName(/^Sort/);
  await expect(plan.locator(".flame-facts")).toContainText("Sort");
  await page.keyboard.press("ArrowUp");
  await expect(cells.first()).toBeFocused();
  await page.keyboard.press("End");
  await expect(cells.last()).toBeFocused();
  await page.keyboard.press("Home");
  await page.keyboard.press("ArrowDown");

  // Enter zooms to the step's subtree, which then takes the whole width; Escape is the way back.
  const width = async () => (await cells.nth(1).boundingBox())?.width ?? 0;
  await page.keyboard.press("Enter");
  await expect(plan.getByRole("button", { name: "Whole plan" })).toBeVisible();
  const zoomed = await width();
  expect(zoomed).toBeGreaterThan(0.95 * ((await graph.boundingBox())?.width ?? Infinity));
  await page.keyboard.press("Escape");
  await expect(plan.getByRole("button", { name: "Whole plan" })).toHaveCount(0);
  await cells.nth(1).click();
  await expect(plan.getByRole("button", { name: "Whole plan" })).toBeVisible();
  await plan.getByRole("button", { name: "Whole plan" }).click();
  await expect(plan.getByRole("button", { name: "Whole plan" })).toHaveCount(0);

  // The picture is the graph's own cells, with no icon's outline in the file.
  await plan.getByRole("button", { name: "Export" }).click();
  const item = page.getByRole("menuitem", { name: "Download SVG" });
  await item.hover();
  const [download] = await Promise.all([
    page.waitForEvent("download"),
    item.getByRole("menuitem", { name: "Light", exact: true }).click(),
  ]);
  expect(download.suggestedFilename()).toBe("plan-flame-graph.svg");
  const svg = readFileSync(await download.path(), "utf8");
  expect(svg).toContain(">Limit<");
  expect(svg).not.toContain("<path");

  // The tab remembers the view for its next plan, and another tab starts as a tree.
  await page.getByRole("button", { name: "Explain" }).click();
  await page.getByRole("menuitem", { name: "Explain analyze" }).click();
  await expect(plan.getByRole("radio", { name: "Flame graph" })).toBeChecked();
  await expect(graph).toBeVisible();
  await searchPalette(page, "plan as a tree");
  await page.getByRole("option", { name: /^Show the plan as a tree/ }).click();
  await expect(plan.getByRole("table", { name: "Plan" })).toBeVisible();
});

test("compares a plan with an earlier one of its tab", async ({ page }) => {
  const plan = await explainAnalyze(page, "SELECT * FROM e2e.customers WHERE id < 10");
  // One plan has nothing to stand beside.
  await expect(plan.getByRole("button", { name: "Compare" })).toBeDisabled();
  await explainAnalyze(page, "SELECT * FROM e2e.customers WHERE id < 100 ORDER BY name");

  await plan.getByRole("button", { name: "Compare" }).click();
  const earlier = page.getByRole("menuitemcheckbox");
  await expect(earlier).toHaveCount(1);
  await expect(earlier).toContainText("id < 10");
  await earlier.click();
  const comparison = plan.getByRole("table", { name: "Plan comparison" });
  await expect(comparison).toBeVisible();
  await expect(plan.getByText("Compared with")).toBeVisible();
  await expect(plan.locator(".plan-compare-whole")).toContainText(
    /execution\s*[\d.,]+ ms → [\d.,]+ ms/,
  );
  // The sort is this plan's alone, and the scan under it stands beside the other plan's first step.
  await expect(comparison.getByRole("row").filter({ hasText: "Sort" })).toContainText(
    "in the other plan",
  );
  await expect(comparison.getByRole("columnheader", { name: "time" })).toBeVisible();

  await plan.getByRole("button", { name: "Stop comparing" }).click();
  await expect(comparison).toHaveCount(0);
  await expect(plan.getByRole("table", { name: "Plan" })).toBeVisible();
});
