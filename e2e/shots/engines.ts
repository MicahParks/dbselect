// The shots of a database's own screens: the connect screen's saved connections across engines, a MongoDB
// collection's documents and a find in a query tab, a Redis database's keys and a command in a query tab, and
// ClickHouse's create options on New table, which creates nothing.
import { expect, type Page } from "@playwright/test";
import { cuts, drag, split } from "./charts.ts";
import { closeUp } from "./editor.ts";
import type { Config } from "./config.ts";
import { type Shot, type Stage, unfocus } from "./stage.ts";

async function savedConnections(page: Page) {
  await page.goto("/connect");
  await page.getByRole("heading", { name: "Connect to a database" }).waitFor();
  await page.locator(".connection-new").waitFor();
}

async function collection(stage: Stage) {
  await stage.workspace("events");
  await stage.table("acme", "events");
}

async function keyspace(stage: Stage) {
  await stage.workspace("sessions");
  await stage.table("2", "keys");
  // SCAN's order changes with each start of the server; sorted by key, the rows' does not.
  await stage.page.getByRole("columnheader", { name: /^key/ }).click();
}

const header = (page: Page, column: string) =>
  page
    .locator("wa-data-grid [part~='header-cell']")
    .filter({ has: page.getByText(column, { exact: true }) });

// A column's width moved by dx, by its resize handle.
const resize = (page: Page, column: string, dx: number) =>
  drag(page, header(page, column).locator("[part~='resize-handle']"), dx, 0);

// The grid's right edge brought onto a column's: the column it cut into starts there, the one before it widened.
async function endBefore(page: Page, before: string, cut: string) {
  const { width } = (await header(page, cut).boundingBox())!;
  const { column } = await cuts(page);
  await resize(page, before, width - column);
}

// The grid's right edge brought onto the end of the column it cuts into, the columns before it narrowed in turn, to
// no less than the grid lets them: their header's eight pixels a letter and 140. A drag past that ends off the
// handle, which the grid takes for a click on the header, and sorts by.
async function endAfter(page: Page, ...narrowed: string[]) {
  let { column: over } = await cuts(page);
  for (const column of narrowed) {
    const { width } = (await header(page, column).boundingBox())!;
    const by = Math.min(over, Math.floor(width - (column.length * 8 + 140)));
    if (by > 0) await resize(page, column, -by);
    over -= by;
  }
  if (over > 0) throw new Error(`the grid still ends ${over}px short of a column's end`);
}

// The window a query tab's close-up is taken in: with the sidebar open, the pane is as wide as a docs page's
// picture.
const PANE = { width: 1000, height: 600 };

// The webhook deliveries a customer's endpoint failed, the most retried first: a find of mongosh's shape over
// lines, its three fields as narrow as leaves the pane room for all of them, the nested one as JSON.
const FIND = `db.webhook_deliveries.find(
  {"response.status": {$gte: 500}},
  {_id: 0, event: 1, attempt: 1, "response.status": 1}
).sort({attempt: -1, _id: -1})`;

// The feature flags every account sees, a hash: its reply is a field and a value a row.
const HGETALL = `# The flags every account sees
HGETALL config:feature-flags`;

// The query pane's close-up: its tabs over it, its toolbar, the editor this tall, and the result's grid to a row.
// The cursor goes back to the text's start, where it touches no bracket, whose match the editor would mark.
async function queryTab(
  stage: Stage,
  connection: "events" | "sessions",
  text: string,
  editor: number,
) {
  const { page } = stage;
  await stage.workspace(connection);
  await stage.query(text);
  await split(page, editor);
  await page
    .locator(".query-pane")
    .getByRole("textbox", { name: /editor$/ })
    .press("ControlOrMeta+Home");
  await unfocus(page);
  return [page.getByRole("navigation", { name: "Open tabs" }), page.locator(".query-pane")];
}

// The compose ClickHouse in place of Acme's analytics, by its test login: the dialog only asks the server how it
// would write the statement, and creates nothing.
const CLICKHOUSE = {
  host: "localhost",
  port: 9001,
  database: "dbselect",
  username: "dbselect",
  password: "dbselect",
};

// Acme's check results as ClickHouse would keep them, the first column the dialog's key: sorted by monitor and
// time, a partition a month. Short names keep the keys whole in their fields.
const CHECK_RESULTS = [
  ["monitor_id", "UInt32"],
  ["ts", "DateTime"],
  ["region", "LowCardinality(String)"],
  ["latency_ms", "UInt32"],
] as const;

