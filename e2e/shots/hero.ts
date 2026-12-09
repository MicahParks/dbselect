// The hero's four frames, which the landing page shows in turn: one question followed from a table to a dashboard.
// Every frame opens the same three tabs in the same window, so only the pane and the tab chosen change.
import { chartOf, cuts, drag, pick, saved, split } from "./charts.ts";
import type { Page } from "@playwright/test";
import { connectionSwitch } from "../tests/screens.ts";
import { type Shot, type Stage, unfocus } from "./stage.ts";

// The catalog's two schemas end at the window's foot, the table's grid on its eighteenth row, and the dashboard's
// second row of tiles with the room over it under it.
const viewport = { width: 1280, height: 855 };

const TABLE = "billing.account_plans";
const QUERY = "MRR by month and plan";
const DASHBOARD = "Company pulse";

// The room the statement's seven lines take in the editor. The divider is dragged here, then on until the
// result's grid ends on a row.
const EDITOR = 178;

// The narrowest the grid draws the column plan: the room its header's name and controls take (the app's
// grid/cells.ts, eight pixels a letter and 140).
const PLAN = 172;

const header = (page: Page, column: string) =>
  page
    .locator("wa-data-grid [part~='header-cell']")
    .filter({ has: page.getByText(column, { exact: true }) });
const handle = (page: Page, column: string) =>
  header(page, column).locator("[part~='resize-handle']");

// The three tabs, in the story's order, with the empty Query 1 the workspace starts with closed.
async function desk(stage: Stage, shown: string) {
  const { page } = stage;
  const tabs = page.getByRole("navigation", { name: "Open tabs" });
  await stage.workspace("acme-prod", "app", "billing");
  await stage.table("billing", "account_plans");
  await tabs.getByRole("button", { name: "Close Query 1" }).click();
  await saved(stage, "Queries", QUERY);
  await stage.run();
  await split(page, EDITOR);
  await saved(stage, "Dashboards", DASHBOARD);
  await page.locator("article.tile wa-chart canvas").nth(5).waitFor();
  await stage.sidebar("Database");
  await tabs.getByRole("link", { name: shown }).click();
}

export const shots: Shot[] = [
  {
    // The same workspace at the width a docs page draws a whole window, numbered where the docs point a newcomer.
    name: "workspace",
    viewport: { width: 1024, height: 640 },
    pins: {
      sidebar: (page) => page.getByRole("tablist", { name: "Sidebar" }),
      tabs: (page) =>
        page.getByRole("navigation", { name: "Open tabs" }).getByRole("link", { name: TABLE }),
      toolbar: (page) => page.getByRole("toolbar", { name: "Rows" }),
      connection: connectionSwitch,
      search: (page) => page.locator(".palette-button"),
      menu: (page) => page.getByRole("button", { name: "Menu", exact: true }),
    },
    scene: async (stage) => {
      const { page } = stage;
      await desk(stage, TABLE);
      await page.getByRole("gridcell").first().waitFor();
      // The grid ends on plan's edge: plan is widened by as much of status as the window shows.
      const short = (await cuts(page)).column;
      const status = (await header(page, "status").boundingBox())!.width;
      await drag(page, handle(page, "plan"), status - short, 0);
    },
  },
  {
    name: "hero-table",
    viewport,
    scene: async (stage) => {
      const { page } = stage;
      await desk(stage, TABLE);
      await page.getByRole("gridcell").first().waitFor();
      // The grid ends on a column's edge: plan is drawn in as far as it goes, and account by what is left. A drag
      // past a column's narrowest ends off its handle, which the grid takes for a click on the header and sorts
      // by. A table's tab draws its columns at their own widths each time it is shown, so this comes last.
      const short = (await cuts(page)).column;
      const plan = Math.min(short, (await header(page, "plan").boundingBox())!.width - PLAN);
      await drag(page, handle(page, "plan"), -plan, 0);
      await drag(page, handle(page, "account"), plan - short, 0);
    },
  },
  {
    name: "hero-query",
    viewport,
    scene: async (stage) => {
      await desk(stage, QUERY);
      await stage.page.getByRole("gridcell").first().waitFor();
    },
  },
  {
    name: "hero-chart",
    viewport,
    scene: async (stage) => {
      const { page } = stage;
      await desk(stage, QUERY);
      await chartOf(page);
      // The first guess draws both number columns as lines: subscriptions is let go, and what is left is drawn
      // as the plans' areas, one on another, in dollars.
      await page.locator("wa-tag[data-value='subscriptions'] [part~='remove-button']").click();
      await pick(page, "Chart", "Area");
      await pick(page, "Split by", "plan");
      await page.getByText("Stacked", { exact: true }).click();
      const more = page.locator("wa-details.chart-more");
      await more.getByText("More options", { exact: true }).click();
      await pick(page, "Format", "Currency");
      await more.getByText("1.2K", { exact: true }).click();
      await more.getByText("More options", { exact: true }).click();
      await unfocus(page);
    },
  },
  {
    name: "hero-dashboard",
    viewport,
    scene: async (stage) => {
      await desk(stage, DASHBOARD);
      await stage.page.locator("article.tile wa-chart canvas").nth(5).waitFor();
    },
  },
];
