import { expect, test } from "@playwright/test";

import { savedConnectionName, savedReadOnlyName } from "../playwright.config";
import {
  appMenu,
  connect,
  connectionMenu,
  openSupport,
  runQuery,
  savedCard,
  searchPalette,
} from "./helpers";

test("shows the connect screen when nothing is connected", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
});

test("Support opens the form of the kind of message chosen, whose link opens the site's support page", async ({
  page,
  context,
}) => {
  await context.route("https://dbselect.app/**", (route) =>
    route.fulfill({ contentType: "text/html", body: "<title>Support</title>" }),
  );
  await page.goto("/connect");
  for (const item of ["Request a feature", "Report a bug"] as const) {
    const form = await openSupport(page, item);
    await expect(form.getByRole("button", { name: "Send" })).toBeDisabled();
    await expect(form.getByText("Sent with no name or email: support cannot reply.")).toBeVisible();
    if (item === "Report a bug") {
      const opened = context.waitForEvent("page");
      await form.getByRole("link", { name: "dbselect.app/support" }).click();
      const tab = await opened;
      await tab.waitForURL("https://dbselect.app/support");
      await tab.close();
    }
    await form.getByRole("button", { name: "Cancel" }).click();
    await expect(form).toHaveCount(0);
  }
});

test("Docs opens the docs in a tab of their own, which a search moves through", async ({
  page,
}) => {
  await page.goto("/connect");
  const opened = page.waitForEvent("popup");
  await appMenu(page, "Docs");
  const docs = await opened;
  await expect(docs.getByRole("heading", { level: 1, name: "Getting started" })).toBeVisible();
  await expect(docs).toHaveTitle("Getting started · dbSelect docs");

  await docs
    .getByRole("button", { name: /Search/ })
    .first()
    .click();
  await docs.getByRole("combobox", { name: "Search the docs" }).fill("cascade");
  await expect(docs.getByRole("option").first()).toBeVisible();
  await docs.keyboard.press("Enter");
  await expect(docs).toHaveURL(/\/docs\/[a-z-]+#/);
  await expect(docs.getByRole("dialog")).toBeHidden();
  // The headings come with the page opened, which marks the one the search landed on.
  const heading = decodeURIComponent(new URL(docs.url()).hash);
  await expect(docs.locator(".docs-toc [aria-current=location]")).toHaveAttribute("href", heading);
});

test("Appearance keeps a scheme, and follows the system's again", async ({ page }) => {
  const html = page.locator("html");
  const stored = () => page.evaluate(() => localStorage.getItem("dbselect.scheme"));
  const choose = async (scheme: string) => {
    await page.getByRole("button", { name: "Menu", exact: true }).click();
    await page.getByRole("menuitem", { name: "Appearance" }).hover();
    await page.getByRole("menuitemcheckbox", { name: scheme }).click();
  };
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto("/");
  await expect(html).toHaveClass(/\bwa-dark\b/);

  await choose("Light");
  await expect(html).toHaveClass(/\bwa-light\b/);
  expect(await stored()).toBe("light");

  await choose("System");
  await expect(html).toHaveClass(/\bwa-dark\b/);
  expect(await stored()).toBeNull();

  await page.emulateMedia({ colorScheme: "light" });
  await expect(html).toHaveClass(/\bwa-light\b/);
});

test("the command palette finds a screen by name and goes to it", async ({ page }) => {
  await page.goto("/connect");
  await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
  await searchPalette(page, "config file");
  await expect(page.getByRole("option", { name: /Settings: Config file/ })).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/settings\/transfer$/);
});

test("rejects an unreachable server with an error", async ({ page }) => {
  await page.goto("/connect/new");
  await page.getByRole("tab", { name: "URL" }).click();
  await page
    .getByLabel("Connection URL")
    .fill("postgres://nobody:wrong@127.0.0.1:1/nothing?connect_timeout=1");
  await page.getByRole("button", { name: "Connect once" }).click();
  await expect(page.getByText("Connection failed")).toBeVisible();
});

test("connects, survives a reload, and disconnects", async ({ page }) => {
  await connect(page);
  await expect(
    page.getByRole("navigation", { name: "Database catalog" }).getByText("e2e", { exact: true }),
  ).toBeVisible();

  await page.reload();
  await expect(page.getByRole("link", { name: /Query \d+/ })).toBeVisible();

  await connectionMenu(page, "Disconnect");
  await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();

  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Connect to a database" })).toBeVisible();
});

test("connects using a saved connection", async ({ page }) => {
  await page.goto("/connect");
  const card = savedCard(page, savedConnectionName);
  await expect(card).toContainText("connection URL");
  await expect(card).not.toContainText("dbselect:dbselect");
  await card.getByRole("button", { name: "Connect", exact: true }).click();
  await page.waitForURL(/\/c\//);
  await expect(page.getByText(savedConnectionName, { exact: true }).first()).toBeVisible();
});

test("a saved connection marked read-only opens read-only", async ({ page }) => {
  await page.goto("/connect");
  await savedCard(page, savedReadOnlyName)
    .getByRole("button", { name: "Connect", exact: true })
    .click();
  await page.waitForURL(/\/c\//);
  await expect(page.locator("header").getByText("read-only", { exact: true })).toBeVisible();
});

test("a card's Connect read-only opens that session read-only", async ({ page }) => {
  await page.goto("/connect");
  const card = savedCard(page, savedConnectionName);
  await card.getByRole("button", { name: `More for ${savedConnectionName}` }).click();
  await page.getByRole("menuitem", { name: /Connect read-only/ }).click();
  await page.waitForURL(/\/c\//);
  await expect(page.locator("header").getByText("read-only", { exact: true })).toBeVisible();
});

test("a read-only session blocks writes", async ({ page }) => {
  await connect(page, { readOnly: true });
  await expect(page.locator("header").getByText("read-only", { exact: true })).toBeVisible();
  await runQuery(page, "INSERT INTO e2e.scratch VALUES (99)");
  await expect(page.getByText(/read-only transaction/)).toBeVisible();
});

test("switches to another database on the same server", async ({ page }) => {
  await connect(page);
  const before = page.url();
  await page.getByRole("button", { name: /^dbselect @ localhost/ }).click();
  await page.getByRole("menuitem", { name: "Switch database" }).hover();
  await page.getByRole("menuitem", { name: /^postgres\b/ }).click();
  await page.waitForURL((url) => url.href !== before && /^\/c\/[0-9a-f]+/.test(url.pathname));
  await expect(page.getByRole("button", { name: /^postgres @ localhost/ })).toBeVisible();
});
