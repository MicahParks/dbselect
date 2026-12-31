import { existsSync, mkdirSync, readFileSync } from "node:fs";
import { dirname } from "node:path";
import { pathToFileURL } from "node:url";

import { expect, test } from "@playwright/test";

import { connect, expectAccessible, openDialog, withSchemas } from "./helpers";

const SHOP = `
  CREATE TYPE SRC.state AS ENUM ('open', 'paid');
  CREATE TABLE SRC.customers (id int PRIMARY KEY, email text NOT NULL);
  COMMENT ON TABLE SRC.customers IS 'Who buys. <img src=x onerror="document.title=1">';
  CREATE TABLE SRC.orders (id int PRIMARY KEY, customer_id int REFERENCES SRC.customers (id), state SRC.state DEFAULT 'open');
  CREATE TABLE SRC.stock (sku text PRIMARY KEY, warehouse_code text);
  CREATE VIEW SRC.paid AS SELECT id FROM SRC.orders WHERE state = 'paid';`;

test("Document schema… writes a page that reads, links, and searches with the network off, in both schemes", async ({
  page,
  browser,
}, testInfo) => {
  test.slow();
  const html = testInfo.outputPath("shop.html");
  const markdown = testInfo.outputPath("shop.md");
  mkdirSync(dirname(html), { recursive: true });
  await withSchemas(SHOP, async (schema) => {
    await connect(page);
    const { pathname } = new URL(page.url());
    await page.goto(`${pathname.split("/").slice(0, 3).join("/")}/er/${schema}`);
    const open = async () => {
      await page.getByRole("button", { name: "Export", exact: true }).click();
      await page.getByRole("menuitem", { name: "Document schema…" }).click();
      await expect(file).toBeVisible();
    };
    const dialog = openDialog(page, `Document ${schema}`);
    const file = dialog.getByRole("textbox", { name: /^File/ });
    const start = dialog.getByRole("button", { name: "Document", exact: true });
    await open();
    await expect(start).toBeDisabled();
    await expect(dialog.getByText("Choose the file to write.")).toBeVisible();
    await expect(dialog.getByRole("radio", { name: `All of ${schema}` })).toBeFocused();
    await expectAccessible(page, "the Document schema dialog", "wa-dialog.tool-dialog[open]");
    await page.screenshot({ path: testInfo.outputPath("dialog.png") });
    await file.fill(html);
    await start.click();
    await expect(dialog.getByText("documents 3 tables and 1 view")).toBeVisible();
    await expect(dialog.getByText(html)).toBeVisible();
    await expectAccessible(page, "the Document schema dialog, done", "wa-dialog.tool-dialog[open]");
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);

    // A path typed never replaces the file there, and the format changes the path's extension.
    await open();
    await file.fill(html);
    await start.click();
    await expect(dialog.getByRole("alert")).toContainText("the file already exists");
    await dialog.getByRole("button", { name: "Back to the options" }).click();
    await dialog.getByRole("radio", { name: /^Markdown/ }).click();
    await expect(file).toHaveValue(markdown);
    await start.click();
    await expect(dialog.getByText("documents 3 tables and 1 view")).toBeVisible();
    expect(existsSync(`${markdown}.part`)).toBe(false);
    expect(readFileSync(markdown, "utf8")).toContain("erDiagram");

    for (const colorScheme of ["light", "dark"] as const) {
      const context = await browser.newContext({ offline: true, colorScheme });
      const read = await context.newPage();
      const problems: string[] = [];
      read.on("console", (m) => m.type() === "error" && problems.push(m.text()));
      read.on("pageerror", (e) => problems.push(e.message));
      read.on("request", (r) => r.url() !== pathToFileURL(html).href && problems.push(r.url()));
      await read.goto(pathToFileURL(html).href);
      await expect(
        read.getByText('Who buys. <img src=x onerror="document.title=1">'),
      ).toBeVisible();
      await read.screenshot({ path: testInfo.outputPath(`${colorScheme}.png`), fullPage: true });
      await expectAccessible(read, `the page in ${colorScheme}`);

      await read
        .getByRole("region", { name: `ER diagram of ${schema}` })
        .getByRole("link", { name: /^orders/ })
        .click();
      await expect(read).toHaveURL(new RegExp(`#t\\.${schema}\\.orders$`));

      const list = read.getByRole("navigation", { name: "Contents" });
      const orders = list.getByRole("link", { name: "orders", exact: true });
      const stock = list.getByRole("link", { name: "stock", exact: true });
      const search = read.getByRole("searchbox", { name: "Find a table, a column, or a comment" });
      await search.fill("warehouse_code");
      await expect(read.getByRole("status")).toHaveText("1 of 4 match");
      await expect(stock).toBeVisible();
      await expect(orders).toBeHidden();
      await search.press("Enter");
      await expect(read).toHaveURL(new RegExp(`#t\\.${schema}\\.stock$`));
      await search.press("Escape");
      await expect(orders).toBeVisible();
      expect(problems).toEqual([]);
      await context.close();
    }

    const plain = await browser.newContext({ offline: true, javaScriptEnabled: false });
    const read = await plain.newPage();
    await read.goto(pathToFileURL(html).href);
    const stock = read.getByRole("heading", { name: "stock", exact: true });
    await stock.scrollIntoViewIfNeeded();
    await expect(stock).toBeVisible();
    await expect(read.getByRole("searchbox")).toHaveCount(0);
    await plain.close();
  });
});
