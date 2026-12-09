import { expect, test } from "@playwright/test";

import { answerLicense, askReporting, connect, openDialog, toast } from "./helpers";
import { endedKey, organizationKey } from "./keys";

const DAY_MS = 86_400_000;

/** shortDay is how the badge writes a day: the server counts them in UTC. */
function shortDay(ms: number) {
  return new Date(ms).toLocaleDateString("en-US", {
    timeZone: "UTC",
    month: "short",
    day: "numeric",
  });
}

// The license belongs to the whole server, so this is the one test that changes it.
test("a free license shows the badge, and a key that covers this version removes it", async ({
  page,
  context,
}) => {
  await context.route("https://dbselect.app/**", (route) =>
    route.fulfill({ contentType: "text/html", body: "<title>Buy</title>" }),
  );
  await page.goto("/connect");
  const dialog = page.locator("wa-dialog[open]");
  await page.getByRole("button", { name: "Noncommercial", exact: true }).click();
  await expect(dialog.getByRole("radio", { name: /^Noncommercial/ })).toBeChecked();
  await expect(dialog.getByRole("button", { name: "Save" })).toBeDisabled();
  await expect(dialog.getByText("PolyForm Noncommercial License 1.0.0")).toBeVisible();
  await expect(dialog.getByText("Hypoxia Builds License 1.0.0")).toBeVisible();
  await expect(dialog.getByRole("link")).toHaveCount(0);

  await dialog.getByRole("radio", { name: /^Free Trial/ }).click();
  await dialog.getByRole("button", { name: "Save" }).click();
  const today = Date.parse(new Date().toISOString().slice(0, 10));
  await page
    .getByRole("button", { name: `Free Trial until ${shortDay(today + 30 * DAY_MS)}` })
    .click();

  const buy = dialog.getByRole("link", { name: "Buy a license key" });
  await expect(buy).toHaveCount(0);
  await dialog.getByRole("radio", { name: /^License key/ }).click();
  const opened = context.waitForEvent("page");
  await buy.click();
  const tab = await opened;
  await tab.waitForURL("https://dbselect.app/buy");
  await tab.close();
  const key = dialog.getByRole("textbox", { name: "License key" });
  const activate = dialog.getByRole("button", { name: "Activate" });
  await expect(activate).toBeDisabled();
  await key.fill("DBSELECT-1.bm90.YSBrZXk");
  await activate.click();
  await expect(dialog.getByText("that license key is not valid")).toBeVisible();
  await key.fill(endedKey);
  await activate.click();
  await expect(toast(page, "Licensed to Grace Hopper")).toBeVisible();

  await page.getByRole("button", { name: "Updates ended Jan 1, 2026" }).click();
  await expect(dialog.getByText(/^This version of dbSelect was released after/)).toBeVisible();
  await dialog.getByRole("textbox", { name: "Replace it with another key" }).fill(organizationKey);
  await dialog.getByRole("button", { name: "Activate" }).click();
  await expect(toast(page, "Licensed to Acme Inc")).toBeVisible();
  await expect(page.locator(".license-badge")).toHaveCount(0);

  await connect(page);
  await page.reload();
  await expect(page.getByRole("link", { name: /Query \d+/ })).toBeVisible();
  await expect(page.locator(".license-badge")).toHaveCount(0);

  await page.goto("/connect");
  await expect(page.getByText("Licensed to Acme Inc")).toBeVisible();
  await page.getByRole("button", { name: "License", exact: true }).click();
  await expect(dialog.getByText("Organization license · 10 floating seats")).toBeVisible();
  await expect(dialog.getByText("Until Jan 1, 2100")).toBeVisible();
  await expect(dialog.getByText(/^\d+\.\d+\.\d+, released /)).toBeVisible();
  await expect(dialog.getByText("Hypoxia Commercial License 1.0.0")).toBeVisible();
  await expect(dialog.getByText("Hypoxia Builds License 1.0.0")).toBeVisible();
});

