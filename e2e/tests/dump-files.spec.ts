import {
  cpSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { gzipSync } from "node:zlib";

import { expect, type Page, test } from "@playwright/test";

import { savedConnectionName, savedSQLiteName } from "../playwright.config";
import {
  connect,
  connectionSwitch,
  connectSaved,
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
  settled,
  statusLine,
  unfold,
  withSchemas,
} from "./helpers";

/** pgHead and pgFoot are what pg_dump writes around a plain dump. */
const pgHead = `--
-- PostgreSQL database dump
--

\\restrict 9qX2mVb7cKfT4wLz

-- Dumped from database version 16.4
-- Dumped by pg_dump version 16.10

SET statement_timeout = 0;
SET lock_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET row_security = off;

`;
const pgFoot = `--
-- PostgreSQL database dump complete
--

\\unrestrict 9qX2mVb7cKfT4wLz

`;

/** entry is one object of a pg_dump, under the comment it heads each with. */
function entry(name: string, type: string, text: string): string {
  return `--\n-- Name: ${name}; Type: ${type}; Schema: public; Owner: shop\n--\n\n${text}\n\n`;
}

/** copied is a table's rows as pg_dump writes them. */
function copied(name: string, columns: string, rows: string[]): string {
  return `--
-- Data for Name: ${name}; Type: TABLE DATA; Schema: public; Owner: shop
--

COPY public.${name} (${columns}) FROM stdin;
${rows.map((row) => `${row}\n`).join("")}\\.


`;
}

const made = [
  entry(
    "order_count(integer)",
    "FUNCTION",
    `CREATE FUNCTION public.order_count(customer integer) RETURNS bigint
    LANGUAGE sql
    AS $$ SELECT count(*) FROM public.orders WHERE customer_id = customer; $$;


ALTER FUNCTION public.order_count(customer integer) OWNER TO shop;`,
  ),
  entry(
    "customers",
    "TABLE",
    `CREATE TABLE public.customers (
    id integer NOT NULL,
    name text NOT NULL,
    city text
);


ALTER TABLE public.customers OWNER TO shop;`,
  ),
  entry("TABLE customers", "COMMENT", `COMMENT ON TABLE public.customers IS 'Who bought';`),
  entry(
    "orders",
    "TABLE",
    `CREATE TABLE public.orders (
    id integer NOT NULL,
    customer_id integer,
    price numeric(10,2),
    total numeric(10,2) GENERATED ALWAYS AS ((price * 1.2)) STORED,
    note text
);


ALTER TABLE public.orders OWNER TO shop;`,
  ),
  entry(
    "orders_id_seq",
    "SEQUENCE",
    `CREATE SEQUENCE public.orders_id_seq
    AS integer
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;`,
  ),
  entry(
    "spending",
    "VIEW",
    `CREATE VIEW public.spending AS
 SELECT customer_id,
    sum(price) AS spent
   FROM public.orders
  GROUP BY customer_id;`,
  ),
  entry(
    "invoices",
    "TABLE",
    `CREATE TABLE public.invoices (
    id integer NOT NULL,
    order_id integer
);`,
  ),
].join("");

const customers = copied("customers", "id, name, city", [
  "1\tAnn\tOslo",
  "2\tBob\tRome",
  "3\tZoë\t\\N",
]);
const orderRows = Array.from(
  { length: 300 },
  (_, i) => `${i + 1}\t${(i % 3) + 1}\t${i + 1}.50\t${i === 41 ? "blue kettle" : "a note"}`,
);
const orders = copied("orders", "id, customer_id, price, note", orderRows);
const invoices = copied("invoices", "id, order_id", ["1\t1", "2\t2"]);
const keys = entry(
  "orders orders_pkey",
  "CONSTRAINT",
  `ALTER TABLE ONLY public.orders
    ADD CONSTRAINT orders_pkey PRIMARY KEY (id);`,
);
const granted = entry("TABLE orders", "ACL", "GRANT SELECT ON TABLE public.orders TO reader;");
const secret = entry(
  "USER MAPPING shop SERVER billing",
  "USER MAPPING",
  `CREATE USER MAPPING FOR shop SERVER billing OPTIONS (
    password 'hunter2',
    "user" 'shop'
);`,
);

const shop = pgHead + made + customers + invoices + orders + keys + secret + granted + pgFoot;
/** cutShop ends inside a row of orders, as a disk that filled leaves a dump. */
const cutShop = pgHead + made + customers + orders.slice(0, orders.indexOf("\n120\t") + 6);

const mysqlShop = `-- MySQL dump 10.13  Distrib 8.4.3, for Linux (x86_64)
--
-- Host: localhost    Database: shop
-- ------------------------------------------------------
-- Server version	8.4.3

/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;
/*!50503 SET NAMES utf8mb4 */;
/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;

--
-- Table structure for table \`customers\`
--

DROP TABLE IF EXISTS \`customers\`;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE \`customers\` (
  \`id\` int NOT NULL AUTO_INCREMENT,
  \`name\` varchar(80) NOT NULL,
  \`initial\` char(1) GENERATED ALWAYS AS (left(\`name\`,1)) STORED,
  PRIMARY KEY (\`id\`)
) ENGINE=InnoDB AUTO_INCREMENT=3 DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

--
-- Dumping data for table \`customers\`
--

LOCK TABLES \`customers\` WRITE;
/*!40000 ALTER TABLE \`customers\` DISABLE KEYS */;
INSERT INTO \`customers\` (\`id\`, \`name\`) VALUES (1,'Ann O\\'Hara'),(2,'Bob');
/*!40000 ALTER TABLE \`customers\` ENABLE KEYS */;
UNLOCK TABLES;
/*!40101 SET CHARACTER_SET_CLIENT=@OLD_CHARACTER_SET_CLIENT */;
/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;

-- Dump completed on 2026-12-30  2:00:00
`;

const LARGE_BLOCKS = 500;

/** write puts a file under the test's own folder and gives its path. */
function write(folder: string, name: string, content: string | Buffer): string {
  mkdirSync(folder, { recursive: true });
  const path = join(folder, name);
  writeFileSync(path, content);
  return path;
}

/**
 * writeLarge writes a compressed dump of a long table, then a short one: gigabytes once unpacked, which take seconds
 * to read, from one block of rows repeated as members of the gzip file.
 */
function writeLarge(folder: string): string {
  const block = gzipSync("7\t1\t7.50\tthe same note on each\n".repeat(200_000));
  const [head, foot] = orders.split(`${orderRows.join("\n")}\n`) as [string, string];
  return write(
    folder,
    "large.sql.gz",
    Buffer.concat([
      gzipSync(`${pgHead}${made}${customers}${head}1\t1\t1.50\tthe first note\n`),
      ...Array.from({ length: LARGE_BLOCKS }, () => block),
      gzipSync(foot + invoices + pgFoot),
    ]),
  );
}

const range = (page: Page) => page.locator(".pager-range");
const cell = (page: Page, text: string) => page.getByRole("gridcell", { name: text, exact: true });
const section = (page: Page, name: string) => page.getByRole("region", { name, exact: true });
const tile = (page: Page, name: string) =>
  page.locator(".fact-tile").filter({ has: page.getByText(name, { exact: true }) });

/** openDump opens a dump by its path and waits for This dump to say what it is. */
async function openDump(page: Page, path: string, name: string) {
  await page.goto("/connect");
  await openFiles(page, [path]);
  await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
  // A dialog on its way out keeps the focus, and what is typed with it.
  await expect(openDialog(page, "Open files")).toHaveCount(0);
  await expect(page.getByRole("heading", { name, level: 1 })).toBeVisible();
}

test("a pg_dump file is opened, looked over, browsed, and queried without a server", async ({
  page,
}, testInfo) => {
  const path = write(testInfo.outputPath("files"), "shop.sql", shop);
  await openDump(page, path, "shop.sql");
  await expect(page.getByRole("heading", { name: "shop.sql", level: 1 })).toBeFocused();
  await expect(page.getByText("Whole: it ends as pg_dump ends a dump.")).toBeVisible();
  await expect(tile(page, "Made by")).toContainText("pg_dump 16.10");
  await expect(tile(page, "From")).toContainText("PostgreSQL 16.4");
  await expect(tile(page, "Made")).toBeVisible();
  await expect(section(page, "Read")).toContainText("3 tables");
  await expect(section(page, "Read")).toContainText("305 rows");
  await expect(page.locator(".topbar-chips")).toContainText("dump file");
  await expect(page.locator(".topbar-chips")).toContainText("read-only");

  // What a server alone has is not offered.
  await connectionSwitch(page).click();
  await expect(page.getByRole("menuitem", { name: "Close this dump" })).toBeVisible();
  for (const name of ["Server activity", "Dump…", "Restore…", "Convert a database…"]) {
    await expect(page.getByRole("menuitem", { name })).toHaveCount(0);
  }
  await page.keyboard.press("Escape");

  // What was left out on purpose, with its text, and a secret in none of it.
  const passed = section(page, "Passed over");
  await unfold(passed, "psql command");
  await expect(passed).toContainText("\\restrict");
  await unfold(passed, "secret hidden");
  await expect(passed).toContainText("•••• hidden");
  await expect(page.getByText("hunter2")).toHaveCount(0);

  await openTable(page, "public", "orders");
  await expect(range(page)).toHaveText("1–25 of 300");
  await expect(cell(page, "generated").first()).toBeVisible();
  await expect(page.getByRole("button", { name: "Insert" })).toHaveCount(1);
  await page.getByRole("searchbox", { name: "Search every column" }).fill("KETTLE");
  await expect(range(page)).toHaveText("1–1 of 1");
  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.locator(".section-why")).toHaveText(
    "A dump is a file. Nothing in it is changed here.",
  );
  await expect(page.getByRole("heading", { name: "As the dump wrote it" })).toBeVisible();
  await expect(page.locator(".ddl").last()).toContainText("CREATE TABLE public.orders");

  const schema = await openSchema(page, "public");
  await schema.getByText("spending", { exact: true }).click();
  await expect(
    page.getByText("A dump holds a view's definition and none of its rows"),
  ).toBeVisible();
  await expect(page.getByLabel("Definition of spending")).toContainText("sum(price) AS spent");
  await schema.getByText("Functions").click();
  await schema.getByText("order_count").click();
  await expect(page.getByText("This is the function's text.")).toBeVisible();
  await expect(page.getByLabel("Definition of order_count")).toContainText("CREATE FUNCTION");

  await page.getByRole("button", { name: "New query" }).first().click();
  await expect(page.getByRole("button", { name: "SQLite's SQL" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Explain" })).toHaveCount(0);
  await runQuery(
    page,
    "SELECT c.name, count(*) AS n FROM public.orders o JOIN customers c ON c.id = o.customer_id GROUP BY c.name ORDER BY c.name",
  );
  await expect(page.getByText("SELECT 3")).toBeVisible();
  await expect(cell(page, "Zoë")).toBeVisible();
  await runQuery(page, "SELECT now()");
  await expect(
    page.getByText("This is a dump read with SQLite's SQL, which has no now()."),
  ).toBeVisible();
});

test("every table of a dump is searched, and a table found opens on what was searched for", async ({
  page,
}, testInfo) => {
  const path = write(testInfo.outputPath("files"), "shop.sql", shop);
  await openDump(page, path, "shop.sql");
  const search = section(page, "Search every table");
  await search.getByRole("searchbox", { name: "Search every table" }).fill("kettle");
  await search.getByRole("button", { name: "Search", exact: true }).click();
  await expect(search.getByText("1 table holds “kettle”, and 2 do not.")).toBeVisible();
  await search.getByRole("link", { name: "orders" }).click();
  await expect(range(page)).toHaveText("1–1 of 1");
  await expect(cell(page, "blue kettle")).toBeVisible();
  // What was found stays while other tabs are shown.
  await searchPalette(page, "Show this dump");
  await page.keyboard.press("Enter");
  await expect(search.getByRole("link", { name: "orders" })).toBeVisible();
});

test("a mysqldump file is opened, its generated column told apart from NULL", async ({
  page,
}, testInfo) => {
  const path = write(testInfo.outputPath("files"), "shop.sql.gz", gzipSync(mysqlShop));
  await openDump(page, path, "shop.sql.gz");
  await expect(page.getByText("Whole: it ends as mysqldump ends a dump.")).toBeVisible();
  await expect(tile(page, "Compression")).toContainText("gzip");
  await expect(tile(page, "Made")).toContainText("2026-12-30");
  await openTable(page, "shop", "customers");
  await expect(range(page)).toHaveText("1–2 of 2");
  await expect(cell(page, "Ann O'Hara")).toBeVisible();
  await expect(cell(page, "generated")).toHaveCount(2);
  await page.getByRole("button", { name: "New query" }).first().click();
  await runQuery(page, "SELECT name FROM shop.customers WHERE id = 2");
  await expect(cell(page, "Bob")).toBeVisible();
});

test("a dump cut short says so over every table, and answers for the tables read whole alone", async ({
  page,
}, testInfo) => {
  const path = write(testInfo.outputPath("files"), "shop.sql", cutShop);
  await openDump(page, path, "shop.sql");
  await expect(page.getByText("shop.sql is cut short.")).toBeVisible();
  await expect(
    page.getByText("orders is missing rows and 1 table after it has none."),
  ).toBeVisible();
  const search = section(page, "Search every table");
  await search.getByRole("searchbox", { name: "Search every table" }).fill("ann");
  await search.getByRole("button", { name: "Search", exact: true }).click();
  await expect(search.getByRole("link", { name: "customers" })).toBeVisible();
  await expect(search.getByText("orders not searched: the dump is cut short")).toBeVisible();
  await expect(search.getByText("invoices not searched: the dump is cut short")).toBeVisible();

  await openTable(page, "public", "orders");
  await expect(page.getByText(/^orders stops at row 1(19|20)\.$/)).toBeVisible();
  await expect(cell(page, "1.50")).toBeVisible();
  await expect(page.getByRole("searchbox", { name: "Search every column" })).toBeDisabled();
  await openTable(page, "public", "invoices");
  await expect(page.getByText("The dump is cut short before invoices's rows.")).toBeVisible();

  await openTable(page, "public", "customers");
  await expect(page.getByText("The dump is cut short after this table.")).toBeVisible();
  await expect(range(page)).toHaveText("1–3 of 3");
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
  const asked = openDialog(page, "This dump is cut short");
  await expect(asked).toContainText("orders is missing rows");
  await asked.getByRole("button", { name: "Cancel" }).click();
  await expect(asked).toHaveCount(0);
  await expect(openDialog(page, "Export all rows to file")).toHaveCount(0);

  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
  await asked.getByRole("button", { name: "Export anyway" }).click();
  const dialog = openDialog(page, "Export all rows to file");
  const saved = testInfo.outputPath("customers.csv");
  await dialog.getByRole("textbox", { name: "File" }).fill(saved);
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog.getByText("Exported 3 rows")).toBeVisible();
  expect(readFileSync(saved, "utf8").trimEnd().split("\r\n")).toHaveLength(4);
});

test("a long dump is used while it is read, stopped, and read on with", async ({
  page,
}, testInfo) => {
  test.slow();
  const path = writeLarge(testInfo.outputPath("files"));
  await openDump(page, path, "large.sql.gz");
  const status = statusLine(page);
  await expect(status).toContainText(/Reading · \d+%/);
  const search = section(page, "Search every table");
  await search.getByRole("searchbox", { name: "Search every table" }).fill("first note");
  await search.getByRole("button", { name: "Search", exact: true }).click();
  await expect(search.getByText(/^Waiting for orders to be read whole…/)).toBeVisible();
  await search.getByRole("button", { name: "Cancel" }).click();
  await expect(search.getByText(/^Cancelled before every table was searched\./)).toBeVisible();
  await status.getByRole("button", { name: "Stop reading" }).click();
  await expect(status).toContainText(/Stopped at \d+%/);
  await expect(page.locator(".topbar-chips")).toContainText(/stopped at \d+%/);

  await openTable(page, "public", "customers");
  await expect(range(page)).toHaveText("1–3 of 3");
  await openTable(page, "public", "invoices");
  await expect(page.getByText("Reading was stopped before invoices's rows.")).toBeVisible();
  await openTable(page, "public", "orders");
  await expect(page.getByText("Reading was stopped inside orders.")).toBeVisible();
  await expect(cell(page, "the first note")).toBeVisible();
  await expect(page.getByRole("searchbox", { name: "Search every column" })).toBeDisabled();
  await page.getByRole("button", { name: "Table actions" }).click();
  await expect(page.getByRole("menuitem", { name: /^Compare with a table…/ })).toBeDisabled();
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: "Read the rest" }).first().click();
  await expect(status).toContainText(/Reading · \d+%/);
  await page.getByRole("searchbox", { name: "Search every column" }).fill("first note");
  await expect(page.getByText(/^Waiting for orders to be read whole…/)).toBeVisible();
  await expect(range(page)).toHaveText("1–1 of 1", { timeout: 120_000 });
  await expect(status.getByRole("button", { name: "Stop reading" })).toHaveCount(0, {
    timeout: 60_000,
  });
  await openTable(page, "public", "invoices");
  await expect(range(page)).toHaveText("1–2 of 2");
});

