import { readFileSync, writeFileSync } from "node:fs";

import { expect, type Locator, type Page, test } from "@playwright/test";

import {
  connect,
  connectionMenu,
  expectAccessible,
  flip,
  openFiles,
  openTable,
  pick,
  postgres,
  withSchemas,
} from "./helpers";

/** ORDERS are a table a file's rows are planted against: one of each kind of difference, and rows no compare tells. */
const ORDERS = `
  CREATE TABLE TGT.orders (id integer PRIMARY KEY, customer text, qty integer, paid boolean);
  INSERT INTO TGT.orders VALUES (1, 'Ann', 5, true), (2, 'Bob', 6, false), (3, 'Cy', 7, NULL), (4, 'Di', 8, true), (9, 'Old', 1, false);`;

/** ordersFile has order 2 changed and 5 added, 9 gone, and a quantity of order 4 that is no number. */
const ordersFile = [
  "id,customer,qty,paid",
  "5,Ed,9,yes",
  "3,Cy,7,",
  "2,Bob,60,no",
  "1,Ann,5,true",
  "4,Di,eight,true",
  "",
].join("\n");

/** open opens files of the texts given, in one connection, and answers their paths. */
async function open(page: Page, files: Record<string, string>): Promise<Record<string, string>> {
  const paths = Object.fromEntries(
    Object.entries(files).map(([name, text]) => {
      const path = test.info().outputPath(`${name}.csv`);
      writeFileSync(path, text);
      return [name, path];
    }),
  );
  await openFiles(page, Object.values(paths));
  await page.waitForURL(/\/t\/main\//);
  return paths;
}

/** withFile opens a compare of a schema's orders with a file of that name, its key the table's own. */
async function withFile(page: Page, target: string, text: string) {
  await connect(page);
  const workspace = new URL(page.url()).pathname;
  const paths = await open(page, { orders: text });
  await page.goto(`${workspace}/compare?to=${target}&view=data&table=orders`);
  await pick(page, "Source connection", /orders/);
  await expect(page.getByRole("list", { name: "Tables to compare" })).toBeVisible();
  return paths["orders"]!;
}

function results(page: Page) {
  return page.getByRole("group", { name: /^Rows of / });
}

async function accessible(page: Page, what: string) {
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expectAccessible(page, `${what}, ${scheme}`);
  }
  await page.emulateMedia({ colorScheme: null });
}

test("a table is compared with a file by its key, and brought to it", async ({ page }) => {
  await withSchemas(ORDERS, async (_, target) => {
    await withFile(page, target, ordersFile);
    await page.getByRole("button", { name: "Compare 1 table" }).click();
    await expect(page.getByRole("checkbox", { name: "1 insert into orders" })).toBeChecked();
    await expect(page.getByRole("checkbox", { name: "1 update of orders" })).toBeChecked();
    await expect(page.getByRole("checkbox", { name: "1 delete from orders" })).not.toBeChecked();

    await page.getByRole("button", { name: "Rows of orders" }).click();
    await results(page).getByText("Not compared", { exact: true }).click();
    await expect(page.getByRole("list", { name: "Not compared of orders" })).toHaveText(
      /Row 5\s*qty = eight\s*it is not a number/,
    );
    await accessible(page, "a file's rows the table cannot hold");

    const report = test.info().outputPath("report.csv");
    await page.getByRole("button", { name: "More", exact: true }).click();
    await page.getByRole("menuitem", { name: "Save report…" }).click();
    await page.getByRole("textbox", { name: "File" }).fill(report);
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Wrote 4 differences.")).toBeVisible();
    await page.keyboard.press("Escape");
    expect(readFileSync(report, "utf8")).toContain(
      "\r\nnot compared,5,,4,qty,eight,,it is not a number\r\n",
    );

    await page.getByRole("button", { name: "Apply 2 rows" }).click();
    await expect(page.getByRole("heading", { name: /^2 rows written to / })).toBeVisible();
    expect(await postgres(`SELECT * FROM ${target}.orders ORDER BY id`)).toEqual([
      { id: 1, customer: "Ann", qty: 5, paid: true },
      { id: 2, customer: "Bob", qty: 60, paid: false },
      { id: 3, customer: "Cy", qty: 7, paid: null },
      { id: 4, customer: "Di", qty: 8, paid: true },
      { id: 5, customer: "Ed", qty: 9, paid: true },
      { id: 9, customer: "Old", qty: 1, paid: false },
    ]);
  });
});

