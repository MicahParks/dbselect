import { expect, test } from "@playwright/test";

import { connect, searchPalette } from "./helpers";

test("the command palette finds a table by name and opens it in a tab", async ({ page }) => {
  await connect(page);
  // The palette reads what the screen offers as it opens: the catalog is offered once it is drawn.
  await expect(
    page.getByRole("navigation", { name: "Database catalog" }).getByText("e2e", { exact: true }),
  ).toBeVisible();

  await searchPalette(page, "unkeyed");
  const tables = page.getByRole("group", { name: "Tables" });
  await expect(tables.getByRole("option", { name: /^unkeyed\s*e2e$/ })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await page.keyboard.press("Enter");

  await expect(page).toHaveURL(/\/c\/[0-9a-f]+\/t\//);
  await expect(page.getByRole("dialog")).toBeHidden();
  await expect(
    page.getByRole("navigation", { name: "Open tabs" }).getByRole("link", { name: "e2e.unkeyed" }),
  ).toHaveAttribute("aria-current", "page");
});

test("the tab strip's menu lists every tab, goes to one, and closes the others", async ({
  page,
}) => {
  await connect(page);
  const strip = page.getByRole("navigation", { name: "Open tabs" });
  const all = strip.getByRole("button", { name: "All tabs" });
  // One tab needs no menu.
  await expect(all).toHaveCount(0);

  await strip.getByRole("button", { name: "New query" }).click();
  await strip.getByRole("button", { name: "New query" }).click();
  await expect(strip.getByRole("link", { name: /^Query \d+$/ })).toHaveCount(3);
  await expect(strip.getByRole("link", { name: "Query 3" })).toHaveAttribute(
    "aria-current",
    "page",
  );

  await all.click();
  await expect(page.getByText("3 open tabs")).toBeVisible();
  await expect(page.getByRole("menuitemcheckbox", { name: "Query 3" })).toBeChecked();
  await page.getByRole("menuitemcheckbox", { name: "Query 1" }).click();
  await expect(strip.getByRole("link", { name: "Query 1" })).toHaveAttribute(
    "aria-current",
    "page",
  );

  await all.click();
  await page.getByRole("menuitem", { name: "Close the other tabs" }).click();
  await expect(strip.getByRole("link", { name: /^Query \d+$/ })).toHaveCount(1);
  await expect(strip.getByRole("link", { name: "Query 1" })).toBeVisible();
  await expect(all).toHaveCount(0);
});
