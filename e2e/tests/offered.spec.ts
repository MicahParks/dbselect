import { expect, test } from "@playwright/test";

import { connect, openTable, postgres } from "./helpers";

test("a column the database writes alone offers no edit, and says why", async ({ page }) => {
  await postgres(
    "DROP TABLE IF EXISTS e2e.written_alone",
    `CREATE TABLE e2e.written_alone (
      id int GENERATED ALWAYS AS IDENTITY (START WITH 41) PRIMARY KEY, body text,
      size int GENERATED ALWAYS AS (length(body) * 100) STORED)`,
    "INSERT INTO e2e.written_alone (body) VALUES ('seven..')",
  );
  for (const change of ["id = 5", "size = 5"]) {
    await expect(postgres(`UPDATE e2e.written_alone SET ${change}`)).rejects.toThrow(
      /can only be updated to DEFAULT/,
    );
  }
  await connect(page);
  await openTable(page, "e2e", "written_alone");
  const edit = page.getByRole("menuitem", { name: "Edit value…" });
  for (const [value, offered] of [
    ["41", false],
    ["seven..", true],
    ["700", false],
  ] as const) {
    await page.getByRole("gridcell", { name: value, exact: true }).click({ button: "right" });
    await expect(page.getByRole("menuitem", { name: "Copy value" })).toBeVisible();
    await expect(edit).toHaveCount(offered ? 1 : 0);
    await page.keyboard.press("Escape");
    await expect(page.getByRole("menuitem", { name: "Copy value" })).toBeHidden();
  }
  await page.getByRole("gridcell", { name: "700", exact: true }).click();
  await expect(page.getByText("The database computes this column's values.")).toBeAttached();
  await expect(page.getByRole("button", { name: "Edit", exact: true })).toBeDisabled();
});

test("a column of a type without an order has no sort, and a time of day is searched as text", async ({
  page,
}) => {
  await postgres(
    "DROP TABLE IF EXISTS e2e.unordered",
    "CREATE TABLE e2e.unordered (id int PRIMARY KEY, body json, at time)",
    `INSERT INTO e2e.unordered VALUES (1, '{"n": 1}', '09:15'), (2, '{"n": 2}', '17:45')`,
  );
  await expect(postgres("SELECT * FROM e2e.unordered ORDER BY body")).rejects.toThrow(
    /could not identify an ordering operator/,
  );
  await connect(page);
  await openTable(page, "e2e", "unordered");
  const header = (name: string) =>
    page.getByRole("columnheader", { name: new RegExp(`^${name}\\b`) });
  await expect(header("id")).toHaveAttribute("aria-sort", "none");
  await expect(header("body")).not.toHaveAttribute("aria-sort");

  await page.getByRole("button", { name: "Filter by at" }).click();
  await page.getByRole("textbox", { name: "Filter by at" }).fill("17:");
  await expect(page.getByRole("gridcell", { name: "17:45:00" })).toBeVisible();
  await expect(page.getByRole("gridcell", { name: "09:15:00" })).toHaveCount(0);
});