async function checkResults(stage: Stage) {
  const { page } = stage;
  await stage.workspace("analytics");
  await page.getByRole("button", { name: "New table" }).click();
  const dialog = page.locator("wa-dialog.new-table[open]");
  await dialog.getByRole("textbox", { name: "Table name" }).fill("check_results");
  for (const [i, [name, type]] of CHECK_RESULTS.entries()) {
    const of = i === 0 ? "" : ` of column ${i + 1}`;
    const named = dialog.getByRole("textbox", { name: `Name${of}`, exact: true });
    if (i > 0) {
      await dialog.getByRole("button", { name: "Add column" }).click();
      // A column added takes the focus a frame later, and a fill begun before then would type into its name.
      await expect(named).toBeFocused();
      // ClickHouse's columns are seldom Nullable, and one in a sorting or a partition key cannot be.
      await dialog.locator("wa-checkbox", { hasText: "NULL" }).nth(i).click();
    }
    await named.fill(name);
    await dialog.getByRole("textbox", { name: `Type${of}`, exact: true }).fill(type);
  }
  const fold = dialog.locator("wa-details.create-fold");
  await fold.getByText("Create options", { exact: true }).click();
  await dialog.getByRole("combobox", { name: "Engine" }).fill("MergeTree");
  await dialog.getByRole("textbox", { name: "Order by" }).fill("(monitor_id, ts)");
  await dialog.getByRole("textbox", { name: "Partition by" }).fill("toYYYYMM(ts)");
  const statement = dialog.getByLabel("Statement");
  await statement.getByText("PARTITION BY toYYYYMM(ts)").waitFor();
  await unfocus(page);
  return fold;
}

export const shots: Shot[] = [
  {
    name: "connect-screen",
    viewport: { width: 1280, height: 1176 },
    scene: ({ page }) => savedConnections(page),
  },
  {
    // The screen whole, from the app's bar to the license under the cards.
    name: "saved-connections",
    viewport: { width: 1024, height: 1157 },
    scene: ({ page }) => savedConnections(page),
  },
  {
    name: "engine-mongodb",
    // The grid ends on the payload column's edge and under its sixteenth row.
    viewport: { width: 1248, height: 791 },
    scene: collection,
  },
  {
    // The grid ends under its fifteenth row, and on account's edge, widened over what the window shows of payload.
    name: "mongodb-collection",
    viewport: { width: 1024, height: 799 },
    scene: async (stage) => {
      await collection(stage);
      await endBefore(stage.page, "account", "payload");
    },
  },
  {
    name: "engine-redis",
    // The keys table's five columns whole, and the demo's sixteen keys, which are every key there is.
    viewport: { width: 1300, height: 791 },
    scene: keyspace,
  },
  {
    // The grid ends under its fifteenth row, and on size's edge, type and key narrowed to bring it there.
    name: "redis-keyspace",
    viewport: { width: 1024, height: 799 },
    scene: async (stage) => {
      await keyspace(stage);
      await endAfter(stage.page, "type", "key");
    },
  },
  // The editor holds the find's four lines.
  closeUp("mongodb-query", PANE, 0, (stage) => queryTab(stage, "events", FIND, 120)),
  // As short as a desktop window is, 30rem, with the editor drawn down until the hash's five fields end at the foot.
  closeUp("redis-console", { ...PANE, height: 480 }, 0, (stage) =>
    queryTab(stage, "sessions", HGETALL, 84),
  ),
  // The fold alone, in the narrowest window that draws its three options side by side: the dialog is as wide as the
  // window less its margins, and a window narrower than 56rem is the compact one, so no desktop window draws the
  // fold within a docs page's 736 pixels. The window is tall enough to hold the dialog unscrolled. The close-up
  // measures its frame into the shot it makes, which takes the engine and the config besides.
  Object.assign(
    closeUp("clickhouse-create-options", { width: 932, height: 1500 }, 16, async (stage) => [
      await checkResults(stage),
    ]),
    {
      engines: ["clickhouse"],
      config: (config: Config) => ({
        ...config,
        connections: config.connections.map((c) =>
          c.name === "analytics" ? { ...c, ...CLICKHOUSE } : c,
        ),
      }),
    },
  ),
];