test("a dump is looked inside from the Restore dialog, and compared with a live table", async ({
  page,
}, testInfo) => {
  const folder = testInfo.outputPath("files");
  const path = write(folder, "shop.sql", shop);
  await connectSaved(page, savedConnectionName);
  await searchPalette(page, "Restore…");
  await page.keyboard.press("Enter");
  const restore = page.locator("wa-dialog.tool-dialog[open]");
  await restore.getByRole("textbox", { name: "File" }).fill(path);
  await restore.getByRole("button", { name: "Look inside it first" }).click();
  await expect(page).toHaveURL(/\/dump$/);
  await expect(page.getByRole("heading", { name: "shop.sql", level: 1 })).toBeVisible();

  // From the dump's side a table is the source, and what it is compared with is still to pick.
  await openTable(page, "public", "orders");
  await page.getByRole("button", { name: "Table actions" }).click();
  await expect(page.getByRole("menuitem", { name: /^Convert to another database/ })).toHaveCount(0);
  await page.getByRole("menuitem", { name: /^Compare with a table…/ }).click();
  await expect(page).toHaveURL(/\/compare\?/);
  await expect(page.getByText("Pick what the dump is compared with")).toBeVisible();

  const lost = write(
    folder,
    "lost.sql",
    pgHead +
      entry(
        "e2e_customers",
        "TABLE",
        "CREATE TABLE public.e2e_customers (\n    id integer NOT NULL,\n    name text\n);",
      ) +
      copied("e2e_customers", "id, name", ["1\tcustomer_001", "100001\tcustomer_lost"]) +
      pgFoot,
  );
  await connectSaved(page, savedSQLiteName);
  await openTable(page, "main", "e2e_customers");
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Compare with a file/ }).click();
  const dialog = openDialog(page, "Compare e2e_customers with a file");
  await dialog.getByRole("textbox", { name: "Path" }).fill(lost);
  await dialog.getByRole("button", { name: "Compare", exact: true }).click();
  await expect(page).toHaveURL(/\/compare\?/);
  await page.getByRole("button", { name: "Compare 1 table" }).click();
  await expect(page.getByText(/1 insert|1 to insert/).first()).toBeVisible();
});

