// The app's shell: the welcome a first start opens with, its License dialog with a free license picked and with a
// key pasted, then the reporting screen that follows it; and the workspace's two ways to everything else, the
// command palette and the connection's menu. Nothing is saved or activated.
import type { Page } from "@playwright/test";
import { connectionSwitch, openDialog, searchPalette } from "../tests/screens.ts";
import type { Config } from "./config.ts";
import { dialogBox, rectOf, settledBox, type Shot, unfocus } from "./stage.ts";

const LICENSE = "Choose your license";
const REPORTING = "Crash reports, usage, and updates";

// A first start: no license chosen and the reporting screen not answered, so each load asks both, the License
// dialog first as Step 1 of 2.
function firstStart(config: Config): Config {
  return { ...config, license: undefined, reporting: undefined };
}

// The key config.ts licenses every other instance with, taken as a first start's config drops it.
let acmeKey = "";

function keyOf(config: Config): Config {
  acmeKey = (config.license as { key: string }).key;
  return firstStart(config);
}

// The License dialog as a first start opens it by itself, with one of its three licenses picked.
async function license(page: Page, choice: RegExp) {
  await page.goto("/connect");
  const dialog = openDialog(page, LICENSE);
  await dialog.getByText("Step 1 of 2").waitFor();
  await dialog.getByRole("radio", { name: choice }).click();
  return dialog;
}

// Two more connections are opened after acme-prod, and the menu goes back to it, so it lists three with acme-prod
// first and in front. The menu's own width, from the top of the connection's button above it: the button reaches a
// little left of the menu, over the sidebar's edge.
const connectionMenu: Shot = {
  name: "connection-menu",
  viewport: { width: 1024, height: 640 },
  scene: async (stage) => {
    const { page } = stage;
    await stage.workspace("acme-prod");
    const prod = page.url();
    await stage.workspace("acme-staging");
    await stage.workspace("events");
    await connectionSwitch(page).click();
    await page.getByRole("menuitemcheckbox", { name: /^acme-prod/ }).click();
    await page.waitForURL(prod);
    await stage.settled();
    await connectionSwitch(page).click();
    await page.getByRole("menuitemcheckbox", { name: /^events/ }).waitFor();
    await unfocus(page);
    const button = await settledBox(connectionSwitch(page));
    const menu = await settledBox(page.locator("wa-dropdown.topbar-connection [part~='menu']"));
    // The menu's box starts a fraction of a pixel left of its border, which is drawn on the next whole pixel.
    connectionMenu.clip = rectOf(
      Math.ceil(menu.x),
      button.y,
      menu.x + menu.width,
      menu.y + menu.height,
    );
  },
};

export const shots: Shot[] = [
  {
    // The dialog whole, in a window tall enough that its terms need no scroll.
    name: "license-choose",
    viewport: { width: 1024, height: 960 },
    config: firstStart,
    clip: dialogBox,
    scene: async ({ page }) => {
      const dialog = await license(page, /^Noncommercial/);
      await dialog.getByText("PolyForm Noncommercial License 1.0.0").waitFor();
      await unfocus(page);
    },
  },
  {
    name: "license-key",
    viewport: { width: 1024, height: 960 },
    config: keyOf,
    clip: dialogBox,
    scene: async ({ page }) => {
      const dialog = await license(page, /^License key/);
      const key = dialog.getByRole("textbox", { name: "License key" });
      await key.fill(acmeKey);
      // Three lines hold most of a key: the field is scrolled back to its start, where DBSELECT-1 is.
      await key.evaluate((field) => (field.scrollTop = 0));
      await dialog
        .getByRole("button", { name: "Activate" })
        .and(page.locator(":enabled"))
        .waitFor();
      await unfocus(page);
    },
  },
  {
    // The second step follows the first as it closes. What is sent, unfolded, makes the dialog as tall as this
    // window lets it be without a scroll inside it.
    name: "reporting-step",
    viewport: { width: 1024, height: 1320 },
    config: firstStart,
    clip: dialogBox,
    scene: async ({ page }) => {
      await page.goto("/connect");
      await openDialog(page, LICENSE).getByText("Step 1 of 2").waitFor();
      await page.keyboard.press("Escape");
      const dialog = openDialog(page, REPORTING);
      await dialog.getByText("Step 2 of 2").waitFor();
      await dialog.getByText("Exactly what is sent", { exact: true }).click();
      await dialog.locator("wa-details.what-is-sent[open]").waitFor();
      await unfocus(page);
    },
  },
  {
    // "plan" finds what each kind the palette offers holds of it: the tables about plans, by their names and
    // their comments, the charts and the saved query, and Explain, which shows a statement's plan. The list holds
    // a line more than its height: Up wraps to its last and takes Explain above it, so it ends on an item.
    name: "command-palette",
    viewport: { width: 1024, height: 840 },
    clip: (page) => page.locator("wa-dialog.palette[open] dialog[part~='dialog']"),
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod", "app");
      // The palette asks what the screen offers as it opens: the query tab offers Explain once it is drawn.
      await page
        .locator(".query-pane")
        .getByRole("textbox", { name: /editor$/ })
        .waitFor();
      await stage.settled();
      await searchPalette(page, "plan");
      await page.keyboard.press("ArrowUp");
      await page.keyboard.press("ArrowUp");
      await page.getByRole("option", { name: /^Explain\s/, selected: true }).waitFor();
      await unfocus(page);
    },
  },
  connectionMenu,
];
