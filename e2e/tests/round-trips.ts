// A table's rows and structure changed, then committed or taken back: the round trips tables.spec.ts runs on
// PostgreSQL and engines.spec.ts on every engine, and the steps they are made of. helpers.ts re-exports them.
import { dirname, resolve } from "node:path";

import { expect, type Locator, type Page } from "@playwright/test";

import {
  committed,
  openTable,
  pagerRange,
  pendingBar,
  structureBar,
  structureMenu,
  toast,
} from "./screens";

/** stageEdit gives the cell that shows text a new value, which waits as a pending change. */
export async function stageEdit(page: Page, text: string, value: string) {
  await page.getByText(text, { exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "Edit value…" }).click();
  const drawer = page.locator("wa-drawer.cell-viewer");
  await drawer.getByRole("textbox").fill(value);
  await drawer.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText(value, { exact: true })).toBeVisible();
}

/**
 * stageInsert stages a new row labeled gamma whose qty is 7, from the Insert drawer: the label by its choice of
 * how it is filled, and the qty by typing in its field, which makes a value of a column that started as NULL.
 */
export async function stageInsert(page: Page, schema: string, table: string) {
  // The empty state of a table without rows has an Insert a row of its own.
  await page.getByRole("button", { name: "Insert", exact: true }).click();
  const insert = page.locator("wa-drawer").filter({ hasText: `Insert into ${schema}.${table}` });
  // A select's menu closing is not the drawer closing.
  await insert.getByRole("combobox", { name: "How label is filled" }).click();
  await page.getByRole("option", { name: "Value", exact: true }).click();
  await insert.locator("wa-textarea").first().getByRole("textbox").fill("gamma");
  await insert.getByRole("textbox").last().fill("7");
  await expect(insert.getByRole("combobox", { name: "How qty is filled" })).toHaveValue("Value");
  await insert.getByRole("button", { name: "Insert row" }).click();
}

/** discardPending takes back what a bar of pending changes holds, through the dialog that asks first. */
export async function discardPending(page: Page, bar: Locator) {
  await bar.getByRole("button", { name: "Discard" }).click();
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Discard" }).click();
  await expect(bar).not.toBeVisible();
}

/**
 * editRoundTrip stages an edit and a new row, reads the SQL, and commits both at once; then it stages the new
 * row's deletion and commits it from the keyboard. The table's first row is labeled alpha.
 */
export async function editRoundTrip(page: Page, schema: string, table: string) {
  await openTable(page, schema, table);
  await expect(page.getByText("alpha")).toBeVisible();
  const bar = pendingBar(page);
  await expect(bar).not.toBeVisible();

  await stageEdit(page, "alpha", "alpha-edited");
  await expect(bar.getByText("1 pending change", { exact: true })).toBeVisible();

  await stageInsert(page, schema, table);
  await expect(page.getByText("gamma")).toBeVisible();
  await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();

  await bar.getByRole("button", { name: "SQL" }).click();
  const sql = bar.getByLabel("Statements of the pending changes");
  await expect(sql).toContainText(/= N?'alpha-edited' WHERE/);
  await expect(sql).toContainText(/VALUES \(N?'gamma', 7\)/);

  await bar.getByRole("button", { name: "Commit", exact: true }).click();
  await expect(committed(page, 2)).toBeVisible();
  await expect(bar).not.toBeVisible();
  await expect(page.getByText("alpha-edited")).toBeVisible();
  await expect(page.getByText("gamma")).toBeVisible();

  await page.getByRole("row").filter({ hasText: "gamma" }).locator("wa-checkbox").click();
  await page.getByRole("button", { name: /Delete 1/ }).click();
  await expect(bar.getByText("1 row deleted")).toBeVisible();
  await expect(page.getByText("gamma")).toBeVisible();
  await page.keyboard.press("ControlOrMeta+s");
  await expect(committed(page, 1)).toBeVisible();
  await expect(page.getByText("gamma")).not.toBeVisible();
}

