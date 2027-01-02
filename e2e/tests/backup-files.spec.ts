import { appendFileSync, copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { expect, test } from "@playwright/test";

import { cell, compareWithLive, deleteSaved, openDump, range, section, tile } from "./dump-pages";
import {
  connect,
  connectionSwitch,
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
  toast,
  withSchemas,
} from "./helpers";

/** SHOP is a backup SQL Server 2022 took of a small database: tables of each compression, a view, and code. */
const SHOP = join(import.meta.dirname, "../../internal/engine/files/testdata/shop.bak");

/** SEALED is the path, without its ending, of an encrypted backup, and of the certificate and the key that open it. */
const SEALED = join(import.meta.dirname, "../../internal/bakfile/testdata/sealed");
const SEALED_PASSWORD = "Pass wörd-1";

/** write puts a backup's first bytes, or all of it, under the test's own folder and gives its path. */
function write(folder: string, name: string, bytes?: number): string {
  mkdirSync(folder, { recursive: true });
  const path = join(folder, name);
  if (bytes === undefined) {
    copyFileSync(SHOP, path);
  } else {
    writeFileSync(path, readFileSync(SHOP).subarray(0, bytes));
  }
  return path;
}

test("a SQL Server backup is opened, looked over, browsed, and queried without a server", async ({
  page,
}, testInfo) => {
  await openDump(page, write(testInfo.outputPath("files"), "shop.bak"), "shop.bak");
  await expect(
    page.getByText("Whole, and of one moment: every table holds the rows a restore would give."),
  ).toBeVisible();
  await expect(tile(page, "Taken by")).toContainText("SQL Server 2022");
  await expect(tile(page, "Database")).toContainText("bakread_shop");
  await expect(tile(page, "Kind")).toContainText("full, copy only");
  await expect(section(page, "Read")).toContainText("7 tables");
  await expect(section(page, "Not read")).toContainText("sessions");
  await expect(section(page, "Columns not shown")).toContainText("half");
  await expect(page.locator(".topbar-chips")).toContainText("backup file");
  await expect(page.locator(".topbar-chips")).toContainText("read-only");
  await connectionSwitch(page).click();
  await expect(page.getByRole("menuitem", { name: "Close this backup" })).toBeVisible();
  await page.keyboard.press("Escape");

  await openTable(page, "sales", "customers");
  await expect(range(page)).toHaveText("1–25 of 200");
  await expect(cell(page, "Zoë Ångström")).toBeVisible();
  // As the column's own collation has it, whichever case a name is in.
  await page.getByRole("searchbox", { name: "Search every column" }).fill("ANNA");
  await expect(range(page)).toHaveText("1–2 of 2");
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.locator(".section-why")).toHaveText(
    "A backup is a file. Nothing in it is changed here.",
  );
  await expect(page.locator(".ddl").last()).toContainText("CREATE TABLE [sales].[customers]");
  await expect(page.locator(".ddl").last()).toContainText("IDENTITY(1,1)");
  await openTable(page, "sales", "order_lines");
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.getByRole("row").filter({ hasText: "decimal(20,2)" })).toContainText(
    "PERSISTED",
  );

  // A table that is not read says so, and is never shown as empty.
  await openTable(page, "dbo", "sessions");
  await expect(page.getByRole("gridcell")).toHaveCount(1);
  await expect(page.getByRole("gridcell")).toContainText("This table is not read");

  const schema = await openSchema(page, "sales");
  await schema.getByText("open_orders", { exact: true }).click();
  await expect(page.getByLabel("Definition of open_orders")).toContainText("state = 'open'");
  await schema.getByText("Functions").click();
  await schema.getByText("spent").click();
  await expect(page.getByLabel("Definition of spent")).toContainText("SUM(total)");

  await page.getByRole("button", { name: "New query" }).first().click();
  await expect(page.getByRole("button", { name: "SQLite's SQL" })).toBeVisible();
  await runQuery(
    page,
    "SELECT c.name, count(*) AS n FROM sales.orders o JOIN sales.customers c ON c.id = o.customer_id WHERE c.name = 'ANNA SMITH' GROUP BY c.id ORDER BY c.id",
  );
  await expect(cell(page, "Anna Smith")).toBeVisible();
  await expect(cell(page, "anna smith")).toBeVisible();
  await runQuery(page, "SELECT * FROM dbo.sessions");
  await expect(page.getByText(/dbo\.sessions can't be read/).first()).toBeVisible();
  await runQuery(page, "DELETE FROM sales.customers");
  await expect(page.getByRole("alert").filter({ hasText: "read-only" })).toBeVisible();
});

test("a later backup that can't be read is named, and the one before it opens", async ({
  page,
}, testInfo) => {
  const path = write(testInfo.outputPath("files"), "two.bak");
  appendFileSync(path, "no set".repeat(900));
  await openDump(page, path, "two.bak");
  await expect(
    page.getByText("A later backup in these files is cut short or damaged."),
  ).toBeVisible();
  const sets = section(page, "Backups in these files");
  await expect(sets).toContainText("bakread_shop");
  await expect(sets).toContainText("A backup that can't be read");
  await expect(sets.getByRole("button", { name: "Open this one" })).toHaveCount(0);
  await expect(section(page, "Read")).toContainText("7 tables");
  if (process.env.DBSELECT_SHOTS) {
    await page.screenshot({ path: `${process.env.DBSELECT_SHOTS}/backup-two.png` });
  }
});

test("a backup's row is copied as its server's INSERT", async ({ page, context }, testInfo) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await openDump(page, write(testInfo.outputPath("files"), "shop.bak"), "shop.bak");
  await openTable(page, "sales", "customers");
  await cell(page, "李 小龍").click({ button: "right" });
  await page.getByRole("menuitem", { name: /^Copy row as INSERT/ }).click();
  await expect(toast(page, "Copied the row as an INSERT")).toBeVisible();
  const sql = await page.evaluate(() => navigator.clipboard.readText());
  expect(sql).toContain("INSERT INTO [sales].[customers] (");
  expect(sql).toContain("N'李 小龍', N'c2@example.com'");
});

