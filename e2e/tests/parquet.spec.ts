import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

import { expect, test } from "@playwright/test";

import {
  connect,
  dropTable,
  expectAccessible,
  newTableFromFile,
  openDialog,
  openTable,
  parquetFixture,
  pickSchema,
  rowsPanel,
  runQuery,
  toast,
  withPaths,
} from "./helpers";

const TYPED = `SELECT i AS id, 'row ' || i AS name, (i || '.5000')::numeric(18,4) AS price,
  timestamptz '2026-01-31 10:20:30.123456+00' + i * interval '1 day' AS moment,
  ARRAY[i, 2] AS tags, CASE WHEN i % 2 = 0 THEN true END AS even
FROM generate_series(1, 12000) AS i`;

const EXPORT_ALL = "Export all rows to file";

test("a query's rows go to a Parquet file, and the file into a new table and then into that table", async ({
  page,
}, testInfo) => {
  const file = testInfo.outputPath("parquet_rows.parquet");
  mkdirSync(dirname(file), { recursive: true });
  await withPaths(page, dirname(file));
  await connect(page);
  await runQuery(page, TYPED);

  await page.getByRole("button", { name: "Export" }).click();
  const downloading = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: /^Download Parquet/ }).click();
  const download = await downloading;
  expect(download.suggestedFilename()).toBe("statement-1.parquet");
  expect(
    readFileSync(await download.path())
      .subarray(0, 4)
      .toString(),
  ).toBe("PAR1");
  await expect(toast(page, "1 column written as text, without its own type")).toBeVisible();

  await page.getByRole("button", { name: "Export" }).click();
  await page.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
  const exporting = openDialog(page, EXPORT_ALL);
  await exporting.getByRole("radio", { name: /^Parquet/ }).click();
  await expect(exporting.getByText("Each column keeps its type")).toBeVisible();
  await exporting.getByRole("textbox", { name: /^File/ }).fill(file);
  await exporting.getByRole("button", { name: "Export", exact: true }).click();
  await expect(exporting.getByText("Exported 12,000 rows")).toBeVisible();
  await expect(exporting.getByText("tags: written without its own type.")).toBeVisible();
  await expectAccessible(page, "the export of a Parquet file, done", "wa-dialog[open]");
  await page.keyboard.press("Escape");
  await expect(exporting).toHaveCount(0);

  const dialog = await newTableFromFile(page);
  await dialog.locator("wa-file-input input[type=file]").setInputFiles(file);
  await expect(dialog.getByRole("textbox", { name: "Table name" })).toHaveValue("parquet_rows");
  await pickSchema(page, dialog, "e2e");
  const statement = dialog.getByLabel("Statement");
  await expect(statement).toContainText(/"price" numeric\(18,4\)/);
  await expect(statement).toContainText(/"moment" timestamptz/);
  await expect(statement).toContainText(/"even" boolean/);
  await expectAccessible(page, "a new table from a Parquet file", "wa-dialog[open]");
  await dialog.getByRole("button", { name: "Create and import" }).click();
  await expect(toast(page, "Created e2e.parquet_rows with 12,000 rows")).toBeVisible();
  await page.waitForURL(/\/parquet_rows$/);
  const first = rowsPanel(page)
    .getByRole("row")
    .filter({ hasText: /row 1\b/ })
    .first();
  await expect(first).toContainText("1.5000");
  await expect(first).toContainText("{1,2}");
  await expect(first).toContainText("NULL");

  // Into the table that is there: each column is matched by its name, and its type is said beside it.
  await page.getByRole("button", { name: "Import", exact: true }).click();
  await dialog.locator("wa-file-input input[type=file]").setInputFiles(file);
  await expect(dialog.getByText("DECIMAL(18,4)")).toBeVisible();
  await expect(dialog.getByRole("combobox", { name: /^moment/ })).toHaveValue("moment");
  await expect(dialog.getByRole("cell", { name: "row 1", exact: true }).first()).toBeVisible();
  await expectAccessible(page, "the import of a Parquet file", "wa-dialog[open]");
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(toast(page, "Imported 12,000 rows")).toBeVisible();

  await page.getByRole("tab", { name: "Structure" }).click();
  await dropTable(page, "e2e", "parquet_rows");
});

test("a file that is no Parquet file, or one cut short, is refused before anything is imported", async ({
  page,
}, testInfo) => {
  const folder = dirname(testInfo.outputPath("x"));
  mkdirSync(folder, { recursive: true });
  writeFileSync(join(folder, "words.parquet"), "label,qty\na,1\n");
  const whole = readFileSync(parquetFixture);
  writeFileSync(join(folder, "cut-short.parquet"), whole.subarray(0, whole.length >> 1));
  await withPaths(page, folder);
  await connect(page);
  await openTable(page, "e2e", "imports");
  await page.getByRole("button", { name: "Import", exact: true }).click();
  const dialog = page.locator("wa-dialog[open]");
  const input = dialog.locator("wa-file-input input[type=file]");

  await input.setInputFiles(join(folder, "words.parquet"));
  await expect(dialog.getByRole("alert")).toContainText("This is not a Parquet file");
  // The place to drop a file is back, for another one.
  await expect(dialog.getByText("Drop file here")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Import", exact: true })).toBeDisabled();
  await expectAccessible(page, "a file refused", "wa-dialog[open]");

  await input.setInputFiles(join(folder, "cut-short.parquet"));
  await expect(dialog.getByRole("alert")).toContainText("This Parquet file is damaged");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toHaveCount(0);
});