/**
 * insertRoundTrip inserts a row into a table that finds no row by a key and commits it, after seeing that a stored
 * row is neither edited nor deleted. The table's first row is labeled alpha.
 */
export async function insertRoundTrip(page: Page, schema: string, table: string) {
  await openTable(page, schema, table);
  await page.getByText("alpha", { exact: true }).click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "Copy value" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Edit value…" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  const stored = page.getByRole("row").filter({ hasText: "alpha" }).locator("wa-checkbox");
  await stored.click();
  await expect(page.getByRole("button", { name: /^Delete/ })).toBeDisabled();
  await stored.click();

  const bar = pendingBar(page);
  await stageInsert(page, schema, table);
  await expect(bar.getByText("1 pending change", { exact: true })).toBeVisible();
  await bar.getByRole("button", { name: "SQL" }).click();
  await expect(bar.getByLabel("Statements of the pending changes")).toContainText(
    "VALUES ('gamma', 7)",
  );
  await bar.getByRole("button", { name: "Commit", exact: true }).click();
  await expect(committed(page, 1)).toBeVisible();
  await expect(bar).not.toBeVisible();
  await expect(page.getByText("gamma", { exact: true })).toBeVisible();
}

/**
 * chooseFile gives the open import dialog a file of this text. The place to drop one is in sight until then, and gone
 * after: the file goes to an input no one sees, which would take it either way.
 */
export async function chooseFile(page: Page, name: string, text: string) {
  const input = page.locator("wa-dialog[open] wa-file-input");
  const place = input.getByText("Drop file here");
  await expect(place).toBeVisible();
  await input
    .locator("input[type=file]")
    .setInputFiles({ name, mimeType: "text/plain", buffer: Buffer.from(text) });
  await expect(place).toBeHidden();
}

/**
 * cascadeRoundTrip deletes a row of table, labelled beta, that dependents' rows reference: the commit is refused,
 * the preview names dependents, and the cascade deletes all of them.
 */
export async function cascadeRoundTrip(
  page: Page,
  schema: string,
  table: string,
  dependents: string,
  rows: number,
) {
  await openTable(page, schema, table);
  await page.getByRole("row").filter({ hasText: "beta" }).locator("wa-checkbox").click();
  await page.getByRole("button", { name: /Delete 1/ }).click();
  const bar = pendingBar(page);
  await bar.getByRole("button", { name: "Commit", exact: true }).click();
  await expect(bar.getByText("Nothing was changed")).toBeVisible();
  await bar.getByRole("button", { name: "Show what depends on these rows" }).click();
  await expect(bar.getByRole("cell", { name: `${schema}.${dependents}` })).toBeVisible();
  await bar.getByRole("button", { name: `Commit, deleting all ${rows} rows` }).click();
  await expect(page.getByText("beta", { exact: true })).not.toBeVisible();
}

/**
 * importRoundTrip imports a file whose third row the database refuses, of which nothing is kept, then one it
 * takes, into a table of a unique label and a quantity that holds no row with these labels.
 */