test("every row of a backup's table is written to a file", async ({ page }, testInfo) => {
  await openDump(page, write(testInfo.outputPath("files"), "shop.bak"), "shop.bak");
  await openTable(page, "sales", "order_lines");
  await expect(range(page)).toHaveText("1–25 of 2,400");
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
  const dialog = openDialog(page, "Export all rows to file");
  const saved = testInfo.outputPath("lines.csv");
  await dialog.getByRole("textbox", { name: "File" }).fill(saved);
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog.getByText(/^Exported 2.?400 rows/)).toBeVisible();
  const lines = readFileSync(saved, "utf8").trimEnd().split("\r\n");
  expect(lines.slice(0, 3)).toEqual([
    "order_id,line,product,quantity,price,amount",
    "1,1,Product 2,1,3.50,3.50",
    "1,2,Product 3,2,7.00,14.00",
  ]);
  expect(lines).toHaveLength(2401);
});

/** LIVE is the table the backup's customers are of, as it is after some of them were deleted. */
const LIVE = `
  CREATE TABLE TGT.customers (id integer PRIMARY KEY, name text NOT NULL, email text NOT NULL,
    joined timestamp(0) NOT NULL, credit numeric(10,2) NOT NULL, active boolean NOT NULL);`;

test("rows deleted from a live table come back from a backup", async ({ page }, testInfo) => {
  await withSchemas(LIVE, async (_, target) => {
    await connect(page);
    const live = new URL(page.url()).pathname.split("/").slice(0, 3).join("/");
    await openFiles(page, [write(testInfo.outputPath("files"), "shop.bak")]);
    await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
    await openTable(page, "sales", "customers");
    await compareWithLive(page, live, target);
    await expect(page.getByRole("checkbox", { name: "200 inserts into customers" })).toBeChecked();
    await page.getByRole("button", { name: "Apply 200 rows" }).click();
    await expect(page.getByRole("heading", { name: /^200 rows written to / })).toBeVisible();
    expect(
      await postgres(
        `SELECT id, name, email, joined::text, credit::text, active FROM ${target}.customers WHERE id IN (2, 5) ORDER BY id`,
      ),
    ).toEqual([
      {
        id: 2,
        name: "李 小龍",
        email: "c2@example.com",
        joined: "2025-01-01 14:00:00",
        credit: "24.68",
        active: true,
      },
      {
        id: 5,
        name: "Customer 5",
        email: "c5@example.com",
        joined: "2025-01-02 11:00:00",
        credit: "61.70",
        active: false,
      },
    ]);
  });
});