/** archive is a custom format archive of pg_dump's own, copied under the test's folder. */
function archive(folder: string): string {
  const own = join(
    import.meta.dirname,
    "../../internal/engine/files/testdata/dumps/small-gzip.dump",
  );
  return write(folder, "small.dump", readFileSync(own));
}

/** LIVE_ORDERS is the table the dump's orders are of, with every row of theirs. */
const LIVE_ORDERS = `
  CREATE TABLE TGT.customers (id integer PRIMARY KEY, name text NOT NULL, city text);
  INSERT INTO TGT.customers VALUES (1, 'Ann', 'Oslo'), (2, 'Bob', 'Rome'), (3, 'Zoë', NULL);
  CREATE TABLE TGT.orders (id integer PRIMARY KEY, customer_id integer, price numeric(10,2),
    total numeric(10,2) GENERATED ALWAYS AS (price * 1.2) STORED, note text);
  INSERT INTO TGT.orders (id, customer_id, price, note)
    SELECT i, (i - 1) % 3 + 1, i + 0.5, CASE i WHEN 42 THEN 'blue kettle' ELSE 'a note' END
    FROM generate_series(1, 300) AS i;`;

test("a row deleted from a live table comes back from a dump", async ({ page }, testInfo) => {
  await withSchemas(LIVE_ORDERS, async (_, target) => {
    const orderIn = () =>
      postgres(
        `SELECT customer_id, price::text, total::text, note FROM ${target}.orders WHERE id = 42`,
      );
    const kept = await orderIn();
    await postgres(`DELETE FROM ${target}.orders WHERE id = 42`);
    expect(await orderIn()).toEqual([]);

    await connect(page);
    const live = new URL(page.url()).pathname.split("/").slice(0, 3).join("/");
    const path = write(testInfo.outputPath("files"), "shop.sql", shop);
    await openFiles(page, [path]);
    await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
    await openTable(page, "public", "orders");
    await page.getByRole("button", { name: "Table actions" }).click();
    await page.getByRole("menuitem", { name: /^Compare with a table…/ }).click();
    await page.getByRole("combobox", { name: "Target connection" }).click();
    await page.locator(`wa-option[value="${live.split("/").pop()}"]:visible`).click();
    await expect(page).toHaveURL(new RegExp(`${live}/compare`));
    await pick(page, "Target schema", target);
    await page.getByRole("button", { name: "Compare 1 table" }).click();
    await expect(page.getByRole("checkbox", { name: "1 insert into orders" })).toBeChecked();
    await page.getByRole("button", { name: "Apply 1 row" }).click();
    await expect(page.getByRole("heading", { name: /^1 row written to / })).toBeVisible();
    expect(await orderIn()).toEqual(kept);
    expect(await postgres(`SELECT count(*)::int AS n FROM ${target}.orders`)).toEqual([{ n: 300 }]);
  });
});

