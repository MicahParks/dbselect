// The shots of the database tools: a schema compare of Acme's staging server against production, with the
// statements its checked differences come to and Apply's confirmation of a drop, and the Dump and Restore dialogs
// filled in, each run by the database's own tool. Nothing is applied, dumped, or restored.
import { fileURLToPath } from "node:url";
import { checkedChanges, connectionMenu, toolDialog } from "../tests/screens.ts";
import { pick } from "./charts.ts";
import type { Config, ConnectionName } from "./config.ts";
import { STAGING } from "./demo.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

// acme-staging opens the staging server's database, whose app schema is a release ahead of production's.
function staging(config: Config): Config {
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

// staging's app schema compared with production's, in production's workspace, since Apply changes the target.
async function compare(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-staging");
  await stage.workspace("acme-prod");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await connectionMenu(page, "Compare schemas…");
  await page.waitForURL(/\/compare\?/);
  // A connection's option names its database after it.
  await page.getByRole("combobox", { name: "Source connection" }).click();
  await page.getByRole("option", { name: /^acme-staging\b/ }).click();
  await pick(page, "Source schema", "app");
  await page.getByRole("list", { name: "Differences", exact: true }).waitFor();
}

export const shots: Shot[] = [
  {
    // The sidebar is put away so the statements' lines fit the bar's SQL. At this height the seven differences end
    // just above the bar, the drop of status_page_host among them unchecked, as a drop starts.
    name: "compare-tab",
    viewport: { width: 1024, height: 1000 },
    config: staging,
    scene: async (stage) => {
      const { page } = stage;
      await compare(stage);
      const bar = checkedChanges(page);
      await bar.getByRole("button", { name: "SQL", exact: true }).click();
      await bar.getByLabel("Statements of the checked changes").waitFor();
      await unfocus(page);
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
