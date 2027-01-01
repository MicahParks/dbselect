// The tables shots: for the landing page, staged row changes and the SQL a commit runs, the cascade-delete preview,
// and one filtered and sorted grid three ways: the grid alone, a JSON value in the cell viewer, and Export open; for
// the docs, a table's tab with its parts numbered, a column's filter, the Insert drawer, the Import dialog, and the
// landing's staged changes and cascade preview framed as the docs draw them. Nothing here is committed or imported.
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Locator, type Page } from "@playwright/test";
import { dialogBox, settledBox, type Shot, type Stage, unfocus } from "./stage.ts";

const header = (page: Page, column: string) =>
  page.getByRole("columnheader", { name: new RegExp(`^${column}\\b`) });

// An item of the menu at the end of a column's header: Sort descending, Hide column.
async function columnMenu(page: Page, column: string, item: string) {
  const head = header(page, column);
  await head.locator("[part~='column-menu-button']").click();
  await head.getByRole("menuitem", { name: item }).click();
}

// The grid has more columns than a window shows whole: the ones a picture can spare leave it by their own menus.
export async function hide(page: Page, ...columns: string[]) {
  for (const column of columns) {
    await columnMenu(page, column, "Hide column");
    await header(page, column).waitFor({ state: "detached" });
  }
  await toFirstColumn(page);
}

// A menu of a column or a cell scrolls the grid to it: the grid goes back to its first column.
export async function toFirstColumn(page: Page) {
  const grid = page.getByRole("grid", { name: /^Rows of / });
  const first = grid.getByRole("columnheader").first();
  await expect(async () => {
    const box = (await grid.boundingBox())!;
    await page.mouse.move(box.x + 300, box.y + 100);
    await page.mouse.wheel(-2000, 0);
    await expect(first).toBeInViewport({ ratio: 1, timeout: 500 });
    expect((await first.boundingBox())!.x).toBeGreaterThanOrEqual(box.x);
  }).toPass();
}

// A column is given a width by dragging its resize handle, as a hand would. The grid holds each to a least width
// of its header's (8 px a letter of its name, and 140).
async function widen(page: Page, column: string, width: number) {
  const head = header(page, column);
  const handle = await head.locator("[part~='resize-handle']").boundingBox();
  const cell = await head.boundingBox();
  if (!handle || !cell) throw new Error(`${column} has no resize handle`);
  const x = handle.x + handle.width / 2;
  const y = handle.y + handle.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + width - cell.width, y, { steps: 4 });
  await page.mouse.up();
}

// The last column the grid shows is drawn out to the grid's right edge.
async function reach(page: Page, column: string) {
  const grid = await page.getByRole("grid", { name: /^Rows of / }).boundingBox();
  const cell = await header(page, column).boundingBox();
  if (!grid || !cell) throw new Error(`nothing is drawn for the grid or ${column}`);
  await widen(page, column, grid.x + grid.width - cell.x);
}

// A column is widened until the one after it, which the grid's right edge cuts, starts at that edge.
async function push(page: Page, column: string, next: string) {
  const grid = await page.getByRole("grid", { name: /^Rows of / }).boundingBox();
  const cell = await header(page, column).boundingBox();
  const cut = await header(page, next).boundingBox();
  if (!grid || !cell || !cut)
    throw new Error(`nothing is drawn for the grid, ${column}, or ${next}`);
  await widen(page, column, cell.width + grid.x + grid.width - cut.x);
}

// A close-up of a grid's columns from first to last, with a margin either side, cut from the top of its header to
// the foot of the row the scene answers, so its top and bottom are the grid's own rules and no row is cut.
function gridCloseUp(
  name: string,
  viewport: Shot["viewport"],
  first: string,
  last: string,
  scene: (stage: Stage) => Promise<Locator>,
): Shot {
  const shot: Shot = {
    name,
    viewport,
    scene: async (stage) => {
      const row = await scene(stage);
      await stage.settled();
      const from = await settledBox(header(stage.page, first));
      const to = await settledBox(header(stage.page, last));
      const foot = await settledBox(row);
      const x = Math.floor(from.x - 12);
      const y = Math.floor(from.y);
      shot.clip = {
        x,
        y,
        width: Math.ceil(to.x + to.width + 12) - x,
        height: Math.ceil(foot.y + foot.height) - y,
      };
    },
  };
  return shot;
}

