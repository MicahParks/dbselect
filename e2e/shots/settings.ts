// The settings pages: General with a change waiting to be saved beside a setting already off its default, its
// Database tools as an install finds them, and the Config file page's export with its choices made. Nothing is
// saved or exported.
import type { Locator, Page } from "@playwright/test";
import { flip } from "../tests/screens.ts";
import type { Config } from "./config.ts";
import { rectOf, settledBox, type Shot, unfocus } from "./stage.ts";

// Sizes the window so that the settings bar, which stays at the window's foot, sits this far under a part: what
// follows the part is then under the bar, as it is in any window shorter than the page.
async function barUnder(page: Page, part: Locator, gap: number) {
  const box = await settledBox(part);
  const bar = await settledBox(page.locator(".settings-bar"));
  await page.setViewportSize({
    width: page.viewportSize()!.width,
    height: Math.ceil(box.y + box.height + gap + bar.height),
  });
}

// Four of Acme's connections: the export's list of all eleven would be taller than the window.
const FOUR = ["acme-prod", "acme-staging", "sessions", "events"];

function four(config: Config): Config {
  return { ...config, connections: config.connections.filter((c) => FOUR.includes(c.name)) };
}

// A machine with every database's own tools but MySQL's two, mysqldump and mysql.
const INSTALLED = [
  "pg_dump",
  "pg_restore",
  "psql",
  "mariadb-dump",
  "mariadb",
  "sqlite3",
  "sqlpackage",
  "expdp",
  "impdp",
  "mongodump",
  "mongorestore",
  "gbak",
];

// The fold from its head down to the first tool it did not find: PostgreSQL's three found, with their path and
// version, then mysqldump and how to get it. The fold's other ten rows would make it three times as tall, so it
// is cut under that row. No margin: the window's top bar is just over the fold, which the link scrolls to the top.
const databaseTools: Shot = {
  name: "settings-database-tools",
  viewport: { width: 1024, height: 1000 },
  installed: INSTALLED,
  scene: async ({ page }) => {
    await page.goto("/settings#database-tools");
    const fold = page.locator("wa-details#database-tools[open]");
    await fold.getByText(`${INSTALLED.length} of 14 found`).waitFor();
    await unfocus(page);
    const missing = fold.locator(".setting").filter({ hasText: "mysqldump isn't installed" });
    const box = await settledBox(fold);
    const row = await settledBox(missing);
    databaseTools.clip = rectOf(box.x, box.y, box.x + box.width, row.y + row.height);
  },
};

export const shots: Shot[] = [
  {
    // The page down to the end of its Rows: rows per page saved at 50, and the rows a query keeps raised and not
    // yet saved, with the bar that counts it under them.
    name: "settings-general",
    viewport: { width: 1024, height: 1400 },
    config: (config) => ({ ...config, defaultPageSize: 50 }),
    scene: async ({ page }) => {
      await page.goto("/settings");
      await page.getByRole("button", { name: "Reset Rows per page to 25" }).waitFor();
      await page.getByRole("spinbutton", { name: "Rows kept from a query" }).fill("50000");
      await page.getByRole("toolbar", { name: "Save General" }).getByText("1 unsaved").waitFor();
      await unfocus(page);
      const rows = page.locator(".settings-section").filter({ hasText: "Exact count threshold" });
      await barUnder(page, rows.locator(".setting").last(), 24);
    },
  },
  databaseTools,
  {
    // The export section whole: three of the four connections ticked, settings included, and the line under it
    // that says what the file will hold.
    name: "settings-export",
    viewport: { width: 1024, height: 1500 },
    config: four,
    clip: (page) => page.getByRole("region", { name: "Export" }),
    margin: 16,
    scene: async ({ page }) => {
      await page.goto("/settings/transfer");
      const section = page.getByRole("region", { name: "Export" });
      await flip(page, /^sessions/, "checkbox");
      await flip(page, "Include settings");
      await section.getByText(/will hold 3 connections .* every setting\.$/).waitFor();
      await unfocus(page);
    },
  },
];
