import { randomBytes } from "node:crypto";
import { DatabaseSync } from "node:sqlite";

import { expect, type Page, test } from "@playwright/test";

import { databaseURL } from "../playwright.config";
import {
  chooseEngine,
  connect,
  connectOnce,
  downloaded,
  expectAccessible,
  flip,
  indexReport,
  postgres,
  postgresIn,
  searchPalette,
  toastGone,
  typeSql,
  withSchemas,
} from "./helpers";

const planted = `
  CREATE TABLE SRC.orders (id INT PRIMARY KEY, customer_id INT NOT NULL, code TEXT COLLATE "C" NOT NULL);
  INSERT INTO SRC.orders SELECT g, g % 10000, 'k' || g FROM generate_series(1, 50000) g;
  ANALYZE SRC.orders;`;

const missing = (page: Page) => page.getByRole("region", { name: "Missing indexes" });

async function plan(page: Page, statement: string) {
  await missing(page).getByRole("textbox", { name: "A query to plan" }).fill(statement);
  await missing(page).getByRole("button", { name: "Suggest indexes" }).click();
}

async function reportOn(page: Page, database: string) {
  const url = new URL(databaseURL);
  url.pathname = `/${database}`;
  await page.goto("/connect/new");
  await page.getByRole("tab", { name: "URL" }).click();
  await page.getByLabel("Connection URL").fill(url.href);
  await connectOnce(page);
  await indexReport(page);
  await page.getByRole("button", { name: "Run report" }).click();
}

test("suggests an index from a query's plan, runs nothing, and saves it as an untested candidate", async ({
  page,
}) => {
  test.slow();
  await withSchemas(planted, async (schema) => {
    await connect(page);
    await indexReport(page);
    await page.getByRole("button", { name: "Run report" }).click();
    const section = missing(page);
    await expect(section).toContainText("No query has been planned yet.");

    await plan(page, `SELECT * FROM ${schema}.orders WHERE customer_id = 7`);
    const found = section.getByRole("list", { name: "Missing indexes" }).locator(":scope > li");
    await expect(found).toHaveCount(1);
    await expect(found).toContainText("untested candidate");
    await expect(found).toContainText("Seq Scan reads 50,000 rows to find 5");
    await expect(found).toContainText("(customer_id)");
    // Nothing planned the query with the index, and the finding does not look as though something had.
    await expect(found).toContainText("Not tried.");
    await expect(found).not.toContainText("Estimated cost");
    await expect(section.getByRole("status")).toContainText("Planned 1 query");
    await found.getByRole("button", { name: /^Show SQL/ }).click();
    await expect(found).toContainText("Why these columns, in this order");
    await expect(found.getByLabel("To create it")).toContainText("CREATE INDEX");
    // Its one query opens whole where it stands, and is not said again under its reasons.
    await expect(found.getByLabel("The query it is for")).toContainText("WHERE customer_id = 7");
    await expect(found.getByText("customer_id = 7")).toHaveCount(1);
    await expect(found.getByText(/^Its (other )?quer/)).toHaveCount(0);
    await expectAccessible(page, "a suggested index with its reasons open");
    await page.emulateMedia({ colorScheme: "dark" });
    await expectAccessible(page, "a suggested index with its reasons open, in the dark");
    await page.emulateMedia({ colorScheme: null });

    await flip(page, new RegExp(`^orders_customer_id_idx on ${schema}`), "checkbox");
    const bar = page.getByRole("region", { name: "Checked findings" });
    await expect(bar).toContainText("1 create");
    const download = page.waitForEvent("download");
    await bar.getByRole("button", { name: "Save as SQL…" }).click();
    const text = (await downloaded(download)).bytes.toString();
    expect(text).toContain(`-- Untested candidate, from the plan of a query: ${schema}.orders`);
    expect(text).not.toContain("SELECT");
    await toastGone(page, "Nothing was changed");
    expect(await postgres(`SELECT 1 FROM pg_indexes WHERE schemaname = '${schema}'`)).toHaveLength(
      1,
    );

    // The comparison is what to change where no index would serve it, so there is nothing to check.
    await plan(page, `SELECT * FROM ${schema}.orders WHERE code = 'k7' COLLATE "en_US"`);
    await expect(found).toContainText("code on");
    await expect(found.getByRole("checkbox")).toHaveCount(0);
    await expect(bar).toContainText("Nothing checked");

    await plan(page, `SELECT * FROM ${schema}.orders`);
    await expect(section.getByRole("status")).toContainText(
      "Nothing is suggested: the query was passed over",
    );
    await expect(section).toContainText("1 query passed over, and why");
    await expect(section).toContainText("It asks for every row of its table.");
    await expectAccessible(page, "a query passed over");

    // The index is made, and the report read again no longer has what was suggested before it.
    await postgres(text);
    await page.getByRole("button", { name: "Run again" }).click();
    await expect(section).toContainText("No query has been planned yet.");
    await plan(page, `SELECT * FROM ${schema}.orders WHERE customer_id = 7`);
    await expect(section).toContainText("It reads too few rows for an index to help.");

    await page.setViewportSize({ width: 390, height: 844 });
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
    ).toBe(true);
    await expectAccessible(page, "the missing indexes in a narrow window");
  });
});