// The rows are filtered by a condition typed in the WHERE box, and the count beside the toolbar then reads rows.
// The box moves between the toolbar and a row of its own as the pane's width changes, as when the sidebar goes,
// and an Enter pressed as it moves can be lost: it is typed and pressed again until the count shows.
async function filter(page: Page, condition: string, rows: string) {
  const where = page.getByRole("textbox", { name: "WHERE clause" });
  const count = page.locator(".rows-total").getByText(rows, { exact: true });
  await expect(async () => {
    await where.fill(condition);
    await where.press("Enter");
    await expect(count).toBeVisible({ timeout: 2000 });
  }).toPass();
}

// app.users' Insert drawer with a new person at Hartwell Freight typed into it: her account, address, and name.
async function newPerson(page: Page) {
  await page.getByRole("button", { name: "Insert", exact: true }).click();
  const insert = page.locator("wa-drawer").filter({ hasText: "Insert into app.users" });
  const field = (column: string) => insert.getByRole("textbox", { name: `${column} value` });
  await field("account_id").fill("1");
  await field("email").fill("lena.okafor@hartwell-freight.example.com");
  await field("name").fill("Lena Okafor");
  return { insert, field };
}

// Hartwell Freight's six users with one promoted, one added, and one who never signed in removed, none of it
// committed. The grid shows the columns the window has room for, each wide enough for its values.
async function staged(
  stage: Stage,
  sidebar: boolean,
  hidden: string[],
  widths: Record<string, number>,
) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "users");
  if (!sidebar) await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await filter(page, "account_id = 1", "6");
  await hide(page, ...hidden);
  for (const [column, width] of Object.entries(widths)) await widen(page, column, width);

  const row = (name: string) => page.getByRole("row").filter({ hasText: name });
  await row("Tobias Engel").getByText("viewer", { exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "Edit value…" }).click();
  const viewer = page.locator("wa-drawer.cell-viewer");
  await viewer.getByRole("textbox").fill("admin");
  await viewer.getByRole("button", { name: "Save" }).click();
  await row("Tobias Engel").getByText("admin", { exact: true }).waitFor();

  // The new row names what a person would type, and leaves the rest to the table's defaults: with last_seen_at
  // among them its INSERT is one line of the statements' box.
  const { insert, field } = await newPerson(page);
  await field("role").fill("member");
  await insert.getByRole("combobox", { name: "How last_seen_at is filled" }).click();
  await page.getByRole("option", { name: "Default", exact: true }).click();
  await insert.getByRole("button", { name: "Insert row" }).click();
  await row("Lena Okafor").waitFor();

  await row("Chiara Adeyemi").getByText("member", { exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "Delete row" }).click();
  const bar = page.getByRole("region", { name: "Pending changes" });
  await bar.getByText("3 pending changes", { exact: true }).waitFor();
  return bar;
}

// The events whose JSON has a theme, the status pages published, by a WHERE only PostgreSQL reads, newest first, with
// the sidebar put away: the grid the section's three frames share, so only the drawer and the menu tell them apart.
// The window is as narrow as holds the condition box in the toolbar's row, once the sidebar is away: the box moves
// there when the pane widens, and is typed in after it has.
async function events(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "events");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await page.locator(".rows-filter-row").waitFor({ state: "detached" });
  await filter(page, "properties ? 'theme'", "1,974");
  await hide(page, "account_id", "user_id");
  await widen(page, "properties", 388);
  await columnMenu(page, "occurred_at", "Sort descending");
  await event(page, "35,623").waitFor();
}

// An event's JSON in the grid. The viewer opens the twelfth row's, whose host is short enough to stay on one line of
// the viewer.
const event = (page: Page, id: string) =>
  page
    .getByRole("row")
    .filter({ hasText: id })
    .getByRole("gridcell", { name: /status\./ });

// The grid ends under its twelfth row.
const EVENTS_VIEWPORT = { width: 1024, height: 664 };

// Hartwell Freight marked for deletion, the commit the database refused, and what the delete would reach. The
// button that would delete it all is never pressed.
async function cascade(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await stage.table("app", "accounts");
  await hide(page, "slug", "status_page_host", "created_at", "churned_at");
  await widen(page, "name", 224);
  await widen(page, "country", 196);
  await widen(page, "billing_email", 400);
  await page
    .getByRole("row")
    .filter({ hasText: "Hartwell Freight" })
    .getByText("Hartwell Freight", { exact: true })
    .click({ button: "right" });
  await page.getByRole("menuitem", { name: "Delete row" }).click();
  const bar = page.getByRole("region", { name: "Pending changes" });
  await bar.getByRole("button", { name: "Commit", exact: true }).click();
  await bar.getByText("Nothing was changed").waitFor();
  await bar.getByRole("button", { name: "Show what depends on these rows" }).click();
  await bar.getByRole("button", { name: /^Commit, deleting all/ }).waitFor();
}