test("a backup's tables are made in a live database, every row proved", async ({
  page,
}, testInfo) => {
  await withSchemas("", async (_, target) => {
    await connect(page);
    const live = new URL(page.url()).pathname.split("/")[2]!;
    await openFiles(page, [write(testInfo.outputPath("files"), "shop.bak")]);
    await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
    const bar = await convertInto(page, "dbo", live, target);
    await pick(page, "Source schema", "sales");
    await expect(bar).toContainText("3 tables to convert");
    await page.getByRole("button", { name: "1 procedure" }).click();
    await expect(page.getByLabel("Source of close_order")).toBeVisible();
    if (process.env.DBSELECT_SHOTS) {
      await page.screenshot({ path: `${process.env.DBSELECT_SHOTS}/backup-convert.png` });
    }
    await bar.getByRole("button", { name: "Check the values" }).click();
    await bar.getByRole("button", { name: "Convert 3 tables" }).click();
    await expect(page.getByRole("heading", { name: "Every row arrived" })).toBeVisible();
    expect(
      await postgres(
        `SELECT count(*)::int AS lines, sum(l.amount)::text AS amount, max(c.name) FILTER (WHERE c.id = 1) AS name
         FROM ${target}.order_lines l JOIN ${target}.orders o ON o.id = l.order_id JOIN ${target}.customers c ON c.id = o.customer_id`,
      ),
    ).toEqual([{ lines: 2400, amount: "21000.00", name: "Zoë Ångström" }]);
  });
});

test("a backup is compared with another, and with a CSV file", async ({ page }, testInfo) => {
  const folder = testInfo.outputPath("files");
  const withFile = async (path: string) => {
    await openTable(page, "sales", "customers");
    await page.getByRole("button", { name: "Table actions" }).click();
    await page.getByRole("menuitem", { name: /^Compare with a file/ }).click();
    const dialog = openDialog(page, "Compare customers with a file");
    await dialog.getByRole("textbox", { name: "Path" }).fill(path);
    await dialog.getByRole("button", { name: "Compare", exact: true }).click();
    await page.getByRole("button", { name: "Compare 1 pair of tables" }).click();
  };
  const csv = join(folder, "customers.csv");
  await openDump(page, write(folder, "today.bak"), "today.bak");
  await withFile(write(folder, "last-week.bak"));
  await expect(page.getByText("0 of 1 pair of tables differ")).toBeVisible();
  await expect(page.getByRole("button", { name: /^Apply/ })).toHaveCount(0);

  writeFileSync(
    csv,
    "id,name,email,joined,credit,active\n1,Zoë Ångström,c1@example.com,2025-01-01 07:00:00,12.340,true\n201,New,new@example.com,2026-01-01,0,1\n",
  );
  await withFile(csv);
  await expect(page.getByText("1 of 1 pair of tables differs")).toBeVisible();
  await expect(page.getByText(/199 only in/).first()).toBeVisible();
  await expect(page.getByText(/1 only in/).first()).toBeVisible();
});