test("a dump that is cut short is compared once that is answered, and no table missing rows is synced", async ({
  page,
}, testInfo) => {
  await withSchemas(LIVE_ORDERS, async (_, target) => {
    await postgres(`DELETE FROM ${target}.customers WHERE id = 2`);
    await connect(page);
    const live = new URL(page.url()).pathname.split("/").slice(0, 3).join("/");
    const path = write(testInfo.outputPath("files"), "cut.sql", cutShop);
    await openFiles(page, [path]);
    await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
    const dump = page.url().split("/c/")[1]!.split("/")[0]!;
    await expect(page.getByText("cut.sql is cut short.")).toBeVisible();
    await page.goto(`${live}/compare?source=${dump}&from=public&to=${target}&view=data`);
    const start = page.getByRole("button", { name: /^Compare \d+ tables?$/ });
    await start.click();
    const asked = openDialog(page, "This dump is cut short");
    await expect(asked).toContainText("orders is missing rows and 1 table after it has none.");
    await expect(asked.getByRole("button", { name: "Cancel" })).toBeFocused();
    await asked.getByRole("button", { name: "Cancel" }).click();
    await expect(asked).toHaveCount(0);
    await expect(page.getByRole("button", { name: /^Apply/ })).toHaveCount(0);

    await start.click();
    await asked.getByRole("button", { name: "Compare anyway" }).click();
    await expect(page.getByRole("checkbox", { name: "1 insert into customers" })).toBeChecked();
    await expect(page.getByRole("checkbox", { name: /(from|of|into) orders$/ })).toHaveCount(0);
    await expect(page.getByText(/the dump is cut short in/).first()).toBeVisible();
    await page.getByRole("button", { name: "Apply 1 row" }).click();
    await expect(page.getByRole("heading", { name: /^1 row written to / })).toBeVisible();
    expect(await postgres(`SELECT count(*)::int AS n FROM ${target}.orders`)).toEqual([{ n: 300 }]);
    expect(await postgres(`SELECT city FROM ${target}.customers WHERE id = 2`)).toEqual([
      { city: "Rome" },
    ]);
  });
});

