import { readFileSync } from "node:fs";

import { expect, test, type Page } from "@playwright/test";

import {
  connect,
  connectionMenu,
  connectionSwitch,
  expectAccessible,
  openDialog,
  openTable,
  pick,
  postgres,
  toast,
  withSchemas,
} from "./helpers";

const shop = `
  CREATE TABLE SRC.customers (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email text NOT NULL UNIQUE,
    full_name text NOT NULL,
    city text
  );
  CREATE TABLE SRC.orders (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    customer_id integer NOT NULL REFERENCES SRC.customers (id),
    status text NOT NULL CHECK (status IN ('open', 'paid', 'sent')),
    note varchar(40) NOT NULL
  );
  INSERT INTO SRC.customers (email, full_name) VALUES ('kept@example.com', 'Kept Row');`;

/** plan opens a schema's test data through a table of it, and checks every table: the menu's own schema is public. */
async function plan(page: Page, schema: string, table: string) {
  await openTable(page, schema, table);
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: "Generate test data…" }).click();
  await page.waitForURL(new RegExp(`/test-data/${schema}$`));
  await expect(page.getByRole("group", { name: `Plan of ${table}` })).toBeVisible();
}

const bar = (page: Page) => page.getByRole("region", { name: "What is filled" });
const tables = (page: Page) => page.getByRole("list", { name: "Tables to fill" });
const rows = (page: Page, table: string) =>
  page.getByRole("spinbutton", { name: `Rows to add to ${table}` });
const count = async (table: string) =>
  Number((await postgres(`SELECT count(*)::int AS n FROM ${table}`))[0]!.n);