export async function importRoundTrip(
  page: Page,
  schema: string,
  table: string,
  refused = "label;qty\nrefused-1;1\nrefused-2;2\nrefused-1;3\n",
) {
  await openTable(page, schema, table);
  const dialog = page.locator("wa-dialog[open]");
  const open = page.getByRole("button", { name: "Import", exact: true }).first();

  // A file whose third row the table refuses.
  await open.click();
  await chooseFile(page, "refused.csv", refused);
  await expect(dialog.getByRole("combobox", { name: "Delimiter" })).toHaveValue("Semicolon");
  await expect(dialog.getByRole("cell", { name: "refused-1" }).first()).toBeVisible();
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(dialog.getByText("Nothing was imported")).toBeVisible();
  await expect(dialog.locator("dt", { hasText: "Row" }).locator("+ dd")).toHaveText("3");
  const label = refused.split("\n")[3]!.split(";")[0]!;
  const row = dialog.getByRole("table", { name: /^Row 3 of the file/ });
  await expect(row.getByRole("cell", { name: label })).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).not.toBeVisible();
  await page.getByRole("button", { name: "Refresh rows" }).click();
  await expect(page.getByText("refused-2")).not.toBeVisible();

  // A header in another case, a quoted comma, an empty field, and a column the table does not have.
  await open.click();
  await chooseFile(page, "kept.csv", 'LABEL,qty,extra\n"kept, one",5,x\nkept-two,,y\n');
  await expect(dialog.getByRole("combobox", { name: "extra" })).toHaveValue("Leave out");
  await expect(dialog.getByRole("cell", { name: "kept, one" }).last()).toBeVisible();
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported 2 rows")).toBeVisible();
  await expect(dialog).not.toBeVisible();
  await expect(page.getByText("kept, one")).toBeVisible();
  await expect(
    page.getByRole("row").filter({ hasText: "kept-two" }).getByText("NULL"),
  ).toBeVisible();
}

/** newTableFromFile opens New table from a file… from the catalog, and is its dialog. */
export async function newTableFromFile(page: Page): Promise<Locator> {
  // The menu's button takes no click while the catalog is read.
  await expect(page.getByRole("treeitem").first()).toBeVisible();
  await page.getByRole("button", { name: "Catalog options" }).click();
  await page.getByRole("menuitem", { name: "New table from a file…" }).click();
  return page.locator("wa-dialog[open]");
}

/** rowsPanel is the open table's rows, without the first rows of a file that a dialog shows until it has closed. */
export function rowsPanel(page: Page): Locator {
  return page.getByRole("tabpanel", { name: "Rows" });
}

/** pickSchema picks the new table's schema, where the login sees more than one: the dialog asks for none where not. */
export async function pickSchema(page: Page, dialog: Locator, schema: string) {
  await expect(dialog.getByRole("textbox", { name: "Table name" })).toBeVisible();
  const schemas = dialog.getByRole("combobox", { name: "Schema" });
  if ((await schemas.count()) > 0) {
    await schemas.click();
    await page.getByRole("option", { name: schema, exact: true }).click();
  }
}

/** A value of every kind a type is taken for, and a row that gives only its code. */
const kinds = {
  code: "02134",
  big: "9223372036854775807",
  price: "12345678901234567.25",
  ratio: "1.5e-3",
  flag: "true",
  day: "2026-01-31",
  at: "2026-01-31 10:20:30.5",
  iso: "2026-01-31T10:20:30",
  zoned: "2026-01-31T10:20:30Z",
  uid: "0b0a6c1e-8f5d-4f1c-9b60-0a3d3b1f2c4d",
  note: "long ".repeat(1200),
};

/**
 * importIntoNewTable makes a table from a CSV file with a value of every kind, first refused by a column that takes
 * no NULL, which leaves no table, then taken. It leaves the new table open.
 */
export async function importIntoNewTable(page: Page, schema: string, table: string) {
  const dialog = await newTableFromFile(page);
  const create = dialog.getByRole("button", { name: "Create and import" });
  await expect(create).toBeDisabled();
  const names = Object.keys(kinds);
  const blank = names.map((name) => (name === "code" ? "00501" : "")).join(",");
  await chooseFile(
    page,
    `${table}.csv`,
    `${names.join()}\n${Object.values(kinds).join()}\n${blank}\n`,
  );
  await expect(dialog.getByRole("textbox", { name: "Table name" })).toHaveValue(table);
  await pickSchema(page, dialog, schema);
  await expect(dialog.getByRole("textbox", { name: "Name of column 2" })).toHaveValue("big");
  await expect(dialog.getByLabel("Statement")).toContainText("CREATE TABLE");

  // The second row gives big nothing.
  const takesNull = dialog.locator('[data-column="2"] wa-checkbox', { hasText: "NULL" });
  await takesNull.click();
  await create.click();
  await expect(dialog.getByText("Nothing was imported")).toBeVisible();
  await expect(dialog.getByText("The new table was dropped.")).toBeVisible();
  await expect(dialog.locator("dt", { hasText: "Row" }).locator("+ dd")).toHaveText("2");

  // The same name is free: a CREATE TABLE of a table that was left would be refused.
  await takesNull.click();
  await create.click();
  await expect(toast(page, `Created ${schema}.${table} with 2 rows`)).toBeVisible();
  await expect(dialog).not.toBeVisible();
  await page.waitForURL(new RegExp(`/${table}$`));
  await expect(pagerRange(page)).toContainText("2");
  for (const exact of [kinds.code, "00501", kinds.big, kinds.price]) {
    await expect(rowsPanel(page).getByText(exact, { exact: true })).toBeVisible();
  }
}