test("a backup is saved as a connection, and opens again from its card", async ({
  page,
}, testInfo) => {
  await openDump(page, write(testInfo.outputPath("files"), "shop.bak"), "shop.bak");
  await connectionSwitch(page).click();
  await page.getByRole("menuitem", { name: "Save as a connection…" }).click();
  const name = `backup ${testInfo.testId}`;
  await page.getByRole("textbox", { name: "Name", exact: true }).fill(name);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const card = savedCard(page, name);
  await expect(card).toContainText("shop.bak");
  await page.reload();
  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
  await openTable(page, "sales", "customers");
  await expect(range(page)).toHaveText("1–25 of 200");

  await deleteSaved(page, name);
});

test("an encrypted backup asks for its certificate, and its saved connection keeps it", async ({
  page,
}, testInfo) => {
  await page.goto("/connect");
  await openFiles(page, [`${SEALED}.bak`]);
  const dialog = openDialog(page, "This backup is encrypted");
  await expect(dialog).toContainText("certificate whose thumbprint is 0x");
  await dialog.getByLabel("Certificate", { exact: true }).fill(`${SEALED}.cer`);
  await dialog.getByLabel("Private key", { exact: true }).fill(`${SEALED}.pvk`);
  await dialog.getByLabel("Private key's password").fill("another");
  await dialog.getByRole("button", { name: "Open", exact: true }).click();
  await expect(dialog).toContainText("the password does not open the private key");
  await dialog.getByLabel("Private key's password").fill(SEALED_PASSWORD);
  await dialog.getByRole("button", { name: "Open", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
  await openTable(page, "dbo", "notes");
  await expect(range(page)).toHaveText("1–25 of 500");

  await connectionSwitch(page).click();
  await page.getByRole("menuitem", { name: "Save as a connection…" }).click();
  const name = `sealed ${testInfo.testId}`;
  await page.getByRole("textbox", { name: "Name", exact: true }).fill(name);
  await expect(page.getByLabel("Certificate", { exact: true })).toHaveValue(`${SEALED}.cer`);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("the private key's password is missing")).toBeVisible();
  await page.getByLabel("Private key's password").fill(SEALED_PASSWORD);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const card = savedCard(page, name);
  await expect(card).toContainText("sealed.bak");
  await page.reload();
  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
  await openTable(page, "dbo", "notes");
  await expect(cell(page, "Note 1")).toBeVisible();

  await deleteSaved(page, name);
});

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`in the ${colorScheme} scheme`, () => {
    test.use({ colorScheme });
    test("a backup's screens are accessible", async ({ page }, testInfo) => {
      const shoot = (name: string) =>
        process.env.DBSELECT_SHOTS
          ? page.screenshot({ path: `${process.env.DBSELECT_SHOTS}/${name}-${colorScheme}.png` })
          : undefined;
      const folder = testInfo.outputPath("files");
      await page.goto("/connect");
      await openFiles(page, [`${SEALED}.bak`]);
      const dialog = openDialog(page, "This backup is encrypted");
      await expect(dialog).toContainText("thumbprint");
      await expectAccessible(page, "asking for a backup's certificate");
      await shoot("backup-certificate");
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).toHaveCount(0);
      await openDump(page, write(folder, "shop.bak"), "shop.bak");
      await expect(page.getByText("Whole, and of one moment")).toBeVisible();
      await expectAccessible(page, "a backup that is whole");
      await shoot("backup");
      await openTable(page, "sales", "customers");
      await expect(range(page)).toHaveText("1–25 of 200");
      await expectAccessible(page, "a backup's rows");
      await shoot("backup-rows");
      await openTable(page, "dbo", "files");
      await expect(page.getByText("1 column is not shown")).toBeVisible();
      await expectAccessible(page, "a backup's table with a column left out");
      await shoot("backup-column");
      await openTable(page, "dbo", "sessions");
      await expect(page.getByText("This table is not read")).toBeVisible();
      await expectAccessible(page, "a backup's table that is not read");
      await shoot("backup-refused");

      await page.setViewportSize({ width: 390, height: 844 });
      await page.getByRole("link", { name: "This backup" }).first().click();
      await expect(section(page, "Read")).toBeVisible();
      await expectAccessible(page, "a backup on a phone");
      await shoot("backup-phone");
    });
  });
}
