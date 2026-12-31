import { expect, test } from "@playwright/test";

import {
  connect,
  downloaded,
  expectAccessible,
  flip,
  indexReport,
  postgres,
  searchPalette,
  toast,
  withSchemas,
} from "./helpers";

const planted = `
  CREATE TABLE SRC.customers (id INT PRIMARY KEY, name TEXT);
  CREATE TABLE SRC.orders (id INT PRIMARY KEY, customer_id INT REFERENCES SRC.customers, note TEXT, placed DATE);
  CREATE INDEX orders_note ON SRC.orders (note);
  CREATE INDEX orders_note_twin ON SRC.orders (note);
  CREATE INDEX orders_placed ON SRC.orders (placed);
  INSERT INTO SRC.orders SELECT g, NULL, 'n' || g, NULL FROM generate_series(1, 100) g;`;

test("reports the indexes to add and drop, and saves the checked ones as SQL", async ({ page }) => {
  test.slow();
  await withSchemas(planted, async (schema) => {
    const indexes = async () =>
      (
        await postgres(
          `SELECT indexname FROM pg_indexes WHERE schemaname = '${schema}' ORDER BY indexname`,
        )
      ).map((row) => row.indexname);
    const before = await indexes();

    await connect(page);
    await indexReport(page);
    // Nothing is read until it is asked for, and the way in is a brand button gone once there is a report.
    await expect(page.getByRole("heading", { name: "Nothing has been read yet" })).toBeVisible();
    await page.getByRole("button", { name: "Run report" }).click();
    await expect(page.getByRole("heading", { name: "What was read" })).toBeVisible();
    await expect(page.getByRole("heading", { name: "Index report", level: 1 })).toBeFocused();

    const filter = page.getByRole("searchbox", { name: "Filter the findings" });
    await filter.fill(schema);
    const listed = (name: string) => page.getByRole("list", { name }).getByRole("listitem");
    const twins = listed("Duplicate and redundant indexes");
    const keys = listed("Foreign keys without an index");
    const unused = listed("Unused indexes");
    await expect(twins).toHaveCount(1);
    await expect(twins).toContainText("Same definition as");
    await expect(keys).toHaveCount(1);
    await expect(keys).toContainText(`references ${schema}.customers`);
    // Its counters are no month old, so the index is named and has no box and no DROP.
    await expect(unused.filter({ hasText: "orders_placed" })).toContainText("too early to say");
    await expect(unused.getByRole("checkbox")).toHaveCount(0);

    // Checked in the order drawn, the DROP first, and written the other way round.
    await flip(page, new RegExp(`^orders_note_twin on ${schema}`), "checkbox");
    await flip(page, new RegExp(`^orders_customer_id_idx on ${schema}`), "checkbox");
    const bar = page.getByRole("region", { name: "Checked findings" });
    await expect(bar).toContainText("2 findings checked");
    await expect(bar).toContainText("1 create");
    await expect(bar).toContainText("1 drop");
    await expectAccessible(page, "the index report");
    await twins.getByRole("button", { name: /^Show SQL/ }).click();
    await expect(twins.getByLabel("To bring it back")).toContainText("CREATE INDEX");
    await bar.getByRole("button", { name: "SQL", exact: true }).click();
    await expect(bar.getByLabel("Statements of the checked findings")).toContainText(
      "CREATE INDEX",
    );
    await expectAccessible(page, "the index report with its statements open");
    await page.emulateMedia({ colorScheme: "dark" });
    await expectAccessible(page, "the index report with its statements open, in the dark");
    await page.emulateMedia({ colorScheme: null });

    const download = page.waitForEvent("download");
    await bar.getByRole("button", { name: "Save as SQL…" }).click();
    const file = await downloaded(download);
    expect(file.name).toMatch(/^index-report-.+-\d{4}-\d\d-\d\d\.sql$/);
    const text = file.bytes.toString();
    const run = text.split("\n").filter((line) => line !== "" && !line.startsWith("--"));
    expect(run).toHaveLength(2);
    expect(run[0]).toMatch(/^CREATE INDEX .*customer_id/);
    expect(run[1]).toMatch(/^DROP INDEX .*orders_note/);
    expect(text).not.toMatch(/safe|recommend/i);
    await expect(toast(page, "Nothing was changed")).toBeVisible();
    expect(await indexes()).toEqual(before);

    // The statements run as they are saved, and a run again finds neither.
    await postgres(text);
    await page.getByRole("button", { name: "Run again" }).click();
    await expect(twins).toHaveCount(0);
    await expect(keys).toHaveCount(0);
    await expect(bar).toContainText("Nothing checked");

    // A finding put away stays away over another tab and another run, and comes back when asked for.
    const placed = unused.filter({ hasText: "orders_placed" });
    await placed.getByRole("button", { name: /^Hide / }).click();
    await expect(placed).toHaveCount(0);
    await expect(page.getByRole("status").filter({ hasText: "1 hidden" })).toBeVisible();
    await page.getByRole("button", { name: "Run again" }).click();
    await expect(page.getByRole("button", { name: "Run again" })).toBeEnabled();
    await expect(placed).toHaveCount(0);
    await searchPalette(page, "Show hidden findings");
    await page.keyboard.press("Enter");
    await expect(placed).toContainText("too early to say");

    // A narrow window keeps the page from scrolling sideways.
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(placed).toBeVisible();
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
    ).toBe(true);
    await expectAccessible(page, "the index report in a narrow window");
  });
});