test("stops a plan that takes long, on the server too, and plans again", async ({ page }) => {
  const slow = `${planted}
    CREATE FUNCTION SRC.slow() RETURNS INT STABLE LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(8); RETURN 7; END $$;`;
  await withSchemas(slow, async (schema) => {
    const planning = () =>
      postgres(
        `SELECT 1 FROM pg_stat_activity WHERE state = 'active' AND query LIKE 'EXPLAIN%${schema}.slow()%'`,
      );
    await connect(page);
    await indexReport(page);
    await page.getByRole("button", { name: "Run report" }).click();
    const section = missing(page);
    await plan(page, `SELECT * FROM ${schema}.orders WHERE customer_id = ${schema}.slow()`);
    await expect(section).toContainText("Planning the query…");
    await expect.poll(planning).toHaveLength(1);
    await section.getByRole("button", { name: "Cancel" }).click();
    await expect(section.getByRole("status")).toContainText("Planning was cancelled.");
    await expect.poll(planning).toHaveLength(0);

    await plan(page, `SELECT * FROM ${schema}.orders WHERE customer_id = 7`);
    await expect(section.getByRole("list", { name: "Missing indexes" })).toContainText(
      "orders_customer_id_idx",
    );

    // A window closed in the middle leaves nothing planning.
    await plan(page, `SELECT * FROM ${schema}.orders WHERE customer_id = ${schema}.slow()`);
    await expect.poll(planning).toHaveLength(1);
    await page.goto("about:blank");
    await expect.poll(planning).toHaveLength(0);
  });
});

test("plans the statement at the cursor of a query tab", async ({ page }, testInfo) => {
  const file = testInfo.outputPath("orders.db");
  const db = new DatabaseSync(file);
  db.exec(`
    CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INT NOT NULL, note TEXT);
    WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 50000)
    INSERT INTO orders SELECT i, i % 10000, 'n' || i FROM n;`);
  db.close();
  await page.goto("/connect/new");
  await chooseEngine(page, "SQLite");
  await page.getByRole("textbox", { name: "Database file" }).fill(file);
  await connectOnce(page);
  await typeSql(page, page, "SELECT 1; SELECT * FROM orders WHERE customer_id = 7;");
  await searchPalette(page, "Suggest indexes");
  await page.keyboard.press("Enter");
  await page.waitForURL(/\/index-report$/);
  const section = missing(page);
  await expect(section.getByRole("list", { name: "Missing indexes" })).toContainText(
    "orders_customer_id_idx",
  );
  await expect(section.getByRole("textbox", { name: "A query to plan" })).toHaveValue(
    "SELECT * FROM orders WHERE customer_id = 7",
  );
  await expectAccessible(page, "a suggestion with no report read");

  // The report adds its own findings beside what was suggested.
  await page.getByRole("button", { name: "Run report" }).click();
  await expect(page.getByRole("heading", { name: "What was read" })).toBeVisible();
  await expect(section.getByRole("list", { name: "Missing indexes" })).toContainText(
    "orders_customer_id_idx",
  );

  // The way back to the tab the statement came from.
  await section.getByRole("button", { name: "Back to Query 1" }).click();
  await expect(page.locator(".cm-content")).toContainText("WHERE customer_id = 7");
});

