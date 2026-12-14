import { expect, test } from "@playwright/test";

import { connect, flip, lockChain, runQuery, serverActivity, toast } from "./helpers";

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

test("ties a lock's waiters to the session that blocks them, and ends it", async ({ page }) => {
  const chain = await lockChain();
  try {
    await connect(page);
    await serverActivity(page);
    const session = (pid: number) =>
      page
        .getByRole("row")
        .filter({ has: page.getByRole("cell", { name: String(pid), exact: true }) });
    const holder = session(chain.holder);
    const waiter = session(chain.waiter);
    const changer = session(chain.changer);

    // The root blocker holds a transaction open and runs nothing, and both waiters lead to it.
    await expect(holder).toContainText("idle in transaction");
    await expect(holder).toContainText("Blocking 2");
    await expect(waiter).toContainText(`Waiting for ${chain.holder}`);
    await expect(waiter).toContainText("Blocking 1");
    await expect(changer).toContainText("Waiting for");
    await expect(changer.getByRole("button", { name: /^Show session/ })).toHaveCount(2);
    await expect(page.getByText(/^\d+ blocked$/)).toBeVisible();

    // A root blocker is listed with its waiters under it, the nearest first.
    const ids = await page
      .getByRole("row")
      .evaluateAll((rows) => rows.map((row) => row.children[2]?.textContent ?? ""));
    const at = (pid: number) => ids.indexOf(String(pid));
    expect(at(chain.holder)).toBeGreaterThan(0);
    expect(at(chain.waiter)).toBeGreaterThan(at(chain.holder));
    expect(at(chain.changer)).toBeGreaterThan(at(chain.waiter));

    // Active only keeps the session the running ones wait for, though it runs nothing.
    await flip(page, "Active only");
    await expect(holder).toBeVisible();

    // A waiter's link brings its blocker's row into view and marks it, out of a filter that hides it too.
    const filter = page.getByRole("searchbox", { name: "Filter the sessions" });
    await filter.fill("ADD COLUMN extra");
    await expect(holder).toHaveCount(0);
    await changer.getByRole("button", { name: `Show session ${chain.holder}` }).click();
    await expect(filter).toHaveValue("");
    await expect(holder).toBeFocused();
    await expect(holder).toBeInViewport();
    await expect(holder).toHaveAttribute("data-marked");

    // A narrow window's cards say the same, and lead to the blocker the same way.
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(holder).toContainText("Blocking 2");
    await changer.scrollIntoViewIfNeeded();
    await changer.getByRole("button", { name: `Show session ${chain.waiter}` }).click();
    await expect(waiter).toBeFocused();
    await expect(waiter).toBeInViewport();

    // Ending the root blocker lets its waiters through.
    await holder.getByRole("button", { name: "Terminate" }).click();
    const dialog = page.locator("wa-dialog[open]");
    await dialog.getByRole("button", { name: "Terminate", exact: true }).click();
    await expect(toast(page, `Terminated session ${chain.holder}`)).toBeVisible();
    await expect(page.getByText(/^\d+ blocked$/)).toHaveCount(0, { timeout: 15_000 });
    await expect(page.getByText("Waiting for")).toHaveCount(0);
  } finally {
    await chain.release();
  }
});
