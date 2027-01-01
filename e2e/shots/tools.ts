// The shots of the database tools: a schema compare of Acme's staging server against production, with the
// statements its checked differences come to and Apply's confirmation of a drop, a data compare of the two, and the
// Dump and Restore dialogs filled in, each run by the database's own tool. Nothing is applied, dumped, or restored.
import { fileURLToPath } from "node:url";
import { checkedChanges, connectionMenu, toolDialog } from "../tests/screens.ts";
import { pick } from "./charts.ts";
import type { Config, ConnectionName } from "./config.ts";
import { STAGING } from "./demo.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

// acme-staging opens the staging server's database, whose app schema is a release ahead of production's.
export function staging(config: Config): Config {
  return {
    ...config,
    connections: config.connections.map((c) =>
      c.name === "acme-staging" ? { ...c, database: STAGING } : c,
    ),
  };
}

// The tools PostgreSQL dumps and restores with, each a script that runs it from the server's image: none is
// installed on the machine the pictures are taken on.
const TOOLS = fileURLToPath(new URL("../../dev/tools/", import.meta.url));

function tools(config: Config): Config {
  return {
    ...config,
    toolPaths: Object.fromEntries(
      ["pg_dump", "pg_restore", "psql"].map((tool) => [tool, TOOLS + tool]),
    ),
  };
}

// The dump the two dialogs name: production's database on its last day, in pg_dump's custom format.
const FILE = "~/backups/acme-2026-10-31.dump";

// The dialog of a database tool, from a connection's workspace, once it has found its tools, FILE typed in it.
async function toolScene(stage: Stage, connection: ConnectionName, item: "Dump…" | "Restore…") {
  const { page } = stage;
  await stage.workspace(connection);
  const dialog = await toolDialog(page, item);
  await dialog.getByRole("list", { name: "The database's tools" }).waitFor();
  await dialog.getByRole("textbox", { name: /^File/ }).fill(FILE);
  await unfocus(page);
}

// A schema of staging's compared with production's, in production's workspace, since Apply changes the target.
async function sides(stage: Stage, item: "Compare schemas…" | "Compare data…", schema: string) {
  const { page } = stage;
  await stage.workspace("acme-staging");
  await stage.workspace("acme-prod");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await connectionMenu(page, item);
  await page.waitForURL(/\/compare\?/);
  // A connection's option names its database after it.
  await page.getByRole("combobox", { name: "Source connection" }).click();
  await page.getByRole("option", { name: /^acme-staging\b/ }).click();
  if (schema !== "app") await pick(page, "Target schema", schema);
  await pick(page, "Source schema", schema);
}

async function compare(stage: Stage) {
  await sides(stage, "Compare schemas…", "app");
  await stage.page.getByRole("list", { name: "Differences", exact: true }).waitFor();
}

// The rows of a schema compared, table by table, once every table is read.
async function compareRows(stage: Stage, schema: string) {
  const { page } = stage;
  await sides(stage, "Compare data…", schema);
  await page.getByRole("button", { name: /^Compare \d+ tables$/ }).click();
  await page.getByRole("list", { name: "Tables that differ" }).waitFor();
  await page.getByRole("region", { name: "Checked rows" }).waitFor();
}

