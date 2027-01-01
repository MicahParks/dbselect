import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { expect, type Page, test, type TestInfo } from "@playwright/test";

import {
  chooseEngine,
  connect,
  connectionMenu,
  openDialog,
  openTable,
  pick,
  postgres,
  withSchemas,
} from "./helpers";

/** dumpOf is what pg_dump writes of a schema of customers and their orders. */
const dumpOf = (rows: string[]) => `--
-- PostgreSQL database dump
--

-- Dumped from database version 16.4
-- Dumped by pg_dump version 16.10

SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;

CREATE TABLE public.customers (
    id integer NOT NULL,
    name text NOT NULL
);

CREATE TABLE public.orders (
    id integer NOT NULL,
    customer_id integer NOT NULL,
    price numeric(10,2),
    placed timestamp with time zone,
    note text
);

COPY public.customers (id, name) FROM stdin;
1\tAnn
2\tZoë
\\.

COPY public.orders (id, customer_id, price, placed, note) FROM stdin;
${rows.join("\n")}
\\.

ALTER TABLE ONLY public.customers
    ADD CONSTRAINT customers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.orders
    ADD CONSTRAINT orders_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.orders
    ADD CONSTRAINT orders_customer_id_fkey FOREIGN KEY (customer_id) REFERENCES public.customers(id);

--
-- PostgreSQL database dump complete
--
`;

const orders = [
  "1\t1\t12.50\t2026-01-02 03:04:05+00\ta kettle",
  "2\t2\t30.00\t2026-01-03 03:04:05+00\t\\N",
  "3\t1\t7.00\t\\N\ta note",
];

function write(testInfo: TestInfo, name: string, content: string): string {
  const folder = testInfo.outputPath("files");
  mkdirSync(folder, { recursive: true });
  const path = join(folder, name);
  writeFileSync(path, content);
  return path;
}

async function connectDump(page: Page) {
  await page.getByRole("button", { name: "Connect once" }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
}

/** openNew opens a dump by its own entry of the connection form. */
async function openNew(page: Page, path: string) {
  await page.goto("/connect/new");
  await chooseEngine(page, "Database dump");
  await page.getByRole("textbox", { name: "Dump file or folder" }).fill(path);
  await connectDump(page);
}

const idOf = (page: Page) => new URL(page.url()).pathname.split("/")[2]!;

async function compareWithFile(page: Page, path: string) {
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Compare with a file/ }).click();
  const dialog = openDialog(page, "Compare orders with a file");
  await dialog.getByRole("textbox", { name: "Path" }).fill(path);
  await dialog.getByRole("button", { name: "Compare", exact: true }).click();
  await expect(page).toHaveURL(/\/compare\?/);
}

test("New connection opens a dump, and refuses a file that is none", async ({ page }, testInfo) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "Database dump");
  const path = page.getByRole("textbox", { name: "Dump file or folder" });
  await path.fill(write(testInfo, "orders.csv", "id\n1\n"));
  await page.getByRole("button", { name: "Connect once" }).click();
  await expect(
    page.getByText(/orders\.csv is not there, or does not read as a dump/),
  ).toBeVisible();
  await path.fill(write(testInfo, "shop.sql", dumpOf(orders)));
  await connectDump(page);
  await expect(page.getByRole("heading", { name: "shop.sql", level: 1 })).toBeVisible();
});

test("a dump's tables are made in a live database, every row proved", async ({
  page,
}, testInfo) => {
  await withSchemas("", async (_, target) => {
    await connect(page);
    const live = idOf(page);
    await openNew(page, write(testInfo, "shop.sql", dumpOf(orders)));
    await connectionMenu(page, "Convert to a database…");
    const dialog = openDialog(page, "Convert public to another database");
    await dialog.getByRole("combobox", { name: "Target" }).click();
    await dialog.locator(`wa-option[value="${live}"]`).click();
    await dialog.getByRole("button", { name: "Continue" }).click();
    await page.waitForURL(new RegExp(`/c/${live}/convert`));
    await pick(page, "Target schema", target);
    const bar = page.getByRole("region", { name: "What is converted" });
    await expect(bar).toContainText("2 tables to convert");
    await expect(page.getByRole("button", { name: /Swap/ })).toBeDisabled();
    await bar.getByRole("button", { name: "Check the values" }).click();
    await bar.getByRole("button", { name: "Convert 2 tables" }).click();
    await expect(page.getByRole("heading", { name: "Every row arrived" })).toBeVisible();
    expect(
      await postgres(
        `SELECT o.id, c.name, o.price::text, o.note FROM ${target}.orders o JOIN ${target}.customers c ON c.id = o.customer_id ORDER BY o.id`,
      ),
    ).toEqual([
      { id: 1, name: "Ann", price: "12.50", note: "a kettle" },
      { id: 2, name: "Zoë", price: "30.00", note: null },
      { id: 3, name: "Ann", price: "7.00", note: "a note" },
    ]);
  });
});

test("a dump is compared with a CSV file, and with another dump", async ({ page }, testInfo) => {
  await openNew(page, write(testInfo, "shop.sql", dumpOf(orders)));
  await openTable(page, "public", "orders");
  await compareWithFile(
    page,
    write(
      testInfo,
      "orders.csv",
      "id,customer_id,price,placed,note\n3,1,7,,a note\n2,2,30.0,2026-01-03T04:04:05+01:00,\n1,1,12.75,2026-01-02 03:04:05Z,a kettle\n4,1,1,,new\n",
    ),
  );
  const start = page.getByRole("button", { name: "Compare 1 pair of tables" });
  await start.click();
  await expect(page.getByText("1 of 1 pair of tables differs")).toBeVisible();
  await expect(page.getByText(/1 only in orders|1 only in the source/).first()).toBeVisible();
  await expect(page.getByRole("button", { name: /^Apply/ })).toHaveCount(0);

  await openTable(page, "public", "orders");
  await compareWithFile(page, write(testInfo, "older.sql", dumpOf(orders.slice(0, 2))));
  await start.click();
  await expect(page.getByText("1 of 1 pair of tables differs")).toBeVisible();
});
