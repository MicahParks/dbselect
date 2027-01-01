// The shots of what a schema or a dashboard becomes outside the app, and of a schema drawn: the page Document schema
// writes and a dashboard's HTML file, each open in a browser with no server; a schema as DBML, going out and as a
// compare's source; and Design on the ER diagram with a table drawn into it. Nothing drawn here is applied.
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import type { Page } from "@playwright/test";
import { connectionMenu, flip, openDialog, searchPalette } from "../tests/screens.ts";
import { HOME } from "./app.ts";
import { pick, saved } from "./charts.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";

async function diagramOf(stage: Stage, schema = "app") {
  const { page } = stage;
  await stage.workspace("acme-prod", schema);
  await connectionMenu(page, "ER diagram");
  await page.waitForURL(new RegExp(`/er/${schema}$`));
  const diagram = page.getByRole("group", { name: `ER diagram of ${schema}` });
  await diagram.waitFor();
  return diagram;
}

async function exported(page: Page, item: string) {
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: item }).click();
}

// The app schema's document, written to a file and opened as a browser opens it from disk.
async function documented(stage: Stage) {
  const { page, app } = stage;
  await diagramOf(stage);
  await exported(page, "Document schema…");
  const dialog = openDialog(page, "Document app");
  await dialog.getByRole("textbox", { name: /^File/ }).fill(join(HOME, "app-schema.html"));
  await dialog.getByRole("button", { name: "Document", exact: true }).click();
  await dialog.getByText(/documents \d+ tables/).waitFor();
  await page.goto(pathToFileURL(join(app.dir, "app-schema.html")).href);
}

async function dashboardFile(stage: Stage) {
  const { page, app } = stage;
  await stage.workspace("acme-prod");
  await saved(stage, "Dashboards", "Reliability");
  await page.locator("article.tile wa-chart canvas").nth(4).waitFor();
  await stage.settled();
  await page.getByRole("button", { name: "Export as HTML…" }).click();
  const download = page.waitForEvent("download");
  await page
    .locator("wa-dialog[open]")
    .getByRole("button", { name: "Export", exact: true })
    .click();
  const file = join(app.dir, "Reliability.html");
  await (await download).saveAs(file);
  await page.goto(pathToFileURL(file).href);
}

// Design on, with a table for monitors' maintenance windows and its key to monitors staged.
async function designed(stage: Stage, around = "monitors", drawn = 5) {
  const { page } = stage;
  const diagram = await diagramOf(stage);
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await pick(page, "Center on", around);
  await page.getByText(`${drawn} of 9 tables`).waitFor();
  await flip(page, "Design");
  await page.getByRole("button", { name: "Add table" }).last().click();
  const panel = page.getByRole("complementary", { name: "Table design" });
  await panel.getByLabel("Table name").fill("maintenance_windows");
  for (const [name, type] of [
    ["monitor_id", "bigint"],
    ["starts_at", "timestamptz"],
    ["ends_at", "timestamptz"],
  ] as const) {
    await panel.getByLabel("Name of new column").fill(name);
    await panel.getByLabel(`Type of ${name}`).fill(type);
  }
  await panel.getByLabel("Type of ends_at").press("Tab");
  const table = (name: string) => diagram.locator(`[data-table="${name}"]`);
  await page
    .getByRole("button", { name: "Fit", exact: true })
    .click()
    .catch(() => undefined);
  const handle = table("maintenance_windows").getByRole("button", { name: /^Column monitor_id/ });
  await handle.hover();
  await handle.locator(".er-handle-dot").hover();
  await page.mouse.down();
  const end = (await table("monitors").boundingBox())!;
  // On the table's name: on a row, the key would be to that row's column.
  await page.mouse.move(end.x + end.width / 2, end.y + 5, { steps: 8 });
  await page.mouse.up();
  await panel.getByText("monitor_id → monitors (id)", { exact: true }).waitFor();
  const bar = page.getByRole("region", { name: "Pending diagram changes" });
  await bar.getByRole("button", { name: "SQL", exact: true }).click();
  await bar.getByLabel("Statements of the pending diagram changes").waitFor();
  await unfocus(page);
}

// A feature sketched in dbdiagram.io's language: on-call rotations, which production lacks.
const SKETCH = `// On-call rotations: who is paged for an account, and when
Table rotations {
  id bigint [pk, increment]
  account_id bigint [not null, ref: > accounts.id]
  name text [not null]
  timezone text [not null, default: 'UTC']
}

Table shifts [note: 'One person, on call from starts_at until ends_at.'] {
  id bigint [pk, increment]
  rotation_id bigint [not null, ref: > rotations.id]
  user_id bigint [not null, ref: > users.id]
  starts_at timestamptz [not null]
  ends_at timestamptz [not null]

  indexes {
    (rotation_id, starts_at) [name: 'shifts_rotation_idx']
  }
}

Table accounts {
  id bigint [pk]
  on_call_email text
}

Table users {
  id bigint [pk]
  phone text
}
`;

async function sketchCompared(stage: Stage) {
  const { page, app } = stage;
  writeFileSync(join(app.dir, "on-call.dbml"), SKETCH);
  await stage.workspace("acme-prod");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await searchPalette(page, "Compare with a DBML file");
  await page.keyboard.press("Enter");
  const asking = openDialog(page, "Compare with a DBML file");
  await asking.getByRole("textbox", { name: "DBML file's path" }).fill(join(HOME, "on-call.dbml"));
  await asking.getByRole("button", { name: "Compare", exact: true }).click();
  await page.waitForURL(/\/compare\?/);
  await pick(page, "Target schema", "app");
  await page.getByRole("list", { name: "Differences", exact: true }).waitFor();
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    name: "schema-document-window",
    viewport: { width: 1280, height: 720 },
    home: true,
    scene: documented,
  },
  {
    name: "schema-document-dialog",
    viewport: { width: 1024, height: 900 },
    scene: async (stage) => {
      const { page } = stage;
      await diagramOf(stage);
      await exported(page, "Document schema…");
      const file = openDialog(page, "Document app").getByRole("textbox", { name: /^File/ });
      await file.fill(join(HOME, "app-schema.html"));
      await unfocus(page);
    },
    clip: dialogBox,
  },
  {
    name: "dashboard-html-window",
    viewport: { width: 1280, height: 842 },
    scene: dashboardFile,
  },
  {
    name: "er-design-window",
    viewport: { width: 1280, height: 860 },
    scene: (stage) => designed(stage),
  },
  {
    name: "er-design",
    viewport: { width: 1024, height: 860 },
    scene: (stage) => designed(stage, "check_rollups", 2),
  },
  {
    name: "dbml-export",
    viewport: { width: 1024, height: 900 },
    scene: async (stage) => {
      await diagramOf(stage);
      await exported(stage.page, "Export schema as DBML…");
      await openDialog(stage.page, "Export app as DBML")
        .getByText(/^\d+ tables$/)
        .waitFor();
      await unfocus(stage.page);
    },
    clip: dialogBox,
  },
  {
    name: "dbml-compare-window",
    viewport: { width: 1280, height: 720 },
    home: true,
    scene: sketchCompared,
  },
];
