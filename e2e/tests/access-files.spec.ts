import { cpSync, mkdirSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { expect, type Page, test } from "@playwright/test";

import {
  connect,
  convertInto,
  expectAccessible,
  openDialog,
  openFiles,
  openSchema,
  openTable,
  pick,
  postgres,
  runQuery,
  savedCard,
  searchPalette,
  unfold,
  withSchemas,
} from "./helpers";

const made = join(import.meta.dirname, "../../internal/engine/access/testdata");

/** copied is a database of the engine's own tests, copied under the test's folder. */
function copied(folder: string, name: string): string {
  mkdirSync(folder, { recursive: true });
  const path = join(folder, name);
  cpSync(join(made, name), path);
  return path;
}

/** openAccess opens one database from the connect screen. */
async function openAccess(page: Page, path: string) {
  await page.goto("/connect/new");
  await openFiles(page, [path]);
}

const cells = (page: Page) => page.getByRole("gridcell");

test("an Access database opens with its tables, and says what of it was not read", async ({
  page,
}, testInfo) => {
  const path = copied(testInfo.outputPath("files"), "shop.accdb");
  const before = statSync(path);
  await openAccess(page, path);
  await expect(page).toHaveURL(/\/c\/[^/]+/);

  await openTable(page, "main", "Products");
  await expect(cells(page).filter({ hasText: "Boston fern" }).first()).toBeVisible();
  await expect(cells(page).filter({ hasText: "922,337,203,685,477.5807" })).toBeVisible();
  // Its attached files, and each color of a column that holds several, are tables beside it.
  await openTable(page, "main", "Products_Colors");
  await expect(cells(page).filter({ hasText: "silver" })).toBeVisible();

  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme });
    await page.getByRole("button", { name: "Access 2007" }).click();
    const about = openDialog(page, "About shop.accdb");
    await expect(about.getByRole("heading", { name: "Linked tables" })).toBeVisible();
    await expect(about.getByRole("heading", { name: "Saved queries" })).toBeVisible();
    await expect(about.getByText(/never writes to it/)).toBeVisible();
    await expectAccessible(page, `About an Access file, ${colorScheme}`);
    await about.locator('wa-button[data-dialog="close"]').click();
    await expect(about).toHaveCount(0);
  }
  await expect(page.getByRole("button", { name: "Insert row" })).toHaveCount(0);

  const after = statSync(path);
  expect([after.mtimeMs, after.size]).toEqual([before.mtimeMs, before.size]);
});

test("a saved query is its text, a linked table says where it is, and SQL is SQLite's", async ({
  page,
}, testInfo) => {
  await openAccess(page, copied(testInfo.outputPath("files"), "shop.accdb"));
  const schema = await openSchema(page, "main");
  await expect(async () => {
    await schema.getByText("Order list", { exact: true }).click();
    await page.waitForURL(/\/t\/main\/Order/, { timeout: 2_000 });
  }).toPass();
  await expect(page.getByText(/dbSelect shows and does not run/)).toBeVisible();
  await expect(page.getByText("SELECT OrderID, Placed")).toBeVisible();
  await expectAccessible(page, "A saved query of an Access file");

  await searchPalette(page, "New query");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("button", { name: "SQLite's SQL" })).toBeVisible();
  await runQuery(
    page,
    "SELECT p.Title, v.Value FROM Products p JOIN Products_Colors v ON v.Colors_ID = p.Colors ORDER BY 1, 2",
  );
  await expect(cells(page).filter({ hasText: "Barrel cactus" })).toBeVisible();
  await runQuery(page, "DELETE FROM Products");
  await expect(page.getByText(/This is an Access database read with SQLite's SQL/)).toBeVisible();
});

test("an Access database with a password is asked for it, and a wrong one says so", async ({
  page,
}, testInfo) => {
  await openAccess(page, copied(testInfo.outputPath("files"), "locked.accdb"));
  const dialog = openDialog(page, "Password for locked.accdb");
  const password = dialog.getByLabel("Password", { exact: true });
  await password.fill("sesame");
  await dialog.getByRole("button", { name: "Open", exact: true }).click();
  await expect(dialog.getByText("This password does not open it.")).toBeVisible();
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme });
    await expectAccessible(page, `An Access file's password, ${colorScheme}`, "wa-dialog[open]");
  }
  await password.fill("open sesame");
  await dialog.getByRole("button", { name: "Open", exact: true }).click();
  await openTable(page, "main", "Products");
  await expect(cells(page).filter({ hasText: "Boston fern" }).first()).toBeVisible();
});

test("a pick of an Access database and a workbook asks for the password of each, in turn", async ({
  page,
}, testInfo) => {
  const folder = testInfo.outputPath("files");
  const database = copied(folder, "locked.accdb");
  const workbook = join(folder, "budget.xlsx");
  cpSync(join(import.meta.dirname, "../../internal/xlsxfile/testdata/agile.xlsx"), workbook);
  await page.goto("/connect/new");
  await openFiles(page, [workbook, database, copied(folder, "shop.accdb")]);
  for (const [name, password] of [
    ["locked.accdb", "open sesame"],
    ["budget.xlsx", "café 7"],
  ] as const) {
    const dialog = openDialog(page, `Password for ${name}`);
    const field = dialog.getByLabel("Password", { exact: true });
    await expect(field).toHaveValue("");
    await field.fill(password);
    await field.press("Enter");
  }
  await expect(page.getByRole("treeitem", { name: "budget", exact: true })).toBeVisible();
  await page.locator(".connection-switch").click();
  for (const name of ["shop.accdb", "locked.accdb"]) {
    await expect(
      page.getByRole("menuitemcheckbox", { name: new RegExp(name) }).first(),
    ).toBeVisible();
  }
});

