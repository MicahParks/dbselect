// The shots of a structure or its rows taken somewhere else: a schema compared with a snapshot of it kept in a file, and
// saved to one; and a schema converted from PostgreSQL to MySQL with every row proved, into a database the scene makes
// and drops.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import mysql from "mysql2/promise";
import { connectionMenu, openDialog, searchPalette, toast } from "../tests/screens.ts";
import { HOME } from "./app.ts";
import { pick } from "./charts.ts";
import { withConnection } from "./config.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";
import { staging } from "./tools.ts";

const SNAPSHOT = "acme/db/app.schema.json";

// The Save dialog over staging's app schema, a release ahead of production's, its file named.
async function snapshotDialog(stage: Stage, file: string) {
  const { page } = stage;
  await stage.workspace("acme-staging", "app");
  await connectionMenu(page, "Save schema snapshot…");
  const dialog = openDialog(page, "Save a schema snapshot");
  await pick(page, "Schema", "app");
  await dialog.getByText("10 tables", { exact: true }).waitFor();
  await dialog.getByRole("textbox", { name: "File" }).fill(file);
  return dialog;
}

// A snapshot says when it was taken, on the machine's clock: a morning of the demo's, here.
function takenOn(file: string, day: string) {
  const text = readFileSync(file, "utf8");
  writeFileSync(file, text.replace(/"taken": "[^"]+"/, `"taken": "${day}T09:00:00Z"`));
}

// Production's app schema compared with the file that dialog saves.
async function snapshotCompared(stage: Stage) {
  const { page, app } = stage;
  const file = join(app.dir, SNAPSHOT);
  mkdirSync(dirname(file), { recursive: true });
  const dialog = await snapshotDialog(stage, join(HOME, SNAPSHOT));
  await dialog.getByRole("button", { name: "Save snapshot" }).click();
  await toast(page, "Saved a snapshot of app").waitFor();
  takenOn(file, "2026-10-30");

  await stage.workspace("acme-prod");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await searchPalette(page, "Compare with a schema snapshot");
  await page.keyboard.press("Enter");
  const asking = openDialog(page, "Compare with a schema snapshot");
  await asking.getByRole("textbox", { name: "schema snapshot's path" }).fill(join(HOME, SNAPSHOT));
  await asking.getByRole("button", { name: "Compare", exact: true }).click();
  await page.waitForURL(/\/compare\?/);
  await pick(page, "Target schema", "app");
  await page.getByRole("list", { name: "Differences", exact: true }).waitFor();
  await page.locator("wa-toast-item").first().waitFor({ state: "detached" });
  await unfocus(page);
}

// The MySQL the conversion makes its tables in: a database of its own on the compose server.
const MYSQL = { host: "localhost", port: 3307, user: "root", password: "dbselect" };
const TARGET = "acme_billing";

async function onMySQL(...statements: string[]) {
  const client = await mysql.createConnection(MYSQL);
  try {
    for (const statement of statements) await client.query(statement);
  } finally {
    await client.end();
  }
}

const dropTarget = () => onMySQL(`DROP DATABASE IF EXISTS ${TARGET}`);

const billingMySQL = withConnection({
  name: "billing-mysql",
  engine: "mysql",
  host: "localhost",
  port: MYSQL.port,
  database: TARGET,
  username: "dbselect",
  password: "dbselect",
});

// The billing schema's plan, from production into the empty MySQL database.
async function conversion(stage: Stage) {
  const { page } = stage;
  await dropTarget();
  await onMySQL(`CREATE DATABASE ${TARGET}`, `GRANT ALL ON ${TARGET}.* TO dbselect`);
  await stage.workspace("acme-prod");
  await stage.workspace("billing-mysql");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await connectionMenu(page, "Convert a database…");
  await page.waitForURL(/\/convert/);
  await pick(page, "Source connection", /acme-prod/);
  await pick(page, "Source schema", "billing");
  const bar = page.getByRole("region", { name: "What is converted" });
  await page.getByRole("list", { name: "Tables to convert" }).waitFor();
  await bar.getByRole("button", { name: "Check the values" }).click();
  return bar;
}

async function converted(stage: Stage) {
  const { page } = stage;
  const bar = await conversion(stage);
  await bar.getByRole("button", { name: /^Convert \d tables/ }).click({ timeout: 60_000 });
  await page.getByRole("heading", { name: "Every row arrived" }).waitFor({ timeout: 120_000 });
  await unfocus(page);
}

// Two releases' snapshots compared with no connection, and the dialog that writes their up and down files.
const RELEASES = { before: "acme/db/2026.10.schema.json", after: "acme/db/2026.11.schema.json" };

async function saveRelease(
  stage: Stage,
  connection: string,
  tables: string,
  file: string,
  day: string,
) {
  const { page, app } = stage;
  mkdirSync(dirname(join(app.dir, file)), { recursive: true });
  await stage.workspace(connection, "app");
  await connectionMenu(page, "Save schema snapshot…");
  const dialog = openDialog(page, "Save a schema snapshot");
  await pick(page, "Schema", "app");
  await dialog.getByText(tables, { exact: true }).waitFor();
  await dialog.getByRole("textbox", { name: "File" }).fill(join(HOME, file));
  await dialog.getByRole("button", { name: "Save snapshot" }).click();
  await toast(page, "Saved a snapshot of app").waitFor();
  takenOn(join(app.dir, file), day);
}

async function releases(stage: Stage) {
  const { page } = stage;
  await saveRelease(stage, "acme-prod", "9 tables", RELEASES.before, "2026-10-01");
  await saveRelease(stage, "acme-staging", "10 tables", RELEASES.after, "2026-10-30");
  await page.goto("/connect");
  await page.getByRole("heading", { name: "Connect to a database" }).waitFor();
  await searchPalette(page, "Compare two schema snapshots");
  await page.keyboard.press("Enter");
  for (const [side, title, file] of [
    ["target", "A schema snapshot as the target", RELEASES.before],
    ["source", "Compare with a schema snapshot", RELEASES.after],
  ] as const) {
    await page.getByRole("button", { name: `Choose the ${side}…` }).click();
    const asking = openDialog(page, title);
    await asking.getByRole("textbox", { name: "schema snapshot's path" }).fill(join(HOME, file));
    await asking.getByRole("button", { name: "Compare", exact: true }).click();
    await asking.waitFor({ state: "detached" });
  }
  await page.getByRole("list", { name: "Differences", exact: true }).waitFor();
  await unfocus(page);
}

async function migration(stage: Stage) {
  const { page } = stage;
  await releases(stage);
  await page.getByRole("button", { name: "Write migration…" }).click();
  const dialog = openDialog(page, "Write migration");
  await dialog
    .getByRole("textbox", { name: "Up file" })
    .fill(join(HOME, "acme/db/migrations/0042_status_pages.up.sql"));
  await dialog.getByRole("list", { name: /^What the down file/ }).waitFor();
  await unfocus(page);
}

// Both files written, and the SQL of the up file under the changes it makes.
async function written(stage: Stage) {
  const { page } = stage;
  mkdirSync(join(stage.app.dir, "acme/db/migrations"), { recursive: true });
  await migration(stage);
  await page.getByRole("button", { name: "Write both files" }).click();
  await toast(page, "Wrote 0042_status_pages.up.sql").waitFor();
  await page.getByRole("button", { name: "SQL", exact: true }).click();
  // Past the head of comments, to the statements.
  await page.getByText("-- Migration up of the schema app").hover();
  await page.mouse.wheel(0, 565);
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    name: "schema-migration-written-window",
    home: true,
    viewport: { width: 1280, height: 860 },
    config: staging,
    scene: written,
  },
  {
    name: "schema-files-window",
    home: true,
    viewport: { width: 1280, height: 720 },
    config: staging,
    scene: releases,
  },
  {
    name: "schema-migration-window",
    home: true,
    viewport: { width: 1280, height: 860 },
    config: staging,
    scene: migration,
  },
  {
    name: "schema-migration-dialog",
    home: true,
    viewport: { width: 1024, height: 1100 },
    config: staging,
    scene: migration,
    clip: dialogBox,
  },
  {
    name: "schema-snapshot-window",
    home: true,
    viewport: { width: 1280, height: 720 },
    config: staging,
    scene: async (stage) => {
      await snapshotCompared(stage);
    },
  },
  {
    name: "schema-snapshot-save",
    home: true,
    viewport: { width: 1024, height: 900 },
    config: staging,
    scene: async (stage) => {
      await snapshotDialog(stage, join(HOME, SNAPSHOT));
      await unfocus(stage.page);
    },
    clip: dialogBox,
  },
  {
    name: "convert-window",
    viewport: { width: 1280, height: 680 },
    engines: ["mysql"],
    config: billingMySQL,
    scene: converted,
    after: dropTarget,
  },
  {
    name: "convert-plan",
    viewport: { width: 1024, height: 760 },
    engines: ["mysql"],
    config: billingMySQL,
    scene: async (stage) => {
      const { page } = stage;
      const bar = await conversion(stage);
      await bar
        .getByRole("button", { name: /^Convert \d tables/ })
        .and(page.locator(":enabled"))
        .waitFor({ timeout: 60_000 });
      await page
        .getByRole("button", { name: /plans$/ })
        .first()
        .click();
      await page.getByRole("group", { name: "Plan of plans" }).waitFor();
      await stage.settled();
      const pane = (await page.locator(".convert-pane .compare-scroll").boundingBox())!;
      const list = page.getByRole("list", { name: "Tables to convert" });
      await page.mouse.move(pane.x + pane.width / 2, pane.y + pane.height / 2);
      await page.mouse.wheel(0, (await list.boundingBox())!.y - pane.y - 40);
      await unfocus(page);
    },
    after: dropTarget,
  },
];
