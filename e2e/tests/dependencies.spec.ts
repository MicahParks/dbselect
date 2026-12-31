import { rmSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";

import { expect, type Locator, type Page, test } from "@playwright/test";

import {
  checkedChanges,
  chooseEngine,
  connect,
  connectionMenu,
  connectOnce,
  expectAccessible,
  openDependency,
  openDialog,
  openTable,
  pick,
  postgres,
  searchPalette,
  structureBar,
  structureMenu,
  toast,
  withSchemas,
} from "./helpers";
import { withShop } from "./shop";

/** structureOf opens a table's Structure tab. */
async function structureOf(page: Page, schema: string, table: string) {
  await openTable(page, schema, table);
  await page.getByRole("tab", { name: "Structure" }).click();
}

/** section is one of the two lists, brought into sight, which is when it is read. */
async function section(page: Page, title: "Used by" | "Uses") {
  await page
    .getByRole("group", { name: "Sections" })
    .getByRole("button", { name: title, exact: true })
    .click();
  return page.getByRole("region", { name: title, exact: true });
}

/** widenTotal stages a type orders.total's views refuse, and opens what the change touches. */
async function widenTotal(page: Page, schema: string) {
  await structureOf(page, schema, "orders");
  await page.getByRole("button", { name: "Edit column total" }).click();
  const drawer = page.locator("wa-drawer[open]");
  await drawer.getByRole("textbox", { name: "Type" }).fill("numeric(14,2)");
  await drawer.getByRole("button", { name: "Save column" }).click();
  await page.getByRole("button", { name: /^used by \d+: orders\.total$/ }).click();
  return structureBar(page);
}

const item = (within: Locator, name: RegExp) => within.getByRole("treeitem", { name });

test("lists what uses a table and a column, and goes on from what it lists", async ({ page }) => {
  await withShop("", async (schema) => {
    await connect(page);
    await structureOf(page, schema, "orders");
    const used = await section(page, "Used by");
    await expect(used.getByText(/^\d+ found$/)).toBeVisible();
    await expect(
      used.getByText("Not seen: SQL a routine builds as it runs, other databases"),
    ).toBeVisible();
    await expect(
      item(
        used,
        new RegExp(`^foreign key invoices_order_id_fkey on ${schema}\\.invoices .*recorded`),
      ),
    ).toBeVisible();
    const routine = item(
      used,
      new RegExp(`^function ${schema}\\.report_memos .*named in its source`),
    );
    await expect(routine).toBeVisible();

    // What only its text says uses the table explains itself, and marks the name in the text.
    await openDependency(routine);
    await expect(used.getByText(/^Found by reading its text\./)).toBeVisible();
    const source = used.getByLabel(`Source of ${schema}.report_memos`).locator("mark");
    await expect(source.first()).toHaveText("orders");

    // A view opens to its query and its own list, and what is above it again does not open.
    const totals = item(used, new RegExp(`^view ${schema}\\.order_totals .*recorded`));
    await openDependency(totals);
    await expect(
      item(totals, new RegExp(`^view ${schema}\\.monthly_report .*recorded`)),
    ).toBeVisible();
    await totals.getByRole("button", { name: `Open ${schema}.order_totals` }).click();
    await page.waitForURL(new RegExp(`/t/${schema}/order_totals$`));
    await page.getByRole("tab", { name: "Structure" }).click();
    const uses = await section(page, "Uses");
    await expect(item(uses, new RegExp(`^table ${schema}\\.orders`))).toBeVisible();
    await expect(uses.getByRole("combobox")).toHaveCount(0);
    const over = await section(page, "Used by");
    await expect(item(over, new RegExp(`^view ${schema}\\.monthly_report`))).toBeVisible();

    // One column's: from its row, then by the list's own field.
    await structureOf(page, schema, "orders");
    await page.getByRole("button", { name: "Used by… for column status" }).click();
    const field = used.getByRole("combobox", { name: "For" });
    await expect(field).toHaveValue("status");
    await expect(item(used, /^index orders_status recorded/)).toBeVisible();
    await expect(used.getByText("1 found")).toBeVisible();
    await field.click();
    await used.getByRole("option", { name: "memo", exact: true }).click();
    await expect(item(used, /report_memos .*named in its source/)).toBeVisible();
    await expect(field).toBeFocused();
  });
});

test("says none found, and never that nothing uses a column", async ({ page }) => {
  await withShop("CREATE TABLE S.alone (id integer PRIMARY KEY, memo text)", async (schema) => {
    await connect(page);
    await structureOf(page, schema, "alone");
    await page.getByRole("button", { name: "Used by… for column memo" }).click();
    const used = page.getByRole("region", { name: "Used by", exact: true });
    await expect(used.getByText("None found.")).toBeVisible();
    await expect(used.getByText(/^Not seen: /)).toBeVisible();
    await expect(used.getByRole("tree")).toHaveCount(0);
  });
});

test("walks the list from the keyboard, and finds it from the palette", async ({ page }) => {
  await withShop("", async (schema) => {
    await connect(page);
    await openTable(page, schema, "orders");
    await searchPalette(page, "What uses orders");
    await page.keyboard.press("Enter");
    const used = page.getByRole("region", { name: "Used by", exact: true });
    await expect(used.getByRole("heading", { name: "Used by" })).toBeFocused();
    const totals = item(used, new RegExp(`^view ${schema}\\.order_totals`));
    await expect(totals).toBeVisible();

    // The field and the graph's button come before the tree; in the tree Down moves, Right opens and reads, Left shuts.
    await page.keyboard.press("Tab");
    await expect(used.getByRole("combobox", { name: "For" })).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(used.getByRole("button", { name: /^Graph of what uses orders/ })).toBeFocused();
    await page.keyboard.press("Tab");
    const first = used.getByRole("treeitem").first();
    await expect(first).toBeFocused();
    await page.keyboard.press("End");
    await page.keyboard.press("Home");
    await expect(first).toBeFocused();
    await totals.focus();
    await page.keyboard.press("ArrowRight");
    const report = item(totals, new RegExp(`^view ${schema}\\.monthly_report`));
    await expect(report).toBeVisible();
    await expect(totals).toHaveAttribute("aria-expanded", "true");
    await page.keyboard.press("ArrowDown");
    await expect(item(totals, /Source of/)).toBeFocused();
    // The source's own keys scroll it, and leave the tree where it is.
    await page.keyboard.press("Tab");
    await expect(totals.locator("pre")).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(totals.locator("pre")).toBeFocused();
    await totals.focus();
    await page.keyboard.press("ArrowLeft");
    await expect(report).toBeHidden();
    await page.keyboard.press("Enter");
    await expect(report).toBeVisible();
  });
});

test("says what stops a table's drop before its name is typed, and what a dropped column breaks", async ({
  page,
}) => {
  await withShop("", async (schema) => {
    await connect(page);
    await structureOf(page, schema, "orders");
    await structureMenu(page);
    await page.getByRole("menuitem", { name: "Drop table" }).click();
    const drop = openDialog(page, `Drop ${schema}.orders`);
    await expect(
      drop.getByText(
        /^The database will refuse this drop while 1 foreign key references orders and 1 view uses it\./,
      ),
    ).toBeVisible();
    await expect(drop.getByRole("button", { name: "Cancel" })).toBeFocused();
    const stops = drop.getByRole("list", { name: "Stops it" });
    await expect(stops.getByText("invoices_order_id_fkey")).toBeVisible();
    await expect(stops.getByText(`${schema}.order_totals`)).toBeVisible();
    await expect(drop.getByRole("list", { name: "Goes with it" })).toContainText("orders_status");
    await expect(drop.getByRole("list", { name: "Left broken" })).toContainText("report_memos");
    await expectAccessible(page, "the drop dialog with what uses the table", "wa-dialog[open]");
    // The database has the last word.
    await drop.getByRole("textbox").fill("orders");
    await drop.getByRole("button", { name: "Drop table" }).click();
    await expect(drop.getByText("The table was not dropped")).toBeVisible();
    await drop.getByRole("button", { name: "Cancel" }).click();
    await expect(drop).toHaveCount(0);

    // A column whose index goes with it is a quiet chip; one a routine's text names is a loud one.
    await page.getByRole("button", { name: "Drop column status" }).click();
    const bar = structureBar(page);
    await expect(bar.getByRole("button", { name: "used by 1" })).toBeVisible();
    await page.getByRole("button", { name: "Drop column memo" }).click();
    await expect(bar.getByRole("button", { name: "used by 2" })).toBeVisible();
    await page.getByRole("button", { name: "used by 1: orders.memo" }).click();
    await expect(bar.getByRole("heading", { name: "What these changes touch" })).toBeFocused();
    await expect(bar.getByRole("heading", { name: "DROP COLUMN memo" })).toBeVisible();
    await expect(bar.getByRole("list", { name: "Left broken" })).toContainText("report_memos");
    await expectAccessible(page, "what staged drops touch", ".structure-tab");

    await bar.getByRole("button", { name: "Apply", exact: true }).click();
    const ask = openDialog(page, "Apply and leave 1 broken");
    await expect(ask.getByText("These changes drop column status, column memo.")).toBeVisible();
    await expect(
      ask.getByText(/stays, and fails the next time it runs\. It was found by reading its source/),
    ).toBeVisible();
    await ask.getByRole("button", { name: "Apply" }).click();
    await expect(toast(page, "Applied 2 structure changes")).toBeVisible();
    // What was read before the change is read again.
    const used = await section(page, "Used by");
    await expect(used.getByText("orders_status")).toHaveCount(0);
  });
});

test("drops and makes again the views a type change is refused for, once that is agreed to", async ({
  page,
}) => {
  await withShop("GRANT SELECT ON S.order_totals TO PUBLIC", async (schema) => {
    await connect(page);
    const bar = await widenTotal(page, schema);
    await expect(bar.getByText("The database refuses the change while these exist.")).toBeVisible();
    await expect(bar.getByText(`${schema}.monthly_report, ${schema}.order_totals`)).toBeVisible();
    const remake = bar.getByRole("switch", { name: "Drop and remake these 2 views" });
    await expect(remake).not.toBeChecked();
    await bar.getByRole("button", { name: "SQL" }).click();
    const sql = bar.getByLabel("Statements of the pending structure changes");
    await expect(sql).toContainText("numeric(14,2)");
    await expect(sql).not.toContainText("DROP VIEW");
    await remake.press("Space");
    await expect(remake).toBeChecked();
    await expect(sql).toContainText("DROP VIEW");
    await expect(sql).toContainText("order_totals");
    await expectAccessible(page, "the views in the way of a type change", ".structure-tab");

    await bar.getByRole("button", { name: "Apply", exact: true }).click();
    await expect(toast(page, "Applied 1 structure change")).toBeVisible();
    const [row] = await postgres(
      `SELECT format_type(atttypid, atttypmod) AS type,
         has_table_privilege('public', '${schema}.order_totals', 'SELECT') AS granted,
         to_regclass('${schema}.monthly_report') IS NOT NULL AS remade
       FROM pg_attribute WHERE attrelid = '${schema}.orders'::regclass AND attname = 'total'`,
    );
    expect(row).toEqual({ type: "numeric(14,2)", granted: true, remade: true });
  });
});

test("says which views are left to be dropped by hand", async ({ page }) => {
  const stats = "CREATE MATERIALIZED VIEW S.order_stats AS SELECT max(total) AS most FROM S.orders";
  await withShop(stats, async (schema) => {
    await connect(page);
    const bar = await widenTotal(page, schema);
    await expect(bar.getByRole("list", { name: "Views to drop by hand" })).toContainText(
      `${schema}.order_stats is a materialized view`,
    );
    await expect(
      bar.getByText("This change can be made once that view is dropped by hand."),
    ).toBeVisible();
    await expect(bar.getByRole("switch")).toHaveCount(0);
  });
});

test("says on SQLite that a table's drop reads the tables with a key to it", async ({
  page,
}, testInfo) => {
  const file = testInfo.outputPath("keyed.db");
  rmSync(file, { force: true });
  const db = new DatabaseSync(file);
  db.exec(`
    CREATE TABLE authors (id INTEGER PRIMARY KEY, name TEXT NOT NULL);
    CREATE TABLE books (id INTEGER PRIMARY KEY, author_id INTEGER NOT NULL REFERENCES authors (id));
    CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT);
    INSERT INTO authors VALUES (1, 'Ada');
    INSERT INTO books VALUES (1, 1);`);
  db.close();
  await page.goto("/connect/new");
  await chooseEngine(page, "SQLite");
  await page.getByRole("textbox", { name: "Database file" }).fill(file);
  await connectOnce(page);
  const reads =
    /dbSelect reads every table with a foreign key to authors, whole, for up to two seconds/;

  await structureOf(page, "main", "authors");
  await structureMenu(page);
  await page.getByRole("menuitem", { name: "Drop table" }).click();
  const drop = openDialog(page, "Drop main.authors");
  await expect(drop.getByRole("list", { name: "Stops it" })).toContainText("books");
  await expect(drop.getByText(reads)).toBeVisible();
  await drop.getByRole("button", { name: "Cancel" }).click();
  await expect(drop).toHaveCount(0);

  // A table no key references has no rows of another to read, and its dialog does not say it reads any.
  await structureOf(page, "main", "notes");
  await structureMenu(page);
  await page.getByRole("menuitem", { name: "Drop table" }).click();
  const quiet = openDialog(page, "Drop main.notes");
  await expect(quiet.getByRole("textbox")).toBeVisible();
  await expect(quiet.getByText(/reads every table with a foreign key/)).toHaveCount(0);
});

test("counts on a compare's rows what uses what they drop, ticked or not", async ({ page }) => {
  const statements = `
    CREATE TABLE SRC.users (id integer PRIMARY KEY, email text NOT NULL);
    CREATE TABLE TGT.users (id integer PRIMARY KEY, email text NOT NULL, code char(4), spare text);
    CREATE VIEW SRC.coded AS SELECT id FROM SRC.users;
    CREATE VIEW TGT.coded AS SELECT id FROM TGT.users;
    CREATE TABLE TGT.old_audit (note text);
    CREATE VIEW TGT.audit_notes AS SELECT note FROM TGT.old_audit;
    CREATE FUNCTION TGT.code_of(integer) RETURNS text LANGUAGE plpgsql AS $$
      BEGIN RETURN (SELECT code FROM TGT.users WHERE id = $1); END $$;
    CREATE FUNCTION TGT.label(integer) RETURNS text LANGUAGE sql AS 'SELECT ''n'' || $1';
    CREATE VIEW TGT.labels AS SELECT TGT.label(id) AS label FROM TGT.users;`;
  await withSchemas(statements, async (source, target) => {
    await connect(page);
    await connectionMenu(page, "Compare schemas…");
    await page.waitForURL(/\/compare\?/);
    await pick(page, "Target schema", target);
    await pick(page, "Source schema", source);
    const list = page.getByRole("list", { name: "Differences", exact: true });
    // A function's drop counts the view that calls it, whose own drop is not ticked, and says the view stops it.
    await page.getByRole("checkbox", { name: "Drop function label(integer)" }).press("Space");
    const calls = list.getByRole("button", { name: "used by 1: label" });
    await calls.click();
    await expect(list.getByRole("list", { name: "Stops it" })).toContainText("labels");
    await calls.click();
    await page.getByRole("checkbox", { name: "Drop view labels" }).press("Space");
    await expect(calls).toHaveCount(0);

    // A column's drop leaves broken the function that reads it, unless the same apply drops the function too.
    const code = page.getByRole("checkbox", { name: /^Drop column code of table users$/ });
    await code.press("Space");
    const chip = list.getByRole("button", { name: "used by 1: users.code" });
    await expect(chip).toBeVisible();
    // A column nothing found uses has no chip.
    await expect(list.getByRole("button", { name: /^used by/ })).toHaveCount(1);
    await page.getByRole("checkbox", { name: "Drop function code_of(integer)" }).press("Space");
    await expect(chip).toHaveCount(0);
    await page.getByRole("checkbox", { name: "Drop function code_of(integer)" }).press("Space");
    await chip.click();
    await expect(list.getByRole("heading", { name: "What this change touches" })).toBeFocused();
    await expect(list.getByRole("list", { name: "Left broken" })).toContainText("code_of");
    await expectAccessible(page, "what a compare's row touches", ".compare-pane");

    // A view dropped by the same apply stops nothing; one whose own drop is not ticked does.
    await page.getByRole("checkbox", { name: "Drop table old_audit" }).press("Space");
    await expect(list.getByRole("button", { name: "used by 1: old_audit" })).toBeVisible();
    await page.getByRole("checkbox", { name: "Drop view audit_notes" }).press("Space");
    await expect(list.getByRole("button", { name: /^used by/ })).toHaveCount(1);
    await checkedChanges(page)
      .getByRole("button", { name: /^Apply/ })
      .click();
    await expect(
      openDialog(page, `Apply to ${target}`).getByText(/code_of\(\) stays, and fails/),
    ).toBeVisible();
  });
});
