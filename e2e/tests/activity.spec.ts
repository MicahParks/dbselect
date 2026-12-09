import { expect, test } from "@playwright/test";

import { connect, flip, runQuery, serverActivity, toast } from "./helpers";

test("lists a running query and cancels it", async ({ page }) => {
  const marker = `e2e_activity_${test.info().workerIndex}_${Date.now()}`;
  await connect(page);
  await runQuery(page, `SELECT pg_sleep(30) AS ${marker}`);
  await expect(page.getByText("running…", { exact: true })).toBeVisible();

  await serverActivity(page);
  // What runs is listed first, and the filter finds it among other specs' sessions by its statement.
  await page.getByRole("searchbox", { name: "Filter the sessions" }).fill(marker);
  const backend = page.getByRole("row").filter({ hasText: marker });
  await expect(backend).toContainText("active");
  await expect(page.getByRole("row")).toHaveCount(2);
  await page.getByRole("searchbox", { name: "Filter the sessions" }).fill("");
  await flip(page, "Active only");
  await expect(backend).toContainText("active");

  // Nothing is stopped until the dialog, which names the statement, is confirmed.
  await backend.getByRole("button", { name: "Cancel" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog).toContainText(marker);
  await dialog.getByRole("button", { name: "Leave it running" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(backend).toContainText("active");
  await backend.getByRole("button", { name: "Cancel" }).click();
  await dialog.getByRole("button", { name: "Cancel the query" }).click();
  await expect(toast(page, "Cancelled the query")).toBeVisible();

  await page.getByRole("link", { name: /Query \d+/ }).click();
  await expect(page.getByText(/canceling statement due to user request/)).toBeVisible();
});
