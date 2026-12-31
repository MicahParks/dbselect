import { expect, type Locator, type Page, test } from "@playwright/test";

import {
  connect,
  downloaded,
  expectAccessible,
  exportChart,
  openTable,
  pngOf,
  searchPalette,
  structureMenu,
} from "./helpers";
import { withShop } from "./shop";

/** graphOf opens a table's or a view's graph from the head of its Used by list. */
async function graphOf(page: Page, schema: string, name: string, kind = "table"): Promise<Locator> {
  await openTable(page, schema, name);
  await page.getByRole("tab", { name: "Structure" }).click();
  await page
    .getByRole("group", { name: "Sections" })
    .getByRole("button", { name: "Used by", exact: true })
    .click();
  await page.getByRole("button", { name: `Graph of what uses ${name}, and what it uses` }).click();
  await page.waitForURL(new RegExp(`/uses/\\d+/${schema}/${name}$`));
  return page.getByRole("group", { name: `What uses ${kind} ${schema}.${name}, and what it uses` });
}

/** box is a thing drawn, by its kind and its whole name, and title the button its name is. */
const box = (graph: Locator, name: string) => graph.locator(`.dg-node[data-name="${name}"]`);
const title = (graph: Locator, name: string) => box(graph, name).getByRole("button");

const many = `
  DO $$ BEGIN FOR i IN 1..30 LOOP
    EXECUTE format('CREATE VIEW S.slice_%s AS SELECT id FROM S.orders WHERE id %% 30 = %s', i, i);
  END LOOP; END $$;`;

test("draws what uses a table and what it uses, and reads further a box at a time", async ({
  page,
}) => {
  await withShop("", async (schema) => {
    await connect(page);
    const graph = await graphOf(page, schema, "orders");
    await expect(title(graph, `table ${schema}.orders`)).toHaveAccessibleName(
      new RegExp(
        `^orders, table in ${schema}, which this graph is of\\. On it: 1 key, 1 check, 1 index\\.`,
      ),
    );
    // A key of another table is the line to that table, and says so in words; so does a use that was only read.
    await expect(box(graph, `table ${schema}.invoices`)).toBeVisible();
    await expect(graph.locator(".dg-part .dg-edge-label")).toHaveText("foreign key");
    await expect(box(graph, `function ${schema}.report_memos()`)).toBeVisible();
    await expect(graph.locator(".dg-named .dg-edge-label")).toHaveText("named");
    await expect(page.getByRole("list", { name: "Legend" })).toContainText(
      "named in a source, which can be wrong",
    );
    await expect(
      page
        .locator(".dg-foot")
        .getByText("Not seen: SQL a routine builds as it runs, other databases"),
    ).toBeVisible();

    // A view over the table's view is drawn only once that view's side is read, and goes when it is hidden.
    const report = box(graph, `view ${schema}.monthly_report`);
    await expect(report).toHaveCount(0);
    await graph.getByRole("button", { name: `Read what uses view ${schema}.order_totals` }).click();
    await expect(report).toBeVisible();
    // A side that finds nothing says that none was found, never that nothing uses it.
    await graph
      .getByRole("button", { name: `Read what uses view ${schema}.monthly_report` })
      .click();
    await expect(page.getByRole("status").filter({ hasText: "none found" })).toHaveText(
      `Read what uses view ${schema}.monthly_report: none found`,
    );
    await expectAccessible(page, "The dependency graph");
    await graph
      .getByRole("button", { name: `Hide what uses view ${schema}.order_totals: 1 found` })
      .click();
    await expect(report).toHaveCount(0);
  });
});

test("goes from box to box by the keyboard, and lists the box selected as text", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await withShop("", async (schema) => {
    await connect(page);
    const graph = await graphOf(page, schema, "orders");
    const totals = title(graph, `view ${schema}.order_totals`);
    await totals.focus();
    await page.keyboard.press("Shift+ArrowLeft");
    const report = title(graph, `view ${schema}.monthly_report`);
    await expect(report).toBeVisible();
    await expect(totals).toBeFocused();
    await page.keyboard.press("ArrowLeft");
    await expect(report).toBeFocused();
    await page.keyboard.press("Enter");
    const lists = page.getByRole("complementary", { name: "Lists" });
    await expect(lists.getByRole("heading", { name: `${schema}.monthly_report` })).toBeVisible();
    await expect(
      lists
        .getByRole("region", { name: `Uses: view ${schema}.monthly_report` })
        .getByRole("treeitem", { name: new RegExp(`^view ${schema}\\.order_totals .*recorded`) }),
    ).toBeVisible();
    await page.keyboard.press("Home");
    await expect(title(graph, `table ${schema}.orders`)).toBeFocused();

    // A picture holds what is drawn and its lines' words, with nothing left for a stylesheet to say or to press.
    const svg = page.waitForEvent("download");
    await exportChart(page, "Download SVG", "Light");
    const file = await downloaded(svg);
    expect(file.name).toBe("orders-dependencies.svg");
    const text = file.bytes.toString("utf8");
    expect(text).not.toMatch(/class=|var\(|oklch|context-stroke|role="button"/);
    for (const word of [
      "monthly_report",
      "order_totals",
      "foreign key",
      "named",
      "1 key, 1 check, 1 index",
    ]) {
      expect(text, word).toContain(`>${word}<`);
    }
    const png = page.waitForEvent("download");
    await exportChart(page, "Download PNG", "Dark");
    const picture = await downloaded(png);
    expect(picture.name).toBe("orders-dependencies.png");
    expect(pngOf(picture.bytes).width).toBeGreaterThan(600);

    // The palette holds the graph's own commands while it is shown.
    await searchPalette(page, "Fit to pane");
    await expect(page.getByRole("option", { name: /Fit to pane/ })).toBeVisible();
  });
});

test("draws a long list a part at a time, and says how many are left", async ({ page }) => {
  await withShop(many, async (schema) => {
    await connect(page);
    // The Structure tab's More opens the same graph as the button at the head of Used by.
    await openTable(page, schema, "orders");
    await page.getByRole("tab", { name: "Structure" }).click();
    await structureMenu(page);
    await page.getByRole("menuitem", { name: "Dependency graph" }).click();
    await page.waitForURL(new RegExp(`/uses/\\d+/${schema}/orders$`));
    const graph = page.getByRole("group", {
      name: `What uses table ${schema}.orders, and what it uses`,
    });
    const more = graph.getByRole("button", {
      name: `+9 more use table ${schema}.orders: draw 9 of them`,
    });
    await expect(more).toBeAttached();
    await expect(page.locator(".pane-facts")).toContainText("9 not drawn");
    await expect(graph.locator(".dg-node")).toHaveCount(25);
    // The box may be past the pane's edge: the keyboard brings it into sight, and Enter does what its press does.
    await more.focus();
    await expect(more).toBeInViewport();
    await page.keyboard.press("Enter");
    await expect(more).toHaveCount(0);
    await expect(graph.locator(".dg-node")).toHaveCount(34);
    // The search dims every box but those it finds, and counts them.
    const find = page.getByRole("searchbox", { name: "Find" });
    await find.fill("slice_19");
    await expect(page.getByText("1 of 34 match")).toBeVisible();
    await find.fill("slice_1");
    await expect(page.getByText("11 of 34 match: Enter goes to each")).toBeVisible();
    // Enter goes to each match in turn, the keyboard staying in the search.
    await find.press("Enter");
    await expect(box(graph, `view ${schema}.slice_1`)).toBeInViewport();
    await find.press("Enter");
    await expect(box(graph, `view ${schema}.slice_10`)).toBeInViewport();
    await expect(find).toBeFocused();
  });
});