test("a schema is planned, a generator changed, and its rows added once the name is typed", async ({
  page,
}, testInfo) => {
  await withSchemas(shop, async (schema) => {
    await connect(page);
    await plan(page, schema, "customers");

    // The table it was opened from is checked alone.
    await expect(bar(page)).toContainText("1 table, 100 rows");
    await expect(tables(page).getByRole("checkbox", { name: "Fill orders" })).not.toBeChecked();
    await page.getByRole("button", { name: "Check all", exact: true }).click();
    await expect(bar(page)).toContainText("2 tables, 200 rows");
    await rows(page, "customers").fill("20");
    await expect(bar(page)).toContainText("2 tables, 120 rows");

    // Each order's rows are counted by the customer they are of.
    await page.getByRole("button", { name: "Show columns of orders" }).click();
    const orders = page.getByRole("group", { name: "Plan of orders" });
    await expect(orders.getByRole("list", { name: "Samples of status" })).toBeVisible();
    await pick(page, "Rows are counted in orders", "For each row of customers");
    await orders.getByRole("spinbutton", { name: /^From/ }).fill("2");
    await orders.getByRole("spinbutton", { name: /^to/ }).fill("2");
    // The customer already there has orders too.
    await expect(tables(page)).toContainText("about 42 rows, 2 a customers row");

    const generator = page.getByRole("combobox", { name: "Generator for note" });
    await generator.click();
    await page.getByRole("option", { name: "Fixed value" }).click();
    await page
      .getByRole("group", { name: "Settings of note" })
      .getByRole("textbox", { name: "Value" })
      .fill("made up");
    const samples = orders.getByRole("list", { name: "Samples of note" }).getByRole("listitem");
    await expect(samples).toHaveText(["made up", "made up", "made up"]);
    await expect(orders.getByRole("button", { name: /^Back to .* for note$/ })).toBeVisible();

    // The plan is its tab's, which a reload finds again.
    await page.reload();
    await expect(tables(page)).toContainText("1 yours");
    await expect(rows(page, "customers")).toHaveValue("20");

    // The same rows go to a file, and none to the database.
    const file = testInfo.outputPath("seed.sql");
    await bar(page).getByRole("button", { name: "Save as SQL…" }).click();
    const save = openDialog(page, "Save the test data as SQL");
    await save.getByRole("textbox", { name: "File" }).fill(file);
    await save.getByRole("button", { name: "Save as SQL" }).click();
    await expect(toast(page, "Saved 62 rows to seed.sql. Nothing was filled.")).toBeVisible();
    const sql = readFileSync(file, "utf8");
    expect(sql).toContain("INSERT INTO");
    expect(sql).toContain("made up");
    expect(await count(`${schema}.orders`)).toBe(0);

    // A table that holds rows has the name typed, exactly, and Enter there does not fill.
    await bar(page).getByRole("button", { name: "Fill 2 tables…" }).click();
    const ask = openDialog(page, "Fill 2 tables in dbselect @ localhost");
    await expect(ask.getByRole("table", { name: "Rows to add" })).toContainText("holds rows");
    const go = ask.getByRole("button", { name: "Fill 2 tables" });
    await expect(go).toBeDisabled();
    const name = ask.getByRole("textbox", { name: /^Type dbselect, the database's name/ });
    await expect(name).toBeFocused();
    await name.fill("DBselect");
    await expect(go).toBeDisabled();
    await name.fill("dbselect");
    await name.press("Enter");
    await expect(go).toBeEnabled();
    expect(await count(`${schema}.orders`)).toBe(0);
    await go.click();

    await expect(page.getByRole("heading", { name: "Filled 2 tables" })).toBeFocused();
    const filled = page.getByRole("table", { name: "What was filled" });
    await expect(filled.getByRole("row", { name: /customers/ })).toHaveText(/1\s*20\s*21/);
    expect(
      await postgres(
        `SELECT count(*)::int AS orders, count(DISTINCT customer_id)::int AS customers, min(note) AS note
         FROM ${schema}.orders`,
      ),
    ).toEqual([{ orders: 42, customers: 21, note: "made up" }]);
    expect(
      await postgres(`SELECT full_name FROM ${schema}.customers WHERE email = 'kept@example.com'`),
    ).toEqual([{ full_name: "Kept Row" }]);

    // A plan changed by hand is not lost to a click.
    const close = page.getByRole("button", { name: `Close Test data · ${schema}` });
    await close.click();
    const closing = openDialog(page, "Close this plan?");
    await expect(closing).toContainText("Its 1 changed column");
    await closing.getByRole("button", { name: "Keep it open" }).click();
    await expect(closing).toHaveCount(0);
    await filled.getByRole("link", { name: "orders" }).click();
    await page.waitForURL(new RegExp(`/t/${schema}/orders`));
  });
});

test("a fill that is cancelled keeps no row, and its tab is not closed under it unasked", async ({
  page,
}) => {
  // Each row waits, so the fill is still going when it is cancelled.
  const slow = `
    CREATE TABLE SRC.slow (id integer PRIMARY KEY, label text NOT NULL);
    CREATE FUNCTION SRC.wait() RETURNS trigger LANGUAGE plpgsql AS
      $$ BEGIN PERFORM pg_sleep(0.004); RETURN NEW; END $$;
    CREATE TRIGGER hold BEFORE INSERT ON SRC.slow FOR EACH ROW EXECUTE FUNCTION SRC.wait();`;
  await withSchemas(slow, async (schema) => {
    await connect(page);
    await plan(page, schema, "slow");
    await expect(page.getByRole("list", { name: "What a fill of slow meets" })).toContainText(
      "hold fires for every row added",
    );
    await rows(page, "slow").fill("50000");
    await bar(page).getByRole("button", { name: "Fill 1 table…" }).click();
    const ask = openDialog(page, "Fill 1 table in dbselect @ localhost");
    await expect(ask).toContainText("1 trigger fires for every row.");
    // It is empty, so no name is typed, and the keyboard starts on Cancel.
    await expect(ask.getByRole("button", { name: "Cancel" })).toBeFocused();
    await ask.getByRole("button", { name: "Fill 1 empty table" }).click();
    await expect(page.getByRole("heading", { name: "Filling dbselect @ localhost" })).toBeFocused();
    await expect(page.getByRole("list", { name: "Filling tables" })).toContainText("filling");

    await page.getByRole("button", { name: `Close Test data · ${schema}` }).click();
    const stop = openDialog(page, "Stop the fill?");
    await stop.getByRole("button", { name: "Keep filling" }).click();
    await expect(stop).toHaveCount(0);
    await page.getByRole("button", { name: "Cancel the fill" }).click();
    await expect(page.getByText("The fill was cancelled. Nothing was kept")).toBeVisible();
    expect(await count(`${schema}.slow`)).toBe(0);
    await page.getByRole("button", { name: "Back to the plan" }).click();
    await expect(rows(page, "slow")).toHaveValue("50000");
  });
});

test("a fill whose end was lost has its rows counted, where the planner's estimate is older", async ({
  page,
}) => {
  const old = `
    CREATE TABLE SRC.towns (id integer PRIMARY KEY, name text NOT NULL) WITH (autovacuum_enabled = false);
    INSERT INTO SRC.towns SELECT n, 'town ' || n FROM generate_series(1, 7) n;
    ANALYZE SRC.towns;`;
  await withSchemas(old, async (schema) => {
    // With its counters gone, the estimate is the ANALYZE's until the fill, and only what was added after it.
    await postgres(`SELECT pg_stat_reset_single_table_counters('${schema}.towns'::regclass)`);
    await connect(page);
    await plan(page, schema, "towns");
    // The rows are committed, and the message that says so never arrives.
    await page.route("**/FillTestData", async (route) => {
      const response = await route.fetch();
      const body = await response.body();
      const kept: Buffer[] = [];
      for (let at = 0; at < body.length;) {
        const end = at + 5 + body.readUInt32BE(at + 1);
        const message = body.subarray(at, end);
        if (!message.includes('"done"')) {
          kept.push(message);
        }
        at = end;
      }
      await route.fulfill({ response, body: Buffer.concat(kept) });
    });
    await rows(page, "towns").fill("5");
    await bar(page).getByRole("button", { name: "Fill 1 table…" }).click();
    const ask = openDialog(page, "Fill 1 table in dbselect @ localhost");
    await ask.getByRole("textbox", { name: /^Type dbselect/ }).fill("dbselect");
    await ask.getByRole("button", { name: "Fill 1 table" }).click();
    await expect(page.getByText("cannot say how the fill ended")).toBeVisible();
    await page.getByRole("button", { name: "Count the rows" }).click();
    await expect(
      page
        .getByRole("table", { name: "The rows there before and now" })
        .getByRole("row", { name: /towns/ }),
    ).toHaveText(/^towns\s*7\s*12$/);
  });
});

test("what cannot be filled says why and the way on, and a refused row leaves every table as it was", async ({
  page,
}) => {
  const odd = `
    CREATE TABLE SRC.codes (code char(1) PRIMARY KEY, name text NOT NULL);
    CREATE FUNCTION SRC.never(n integer) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS
      $$ BEGIN RETURN n IS NULL; END $$;
    CREATE TABLE SRC.strict (id integer PRIMARY KEY, amount integer NOT NULL CHECK (SRC.never(amount)));`;
  await withSchemas(odd, async (schema) => {
    await connect(page);
    await plan(page, schema, "codes");
    const fill = bar(page).getByRole("button", { name: /^Fill/ });
    await rows(page, "codes").fill("5000");
    await expect(bar(page)).toContainText("can't be filled");
    await expect(fill).toBeDisabled();
    await bar(page).getByRole("button", { name: "1 can't be filled" }).click();
    await tables(page)
      .getByRole("button", { name: /^Fill \d+ rows$/ })
      .first()
      .click();
    await expect(fill).toBeEnabled();

    await tables(page).getByRole("checkbox", { name: "Fill strict" }).press("Space");
    // More rows than are tried first.
    await rows(page, "strict").fill("200");
    await expect(bar(page)).toContainText("1 check not read");
    await bar(page).getByRole("button", { name: "Fill 2 tables…" }).click();
    await openDialog(page, "Fill 2 tables in dbselect @ localhost")
      .getByRole("button", { name: "Fill 2 empty tables" })
      .click();
    await expect(page.getByRole("heading", { name: "The trial fill was refused" })).toBeFocused();
    const refused = page.getByRole("alert");
    await expect(refused).toContainText("strict refused one of the 100 rows tried.");
    await expect(refused).toContainText("violates check constraint");
    await expect(refused).toContainText("Nothing was written");
    expect(await count(`${schema}.codes`)).toBe(0);
    await refused.getByRole("button", { name: "Back to the plan" }).click();
    await expect(tables(page)).toBeVisible();
  });
});

test("a read-only session is filled from nowhere, and says why", async ({ page }) => {
  await connect(page, { readOnly: true });
  await connectionSwitch(page).click();
  const item = page.getByRole("menuitem", { name: /^Generate test data…/ });
  await expect(item).toBeDisabled();
  await expect(item).toContainText("This session is read-only, so nothing is filled from it.");
});

test("a plan of test data on a phone wraps, and never scrolls sideways", async ({ page }) => {
  await withSchemas(shop, async (schema) => {
    await connect(page);
    await plan(page, schema, "orders");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByRole("button", { name: "Settings of status" }).click();
    await expect(page.getByRole("group", { name: "Settings of status" })).toBeVisible();
    const wide = () =>
      page.evaluate(() =>
        Math.max(
          document.documentElement.scrollWidth,
          ...[...document.querySelectorAll(".gen-pane, .gen-pane .pane-scroll")].map(
            (el) => el.scrollWidth,
          ),
        ),
      );
    expect(await wide()).toBeLessThanOrEqual(390);
    await expectAccessible(page, "a plan of test data on a phone");
    await expect(bar(page).getByRole("button", { name: "Fill 1 table…" })).toBeEnabled();
    await bar(page).getByRole("button", { name: "Fill 1 table…" }).click();
    await expect(
      openDialog(page, "Fill 1 table in dbselect @ localhost").getByRole("button", {
        name: "Fill 1 empty table",
      }),
    ).toBeInViewport();
    expect(await wide()).toBeLessThanOrEqual(390);
  });
});

test("the connection's menu plans the whole schema it opens on", async ({ page }) => {
  await connect(page);
  await connectionMenu(page, "Generate test data…");
  await page.waitForURL(/\/test-data\//);
  await expect(page.getByRole("heading", { name: /^Test data for / })).toBeVisible();
});