test("with no license chosen, the dialog opens on each load and never over the docs", async ({
  page,
}) => {
  await answerLicense(page, { state: "LICENSE_STATE_UNCHOSEN" });
  await page.goto("/connect");
  const asking = page.getByRole("dialog", { name: "Choose your license" });
  const dialog = page.locator("wa-dialog[open]");
  await expect(asking).toBeVisible();
  await expect(dialog.getByRole("radio", { name: /^Free Trial/ })).toContainText(
    "for 31 days from today",
  );
  await page.keyboard.press("Escape");
  await expect(asking).toBeHidden();
  await expect(page.getByRole("button", { name: "Choose a license" })).toBeVisible();

  await page.getByRole("button", { name: "New connection" }).click();
  await expect(page.getByRole("heading", { name: "New connection" })).toBeVisible();
  await expect(asking).toBeHidden();

  const asked = page.waitForResponse(/GetLicense/);
  await page.goto("/docs");
  await asked;
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  await expect(asking).toBeHidden();
});

test("on a first start the License dialog and the reporting screen are two steps of one welcome", async ({
  page,
}) => {
  // Nothing is chosen in either: the load asks both, the license first.
  await answerLicense(page, { state: "LICENSE_STATE_UNCHOSEN" });
  await askReporting(page);
  await page.goto("/connect");
  const license = openDialog(page, "Choose your license");
  const reporting = openDialog(page, "Crash reports, usage, and updates");
  await expect(license).toContainText("Step 1 of 2");
  await expect(page.getByRole("dialog", { name: "Choose your license" })).toBeVisible();
  await expect(reporting).toHaveCount(0);

  // The License dialog closed, the reporting screen follows as the second step, whatever was or was not chosen.
  await page.keyboard.press("Escape");
  await expect(reporting).toContainText("Step 2 of 2");
  await expect(reporting.getByRole("switch", { name: "Crash reports" })).not.toBeChecked();
  await expect(license).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(reporting).toHaveCount(0);

  // Opened again from its badge, the License dialog is no step of anything.
  await page.getByRole("button", { name: "Choose a license" }).click();
  await expect(license.getByRole("radio", { name: /^Noncommercial/ })).toBeVisible();
  await expect(license).not.toContainText("Step 1 of 2");
});

test("the reporting screen alone is not numbered", async ({ page }) => {
  await askReporting(page);
  await page.goto("/connect");
  const reporting = openDialog(page, "Crash reports, usage, and updates");
  await expect(reporting.getByRole("button", { name: "Continue" })).toBeVisible();
  await expect(reporting).not.toContainText("Step 2 of 2");
  await page.keyboard.press("Escape");
  await expect(reporting).toHaveCount(0);
});

test("when the Free Trial is over, the app asks for another license", async ({ page }) => {
  await answerLicense(page, {
    state: "LICENSE_STATE_FREE_TRIAL_ENDED",
    trialStartTime: "2026-10-01T00:00:00Z",
    trialEndTime: "2026-11-01T00:00:00Z",
  });
  await page.goto("/connect");
  await expect(page.getByRole("dialog", { name: "Choose your license" })).toBeVisible();
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog.getByText("Your Free Trial ended after Oct 31, 2026.")).toBeVisible();
  await expect(dialog.getByRole("radio", { name: /^Free Trial/ })).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "Free Trial ended" })).toBeVisible();
});

test("a revoked key asks for another license", async ({ page }) => {
  await answerLicense(page, { state: "LICENSE_STATE_REVOKED" });
  await page.goto("/connect");
  await expect(page.getByRole("dialog", { name: "Choose your license" })).toBeVisible();
  const dialog = page.locator("wa-dialog[open]");
  await expect(dialog.getByText(/^Your license key was revoked\./)).toBeVisible();
  await expect(dialog.getByRole("radio", { name: /^Noncommercial/ })).toBeEnabled();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "License key revoked" })).toBeVisible();
  await expect(page.getByText("The license key was revoked")).toBeVisible();
});