async function plansCompared(stage: Stage) {
  const { page } = stage;
  await compareRows(stage, "billing");
  await page.getByRole("button", { name: "Rows of plans" }).click();
  const rows = page.getByRole("group", { name: "Rows of plans", exact: true });
  await rows.getByText("Updates", { exact: true }).click();
  await rows.getByRole("table", { name: "Updates of plans" }).waitFor();
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    // The sidebar is put away so each difference has its line. At this height the seven end just above the bar, the
    // drop of status_page_host among them unchecked, as a drop starts.
    name: "compare-tab",
    viewport: { width: 1024, height: 740 },
    config: staging,
    scene: async (stage) => {
      await compare(stage);
      await unfocus(stage.page);
    },
  },
  {
    // The same compare for the site, with what each checked change blocks and the SQL of them all.
    name: "compare-locks-window",
    viewport: { width: 1280, height: 960 },
    config: staging,
    scene: async (stage) => {
      await compare(stage);
      await stage.page.getByRole("button", { name: "SQL", exact: true }).click();
      await unfocus(stage.page);
    },
  },
  {
    // The drop of status_page_host is checked, so the confirmation names the column whose data it removes.
    name: "compare-apply",
    viewport: { width: 1024, height: 900 },
    config: staging,
    scene: async (stage) => {
      const { page } = stage;
      await compare(stage);
      await page.getByRole("checkbox", { name: /^Drop column status_page_host/ }).press("Space");
      await checkedChanges(page)
        .getByRole("button", { name: /^Apply/ })
        .click();
      await page
        .locator("wa-dialog[open]")
        .getByRole("button", { name: /^Apply \d+ changes/ })
        .waitFor();
    },
    clip: dialogBox,
  },
  {
    // Staging's plans, a release ahead: one more and two changed, whose changed columns alone are drawn.
    name: "data-compare",
    viewport: { width: 1024, height: 560 },
    config: staging,
    scene: plansCompared,
  },
  {
    // The same for the site, as wide as its other windows, with the three tables that are the same listed.
    name: "data-compare-window",
    viewport: { width: 1280, height: 720 },
    config: staging,
    scene: async (stage) => {
      const { page } = stage;
      await plansCompared(stage);
      await page.getByRole("button", { name: /tables the same/ }).click();
      await page.getByRole("list", { name: "Tables that are the same" }).waitFor();
      await unfocus(page);
    },
  },
  {
    // The narrowing of monitors, whose every setting has something in it: a column left out and a WHERE a side.
    name: "data-compare-narrow",
    viewport: { width: 1024, height: 1006 },
    config: staging,
    scene: async (stage) => {
      const { page } = stage;
      await sides(stage, "Compare data…", "app");
      await page.getByRole("searchbox", { name: "Filter the tables" }).fill("monitors");
      await page.getByRole("button", { name: /^Narrow monitors/ }).click();
      const narrowing = page.getByRole("group", { name: "Narrowing of monitors", exact: true });
      await narrowing.getByRole("textbox", { name: "Source rows where" }).fill("account_id <= 40");
      await narrowing.getByRole("textbox", { name: "Target rows where" }).fill("account_id <= 40");
      await unfocus(page);
    },
  },
  {
    // Production's four newest API keys, which staging lacks, checked to be deleted.
    name: "data-compare-apply",
    viewport: { width: 1024, height: 900 },
    config: staging,
    scene: async (stage) => {
      const { page } = stage;
      await compareRows(stage, "app");
      await page.getByRole("checkbox", { name: "4 deletes from api_keys" }).press("Space");
      await page
        .getByRole("region", { name: "Checked rows" })
        .getByRole("button", { name: /^Apply/ })
        .click();
      await page
        .locator("wa-dialog[open]")
        .getByRole("textbox", { name: /^Type api_keys / })
        .waitFor();
    },
    clip: dialogBox,
  },
  {
    // Production's whole database with its defaults, to a file under the home directory, in a window taller than
    // the dialog so none of it scrolls.
    name: "dump-dialog",
    viewport: { width: 1024, height: 1000 },
    config: tools,
    scene: (stage) => toolScene(stage, "acme-prod", "Dump…"),
    clip: dialogBox,
  },
  {
    // That file restored into staging, the dialog's own target, with All or nothing as it starts, in a window
    // taller than the dialog.
    name: "restore-dialog",
    viewport: { width: 1024, height: 1000 },
    config: (config) => tools(staging(config)),
    scene: (stage) => toolScene(stage, "acme-staging", "Restore…"),
    clip: dialogBox,
  },
];