test("a custom format archive opens, and every row of its table is written to a file", async ({
  page,
}, testInfo) => {
  await openDump(page, archive(testInfo.outputPath("files")), "small.dump");
  await expect(page.getByText("Whole: it ends as pg_dump ends a dump.")).toBeVisible();
  await expect(tile(page, "Format")).toContainText("custom archive");
  await expect(tile(page, "Compression")).toContainText("gzip");
  await openTable(page, "public", "middle");
  await expect(range(page)).toHaveText("1–25 of 60");
  await expect(cell(page, "it's; ),(")).toBeVisible();
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Export all rows to file…/ }).click();
  const dialog = openDialog(page, "Export all rows to file");
  const saved = testInfo.outputPath("middle.csv");
  await dialog.getByRole("textbox", { name: "File" }).fill(saved);
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog.getByText("Exported 60 rows")).toBeVisible();
  const lines = readFileSync(saved, "utf8").trimEnd().split("\r\n");
  expect(lines.slice(0, 5)).toEqual([
    "id,note,amount",
    "1,tab\tand \\ slash,1.50",
    '2,"it\'s; ),(",',
    '3,"",3.10',
    "4,note 4,0.40",
  ]);
  expect(lines).toHaveLength(61);
});

test("a pg_dump folder opens as one dump, and a file that is not there cuts its own table alone", async ({
  page,
}, testInfo) => {
  const own = join(import.meta.dirname, "../../internal/engine/files/testdata/dumps/small-folder");
  const folder = testInfo.outputPath("shop");
  cpSync(own, folder, { recursive: true });
  await openDump(page, folder, "shop");
  await expect(page.getByText("Whole: it ends as pg_dump ends a dump.")).toBeVisible();
  await expect(tile(page, "Format")).toContainText("directory archive");
  await expect(tile(page, "Compression")).toContainText("gzip");
  await openTable(page, "public", "middle");
  await expect(range(page)).toHaveText("1–25 of 60");

  // The largest of its files has the rows of middle.
  const files = readdirSync(folder).filter((name) => name !== "toc.dat");
  const size = (name: string) => statSync(join(folder, name)).size;
  const [largest] = files.sort((a, b) => size(b) - size(a));
  rmSync(join(folder, largest!));
  await openDump(page, join(folder, "toc.dat"), "shop");
  await expect(page.getByText("shop is cut short.")).toBeVisible();
  await expect(page.getByText("1 table has no rows.")).toBeVisible();
  await page.getByText("1 table not whole here").click();
  await expect(
    page.getByText(`middle: its file ${largest!.replace(".gz", "")} is not in the dump`),
  ).toBeVisible();
  await openTable(page, "public", "middle");
  await expect(
    page.getByText(
      `middle has no rows here: its file ${largest!.replace(".gz", "")} is not in the dump.`,
    ),
  ).toBeVisible();
  await openTable(page, "public", "first");
  await expect(page.getByText("The dump is cut short in another table.")).toBeVisible();
  await expect(range(page)).toHaveText("1–3 of 3");
});

