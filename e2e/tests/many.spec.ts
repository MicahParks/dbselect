import { randomBytes } from "node:crypto";

import { expect, type Page, test } from "@playwright/test";

import { savedConnectionName, savedReadOnlyName } from "../playwright.config";
import {
  connect,
  downloaded,
  expectAccessible,
  flip,
  openDialog,
  postgres,
  postgresIn,
  searchPalette,
  toast,
  typeSql,
} from "./helpers";

// The databases are this file's own, however many runs share the server.
const prefix = `e2e_many_${randomBytes(3).toString("hex")}_`;
const all = ["a", "b", "c", "d", "e"].map((name) => prefix + name);
const [plain, , other, lacking] = all as [string, string, string, string];

test.beforeAll(async () => {
  for (const [i, name] of all.entries()) {
    await postgres(`CREATE DATABASE ${name}`);
    if (name !== lacking) {
      const column = name === other ? "region" : "plan";
      await postgresIn(
        name,
        `CREATE TABLE accounts (id int, ${column} text)`,
        `INSERT INTO accounts SELECT i, 'p${i}' FROM generate_series(1, 3) i`,
      );
    }
  }
});

test.afterAll(async () => {
  for (const name of all) {
    await postgres(`DROP DATABASE IF EXISTS ${name} WITH (FORCE)`);
  }
});

const toolbar = (page: Page) => page.getByRole("toolbar", { name: "Query" });
const result = (page: Page) => page.getByRole("toolbar", { name: "Result" });
const list = (page: Page) => page.getByRole("listbox", { name: "Databases" });
const answer = (page: Page, name: string) => list(page).getByRole("option", { name });
const picker = (page: Page) => openDialog(page, "Run on");

/** pick sets this file's databases as what Run runs on, and leaves out the tab's own. */
async function pick(page: Page) {
  await toolbar(page).getByRole("button", { name: "More" }).click();
  await page.getByRole("menuitem", { name: "Run on many databases…" }).click();
  await picker(page).getByRole("button", { name: "Check none" }).click();
  await picker(page)
    .getByRole("tab", { name: /^Databases of / })
    .click();
  await picker(page).getByRole("searchbox", { name: "Filter the databases" }).fill(prefix);
  await expect(picker(page).getByRole("checkbox")).toHaveCount(all.length);
  await picker(page).getByRole("button", { name: "Check all" }).click();
  await expect(picker(page).getByRole("status")).toContainText("5 of");
  await picker(page).getByRole("button", { name: "Use 5 databases" }).click();
  await expect(picker(page)).toHaveCount(0);
  await expect(toolbar(page).getByRole("button", { name: "Runs on 5 databases" })).toBeVisible();
}

async function run(page: Page, sql: string) {
  await typeSql(page, page, sql);
  await page.keyboard.press("ControlOrMeta+Enter");
}

/** held is how many connections the app has open on this file's databases. */
async function held(): Promise<number> {
  const rows = await postgres(
    `SELECT count(*)::int AS n FROM pg_stat_activity WHERE datname LIKE '${prefix}%' AND application_name LIKE 'dbselect/%'`,
  );
  return rows[0]!.n as number;
}

test("runs one statement on five databases, names the failed, runs them again, and exports", async ({
  page,
}) => {
  await connect(page);
  await pick(page);
  await run(page, "SELECT * FROM accounts ORDER BY id");
  await expect(result(page)).toContainText("4 of 5 databases");
  await expect(result(page)).toContainText("12 rows");
  await expect(answer(page, lacking)).toContainText('relation "accounts" does not exist');
  await expect(answer(page, plain)).toContainText("3 rows");
  await expect(answer(page, other)).toContainText("no plan");
  await expect(page.getByRole("columnheader", { name: /plan · not in 1/ })).toBeVisible();
  await expect(page.getByRole("columnheader", { name: /region · not in 3/ })).toBeVisible();
  await expect(page.getByRole("gridcell", { name: "no column" }).first()).toBeVisible();
  await expect(page.getByRole("gridcell", { name: "NULL" })).toHaveCount(0);
  await expect(toolbar(page)).toContainText("failed after");
  expect(await held()).toBe(0);

  const save = async (item: string) => {
    const file = downloaded(page.waitForEvent("download"));
    await result(page).getByRole("button", { name: "Export" }).click();
    await page.getByRole("menuitem", { name: item }).click();
    return file;
  };
  const csv = await save("Download CSV");
  expect(csv.name).toBe("statement-1-4-of-5.csv");
  const lines = csv.bytes.toString().trim().split("\r\n");
  expect(lines[0]).toBe("Database,id,plan,region");
  expect(lines).toHaveLength(13);
  expect(lines[1]).toBe(`${plain},1,p0,`);
  await expect(toast(page, `${lacking} is not in the file`)).toContainText("4 of 5 databases");
  const json = JSON.parse((await save("Download JSON")).bytes.toString()) as object[];
  expect(json[0]).toEqual({ Database: plain, id: "1", plan: "p0" });
  expect(json[6]).toEqual({ Database: other, id: "1", region: "p2" });

  await postgresIn(lacking, "CREATE TABLE accounts (id int, plan text)");
  // What ran runs again, not what the editor holds by now.
  await typeSql(page, page, "SELECT 'another query'");
  await result(page).getByRole("button", { name: "Run the failed again" }).click();
  await expect(result(page)).toContainText("5 of 5 databases");
  await expect(result(page)).toContainText("12 rows");
  await expect(answer(page, lacking)).toContainText("0 rows");
  await expect(result(page).getByRole("button", { name: "Run the failed again" })).toHaveCount(0);
  await postgresIn(lacking, "DROP TABLE accounts");

  await answer(page, other).click();
  await expect(result(page)).toContainText(`only ${other}`);
  await expect(result(page)).toContainText("3 rows");
  await page.keyboard.press("Escape");
  await expect(result(page)).toContainText("12 rows");
});