test("plans the queries the server found slow, one or the slowest together", async ({ page }) => {
  // The extension is a database's own, and another test expects the one they share to have none.
  const name = `e2e_planned_${randomBytes(4).toString("hex")}`;
  await postgres(`CREATE DATABASE ${name}`);
  try {
    const slow = "SELECT count(id) FROM orders WHERE customer_id = ";
    await postgresIn(
      name,
      "CREATE EXTENSION pg_stat_statements",
      "CREATE EXTENSION hypopg",
      planted.replaceAll("SRC.", ""),
      ...Array.from({ length: 30 }, (_, i) => `${slow}${i}`),
    );
    await reportOn(page, name);
    const filter = page.getByRole("searchbox", { name: "Filter the findings" });
    await filter.fill(slow);
    const row = page.getByRole("table", { name: "Slowest queries" }).getByRole("row").nth(1);
    await expect(row).toContainText(`${slow}$1`);
    await row.getByRole("button", { name: "Suggest indexes" }).click();
    const section = missing(page);
    await expect(section.getByRole("heading", { name: "Missing indexes" })).toBeFocused();
    await filter.fill("");
    const found = section.getByRole("list", { name: "Missing indexes" });
    await expect(found).toContainText(/For 1 query.+% of the time of all queries/);
    await expect(found).toContainText(/Estimated cost\s*[\d,.]+ now, [\d,.]+ with the index/);
    await expect(found).toContainText("HypoPG planned the query with the index");
    await expect(section.getByRole("status")).toContainText("Planned 1 query");

    await section.getByRole("button", { name: /^Plan the \d+ slowest queries$/ }).click();
    await expect(section.getByRole("status")).toContainText(/Planned \d+ queries/);
    await expect(found).toContainText("orders_customer_id_idx");
    await expectAccessible(page, "indexes suggested for the slowest queries");

    // However long the report, the window itself has nothing to scroll, so a wheel past the report's end stays put.
    for (const size of [
      { width: 844, height: 390 },
      { width: 390, height: 844 },
    ]) {
      await page.setViewportSize(size);
      expect(
        await page.evaluate(() => document.documentElement.scrollHeight - window.innerHeight),
      ).toBeLessThanOrEqual(0);
    }
  } finally {
    await postgres(`DROP DATABASE ${name} WITH (FORCE)`);
  }
});

test("plans no query of another login's that could run its code, and says whose", async ({
  page,
}) => {
  const name = `e2e_other_${randomBytes(4).toString("hex")}`;
  await postgres(`CREATE DATABASE ${name}`, `CREATE ROLE ${name}`);
  try {
    const query = "SELECT count(id) FROM orders WHERE customer_id = tells()";
    await postgresIn(
      name,
      "CREATE EXTENSION pg_stat_statements",
      planted.replaceAll("SRC.", ""),
      `CREATE FUNCTION tells() RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT 7'; ALTER FUNCTION tells() OWNER TO ${name}; GRANT SELECT ON orders TO ${name}`,
      `SET ROLE ${name}`,
      query,
    );
    await reportOn(page, name);
    await page.getByRole("searchbox", { name: "Filter the findings" }).fill(query);
    const row = page.getByRole("table", { name: "Slowest queries" }).getByRole("row").nth(1);
    await row.getByRole("button", { name: "Suggest indexes" }).click();
    const section = missing(page);
    await expect(section).toContainText(
      "1 query was not planned, since that could run another login's code with your rights.",
    );
    await section.getByRole("button", { name: /passed over, and why$/ }).click();
    await expect(section).toContainText(
      `code of the login ${name} with your rights, by the function public.tells()`,
    );
  } finally {
    await postgres(`DROP DATABASE ${name} WITH (FORCE)`, `DROP ROLE ${name}`);
  }
});
