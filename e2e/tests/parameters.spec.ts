import { readFileSync } from "node:fs";

import { expect, test, type Page } from "@playwright/test";

import { connect, expectAccessible, openDialog, runQuery, searchPalette, typeSql } from "./helpers";

test.beforeEach(async ({ page }) => {
  await connect(page);
});

const strip = (page: Page) => page.getByRole("group", { name: "Parameters" });
const value = (page: Page, name: string) =>
  strip(page).getByRole("textbox", { name: `Value of :${name}`, exact: true });
const result = (page: Page) => page.getByRole("toolbar", { name: "Result" });

/** send picks how a parameter's value is sent, or that it has none, from its menu. */
async function send(page: Page, name: string, item: string | RegExp) {
  const menu = strip(page)
    .locator("wa-dropdown")
    .filter({ has: page.getByRole("button", { name: new RegExp(`^Type of :${name},`) }) });
  await menu.getByRole("button").click();
  await menu.getByRole("menuitemcheckbox", { name: item }).click();
}

test("runs a query twice with one value changed, from the keyboard", async ({ page }) => {
  await typeSql(
    page,
    page,
    "SELECT id, name, ':kept'::text AS k FROM e2e.customers WHERE name = :who AND id < :below",
  );
  await expect(strip(page).getByRole("textbox")).toHaveCount(2);

  await value(page, "who").fill("customer_007");
  await value(page, "below").fill("100");
  await value(page, "below").press("Enter");
  await expect(page.getByRole("gridcell", { name: "customer_007" })).toBeVisible();
  await expect(result(page)).toContainText(":who customer_007");
  await expect(result(page)).toContainText(":below 100");

  // The focus stays, with the value selected: the next is typed over it.
  await value(page, "who").focus();
  await value(page, "who").press("Enter");
  await expect(value(page, "who")).toBeFocused();
  await page.keyboard.type("customer_008");
  await expect(result(page)).toContainText(":who customer_007");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("gridcell", { name: "customer_008" })).toBeVisible();
  await expect(page.getByRole("gridcell", { name: "customer_007" })).toHaveCount(0);
  await expect(result(page)).toContainText(":who customer_008");

  await page.keyboard.press("Escape");
  await expect(page.getByRole("textbox", { name: "SQL editor" })).toBeFocused();
});

test("a value is data, whatever it holds, and stays out of what the browser stores", async ({
  page,
}) => {
  const hostile = "it's'; DROP TABLE e2e.customers; --";
  await typeSql(page, page, "SELECT :v AS v, :n::date IS NULL AS missing");
  await value(page, "v").fill(hostile);
  await send(page, "n", "NULL");
  await value(page, "v").press("Enter");
  await expect(page.getByRole("gridcell", { name: hostile, exact: true })).toBeVisible();
  await expect(page.getByRole("gridcell", { name: "true", exact: true })).toBeVisible();

  // The tab's text is stored a moment after it changes, and its values never are: they go with the page.
  await expect
    .poll(() => page.evaluate(() => JSON.stringify({ ...localStorage })))
    .toContain("AS missing");
  expect(
    await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage })),
  ).not.toContain("DROP TABLE");
  await page.reload();
  await expect(strip(page).getByRole("textbox")).toHaveCount(2);
  await expect(value(page, "v")).toHaveValue("");
});

test("nothing runs for a value that is missing or cannot be read, and the fields say which", async ({
  page,
}) => {
  await runQuery(page, "SELECT 41 + 1 AS answer");
  await expect(strip(page)).toHaveCount(0);
  await runQuery(page, "SELECT :a::int + :b::int AS total; SELECT :c AS later");
  await expect(strip(page).getByRole("status")).toContainText(
    "Nothing ran. 3 parameters have no value: :a, :b, :c.",
  );
  await expect(strip(page)).toContainText("3 to fill");
  await expect(value(page, "a")).toBeFocused();
  await expect(page.getByRole("gridcell", { name: "42" })).toBeVisible();
  await expectAccessible(page, "a query that waits for its parameters");
  await page.emulateMedia({ colorScheme: "dark" });
  await expectAccessible(page, "a query that waits for its parameters, dark");

  await value(page, "a").fill("2");
  await value(page, "b").fill("ten");
  await send(page, "b", "Number");
  await expect(strip(page).getByRole("status")).toContainText(
    "Nothing ran. :c has no value: type one, or choose NULL or Empty text from its menu.",
  );
  await send(page, "c", "Empty text");
  await expect(strip(page).getByRole("status")).toBeEmpty();

  await value(page, "a").press("ControlOrMeta+Shift+Enter");
  await expect(strip(page).getByRole("status")).toContainText(
    ":b is Number, and ten is not a number.",
  );
  await expect(value(page, "b")).toBeFocused();
  await value(page, "b").fill("10");
  await value(page, "b").press("Enter");
  await expect(page.getByText("2 statements in")).toBeVisible();
  await expect(page.getByRole("gridcell", { name: "12", exact: true })).toBeVisible();
});

test("says where a parameter cannot go, and sends the text as written when told to", async ({
  page,
}) => {
  await typeSql(page, page, "SELECT * FROM :relation WHERE id IN (:ids)");
  await expect(strip(page)).toContainText(":relation stands where a name goes.");
  await value(page, "relation").fill("customers");
  await expect(strip(page)).not.toContainText("is sent as one value");
  await value(page, "ids").fill("1,2,3");
  await expect(strip(page)).toContainText(":ids is sent as one value");
  await expectAccessible(page, "parameters where none can go");
  await page.emulateMedia({ colorScheme: "dark" });
  await expectAccessible(page, "parameters where none can go, dark");
  await value(page, "ids").press("Enter");
  const failure = page.locator(".results").getByRole("alert");
  await expect(failure).toContainText("42601");
  await expect(failure).toContainText("$1 is :relation, $2 is :ids");

  await searchPalette(page, "Ask for :name values");
  await page.getByRole("option", { name: /turn off/ }).click();
  await expect(strip(page)).toHaveCount(0);
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(failure).toContainText('syntax error at or near ":"');
});

test("shows the values a write is sent before it runs, and exports every row with them", async ({
  page,
}) => {
  await connect(page, { confirmWrites: true });
  await typeSql(page, page, "DELETE FROM e2e.scratch WHERE id = :id AND :id::text = :never");
  await value(page, "id").fill("7");
  await value(page, "never").fill("x");
  await value(page, "never").press("Enter");
  const ask = openDialog(page, "Run 1 statement that may write");
  await expect(ask.getByRole("listitem")).toContainText("with :id = 7, :never = x");
  await ask.getByRole("button", { name: "Run it" }).click();
  await expect(page.getByText("0 rows affected")).toBeVisible();

  await typeSql(page, page, "SELECT name FROM e2e.customers WHERE name = :who");
  await value(page, "who").fill("customer_003");
  const path = test.info().outputPath("rows.csv");
  await searchPalette(page, "Export all rows");
  await page.getByRole("option", { name: /Export all rows to file/ }).click();
  const dialog = openDialog(page, "Export all rows to file");
  await dialog.getByRole("textbox", { name: /^File/ }).fill(path);
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  await expect(dialog).toContainText("Exported 1 row");
  expect(readFileSync(path, "utf8").replaceAll("\r", "").trim()).toBe("name\ncustomer_003");
});