test("a key that repeats in the file stops the sync, and a changed file is opened again", async ({
  page,
}) => {
  await withSchemas(ORDERS, async (_, target) => {
    const path = await withFile(page, target, `${ordersFile}5,Eve,1,no\n`);
    await page.getByRole("button", { name: "Compare 1 table" }).click();
    await expect(
      page.getByText("a key repeats, so a sync could write the wrong row"),
    ).toBeVisible();
    await expect(page.getByRole("region", { name: "Checked rows" })).toContainText(
      "Nothing checked",
    );
    await page.getByRole("button", { name: "Rows of orders" }).click();
    await results(page).getByText("Repeated keys", { exact: true }).click();
    const repeated = page.getByRole("list", { name: "Repeated keys of orders" });
    await expect(repeated).toContainText("2 rows in the file (rows 1, 6)");
    await repeated.getByRole("button", { name: "Rows of id = 5" }).click();
    await expect(repeated.getByRole("table")).toContainText("Eve");
    await accessible(page, "a file's repeated keys");

    writeFileSync(path, ordersFile);
    await page.getByRole("button", { name: "Compare again" }).click();
    await expect(page.getByText(/was cut short since it was opened/)).toBeVisible();
    await page.getByRole("button", { name: "Open it again and compare" }).click();
    await expect(page.getByRole("button", { name: "Apply 2 rows" })).toBeEnabled();
  });
});

/** twoFiles opens two files with one row of each kind of difference, their pair picked and its key not. */
async function twoFiles(page: Page) {
  await page.goto("/connect");
  const paths = await open(page, {
    now: "id,name,price\n1,Ann,1.50\n2,Bob,2\n3,Cy,3\n3,Cy,3\n5,Ed,5\n",
    before: "price,id,name\n1.5,1,ANN\n2,2,Bob\n3,3,Cy\n4,4,Di\n",
  });
  await connectionMenu(page, "Compare data…");
  await expect(page.getByRole("heading", { name: "Pick the two files" })).toBeVisible();
  await pick(page, "Source file", "now");
  await pick(page, "Target file", "before");
  return { paths, setup: page.getByRole("group", { name: "Narrowing of now → before" }) };
}

async function byId(page: Page, setup: Locator) {
  await setup.getByRole("combobox", { name: "Key columns" }).click();
  await page.getByRole("option", { name: "id", exact: true }).click();
  await page.keyboard.press("Escape");
}

test("two files are compared by a key, by rules, and by whole rows", async ({ page }) => {
  const { setup } = await twoFiles(page);
  await expect(
    page
      .getByRole("region", { name: "What is compared" })
      .getByRole("button", { name: "Compare files" }),
  ).toBeDisabled();
  await byId(page, setup);
  await accessible(page, "how two files are compared");

  await page.getByRole("button", { name: "Compare 1 pair of files" }).click();
  await expect(page.getByText("1 different")).toBeVisible();
  await expect(page.getByText("1 only in now")).toBeVisible();
  await expect(page.getByText("1 only in before")).toBeVisible();
  await expect(page.getByText("1 repeated key")).toBeVisible();
  await expect(page.getByRole("region", { name: "Checked rows" })).toHaveCount(0);

  // The one difference is letter case and a zero no number has.
  await page.getByRole("button", { name: "Change setup" }).click();
  await pick(page, "Add a column", "name");
  await flip(page, "Ignore letter case");
  await pick(page, "Add a column", "price");
  await setup
    .getByRole("group", { name: "How price is compared" })
    .getByRole("spinbutton", { name: "Numbers equal within" })
    .fill("0.01");
  await page.getByRole("button", { name: "Compare 1 pair of files" }).click();
  await expect(page.getByText("2 the same")).toBeVisible();
  await expect(page.getByText("1 different")).toHaveCount(0);

  await page.getByRole("button", { name: "Change setup" }).click();
  await setup.getByText("Whole rows", { exact: true }).click();
  await page.getByRole("button", { name: "Compare 1 pair of files" }).click();
  await expect(page.getByText("3 only in now")).toBeVisible();
  await page.getByRole("button", { name: "Rows of now → before" }).click();
  await expect(page.getByRole("table", { name: "Only in now of now → before" })).toBeVisible();
  await accessible(page, "the rows of two files that differ");

  await page.getByRole("button", { name: "Swap" }).click();
  // The setup, open again, has a Source file of its own.
  const sides = page.locator(".compare-sides");
  await expect(sides.getByRole("combobox", { name: "Source file" })).toHaveValue("before");
  await expect(sides.getByRole("combobox", { name: "Target file" })).toHaveValue("now");
});