test("a dump is saved as a connection, and opens again from its card", async ({
  page,
}, testInfo) => {
  const path = archive(testInfo.outputPath("files"));
  await openDump(page, path, "small.dump");
  await connectionSwitch(page).click();
  await page.getByRole("menuitem", { name: "Save as a connection…" }).click();
  const name = `dump ${testInfo.testId}`;
  await expect(page.getByRole("textbox", { name: "Files" })).toHaveValue(path);
  await page.getByRole("textbox", { name: "Name", exact: true }).fill(name);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const card = savedCard(page, name);
  await expect(card).toContainText("small.dump");
  await page.reload();
  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+\/dump$/);
  await openTable(page, "public", "first");
  await expect(range(page)).toHaveText("1–3 of 3");

  await page.goto("/connect");
  await card.getByRole("button", { name: `More for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Delete" }).click();
  await expect(card).toHaveCount(0);
});

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`in the ${colorScheme} scheme`, () => {
    test.use({ colorScheme });
    test("a dump's screens are accessible", async ({ page }, testInfo) => {
      test.slow();
      const shoot = (name: string) =>
        process.env.DBSELECT_SHOTS
          ? page.screenshot({ path: `${process.env.DBSELECT_SHOTS}/${name}-${colorScheme}.png` })
          : undefined;
      const folder = testInfo.outputPath("files");
      await openDump(page, write(folder, "shop.sql", shop), "shop.sql");
      await expect(section(page, "Read")).toContainText("305 rows");
      await expectAccessible(page, "a dump that is whole");
      await shoot("whole");
      await unfold(section(page, "Passed over"), "secret hidden");
      await expect(page.getByText("•••• hidden").first()).toBeVisible();
      await expectAccessible(page, "what a dump's reading passed over");
      await shoot("passed-over");
      await openTable(page, "public", "orders");
      await expect(range(page)).toHaveText("1–25 of 300");
      await expectAccessible(page, "a dump's rows");
      await shoot("rows");
      await page.getByRole("tab", { name: "Structure" }).click();
      await page.getByRole("heading", { name: "As the dump wrote it" }).scrollIntoViewIfNeeded();
      await expectAccessible(page, "a dump's table, as the dump wrote it");
      await shoot("structure");
      const schema = await openSchema(page, "public");
      await schema.getByText("spending", { exact: true }).click();
      await expect(page.getByLabel("Definition of spending")).toBeVisible();
      await expectAccessible(page, "a view's definition in a dump");
      await shoot("view");
      await page.getByRole("button", { name: "New query" }).first().click();
      await runQuery(page, "SELECT now()");
      await expect(page.getByText("which has no now()")).toBeVisible();
      await expectAccessible(page, "a query a dump refuses");
      await shoot("refused");

      await openDump(page, write(folder, "cut.sql", cutShop), "cut.sql");
      await page.getByText("1 table has no rows here").click();
      await expect(page.locator(".dump-lost")).toBeVisible();
      await expectAccessible(page, "a dump that is cut short");
      await shoot("cut");
      await openTable(page, "public", "orders");
      await expect(cell(page, "1.50")).toBeVisible();
      await expectAccessible(page, "a table a dump is cut short in");
      await shoot("cut-rows");
      await openTable(page, "public", "invoices");
      await expect(page.getByText("No rows in the file")).toBeVisible();
      await shoot("cut-missing");

      await openDump(page, writeLarge(folder), "large.sql.gz");
      await expect(statusLine(page)).toContainText(/Reading · \d+%/);
      await shoot("reading");
      await statusLine(page).getByRole("button", { name: "Stop reading" }).click();
      await expect(statusLine(page)).toContainText("Stopped at");
      await expectAccessible(page, "a dump whose reading was stopped");
      await openTable(page, "public", "orders");
      await expect(page.getByText("Reading was stopped inside orders.")).toBeVisible();
      await expectAccessible(page, "a table a read was stopped in");
      await shoot("stopped-rows");

      await page.setViewportSize({ width: 390, height: 844 });
      await expectAccessible(page, "a table a read was stopped in, on a phone");
      await shoot("stopped-rows-phone");
      await page.getByRole("link", { name: "This dump" }).click();
      await expect(section(page, "Read")).toBeVisible();
      await expectAccessible(page, "a dump on a phone");
      await shoot("stopped-phone");
      await page.getByRole("button", { name: "Read the rest" }).click();
      await expect(page.getByRole("button", { name: /^Stop/ })).toBeVisible();
      await settled(page);
      await shoot("reading-phone");
      await openDump(page, write(folder, "short.sql", cutShop), "short.sql");
      await expect(
        page.locator(".topbar").getByRole("button", { name: "cut short" }),
      ).toBeVisible();
      await expectAccessible(page, "a dump that is cut short, on a phone");
      await shoot("cut-phone");
      await page.getByRole("button", { name: "Sidebar" }).click();
      await settled(page);
      await shoot("catalog-phone");
    });
  });
}
