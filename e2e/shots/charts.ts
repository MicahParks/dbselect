// The shots of charts and dashboards, the landing page's showpiece: a dashboard of reliability, a result made into
// a chart with its options beside it, the nine chart types on one dashboard, one tile close up, and a chart's PNG
// export; then the docs' own: the same builder, export, and dashboard in a window a docs page's width, and More
// options close up. What they open is saved.ts's. The helpers the hero's and the AI shots share are here too.
import { type Shot, type Stage, unfocus } from "./stage.ts";

type Page = Stage["page"];
type Locator = ReturnType<Page["locator"]>;

// A result's switch from its rows to their chart, drawn as the app first guesses.
export async function chartOf(page: Page) {
  await page.getByRole("radio", { name: "Chart" }).click();
  await page.locator("wa-chart canvas").waitFor();
}

// One choice of a select, by the select's label, in the page or in a part of it.
export async function pick(
  page: Page,
  select: string,
  option: string | RegExp,
  within: Locator | Page = page,
) {
  await within.getByRole("combobox", { name: select, exact: true }).click();
  await page.getByRole("option", { name: option, exact: typeof option === "string" }).click();
}

// A drag of whatever the locator finds, by the pointer, as a hand would move a divider or a column's edge.
export async function drag(page: Page, handle: Locator, dx: number, dy: number) {
  const box = await handle.boundingBox();
  if (!box) throw new Error(`nothing to drag at ${handle}`);
  const x = box.x + box.width / 2;
  const y = box.y + box.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + dx, y + dy, { steps: 8 });
  await page.mouse.up();
}

// How far the shown grid's bottom edge is into a row, and its right edge short of a column's end: 0 where whole.
export function cuts(page: Page) {
  return page.evaluate(() => {
    const table = [...document.querySelectorAll("wa-data-grid")]
      .find((grid) => grid.checkVisibility())
      ?.shadowRoot?.querySelector("[part~='table']");
    if (!table) throw new Error("no grid is shown");
    const edge = table.getBoundingClientRect();
    const boxes = (part: string) =>
      [...table.querySelectorAll(`[part~='${part}']`)].map((el) => el.getBoundingClientRect());
    const row = boxes("row").find(
      (box) => box.top < edge.bottom - 1 && box.bottom > edge.bottom + 1,
    );
    const column = boxes("header-cell").find(
      (box) => box.left < edge.right - 1 && box.right > edge.right + 1,
    );
    return {
      row: row ? Math.round(edge.bottom - row.top) : 0,
      column: column ? Math.round(column.right - edge.right) : 0,
    };
  });
}

// The query pane's editor, drawn to this height by its divider, then on until the result's grid ends on a row.
export async function split(page: Page, editor: number) {
  const panel = page.locator("wa-split-panel.query-split");
  const divider = panel.locator("[part~='divider']");
  const from = (await divider.boundingBox())!.y - (await panel.boundingBox())!.y;
  await drag(page, divider, 0, editor - from);
  // The grid draws its rows again a moment after its height changes.
  await page.waitForTimeout(300);
  await drag(page, divider, 0, (await cuts(page)).row);
}

// The sidebar's Saved view, and one of its lists' links followed.
export async function saved(
  stage: Stage,
  list: "Queries" | "Dashboards" | "Charts",
  name: string | RegExp,
) {
  await stage.sidebar("Saved");
  await stage.page.getByRole("navigation", { name: list }).getByRole("link", { name }).click();
}

// A saved dashboard in a window of its own width: the sidebar is put away, so its four columns have the window.
// A chart drawn before the sidebar went and resized after it sits a pixel or two from one drawn at its final
// size, and which happens first is a race: Run again draws every tile once more where it now stands.
async function dashboard(stage: Stage, title: string, tiles: number) {
  const { page } = stage;
  const drawn = () =>
    page
      .locator("article.tile wa-chart canvas")
      .nth(tiles - 1)
      .waitFor();
  await stage.workspace("acme-prod");
  await saved(stage, "Dashboards", title);
  await drawn();
  await page.getByRole("button", { name: "Sidebar" }).click();
  await stage.settled();
  await page.getByRole("button", { name: "Run again" }).click();
  await stage.settled();
  await drawn();
}

// Signups a week this year, with the average of each week and the three before it: what the builder's query tab
// runs and draws.
const SIGNUPS = `SELECT week, signups,
       round(avg(signups) OVER (ORDER BY week ROWS 3 PRECEDING), 1) AS "4-week average"
FROM (SELECT date_trunc('week', created_at)::date AS week, count(*) AS signups
      FROM app.accounts WHERE created_at >= date '2026-01-05' GROUP BY 1) weekly
ORDER BY week;`;

// Monthly recurring revenue and the accounts paying it, a year to the demo's last month: dollars and a count, two
// sizes that want two axes.
const MRR_AND_ACCOUNTS = `SELECT m::date AS month,
       sum(s.mrr_cents) / 100 AS mrr,
       count(*) AS accounts
FROM generate_series(date '2025-11-01', date '2026-10-01', interval '1 month') m
JOIN billing.subscriptions s ON s.started_at < m + interval '1 month'
 AND (s.canceled_at IS NULL OR s.canceled_at >= m + interval '1 month')
WHERE s.mrr_cents > 0
GROUP BY m
ORDER BY m;`;

