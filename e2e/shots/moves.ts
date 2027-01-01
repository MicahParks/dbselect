// The shots of a structure or its rows taken somewhere else, and of what a database could do better: a schema compared
// with a snapshot of it kept in a file, and saved to one; a schema converted from PostgreSQL to MySQL with every row
// proved, into a database the scene makes and drops; and the index report with the slowest queries.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import mysql from "mysql2/promise";
import { connectionMenu, indexReport, openDialog, searchPalette, toast } from "../tests/screens.ts";
import { HOME } from "./app.ts";
import { pick } from "./charts.ts";
import { withConnection } from "./config.ts";
import { asSuperuser, owner, POSTGRES } from "./demo.ts";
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

const EUROPE = "acme_eu";
export const europe = withConnection({
  name: "acme-eu",
  engine: "postgresql",
  ...POSTGRES,
  database: EUROPE,
});

// What Acme's product asks its database all day, slow and quick, run from here by the login the app signs in as.
const WORKLOAD: [string, number][] = [
  [
    `SELECT a.name, count(e.id) AS events, max(e.occurred_at) AS last_seen
FROM app.accounts a LEFT JOIN app.events e ON e.user_id IN (SELECT id FROM app.users WHERE account_id = a.id)
WHERE a.churned_at IS NULL AND a.id % 40 = $1
GROUP BY a.id ORDER BY events DESC`,
    3,
  ],
  [
    `SELECT day, sum(checks) AS checks, sum(failures) AS failures
FROM app.check_rollups WHERE monitor_id % 1000 = $1 GROUP BY day ORDER BY day`,
    40,
  ],
  [
    `SELECT properties->>'method' AS method, count(*)
FROM app.events WHERE properties->>'ip' LIKE '203.0.113.' || $1 GROUP BY 1`,
    120,
  ],
  [`SELECT * FROM billing.invoices WHERE subscription_id = $1 ORDER BY issued_at DESC`, 600],
  [
    `SELECT m.name, avg(r.p95_ms) AS p95 FROM app.monitors m JOIN app.check_rollups r ON r.monitor_id = m.id
WHERE m.account_id % 40 = $1 GROUP BY m.id ORDER BY p95 DESC LIMIT 20`,
    40,
  ],
  [`SELECT count(*) FROM app.alerts WHERE acknowledged_at IS NULL AND id % 40 <> $1`, 300],
  [`SELECT name, last_seen_at FROM app.users WHERE last_seen_at IS NULL AND id % 40 = $1`, 400],
  [
    `SELECT severity, count(*) FROM app.incidents WHERE resolved_at - started_at > $1 * interval '1 hour' GROUP BY severity`,
    200,
  ],
  [`SELECT name, prefix FROM app.api_keys WHERE revoked_at IS NULL AND id % 40 = $1`, 300],
  [`SELECT method, sum(amount_cents) FROM billing.payments WHERE id % 40 = $1 GROUP BY method`, 60],
];

const STATISTICS = "monitoring";

// The extension that lists the slowest queries, in a schema the scene makes and drops, over the day's queries.
async function workload() {
  await forgetWorkload();
  await asSuperuser(
    EUROPE,
    `CREATE SCHEMA ${STATISTICS}`,
    `GRANT USAGE ON SCHEMA ${STATISTICS} TO ${POSTGRES.username}`,
    `GRANT pg_read_all_stats TO ${POSTGRES.username}`,
    `CREATE EXTENSION pg_stat_statements SCHEMA ${STATISTICS}`,
    `SELECT ${STATISTICS}.pg_stat_statements_reset(0, (SELECT oid FROM pg_database WHERE datname = '${EUROPE}'), 0)`,
  );
  const client = owner("acme-api", EUROPE);
  await client.connect();
  try {
    for (const [statement, times] of WORKLOAD) {
      for (let i = 0; i < times; i++) await client.query(statement, [i % 40]);
    }
  } finally {
    await client.end();
  }
}

const forgetWorkload = () =>
  asSuperuser(
    EUROPE,
    `DROP SCHEMA IF EXISTS ${STATISTICS} CASCADE`,
    `REVOKE pg_read_all_stats FROM ${POSTGRES.username}`,
  );

async function report(stage: Stage) {
  const { page } = stage;
  await workload();
  await stage.workspace("acme-eu");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await indexReport(page);
  await page.getByRole("button", { name: "Run report" }).click();
  await page.getByRole("heading", { name: "What was read" }).waitFor();
  await unfocus(page);
}

async function goTo(stage: Stage, section: RegExp) {
  const { page } = stage;
  await page.getByRole("button", { name: "Go to" }).click();
  await page.getByRole("menuitem", { name: section }).click();
  await stage.settled();
  await unfocus(page);
}

// The report at its duplicates and its foreign keys, two of each checked.
async function checkedReport(stage: Stage) {
  await report(stage);
  await goTo(stage, /Duplicate/);
  for (const index of ["index_incidents_on_monitor_id", "index_events_on_account_id"]) {
    await stage.page.getByRole("checkbox", { name: new RegExp(`^${index}`) }).press("Space");
  }
  for (const index of ["events_user_id_idx", "invoices_subscription_id_idx"]) {
    await stage.page.getByRole("checkbox", { name: new RegExp(`^${index}`) }).press("Space");
  }
  await unfocus(stage.page);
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
    name: "unused-indexes-window",
    viewport: { width: 1280, height: 760 },
    config: europe,
    scene: async (stage) => {
      await report(stage);
      await goTo(stage, /Unused/);
    },
    after: forgetWorkload,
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
  {
    name: "index-report-window",
    viewport: { width: 1280, height: 804 },
    config: europe,
    scene: checkedReport,
    after: forgetWorkload,
  },
  {
    name: "index-report",
    viewport: { width: 1024, height: 860 },
    config: europe,
    scene: checkedReport,
    after: forgetWorkload,
  },
  {
    name: "slowest-queries-window",
    viewport: { width: 1280, height: 725 },
    config: europe,
    scene: async (stage) => {
      await report(stage);
      await goTo(stage, /[Ss]low/);
    },
    after: forgetWorkload,
  },
];
