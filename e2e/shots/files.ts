// The shots of files opened as databases: a CSV file and an Excel workbook joined by one query, a CSV file's rows, and
// a dump of production looked into with no server. The files are made from the demo as the scenes need them, in the
// instance's own directory: the CSV and the dump by PostgreSQL's own tools, the workbook by the app's export.
import { execFile } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { expect, type Page } from "@playwright/test";
import { connectionMenu, openDialog, openFiles, openTable } from "../tests/screens.ts";
import { zipped } from "../tests/zipped.ts";
import { pick, split } from "./charts.ts";
import { asSuperuser, owner, POSTGRES, STAGING } from "./demo.ts";
import { dialogBox, type Shot, type Stage, unfocus } from "./stage.ts";
import { staging } from "./tools.ts";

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
  // A click on a button drawn again meanwhile can scroll the tab: it goes back to its top.
  const whole = page.getByText("Whole: it ends as pg_dump ends a dump.");
  await expect(async () => {
    await search.hover();
    await page.mouse.wheel(0, -10_000);
    await expect(whole).toBeInViewport({ ratio: 1, timeout: 500 });
  }).toPass();
}

// The backup's billing schema made again in a schema of staging's own, every row proved.
const RECOVERED = "billing_recovered";
const dropRecovered = () => asSuperuser(STAGING, `DROP SCHEMA IF EXISTS ${RECOVERED} CASCADE`);

// The open file's schema made in one of a live connection's, its values checked, its tables made, and every row proved.
export async function convertTo(
  page: Page,
  { target, source, schema }: { target: string; source: string; schema: string },
) {
  await connectionMenu(page, "Convert to a database…");
  const dialog = page.locator("wa-dialog[open][label^='Convert ']");
  await dialog.getByRole("combobox", { name: "Target" }).click();
  await dialog.locator(`wa-option[value="${target}"]`).click();
  await dialog.getByRole("button", { name: "Continue" }).click();
  await page.waitForURL(new RegExp(`/c/${target}/convert`));
  await pick(page, "Source schema", source);
  await pick(page, "Target schema", schema);
  const bar = page.getByRole("region", { name: "What is converted" });
  await bar.getByRole("button", { name: "Check the values" }).click();
  await bar.getByRole("button", { name: /^Convert \d tables/ }).click({ timeout: 60_000 });
  await page.getByRole("heading", { name: "Every row arrived" }).waitFor({ timeout: 120_000 });
  await unfocus(page);
}

async function dumpConverted(stage: Stage) {
  const { page } = stage;
  await dropRecovered();
  await asSuperuser(STAGING, `CREATE SCHEMA ${RECOVERED} AUTHORIZATION acme`);
  await stage.workspace("acme-staging");
  const target = new URL(page.url()).pathname.split("/")[2]!;
  await dump(stage);
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await convertTo(page, { target, source: "billing", schema: RECOVERED });
}