// The chart options scroll in their panel: More options' head is brought to its top, so what the fold holds shows.
// The panel draws again as a field's value is taken, which can put it back at its top or leave it scrolled part of
// the way, so the scroll is made until the head is at the top and stays there.
async function foldOnTop(page: Page) {
  const more = page.locator("wa-details.chart-more");
  const body = page.locator(".chart-options-body");
  const gap = async () => (await more.boundingBox())!.y - (await body.boundingBox())!.y;
  for (let attempt = 0; attempt < 20 && Math.abs(await gap()) > 1; attempt++) {
    await more.evaluate((fold) => fold.scrollIntoView({ block: "start" }));
    await page.waitForTimeout(150);
  }
}

// The signups' result drawn as bars, its 4-week average as a line, with a target line across, and the options
// beside it with the sidebar put away.
async function builder(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod");
  await page.getByRole("button", { name: "Sidebar" }).click();
  await stage.query(SIGNUPS);
  await split(page, 132);
  await chartOf(page);
  await pick(page, "Chart", "Bar");
  const more = page.locator("wa-details.chart-more");
  await more.getByText("More options", { exact: true }).click();
  await pick(page, "Draw as", "Line", page.getByRole("group", { name: "4-week average" }));
  await more.getByRole("button", { name: "Add a line" }).click();
  const line = more.getByRole("group", { name: "Reference line 1" });
  await line.getByRole("spinbutton", { name: "Value" }).fill("30");
  await line.getByRole("textbox", { name: "Label" }).fill("Target");
  await line.getByRole("textbox", { name: "Label" }).press("Tab");
  await unfocus(page);
  await stage.settled();
  await foldOnTop(page);
}

// The saved chart of MRR by plan in its tab, with Export's PNG backdrops open.
async function exportMenu(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod");
  await saved(stage, "Charts", "MRR by plan");
  await page.locator("wa-chart canvas").waitFor();
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: "Download PNG" }).hover();
  await page.getByRole("menuitem", { name: "Transparent", exact: true }).waitFor();
}

export const shots: Shot[] = [
  {
    name: "charts-dashboard",
    // Two rows of tiles, with the room over them under them.
    viewport: { width: 1280, height: 844 },
    scene: (stage) => dashboard(stage, "Reliability", 5),
  },
  {
    name: "charts-builder",
    viewport: { width: 1280, height: 834 },
    scene: builder,
  },
  {
    name: "charts-types",
    viewport: { width: 1280, height: 1240 },
    clip: (page) => page.locator(".dashboard-grid"),
    margin: 16,
    scene: (stage) => dashboard(stage, "Monthly review", 9),
  },
  {
    name: "charts-tile",
    viewport: { width: 1280, height: 844 },
    clip: (page) => page.getByRole("article", { name: "p95 latency by region" }),
    margin: 16,
    scene: (stage) => dashboard(stage, "Reliability", 5),
  },
  {
    name: "charts-export",
    viewport: { width: 1280, height: 720 },
    // The pointer stays on Download PNG, which is what holds its menu of backdrops open.
    keepPointer: true,
    scene: exportMenu,
  },
  {
    name: "charts-more-options",
    // The chart and its options, which draw beside it in a pane of at least 46rem: the sidebar takes the rest of
    // the window. The window is as tall as shows both columns' settings under More options' head, and ends
    // between them and the tooltip's.
    viewport: { width: 1010, height: 806 },
    clip: (page) => page.locator(".chart-pane"),
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod");
      await stage.query(MRR_AND_ACCOUNTS);
      // The editor is out of the picture, so it is drawn short and the chart has the room.
      await split(page, 40);
      await chartOf(page);
      await pick(page, "Chart", "Bar");
      const more = page.locator("wa-details.chart-more");
      await more.getByText("More options", { exact: true }).click();
      const mrr = page.getByRole("group", { name: "mrr" });
      const accounts = page.getByRole("group", { name: "accounts" });
      await pick(page, "Draw as", "Line", accounts);
      await pick(page, "Axis", "Right", accounts);
      await pick(page, "Format", "Currency", mrr);
      await mrr.getByText("1.2K", { exact: true }).click();
      await unfocus(page);
      await stage.settled();
      await foldOnTop(page);
    },
  },
  {
    name: "result-chart",
    // The builder's window at a docs page's width: the options' panel ends under the line's settings.
    viewport: { width: 1024, height: 834 },
    scene: builder,
  },
  {
    name: "chart-export-menu",
    // The export's window at a docs page's width, where the chart's tab still has its options beside the chart,
    // and the sidebar's list ends on a chart. The pointer holds the backdrops' menu open.
    viewport: { width: 1024, height: 720 },
    keepPointer: true,
    scene: exportMenu,
  },
  {
    name: "dashboard",
    // Reliability at a docs page's width, still four columns with the sidebar away: two rows of tiles, with the
    // room over them under them.
    viewport: { width: 1024, height: 844 },
    pins: {
      tab: (page) =>
        page
          .getByRole("navigation", { name: "Open tabs" })
          .getByRole("link", { name: "Reliability" }),
      "run-again": (page) => page.getByRole("button", { name: "Run again" }),
      "add-chart": (page) => page.getByRole("button", { name: "Add chart" }),
      refresh: (page) => page.getByRole("button", { name: /^Refresh/ }),
      tile: (page) => page.getByRole("article", { name: "p95 latency by region" }),
      "tile-menu": (page) => page.getByRole("button", { name: "Tile of p95 latency by region" }),
    },
    scene: (stage) => dashboard(stage, "Reliability", 5),
  },
];