// A file of Hartwell Freight's people from another tool, to import into app.users: its name column is full_name,
// which the table calls name, and its team column the table has no place for.
const PEOPLE = `account_id,email,full_name,role,team
1,lena.okafor@hartwell-freight.example.com,Lena Okafor,member,Logistics
1,ravi.menon@hartwell-freight.example.com,Ravi Menon,admin,Platform
1,sofia.lindqvist@hartwell-freight.example.com,Sofia Lindqvist,viewer,Finance
1,tomas.novak@hartwell-freight.example.com,Tomas Novak,member,Logistics
1,amara.diallo@hartwell-freight.example.com,Amara Diallo,billing,Finance
1,jonah.whitfield@hartwell-freight.example.com,Jonah Whitfield,member,Platform
`;

const openDrawer = (page: Page) => page.locator("wa-drawer[open] [part~='dialog']");

export const shots: Shot[] = [
  {
    // The window ends under the grid's tenth row, and on the edge of slug, which is widened until country, the next
    // column, starts where the grid ends. Table actions is open over the condition box's end and the toolbar's, so
    // the box is numbered at its WHERE and the toolbar at Insert, its first control.
    name: "table-tab",
    viewport: { width: 1024, height: 640 },
    pins: {
      // The row's icon and the field's box, not their words, so the pin on each corner leaves the words in sight.
      catalog: (page) =>
        page
          .getByRole("navigation", { name: "Database catalog" })
          .locator('wa-tree-item[data-name="accounts"] .catalog-icon'),
      views: (page) => page.getByRole("tablist", { name: "Rows or structure" }),
      estimate: (page) => page.getByTitle("The planner's estimate"),
      where: (page) => page.locator(".rows-filter wa-input"),
      toolbar: (page) =>
        page.getByRole("toolbar", { name: "Rows" }).getByRole("button", { name: "Insert" }),
      actions: (page) => page.getByRole("button", { name: "Table actions" }),
    },
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod", "app");
      await stage.table("app", "accounts");
      await push(page, "slug", "country");
      await page.getByRole("button", { name: "Table actions" }).click();
      await page.getByRole("menuitem", { name: /^Query this table/ }).waitFor();
    },
  },
  // The funnel of check_rollups' p95_ms, the slow days' latency, open on a range of one to two seconds, over the
  // headers from failures to p95_ms and the rows the range keeps. With the sidebar away and monitor_id and region
  // hidden the grid fits the window, so it never scrolls sideways to the focused field.
  gridCloseUp(
    "table-column-filter",
    { width: 1024, height: 640 },
    "failures",
    "p95_ms",
    async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod", "app");
      await stage.table("app", "check_rollups");
      await page.getByRole("button", { name: "Sidebar", exact: true }).click();
      await hide(page, "monitor_id", "region");
      await page.getByRole("button", { name: "Filter by p95_ms" }).click();
      const popover = page.locator("wa-popover.filter-panel[open]");
      // The panel gives its first field the focus once it has opened, which is waited for, so the focus is not taken
      // back after it is let go. Both fields are in the grid's shadow root, where blur() on the page's own focused
      // element does not reach.
      await page.waitForFunction(
        () => document.activeElement?.shadowRoot?.activeElement?.tagName === "WA-INPUT",
      );
      await popover.getByRole("spinbutton", { name: "Min" }).fill("1000");
      await popover.getByRole("spinbutton", { name: "Max" }).fill("2000");
      await page.locator(".rows-total").getByText("8,990", { exact: true }).waitFor();
      await page.evaluate(() => {
        let focused = document.activeElement;
        while (focused?.shadowRoot?.activeElement) focused = focused.shadowRoot.activeElement;
        (focused as HTMLElement | null)?.blur();
      });
      return page.getByRole("row").nth(9);
    },
  ),
  {
    // The drawer whole, in a window as tall as its seven fields: a new person at Hartwell Freight, typed, with the
    // rest left to the table.
    name: "table-insert",
    viewport: { width: 1024, height: 724 },
    clip: openDrawer,
    scene: async (stage) => {
      const { page } = stage;
      await stage.workspace("acme-prod", "app");
      await stage.table("app", "users");
      await newPerson(page);
      await unfocus(page);
    },
  },
  {
    // The dialog in a window as short as its second and third steps, scrolled to them: the file chosen above them
    // is named in the second's head. Its columns are matched, full_name taken by hand for name and team left out.
    name: "table-import",
    viewport: { width: 1024, height: 750 },
    scene: async (stage) => {
      const { page, app } = stage;
      const file = join(app.dir, "hartwell-freight-people.csv");
      writeFileSync(file, PEOPLE);
      await stage.workspace("acme-prod", "app");
      await stage.table("app", "users");
      await page.getByRole("button", { name: "Import", exact: true }).click();
      const dialog = page.locator("wa-dialog[open]");
      await dialog.locator("wa-file-input input[type=file]").setInputFiles(file);
      await dialog.getByRole("combobox", { name: "full_name", exact: true }).click();
      await page.getByRole("option", { name: "name", exact: true }).click();
      await dialog.getByRole("cell", { name: "Lena Okafor" }).waitFor();
      await unfocus(page);
      await stage.settled();
      await dialog
        .locator(".import-step")
        .nth(1)
        .evaluate((step) => {
          const body = step.closest("wa-dialog")!.shadowRoot!.querySelector("[part~='body']")!;
          const above = step.getBoundingClientRect().top - body.getBoundingClientRect().top;
          body.scrollTop += above - parseFloat(getComputedStyle(body).paddingTop);
        });
    },
    clip: dialogBox,
  },
  {
    // The landing's tables-sql at the docs' width: with the sidebar away, the grid's id, email, name, and role end
    // on the window's edge, role drawn out to it.
    name: "pending-changes",
    viewport: { width: 1024, height: 661 },
    scene: async (stage) => {
      const bar = await staged(stage, false, ["account_id", "last_seen_at", "created_at"], {
        email: 420,
        name: 240,
      });
      await reach(stage.page, "role");
      await bar.getByRole("button", { name: "SQL" }).click();
      await bar.getByLabel("Statements of the pending changes").waitFor();
    },
  },
  {
    // The landing's tables-cascade-list beside the sidebar, so the bar is as narrow as a docs page draws it whole.
    name: "cascade-delete",
    viewport: { width: 1000, height: 1340 },
    clip: (page) => page.getByRole("region", { name: "Pending changes" }),
    scene: cascade,
  },
  {
    // As short as the catalog beside it allows: five columns end on the window's edge.
    name: "tables-staged",
    viewport: { width: 1280, height: 640 },
    scene: async (stage) => {
      await staged(stage, true, ["account_id", "email"], { name: 192 });
    },
  },
  {
    // The same changes with the sidebar hidden, so the pane is as wide as the window: the email column fits, and
    // so does the INSERT, on one line of the box of statements.
    name: "tables-sql",
    viewport: { width: 1280, height: 661 },
    scene: async (stage) => {
      const bar = await staged(stage, false, ["account_id", "created_at"], {
        email: 408,
        name: 250,
        role: 200,
      });
      await bar.getByRole("button", { name: "SQL" }).click();
      await bar.getByLabel("Statements of the pending changes").waitFor();
    },
  },
  {
    // The bar may take six tenths of the rows' panel: at this height the whole preview shows without scrolling,
    // and the grid above it ends under its eighth row.
    name: "tables-cascade",
    viewport: { width: 1280, height: 1312 },
    scene: async (stage) => {
      await cascade(stage);
    },
  },
  {
    // The preview alone, for where the whole window is too tall or drawn too small to read.
    name: "tables-cascade-list",
    viewport: { width: 1280, height: 1312 },
    clip: (page) => page.getByRole("region", { name: "Pending changes" }),
    scene: async (stage) => {
      await cascade(stage);
    },
  },
  {
    name: "tables-filter",
    viewport: EVENTS_VIEWPORT,
    scene: events,
  },
  {
    name: "tables-json",
    viewport: EVENTS_VIEWPORT,
    scene: async (stage) => {
      const { page } = stage;
      await events(stage);
      await event(page, "35,433").click();
      const viewer = page.locator("wa-drawer.cell-viewer");
      await viewer.locator(".cm-line").first().waitFor();
      // The components array folded, from the arrow beside its first line: the last of the three that fold.
      await viewer.locator(".cm-foldGutter span[title='Fold line']").nth(2).click();
      await viewer.locator(".cm-foldPlaceholder").waitFor();
      // The caret starts beside the value's first brace, which the editor then boxes with its match: it goes to the
      // end of the host's line, and the editor gives up the focus so no caret is drawn.
      await viewer.locator(".cm-line").nth(1).click();
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
    },
  },
  {
    name: "tables-export",
    viewport: EVENTS_VIEWPORT,
    scene: async (stage) => {
      const { page } = stage;
      await events(stage);
      await page.getByRole("button", { name: "Export", exact: true }).click();
      await page.getByRole("menuitem", { name: "Copy as Markdown" }).waitFor();
    },
  },
];