/**
 * importJSONIntoNewTable makes a table from a JSON file whose second object has a field the first lacks, and an object
 * in a field of its own. A string of digits stays one. It leaves the new table open.
 */
export async function importJSONIntoNewTable(page: Page, schema: string, table: string) {
  const dialog = await newTableFromFile(page);
  const lines = [
    { id: 1, sku: "007", made: { by: "ada" } },
    { id: 2, sku: "x", late: true },
  ];
  await chooseFile(page, `${table}.json`, lines.map((line) => JSON.stringify(line)).join("\n"));
  await pickSchema(page, dialog, schema);
  await expect(dialog.getByRole("textbox", { name: "Name of column 4" })).toHaveValue("late");
  await dialog.getByRole("button", { name: "Create and import" }).click();
  await expect(toast(page, `Created ${schema}.${table} with 2 rows`)).toBeVisible();
  await page.waitForURL(new RegExp(`/${table}$`));
  await expect(rowsPanel(page).getByText("007", { exact: true })).toBeVisible();
  await expect(page.getByRole("gridcell", { name: /^\{\s*"by":\s*"ada"\s*\}$/ })).toBeVisible();
}

/** parquetFixture is a Parquet file of two rows, with a column of every type and a second row that gives only its code. */
export const parquetFixture = resolve(
  import.meta.dirname,
  "../../internal/parquetfile/testdata/kinds.parquet",
);

/**
 * withPaths stands in for the desktop shell, which alone tells where a file chosen is: every one is in folder. What else
 * the page tells the shell goes nowhere.
 */
export async function withPaths(page: Page, folder: string) {
  const standIn = (folder: string) => {
    const shell = {
      pathOf: (file: File) => `${folder}/${file.name}`,
      aiWritesWait: () => undefined,
      onReviewAiWrites: () => () => undefined,
    };
    (window as unknown as Record<string, unknown>).dbselectDesktop = shell;
  };
  await page.addInitScript(standIn, folder);
  await page.evaluate(standIn, folder);
}

/** importParquetIntoNewTable makes a table with a column of every type a Parquet file has. It leaves the table open. */
export async function importParquetIntoNewTable(page: Page, schema: string, table: string) {
  await withPaths(page, dirname(parquetFixture));
  const dialog = await newTableFromFile(page);
  await dialog.locator("wa-file-input input[type=file]").setInputFiles(parquetFixture);
  const name = dialog.getByRole("textbox", { name: "Table name" });
  await expect(name).toHaveValue("kinds");
  await name.fill(table);
  await pickSchema(page, dialog, schema);
  await dialog.getByRole("button", { name: "Create and import" }).click();
  await expect(toast(page, `Created ${schema}.${table} with 2 rows`)).toBeVisible();
  await page.waitForURL(new RegExp(`/${table}$`));
  for (const exact of ["02134", "00501", "9223372036854775807", "18446744073709551615"]) {
    await expect(rowsPanel(page).getByText(exact, { exact: true })).toBeVisible();
  }
}