test("a report has every difference of two files, and writes over neither", async ({ page }) => {
  const { paths, setup } = await twoFiles(page);
  await byId(page, setup);
  await page.getByRole("button", { name: "Compare 1 pair of files" }).click();
  const report = test.info().outputPath("report.csv");
  await page.getByRole("button", { name: "Save report…" }).click();
  await accessible(page, "saving a report of two files");
  await page.getByRole("textbox", { name: "File" }).fill(paths["now"]!);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("choose another file to write")).toBeVisible();
  await page.getByRole("button", { name: "Back to the file" }).click();
  await page.getByRole("textbox", { name: "File" }).fill(report);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Wrote 4 differences.")).toBeVisible();
  await page.keyboard.press("Escape");
  expect(readFileSync(report, "utf8").trimEnd().split("\r\n")).toEqual([
    "difference,source row,target row,id,column,source value,target value,reason",
    "only in source,5,,5,,,,",
    "different,1,1,1,price,1.50,1.5,",
    "different,1,1,1,name,Ann,ANN,",
    "only in target,,4,4,,,,",
    "repeated key,3,,3,,,,",
    "repeated key,4,,3,,,,",
    "repeated key,,3,3,,,,",
  ]);
});

test("a file is never the target of a table: the sides are swapped", async ({ page }) => {
  await withSchemas(ORDERS, async (_, target) => {
    await connect(page);
    await open(page, { orders: ordersFile });
    await connectionMenu(page, "Compare data…");
    await pick(page, "Source connection", /^dbselect @/);
    await pick(page, "Source schema", target);
    await expect(page.getByRole("heading", { name: "A file is never written" })).toBeVisible();
    await accessible(page, "a file as the target of a table");
    await page.getByRole("button", { name: "Swap the sides" }).click();
    await expect(page.getByRole("combobox", { name: "Target schema" })).toHaveValue(target);
    await expect(page.getByRole("list", { name: "Tables to compare" })).toContainText("orders");
    await expect(page.getByRole("button", { name: "Compare 1 table" })).toBeEnabled();
  });
});

test("a table's own menu compares it with a file, and a files workspace two of its files", async ({
  page,
}) => {
  await withSchemas(ORDERS, async (_, target) => {
    const path = test.info().outputPath("march.csv");
    writeFileSync(path, ordersFile);
    await connect(page);
    await openTable(page, target, "orders");
    await page.getByRole("button", { name: "Table actions" }).click();
    await page.getByRole("menuitem", { name: "Compare with a file…" }).click();
    const asked = page.getByRole("textbox", { name: "Path" });
    await asked.fill(path);
    await page.getByRole("button", { name: "Compare", exact: true }).click();
    await page.waitForURL(/\/compare\?/);
    await expect(
      page.locator(".compare-sides").getByRole("combobox", { name: "Source file" }),
    ).toHaveValue("march");
    await page.getByRole("button", { name: "Compare 1 table" }).click();
    await expect(page.getByRole("checkbox", { name: "1 update of march → orders" })).toBeChecked();
    await expect(page.getByText("1 row not compared")).toBeVisible();
  });

  await page.goto("/connect");
  await open(page, { march: "id\n1\n", april: "id\n1\n2\n" });
  await page.getByRole("button", { name: "Compare files" }).click();
  await expect(
    page.locator(".compare-sides").getByRole("combobox", { name: "Source file" }),
  ).toHaveValue("march");
  await expect(page.getByRole("combobox", { name: "Target file" })).toHaveValue("april");
});