test("an Access database is saved as a connection, with its password", async ({
  page,
}, testInfo) => {
  const name = `access-${testInfo.workerIndex}-${Date.now()}`;
  const path = copied(testInfo.outputPath("files"), "locked.accdb");
  await page.goto("/connect/new");
  await page.getByText("Access", { exact: true }).click();
  await page.getByLabel("Name", { exact: true }).fill(name);
  await page.getByRole("textbox", { name: "Database file" }).fill(path);
  await page.getByRole("textbox", { name: "Password", exact: true }).fill("open sesame");
  await expect(page.getByRole("combobox", { name: "The file is" })).toHaveCount(0);
  await unfold(page.locator("form"), "More options");
  await pick(page, "Store password in", "Config file");
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme });
    await expectAccessible(page, `The form of an Access file, ${colorScheme}`);
  }
  await page.getByRole("button", { name: "Save & connect" }).click();
  await openTable(page, "main", "Products");
  await expect(cells(page).filter({ hasText: "Boston fern" }).first()).toBeVisible();

  await page.goto("/connect");
  await savedCard(page, name)
    .getByRole("button", { name: /connect/i })
    .first()
    .click();
  await expect(page).toHaveURL(/\/c\/[^/]+/);
});

test("a file that changed on disk is read no further until it is opened again", async ({
  page,
}, testInfo) => {
  const path = copied(testInfo.outputPath("files"), "shop.accdb");
  await openAccess(page, path);
  await openTable(page, "main", "Products");
  await expect(cells(page).filter({ hasText: "Boston fern" }).first()).toBeVisible();
  writeFileSync(path.replace(/accdb$/, "laccdb"), "");
  cpSync(join(made, "shop.accdb"), path);
  await page.reload();
  await expect(page.getByRole("button", { name: "Open it again" })).toBeVisible();
  await page.getByRole("button", { name: "Open it again" }).click();
  await expect(page.getByText(/is open in Access/)).toBeVisible();
  await openTable(page, "main", "Products");
  await expect(cells(page).filter({ hasText: "Boston fern" }).first()).toBeVisible();
});

test("an Access database is converted to PostgreSQL, every row and attached file proved, and compared with it", async ({
  page,
}, testInfo) => {
  await withSchemas("", async (_, target) => {
    await connect(page, { confirmWrites: true });
    const live = new URL(page.url()).pathname.split("/")[2]!;
    await openAccess(page, copied(testInfo.outputPath("files"), "shop.accdb"));
    await page.waitForURL((url) => !url.pathname.includes(live) && url.pathname.startsWith("/c/"));
    const opened = new URL(page.url()).pathname.split("/")[2]!;
    const bar = await convertInto(page, "main", live, target);
    await expect(bar).toContainText("8 tables to convert");
    await bar.getByRole("button", { name: "Check the values" }).click();
    await expect(bar.getByRole("button", { name: "Convert 8 tables" })).toBeEnabled();
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme });
      await expectAccessible(page, `A conversion from Access, ${colorScheme}`);
    }
    await bar.getByRole("button", { name: "Convert 8 tables" }).click();
    await openDialog(page, `Convert 8 tables into dbselect @ localhost.${target}`)
      .getByRole("button", { name: "Convert" })
      .click();
    await expect(page.getByRole("heading", { name: "Every row arrived" })).toBeVisible();
    expect(
      await postgres(
        `SELECT p.title, f.filename AS file, length(f.filedata) AS bytes FROM ${target}.products p JOIN ${target}.products_files f ON f.files_id = p.files ORDER BY 2`,
      ),
    ).toEqual([
      { title: "Boston fern", file: "care.txt", bytes: 8000 },
      { title: "Barrel cactus", file: "empty.txt", bytes: 0 },
      { title: "Boston fern", file: "fern.png", bytes: 54008 },
    ]);

    // A table of the file is compared with the one made of it.
    await page.goto(`/c/${opened}`);
    await openTable(page, "main", "Orders");
    await page.getByRole("button", { name: "Table actions" }).click();
    await page.getByRole("menuitem", { name: /^Compare with a table/ }).click();
    await page.waitForURL(/\/compare\?/);
    await page.getByRole("combobox", { name: "Target connection" }).click();
    await page.locator(`wa-option[value="${live}"]:visible`).click();
    await page.waitForURL(new RegExp(`/c/${live}/compare`));
    await pick(page, "Target schema", target);
    // PostgreSQL's tables have their names in lower case, and two of the eight have no key.
    await expect(page.getByText("Only orders is listed.")).toBeVisible();
    await page.getByRole("button", { name: "Compare 1 table" }).click();
    await expect(page.getByText("0 of 1 table differ")).toBeVisible();
    await page.getByRole("button", { name: "Change tables" }).first().click();
    await page.getByRole("button", { name: "Compare every table" }).first().click();
    await page.getByRole("button", { name: "Compare 6 tables" }).click();
    await expect(page.getByText("0 of 6 tables differ")).toBeVisible();

    // From the table made, the file is picked by its path, and is the source.
    await page.goto(`/c/${live}`);
    await openSchema(page, target);
    await openTable(page, target, "orders");
    await page.getByRole("button", { name: "Table actions" }).click();
    await page.getByRole("menuitem", { name: /^Compare with a file/ }).click();
    const asked = openDialog(page, "Compare orders with a file");
    await asked
      .getByRole("textbox", { name: "Path" })
      .fill(join(testInfo.outputPath("files"), "shop.accdb"));
    await asked.getByRole("button", { name: "Compare", exact: true }).click();
    await page.waitForURL(/with=Orders/);
    await page.getByRole("button", { name: "Compare 1 table" }).click();
    await expect(page.getByText("0 of 1 table differ")).toBeVisible();
  });
});