/** dropTable drops the open table from its Structure tab, once its name is typed. */
export async function dropTable(page: Page, schema: string, name: string) {
  const dialog = page.locator("wa-dialog[open]");
  await structureMenu(page);
  await page.getByRole("menuitem", { name: "Drop table" }).click();
  const drop = dialog.getByRole("button", { name: "Drop table" });
  await expect(drop).toBeDisabled();
  await dialog.getByRole("textbox").fill(name);
  await drop.click();
  await expect(toast(page, `Dropped ${schema}.${name}`)).toBeVisible();
}

/** addColumn stages a new column of the open table's structure. */
export async function addColumn(page: Page, name: string, type: string) {
  // The first is the structure toolbar's: the drawer's button of the same name follows it.
  await page.getByRole("button", { name: "Add column", exact: true }).first().click();
  const drawer = page.locator("wa-drawer[open]");
  await drawer.getByRole("textbox", { name: "Name" }).fill(name);
  await drawer.getByRole("textbox", { name: "Type" }).fill(type);
  await drawer.getByRole("button", { name: "Add column" }).click();
  await expect(drawer).not.toBeVisible();
}

/** Structure is what an engine does to a table's structure, for structureRoundTrip. */
export interface Structure {
  /** type is a column's type in the engine's words. */
  type: string;
  /** rollsBack takes the changes before a refused one back with it. */
  rollsBack: boolean;
  /** alters changes a column's type and adds a key on a table that exists; checks adds a check in place of the key. */
  alters: boolean;
  /** retypes offers a column's type in its drawer where alters is false: the engine may, its catalog not. */
  retypes?: boolean;
  checks?: boolean;
  /** indexes adds an index, where it is not false; where it is, Add index is not drawn. */
  indexes?: boolean;
  statements?: string[];
  /** retyped is the type a column is changed to, and shown, the shown text where it reads otherwise. */
  retyped?: { type: string; shown: RegExp };
  /** renames renames a table, where it is not false; where it is, More has no Rename table…: Firebird's. */
  renames?: boolean;
}

/**
 * structureRoundTrip changes a table of a label, a quantity, and a legacy column, then renames and drops it, as
 * what says the engine does.
 */