// October's usage by the meter, and by a warehouse that rounds to one decimal, keeps another order, lost an account,
// and counted two of them again after the month had closed.
async function twoUsages(stage: Stage) {
  const { page, app } = stage;
  mkdirSync(join(app.dir, "usage"), { recursive: true });
  const [, ...rows] = (await csvOf(USAGE)).split("\n").map((line) => line.split(","));
  const uptime = (row: string[], digits: number) =>
    (100 * (1 - Number(row[4]) / Number(row[3]))).toFixed(digits);
  const csv = (head: string, lines: string[][]) =>
    [head, ...lines.map((line) => line.join(","))].join("\n") + "\n";
  writeFileSync(
    join(app.dir, "usage/meter.csv"),
    csv(
      "account,country,monitors,checks,uptime_pct",
      rows.map((row) => [...row.slice(0, 4), uptime(row, 3)]),
    ),
  );
  writeFileSync(
    join(app.dir, "usage/warehouse.csv"),
    csv(
      "account,uptime_pct,monitors,checks,country",
      rows
        .filter((_, i) => i !== 11)
        .map((row, i) => [
          row[0]!,
          uptime(row, 1),
          row[2]!,
          String(Number(row[3]) + (i === 4 || i === 30 ? 1440 : 0)),
          row[1]!,
        ])
        .reverse(),
    ),
  );
  await page.goto("/connect");
  await openFiles(page, ["usage/meter.csv", "usage/warehouse.csv"]);
  await page.waitForURL(/\/t\/main\//);
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await connectionMenu(page, "Compare data…");
  await pick(page, "Source file", "meter");
  await pick(page, "Target file", "warehouse");
  const setup = page.getByRole("group", { name: "Narrowing of meter → warehouse" });
  await setup.getByRole("combobox", { name: "Key columns" }).click();
  await page.getByRole("option", { name: "account", exact: true }).click();
  await page.keyboard.press("Escape");
  await page.getByRole("option", { name: "account", exact: true }).waitFor({ state: "hidden" });
  await pick(page, "Add a column", "uptime_pct");
  await setup
    .getByRole("group", { name: "How uptime_pct is compared" })
    .getByRole("spinbutton", { name: "Numbers equal within" })
    .fill("0.05");
  await unfocus(page);
}

async function usagesCompared(stage: Stage) {
  const { page } = stage;
  await twoUsages(stage);
  await page.getByRole("button", { name: "Compare 1 pair of files" }).click();
  await page.getByRole("button", { name: "Rows of meter → warehouse" }).click();
  const rows = page.getByRole("group", { name: "Rows of meter → warehouse", exact: true });
  await rows.getByText("Different", { exact: true }).click();
  await rows.getByRole("table", { name: /^Different/ }).waitFor();
  await unfocus(page);
}

// A sheet of renewals that keeps the discounts beside them, a table of their own that the workbook names.
const RENEWING = [
  ["Account", "Plan", "Renews", "Annual", "", "Plan", "Discount"],
  ["brightwell", "Business", "2027-01-11", 4188, "", "Team", 0.05],
  ["hartwell", "Enterprise", "2027-01-19", 11880, "", "Business", 0.1],
  ["lindqvist", "Business", "2027-02-02", 3588, "", "Enterprise", 0.15],
  ["tamarack", "Enterprise", "2027-02-23", 14280],
  ["yarrowby", "Business", "2027-03-08", 5388],
];

async function secondTable(stage: Stage) {
  const { page, app } = stage;
  const kinds = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
  const rows = RENEWING.map(
    (row, y) =>
      `<row r="${y + 1}">${row
        .map((value, x) => {
          const at = `${"ABCDEFG"[x]}${y + 1}`;
          if (value === "") return "";
          return typeof value === "number"
            ? `<c r="${at}"><v>${value}</v></c>`
            : `<c r="${at}" t="inlineStr"><is><t>${value}</t></is></c>`;
        })
        .join("")}</row>`,
  );
  mkdirSync(join(app.dir, "sales"), { recursive: true });
  writeFileSync(
    join(app.dir, "sales/renewals.xlsx"),
    zipped({
      "_rels/.rels": `<Relationships><Relationship Id="r1" Type="${kinds}/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
      "xl/workbook.xml": `<workbook xmlns:r="${kinds}"><sheets><sheet name="2027" sheetId="1" r:id="s1"/></sheets><definedNames><definedName name="Discounts">'2027'!$F$1:$G$4</definedName></definedNames></workbook>`,
      "xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="s1" Type="${kinds}/worksheet" Target="s1.xml"/></Relationships>`,
      "xl/s1.xml": `<worksheet><sheetData>${rows.join("")}</sheetData></worksheet>`,
    }),
  );
  await page.goto("/connect");
  await openFiles(page, ["sales/renewals.xlsx"]);
  await page.waitForURL(/\/t\/main\//);
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Add a table/ }).click();
  const adding = openDialog(page, "Add a table from 2027 of renewals.xlsx");
  await adding.getByRole("combobox", { name: "Names and tables on this sheet" }).click();
  await adding.getByRole("option", { name: /^Discounts/ }).click();
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    name: "dump-convert-window",
    home: true,
    viewport: { width: 1280, height: 680 },
    config: staging,
    scene: dumpConverted,
    after: dropRecovered,
  },
  {
    name: "files-compare-window",
    viewport: { width: 1280, height: 520 },
    scene: usagesCompared,
  },
  {
    name: "files-compare-setup",
    viewport: { width: 1024, height: 898 },
    scene: twoUsages,
  },
  {
    name: "workbook-add-table",
    viewport: { width: 1024, height: 900 },
    scene: secondTable,
    clip: dialogBox,
  },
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