test("nothing that may write is sent to a database", async ({ page }) => {
  await connect(page);
  await pick(page);
  await run(page, "DELETE FROM accounts");
  const refusal = page.getByRole("alert").filter({ hasText: "Nothing ran" });
  await expect(refusal).toContainText("Nothing ran: this statement may write");
  await expect(list(page)).toHaveCount(0);
  await typeSql(page, page, "SELECT 1; SELECT 2");
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(refusal).toContainText("a run on many databases takes one statement");
  await expect(toolbar(page).getByRole("button", { name: "Run all" })).toBeDisabled();

  await run(page, "SELECT count(*) AS left_there FROM accounts");
  await expect(result(page)).toContainText("4 of 5 databases");
  await expect(refusal).toHaveCount(0);
  await expect(page.getByRole("gridcell", { name: "3", exact: true })).toHaveCount(4);
  await answer(page, lacking).click();
  await expect(page.getByRole("alert")).toContainText(`${lacking} failed`);
});

test("a parameter is asked for once, and a cancel and a closed tab leave no connection", async ({
  page,
}) => {
  await connect(page);
  await pick(page);
  await run(page, "SELECT id FROM accounts WHERE id = :id");
  const id = page.getByRole("textbox", { name: "Value of :id", exact: true });
  await expect(id).toBeFocused();
  await id.fill("2");
  await id.press("Enter");
  await expect(result(page)).toContainText("4 of 5 databases");
  await expect(page.getByRole("gridcell", { name: "2", exact: true })).toHaveCount(4);

  await run(page, "SELECT id, pg_sleep(600) FROM accounts");
  await expect.poll(held).toBeGreaterThan(0);
  await expect(toolbar(page)).toContainText("Running on 5 databases");
  await toolbar(page).getByRole("button", { name: "Cancel" }).click();
  await expect(toolbar(page)).toContainText("cancelled after");
  expect(await held()).toBe(0);
  await expect(result(page)).toContainText("0 of 5 databases");
  await expect(page.getByText("No database answered")).toBeVisible();

  await run(page, "SELECT pg_sleep(600)");
  await expect.poll(held).toBe(4);
  await page.getByRole("button", { name: /^Close Query/ }).click();
  await expect.poll(held).toBe(0);
});

test("picks saved connections, and goes back to the tab's own database", async ({ page }) => {
  await connect(page);
  await expect(toolbar(page)).toBeVisible();
  await searchPalette(page, "Run on many");
  await page.getByRole("option", { name: "Run on many databases…" }).click();
  await expect(picker(page).getByRole("searchbox")).toBeFocused();
  await expect(picker(page).getByRole("button", { name: /^Use / })).toBeDisabled();
  await flip(page, new RegExp(`^${savedConnectionName}`), "checkbox");
  await flip(page, new RegExp(`^${savedReadOnlyName} ?read-only`), "checkbox");
  await picker(page).getByRole("button", { name: "Use 3 databases" }).click();
  await run(page, "SELECT current_setting('default_transaction_read_only') AS held");
  await expect(result(page)).toContainText("3 of 3 databases");
  await expect(answer(page, savedReadOnlyName)).toContainText("1 row");

  await toolbar(page).getByRole("button", { name: "Runs on 3 databases" }).click();
  await picker(page).getByRole("button", { name: "Run on this database only" }).click();
  await expect(toolbar(page).getByRole("button", { name: /^Runs on/ })).toHaveCount(0);
  await page.locator(".cm-content").click();
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(list(page)).toHaveCount(0);
  await expect(result(page)).toContainText("1 row");
});

for (const colorScheme of ["light", "dark"] as const) {
  test(`can be read by everyone in the ${colorScheme} scheme, wide and narrow`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme });
    await connect(page, { color: "Orange" });
    await toolbar(page).getByRole("button", { name: "More" }).click();
    await page.getByRole("menuitem", { name: "Run on many databases…" }).click();
    await expectAccessible(page, "the databases to run on");
    await page.keyboard.press("Escape");
    await pick(page);
    await run(page, "SELECT * FROM accounts ORDER BY id");
    await expect(result(page)).toContainText("4 of 5 databases");
    await expectAccessible(page, "a run on many databases");
    await answer(page, lacking).click();
    await expect(page.getByRole("alert")).toBeVisible();
    await expectAccessible(page, "a database that failed");

    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.getByRole("tab", { name: "Databases 4 of 5" })).toBeVisible();
    await expectAccessible(page, "a database that failed, on a phone");
    await page.getByRole("tab", { name: "Databases 4 of 5" }).click();
    await expectAccessible(page, "the databases of a run, on a phone");
  });
}