export async function structureRoundTrip(
  page: Page,
  schema: string,
  table: string,
  what: Structure,
) {
  await openTable(page, schema, table);
  await page.getByRole("tab", { name: "Structure" }).click();
  const bar = structureBar(page);
  const columns = page.getByRole("grid", { name: "Columns" });
  const dialog = page.locator("wa-dialog[open]");
  const apply = async () => {
    await bar.getByRole("button", { name: "Apply", exact: true }).click();
  };

  // A change the database refuses, a second column of a name the table has: the one before it is taken
  // back with it, or stays.
  await addColumn(page, "kept", what.type);
  await addColumn(page, "label", what.type);
  await apply();
  if (what.rollsBack) {
    await expect(bar.getByText("Nothing was changed")).toBeVisible();
    await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();
  } else {
    await expect(bar.getByText("1 of 2 changes were applied and stay.")).toBeVisible();
    await expect(bar.getByText("1 pending change", { exact: true })).toBeVisible();
  }
  await discardPending(page, bar);
  await expect(columns.getByText("kept", { exact: true })).toHaveCount(what.rollsBack ? 0 : 1);

  // A new column, a rename, a drop, and an index, read as SQL and applied together.
  await addColumn(page, "note", what.type);
  await page.getByRole("button", { name: "Edit column qty" }).click();
  const drawer = page.locator("wa-drawer[open]");
  await expect(drawer.getByRole("textbox", { name: "Type" })).toBeEnabled({
    enabled: what.alters || what.retypes === true,
  });
  await drawer.getByRole("textbox", { name: "Name" }).fill("quantity");
  await drawer.getByRole("button", { name: "Save column" }).click();
  await page.getByRole("button", { name: "Drop column legacy" }).click();
  const indexes = what.indexes !== false;
  await expect(page.getByRole("button", { name: "Add index" })).toHaveCount(indexes ? 1 : 0);
  if (indexes) {
    await page.getByRole("button", { name: "Add index" }).click();
    await dialog.getByRole("textbox", { name: "Columns" }).fill("label, quantity");
    await dialog.getByRole("button", { name: "Add index" }).click();
  }
  const changes = indexes ? 4 : 3;
  await expect(bar.getByText(`${changes} pending changes`, { exact: true })).toBeVisible();
  await expect(bar.getByText(indexes ? "3 columns · 1 index" : "3 columns")).toBeVisible();

  await bar.getByRole("button", { name: "SQL" }).click();
  const sql = bar.getByLabel("Statements of the pending structure changes");
  const statements = what.statements ?? [
    "DROP COLUMN",
    "RENAME COLUMN",
    "ADD COLUMN",
    "CREATE INDEX",
  ];
  for (const statement of statements) {
    await expect(sql).toContainText(statement);
  }
  await apply();
  await expect(dialog.getByText("These changes drop column legacy.")).toBeVisible();
  await dialog.getByRole("button", { name: "Apply" }).click();
  // CockroachDB applies each statement as a schema change job of its own, which under a full run's workers took
  // longer than an expect's five seconds for four of them.
  await expect(toast(page, `Applied ${changes} structure changes`)).toBeVisible({
    timeout: 20_000,
  });
  await expect(bar).not.toBeVisible();
  await expect(columns.getByText("quantity", { exact: true })).toBeVisible();
  await expect(columns.getByText("legacy", { exact: true })).toHaveCount(0);
  if (indexes) {
    await expect(
      page
        .getByRole("grid", { name: "Indexes" })
        .getByText(`${table}_label_quantity_idx`, { exact: true }),
    ).toBeVisible();
  }

  // What an engine does to a table that exists: a column's type and a key or a check, or neither.
  const add = what.checks ? "Add check" : "Add key";
  await expect(page.getByRole("button", { name: add })).toHaveCount(what.alters ? 1 : 0);
  if (what.alters) {
    const retyped = what.retyped ?? {
      type: "varchar(40)",
      shown: /varchar2?\(40\)|character varying\(40\)/i,
    };
    const constraint = what.checks ? "shaped_quantity_check" : "shaped_quantity_key";
    await page.getByRole("button", { name: "Edit column note" }).click();
    await drawer.getByRole("textbox", { name: "Type" }).fill(retyped.type);
    await drawer.getByRole("button", { name: "Save column" }).click();
    await page.getByRole("button", { name: add }).click();
    if (what.checks) {
      // A check is the one kind such an engine adds, so the dialog offers no other, and it is the one picked.
      const kinds = dialog.getByRole("radiogroup", { name: "Kind" }).getByRole("radio");
      await expect(kinds).toHaveCount(1);
      await expect(dialog.getByRole("radio", { name: /^Check/ })).toBeChecked();
      await dialog.getByRole("textbox", { name: "Condition" }).fill("quantity >= 0");
    } else {
      await dialog.getByRole("textbox", { name: "Columns" }).fill("quantity");
    }
    await dialog.getByRole("textbox", { name: "Name" }).fill(constraint);
    await dialog.getByRole("button", { name: add }).click();
    await apply();
    // Pressed before what uses the column is read, Apply asks first.
    const applied = toast(page, "Applied 2 structure changes");
    const asks = dialog.getByRole("button", { name: "Apply", exact: true });
    await expect(applied.or(asks).first()).toBeVisible({ timeout: 20_000 });
    if (await asks.isVisible()) {
      await asks.click();
    }
    await expect(applied).toBeVisible({ timeout: 20_000 });
    await expect(columns.getByText(retyped.shown)).toBeVisible();
    await expect(page.getByRole("button", { name: `Drop constraint ${constraint}` })).toBeVisible();
  }

  // The table's own name is a pending change too, and its tab follows it. Rename table… is under More.
  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  const renames = what.renames !== false;
  await structureMenu(page);
  await expect(page.getByRole("menuitem", { name: "Drop table" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Rename table" })).toHaveCount(renames ? 1 : 0);
  const named = renames ? "e2e_reshaped" : table;
  if (renames) {
    await page.getByRole("menuitem", { name: "Rename table" }).click();
    await dialog.getByRole("textbox", { name: "New name" }).fill("e2e_reshaped");
    await dialog.getByRole("button", { name: "Rename", exact: true }).click();
    await apply();
    await page.waitForURL(new RegExp(`/t/${schema}/e2e_reshaped`));
    await expect(tabs.getByRole("link", { name: `${schema}.e2e_reshaped` })).toBeVisible();
    await expect(tabs.getByRole("link", { name: `${schema}.${table}`, exact: true })).toHaveCount(
      0,
    );
  } else {
    await page.keyboard.press("Escape");
  }

  // A table is dropped only once its name is typed.
  await page.getByRole("tab", { name: "Structure" }).click();
  await dropTable(page, schema, named);
  await expect(tabs.getByRole("link", { name: `${schema}.${named}`, exact: true })).toHaveCount(0);
  await expect(
    page.getByRole("navigation", { name: "Database catalog" }).getByText(named, { exact: true }),
  ).toHaveCount(0);
}

/**
 * browseCustomers opens the seeded table of 120 customers, pages it to its end, the pager saying the rows each
 * page holds, and filters it with the WHERE box by where, the engine's spelling of id > 118. sorts pages it sorted
 * by name, for an engine whose rows have no order of their own from page to page.
 */
export async function browseCustomers(
  page: Page,
  schema: string,
  table: string,
  where = "id > 118",
  sorts = false,
) {
  await openTable(page, schema, table);
  await expect(page.getByText("120 rows").first()).toBeVisible();
  if (sorts) {
    await page.getByRole("columnheader", { name: /^name/ }).click();
  }
  await expect(page.getByText("customer_001")).toBeVisible();
  // A cell's, not the NULL of the definition the Structure tab keeps drawn.
  await expect(page.getByRole("gridcell", { name: "NULL", exact: true }).first()).toBeVisible();
  await expect(pagerRange(page)).toHaveText("1–25 of 120");

  await page.getByRole("button", { name: "Next page" }).click();
  await expect(page.getByText("customer_026")).toBeVisible();
  await expect(pagerRange(page)).toHaveText("26–50 of 120");

  await page.getByRole("button", { name: "Last page" }).click();
  await expect(page.getByText("customer_120")).toBeVisible();
  await expect(page.getByText("customer_101")).toBeVisible();
  await expect(pagerRange(page)).toHaveText("101–120 of 120");

  await keepLastTwo(page, "column_name = 'example'", where);
}

/**
 * keepLastTwo types a condition that keeps the customers past 118 into the rows toolbar's box, whose placeholder
 * names it, and applies it.
 */
async function keepLastTwo(page: Page, placeholder: string, condition: string) {
  await page.getByPlaceholder(placeholder).fill(condition);
  await page.getByRole("button", { name: "Apply" }).click();
  await expect(page.getByText("2 rows")).toBeVisible();
  await expect(page.getByText("customer_119")).toBeVisible();
}

/** filterLastTwo keeps the customers past 118, as keepLastTwo does, and opens the table's structure. */
export async function filterLastTwo(page: Page, placeholder: string, condition: string) {
  await keepLastTwo(page, placeholder, condition);
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.getByRole("heading", { name: /Columns/ })).toBeVisible();
}

/** deleteGamma stages the deletion of the row labeled gamma and commits it from the keyboard. */
export async function deleteGamma(page: Page) {
  await page.getByRole("row").filter({ hasText: "gamma" }).locator("wa-checkbox").click();
  await page.getByRole("button", { name: /Delete 1/ }).click();
  await page.keyboard.press("ControlOrMeta+s");
  await expect(committed(page, 1)).toBeVisible();
  await expect(page.getByText("gamma")).not.toBeVisible();
}
