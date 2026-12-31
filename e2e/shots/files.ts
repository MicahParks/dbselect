// The shots of files opened as databases: a CSV file and an Excel workbook joined by one query, a CSV file's rows, and
// a dump of production looked into with no server. The files are made from the demo as the scenes need them, in the
// instance's own directory: the CSV and the dump by PostgreSQL's own tools, the workbook by the app's export.
import { execFile } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { expect, type Page } from "@playwright/test";
import { openFiles, openTable } from "../tests/screens.ts";
import { split } from "./charts.ts";
import { owner, POSTGRES } from "./demo.ts";
import { type Shot, type Stage, unfocus } from "./stage.ts";

const COMPOSE = fileURLToPath(new URL("../../docker-compose.yml", import.meta.url));

// October's checks of each paying account, as a usage meter would export them.
const USAGE = `SELECT a.slug AS account, a.country, count(DISTINCT m.id) AS monitors, sum(r.checks) AS checks, sum(r.failures) AS failures
FROM app.accounts a
JOIN app.monitors m ON m.account_id = a.id
JOIN app.check_rollups r ON r.monitor_id = m.id
WHERE r.day >= date '2026-10-01'
GROUP BY a.id
ORDER BY a.slug`;

// The renewals the sales team keeps in a spreadsheet: every Business and Enterprise account's, who owns it, and what
// it was offered.
const RENEWALS = `SELECT a.slug AS account, a.name, p.plan, (ARRAY['Dana Whitlock', 'Marcus Oyelaran', 'Priya Raman'])[1 + a.id % 3] AS owner,
       (date '2027-01-01' + (a.id * 7 % 90)::int) AS renews_on, p.mrr_cents * 12 / 100 AS annual_usd,
       (ARRAY[0, 5, 10, 15])[1 + a.id % 4] AS discount_percent
FROM billing.account_plans p
JOIN app.accounts a ON a.id = p.account_id
WHERE p.plan IN ('Business', 'Enterprise')
ORDER BY renews_on, a.slug`;

const JOINED = `-- Renewals this quarter, against what each account used in October
SELECT r.name, r.owner, r.renews_on, r.annual_usd,
       u.monitors, u.checks
FROM renewals AS r
JOIN "usage-2026-10" AS u ON u.account = r.account
WHERE r.discount_percent >= 10
ORDER BY u.checks DESC;`;

async function csvOf(query: string) {
  const client = owner();
  await client.connect();
  try {
    const { rows, fields } = await client.query({ text: query, rowMode: "array" });
    return [fields.map((field) => field.name), ...(rows as unknown[][])]
      .map((row) => row.join(","))
      .join("\n");
  } finally {
    await client.end();
  }
}

// The two files, in the instance's directory, by the names they are opened by.
async function salesFiles(stage: Stage) {
  const { page, app } = stage;
  mkdirSync(join(app.dir, "sales"), { recursive: true });
  writeFileSync(join(app.dir, "sales/usage-2026-10.csv"), (await csvOf(USAGE)) + "\n");
  await stage.workspace("acme-prod");
  await stage.query(RENEWALS);
  await page.getByRole("button", { name: "Export" }).click();
  const download = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: /^Download Excel/ }).click();
  await (await download).saveAs(join(app.dir, "sales/renewals.xlsx"));
  await page.goto("/connect");
  await openFiles(page, ["sales/renewals.xlsx", "sales/usage-2026-10.csv"]);
  await page.waitForURL(/\/t\/main\//);
  await page.getByRole("gridcell").first().waitFor();
}

// Production's database dumped as its nightly backup is, by the server's own pg_dump, as plain SQL.
async function backup(stage: Stage) {
  mkdirSync(join(stage.app.dir, "backups"), { recursive: true });
  const { stdout } = await promisify(execFile)(
    "docker",
    [
      "compose",
      "-f",
      COMPOSE,
      "exec",
      "-T",
      "-e",
      "PGPASSWORD=" + POSTGRES.password,
      "postgres",
    ].concat(["pg_dump", "-h", "localhost", "-U", POSTGRES.username, POSTGRES.database]),
    { maxBuffer: 512 * 1024 * 1024 },
  );
  const file = "backups/acme-2026-10-31.sql";
  writeFileSync(join(stage.app.dir, file), stdout);
  return file;
}

async function dump(stage: Stage) {
  const { page } = stage;
  const file = await backup(stage);
  await page.goto("/connect");
  await openFiles(page, [file]);
  await page.getByText("Whole: it ends as pg_dump ends a dump.").waitFor({ timeout: 60_000 });
}

async function searched(page: Page, words: string) {
  const search = page.getByRole("region", { name: "Search every table" });
  const button = search.getByRole("button", { name: "Search", exact: true });
  // The tab draws again as the read ends, and a box filled just before then is empty after it.
  await expect(async () => {
    await search.getByRole("searchbox", { name: "Search every table" }).fill(words);
    await expect(button).toBeEnabled({ timeout: 500 });
    await button.click({ timeout: 500 });
  }).toPass();
  await search.getByText(/tables? holds? /).waitFor({ timeout: 60_000 });
}

export const shots: Shot[] = [
  {
    name: "files-query-window",
    viewport: { width: 1280, height: 720 },
    scene: async (stage) => {
      const { page } = stage;
      await salesFiles(stage);
      await page.getByRole("button", { name: "New query" }).first().click();
      await stage.query(JOINED);
      await split(page, 210);
      await unfocus(page);
    },
  },
  {
    name: "files-table",
    viewport: { width: 1024, height: 632 },
    scene: async (stage) => {
      const { page } = stage;
      await salesFiles(stage);
      await openTable(page, "main", "usage-2026-10");
      await page.getByRole("button", { name: "Sidebar", exact: true }).click();
      await page.getByRole("gridcell").first().waitFor();
      await unfocus(page);
    },
  },
  {
    name: "dump-file-window",
    home: true,
    viewport: { width: 1280, height: 720 },
    scene: async (stage) => {
      await dump(stage);
      await searched(stage.page, "Hartwell");
      await unfocus(stage.page);
    },
  },
  {
    name: "dump-file",
    viewport: { width: 1024, height: 760 },
    home: true,
    scene: async (stage) => {
      await dump(stage);
      await stage.page.getByRole("button", { name: "Sidebar", exact: true }).click();
      await searched(stage.page, "Hartwell");
      await unfocus(stage.page);
    },
  },
];
