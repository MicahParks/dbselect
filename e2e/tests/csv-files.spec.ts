import { appendFileSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { basename } from "node:path";

import { expect, type Locator, type Page, test } from "@playwright/test";

import { savedSQLiteName } from "../playwright.config";
import {
  connectSaved,
  expectAccessible,
  flip,
  openDialog,
  openFiles,
  openTable,
  runQuery,
  savedCard,
  searchPalette,
} from "./helpers";

const orders = [
  "id,customer,price,day,note",
  '1,Ann,1.50,2026-01-05,"two\nlines"',
  "2,007,20,2026-01-06,",
  '3,Zoë,,2026-01-07,""',
  "4,Bob,3",
  "5,Ann,7.25,2026-01-08,last,one more",
  ...Array.from({ length: 295 }, (_, i) => `${i + 6},customer ${i + 6},${i}.10,2026-02-01,x`),
];

/** csvFiles writes files under the test's own folder and gives their paths. */
function csvFiles(folder: string, files: Record<string, string | Buffer>): string[] {
  mkdirSync(folder, { recursive: true });
  return Object.entries(files).map(([name, text]) => {
    writeFileSync(`${folder}/${name}`, text);
    return `${folder}/${name}`;
  });
}

const range = (page: Page) => page.locator(".pager-range");
const cell = (page: Page, text: string): Locator =>
  page.getByRole("gridcell", { name: text, exact: true });

test("CSV files open as tables, searched, sorted, gone to by row, and queried", async ({
  page,
}, testInfo) => {
  const [first, second, missing] = [
    ...csvFiles(testInfo.outputPath("files"), {
      "orders.csv": orders.join("\n") + "\n",
      "customers.tsv": "name\tcity\nAnn\tParis\nBob\tOslo\n",
    }),
    testInfo.outputPath("files/missing.csv"),
  ] as [string, string, string];
  await page.goto("/connect");
  await openFiles(page, [first, second, missing]);

  // The file that is not there is said, and the others are open.
  const left = openDialog(page, "1 file not opened");
  await expect(left).toContainText("missing.csv");
  await expect(left).toContainText("there is no such file");
  await left.getByRole("button", { name: "Close", exact: true }).last().click();
  // It gives the focus back once it has gone, which would take it from a box typed in.
  await expect(left).toHaveCount(0);
  await expect(page).toHaveURL(/\/t\/main\/orders$/);
  await expect(page.getByRole("heading", { name: "orders", exact: true })).toBeVisible();
  await expect(range(page)).toHaveText("1–25 of 300");

  // Values are as the file has them, each kind of nothing told apart.
  await expect(cell(page, "1.50")).toBeVisible();
  await expect(cell(page, "007")).toBeVisible();
  await expect(cell(page, "NULL").first()).toBeVisible();
  await expect(cell(page, "no field").first()).toBeVisible();
  await expect(cell(page, "one more")).toBeVisible();
  await expect(cell(page, "Row 4: too few fields")).toBeVisible();

  await page.getByRole("searchbox", { name: "Search every column" }).fill("ANN");
  await expect(range(page)).toHaveText("1–2 of 2");
  await expect(page.locator("mark", { hasText: "Ann" })).toHaveCount(2);

  // Every row the search keeps is saved to a file of its own, as the file has it, and never over the file read.
  await page.getByRole("button", { name: "Export" }).click();
  await page.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
  const dialog = openDialog(page, "Export all rows to file");
  await expect(dialog.getByText("that the search and the filters keep")).toBeVisible();
  const saved = testInfo.outputPath("kept.csv");
  await dialog.getByRole("textbox", { name: "File" }).fill(saved);
  await expectAccessible(page, "the export of a file's rows", "wa-dialog.tool-dialog[open]");
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog.getByText("Exported 2 rows")).toBeVisible();
  const kept = readFileSync(saved, "utf8").trimEnd().split("\r\n");
  expect(kept).toHaveLength(3);
  expect(kept[1]).toContain("1.50");
  await dialog.getByRole("button", { name: "Close", exact: true }).last().click();
  await expect(dialog).toHaveCount(0);

  // A row by its number: under a search it is offered in the file's own order.
  await page.keyboard.press("ControlOrMeta+g");
  const field = page.getByRole("spinbutton", { name: "Go to row" });
  await expect(field).toBeFocused();
  await page.keyboard.type("290");
  await page.keyboard.press("Enter");
  await page.getByRole("button", { name: "Clear filters and go" }).click();
  await expect(range(page)).toHaveText("276–300 of 300");
  await expect(page.locator(".pg-row-found")).toContainText("customer 290");
  await field.fill("301");
  await field.press("Enter");
  await expect(page.getByText("orders.csv has 300 rows.")).toBeVisible();

  // The malformed rows, and a way to one.
  await page.getByRole("button", { name: "2 rows malformed" }).click();
  await expect(page.getByText("Row 5, line 7: 6 fields, the header has 5")).toBeVisible();
  await expect(page.getByText("4,Bob,3", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Go to row 4" }).click();
  await expect(page.locator(".pg-row-found")).toContainText("Bob");

  await page.getByRole("tab", { name: "Structure" }).click();
  await page.getByRole("button", { name: "Read statistics" }).click();
  const price = page.getByRole("grid", { name: "Statistics" }).getByRole("row", { name: /^price/ });
  await expect(price).toContainText("43426.25");
  await expect(price).toContainText("294.10");

  await page.getByRole("button", { name: "New query" }).first().click();
  await runQuery(
    page,
    "SELECT city, sum(price) AS spent FROM orders JOIN customers ON name = customer GROUP BY city ORDER BY city",
  );
  await expect(page.getByText("SELECT 2")).toBeVisible();
  await expect(cell(page, "8.75")).toBeVisible();
  await runQuery(page, "ATTACH 'other.db' AS other");
  await expect(page.getByText("the files are open read-only")).toBeVisible();
});

test("a CSV file is read another way, and again once it changed on disk", async ({
  page,
}, testInfo) => {
  const [path] = csvFiles(testInfo.outputPath("files"), {
    "prices.csv": "name;price\nchair;1,5\ntable;2,5\n",
  }) as [string];
  await page.goto("/connect");
  await openFiles(page, [path]);
  await expect(range(page)).toHaveText("1–2 of 2");
  await page.getByRole("button", { name: "semicolon · UTF-8 · header row" }).click();
  const dialog = openDialog(page, "Read prices.csv as");
  await expect(dialog.getByRole("button", { name: "Read again" })).toBeDisabled();
  await dialog.getByRole("radio", { name: "Comma" }).click();
  await expect(dialog.getByText("Detected: semicolon.")).toBeVisible();
  await expect(dialog.getByRole("columnheader", { name: "name;price" })).toBeVisible();
  await flip(page, "The first row holds the column names");
  await expect(dialog.getByRole("columnheader", { name: "column_1" })).toBeVisible();
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(range(page)).toHaveText("1–3 of 3");
  await expect(cell(page, "name;price")).toBeVisible();

  appendFileSync(path, "lamp;3,5\n");
  await page.getByRole("button", { name: "Refresh rows" }).click();
  await expect(page.getByText("prices.csv changed on disk")).toBeVisible();
  await expect(cell(page, "name;price")).toBeVisible();
  await page.getByRole("button", { name: "Open it again" }).click();
  await expect(range(page)).toHaveText("1–4 of 4");
  await expect(page.getByText("prices.csv changed on disk")).toBeHidden();

  rmSync(path);
  await page.getByRole("button", { name: "Refresh rows" }).click();
  await expect(page.getByText("prices.csv is no longer on disk.")).toBeVisible();
  await page.getByRole("button", { name: "Close file" }).click();
  await expect(page).toHaveURL(/\/connect/);
});

test("a CSV file whose encoding is guessed says so, and takes another", async ({
  page,
}, testInfo) => {
  const [path] = csvFiles(testInfo.outputPath("files"), {
    "cafes.csv": Buffer.from("name,dish\nAndré,crème brûlée\nZoë,pâté\n", "latin1"),
  }) as [string];
  await page.goto("/connect");
  await openFiles(page, [path]);
  await expect(cell(page, "crème brûlée")).toBeVisible();
  await expect(page.getByRole("button", { name: "comma · Windows-1252" })).toBeVisible();
  await page.getByRole("button", { name: "encoding guessed" }).click();
  const dialog = openDialog(page, "Read cafes.csv as");
  await dialog.getByRole("combobox", { name: "Encoding" }).click();
  await page.getByRole("option", { name: "Windows-1250", exact: true }).click();
  await dialog.getByRole("button", { name: "Read again" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole("button", { name: "encoding guessed" })).toHaveCount(0);
});

test("open files are saved as a connection, and one is added to them and closed", async ({
  page,
}, testInfo) => {
  const [first, second] = csvFiles(testInfo.outputPath("files"), {
    "a.csv": "x\n1\n",
    "b.csv": "y\n2\n",
  }) as [string, string];
  await page.goto("/connect");
  await openFiles(page, [first]);
  await expect(range(page)).toHaveText("1–1 of 1");
  await searchPalette(page, "Open files");
  await page.keyboard.press("Enter");
  const dialog = openDialog(page, "Open files");
  await dialog.getByRole("textbox", { name: "Paths" }).fill(second);
  await dialog.getByRole("button", { name: "Open", exact: true }).click();
  await expect(page.getByRole("heading", { name: "b", exact: true })).toBeVisible();
  await expect(page.getByRole("treeitem", { name: "a", exact: true })).toBeVisible();

  await page.locator(".connection-switch").click();
  await page.getByRole("menuitem", { name: "Save as a connection…" }).click();
  const name = `csv ${testInfo.testId}`;
  await expect(page.getByRole("textbox", { name: "Files" })).toHaveValue(`${first}\n${second}`);
  await page.getByRole("textbox", { name: "Name", exact: true }).fill(name);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const card = savedCard(page, name);
  await expect(card).toContainText(basename(second));
  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await openTable(page, "main", "b");
  await expect(range(page)).toHaveText("1–1 of 1");
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Close file/ }).click();
  await expect(page.getByRole("treeitem", { name: "b", exact: true })).toHaveCount(0);
  await expect(page.getByRole("treeitem", { name: "a", exact: true })).toBeVisible();

  await page.goto("/connect");
  await card.getByRole("button", { name: `More for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Delete" }).click();
  await expect(card).toHaveCount(0);
});

test("a file is compared with another from the sidebar, and with a table from the table's menu", async ({
  page,
}, testInfo) => {
  const [first, second, third] = csvFiles(testInfo.outputPath("files"), {
    "before.csv": "id,name\n1,Ann\n2,Bob\n",
    "after.csv": "id,name\n2,Bobby\n3,Cy\n",
    "customers.csv": "id,name\n1,customer_001\n",
  }) as [string, string, string];
  await page.goto("/connect");
  await openFiles(page, [first, second]);
  await expect(range(page)).toHaveText("1–2 of 2");
  await page.getByRole("button", { name: "Compare files" }).click();
  await expect(page).toHaveURL(/\/compare\?/);
  await expect(page.getByRole("group", { name: "Narrowing of before → after" })).toBeVisible();

  await connectSaved(page, savedSQLiteName);
  await openTable(page, "main", "e2e_customers");
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Compare with a file/ }).click();
  const dialog = openDialog(page, "Compare e2e_customers with a file");
  await dialog.getByRole("textbox", { name: "Path" }).fill(testInfo.outputPath("files/none.csv"));
  await dialog.getByRole("button", { name: "Compare", exact: true }).click();
  await expect(dialog).toContainText("there is no such file");
  await dialog.getByRole("textbox", { name: "Path" }).fill(third);
  await dialog.getByRole("button", { name: "Compare", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page).toHaveURL(/\/compare\?/);
  await page.getByRole("button", { name: "Compare 1 table" }).click();
  await expect(
    page.getByRole("checkbox", { name: /deletes? from customers → e2e_customers/ }),
  ).not.toBeChecked();
});

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`in the ${colorScheme} scheme`, () => {
    test.use({ colorScheme });
    test(`a CSV file's screens are accessible`, async ({ page }, testInfo) => {
      test.slow();
      const shoot = (name: string) =>
        process.env.DBSELECT_SHOTS
          ? page.screenshot({ path: `${process.env.DBSELECT_SHOTS}/${name}-${colorScheme}.png` })
          : undefined;
      const [path] = csvFiles(testInfo.outputPath("files"), {
        "orders.csv": orders.join("\n") + "\n",
      }) as [string];
      await page.goto("/connect");
      await page.getByRole("button", { name: "Open files" }).click();
      const asked = openDialog(page, "Open files");
      await expect(asked.getByRole("textbox", { name: "Paths" })).toBeVisible();
      await expectAccessible(page, "the dialog for files' paths");
      await shoot("paths");
      await asked.getByRole("textbox", { name: "Paths" }).fill(path);
      await asked.getByRole("button", { name: "Open", exact: true }).click();
      await expect(range(page)).toHaveText("1–25 of 300");
      await expectAccessible(page, "a CSV file's rows");
      await shoot("rows");
      await page.getByRole("button", { name: "comma · UTF-8 · header row" }).click();
      const dialog = openDialog(page, "Read orders.csv as");
      await expect(dialog.getByRole("columnheader", { name: "customer" })).toBeVisible();
      await expectAccessible(page, "how a CSV file is read");
      await shoot("read-as");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).toHaveCount(0);
      await page.getByRole("tab", { name: /^Problems/ }).click();
      await expect(page.getByText("Row 5, line 7: 6 fields, the header has 5")).toBeVisible();
      await expectAccessible(page, "a CSV file's problems");
      await shoot("problems");
      await page.getByRole("tab", { name: "Structure" }).click();
      await page.getByRole("button", { name: "Read statistics" }).click();
      const last = page.getByRole("grid", { name: "Statistics" }).getByText("extra_1");
      await last.scrollIntoViewIfNeeded();
      await expectAccessible(page, "the statistics of a file's columns");
      await shoot("statistics");
      await page.getByRole("tab", { name: "Rows" }).click();
      appendFileSync(path, "301,late,1,2026-03-01,x\n");
      await page.getByRole("button", { name: "Refresh rows" }).click();
      await expect(page.getByText("orders.csv changed on disk")).toBeVisible();
      await expectAccessible(page, "a CSV file that changed on disk");
      await shoot("changed");
      await page.setViewportSize({ width: 390, height: 844 });
      await shoot("changed-phone");
      await page.getByRole("button", { name: "Open it again" }).click();
      await expect(range(page)).toHaveText("1–25 of 301");
      await shoot("rows-phone");
      await page.getByRole("tab", { name: /^Problems/ }).click();
      await shoot("problems-phone");
      await page.getByRole("button", { name: "comma · UTF-8 · header row" }).click();
      await expect(dialog.getByRole("columnheader", { name: "customer" })).toBeVisible();
      await expectAccessible(page, "how a CSV file is read, on a phone");
      await shoot("read-as-phone");
    });
  });
}
