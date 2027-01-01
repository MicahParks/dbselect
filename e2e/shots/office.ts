// The shots of work that began in an office program: a Microsoft Access database opened, asked for its password, and
// planned into PostgreSQL; and a table's rows exported to Excel, edited there, and brought back as the edits alone.
// The database is written by accessdb beside this file, and the workbook is the app's own export, its cells changed.
import { execFile } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { connectionMenu, openDialog, openFiles, openTable } from "../tests/screens.ts";
import { unzipped, zipped } from "../tests/zipped.ts";
import { HOME } from "./app.ts";
import { pick } from "./charts.ts";
import { asSuperuser, STAGING } from "./demo.ts";
import { europe } from "./indexes.ts";
import { dialogBox, dialogNamed, type Shot, type Stage, unfocus } from "./stage.ts";
import { hide } from "./tables.ts";
import { staging as onStaging } from "./tools.ts";

const ROOT = fileURLToPath(new URL("../..", import.meta.url));
const REGISTER = "Documents/equipment.accdb";

async function register(stage: Stage, password?: string) {
  const path = join(stage.app.dir, REGISTER);
  mkdirSync(join(path, ".."), { recursive: true });
  await promisify(execFile)(
    "go",
    ["run", "./e2e/shots/accessdb", path, ...(password ? [password] : [])],
    { cwd: ROOT },
  );
}

async function openRegister(stage: Stage) {
  const { page } = stage;
  await page.goto("/connect");
  await openFiles(page, [`~/${REGISTER}`]);
}

async function opened(stage: Stage) {
  const { page } = stage;
  await register(stage);
  await openRegister(stage);
  await openTable(page, "main", "Equipment_Photos");
  await page.getByRole("gridcell").first().waitFor();
  await hide(page, "FileFlags", "FileTimeStamp", "FileURL");
  await unfocus(page);
}

async function about(stage: Stage) {
  await opened(stage);
  await stage.page.getByRole("button", { name: "Access 2010" }).click();
  await openDialog(stage.page, "About equipment.accdb")
    .getByRole("heading", { name: "Saved queries" })
    .waitFor();
  await unfocus(stage.page);
}

async function locked(stage: Stage) {
  await register(stage, "cutlers-yard");
  await openRegister(stage);
  const password = openDialog(stage.page, "Password for equipment.accdb").getByLabel("Password", {
    exact: true,
  });
  await password.fill("cutlers-yard");
  await unfocus(stage.page);
}

// The register's plan into a schema of staging's made for it, its values checked and what stays behind in sight.
const SCHEMA = "equipment";
const dropSchema = () => asSuperuser(STAGING, `DROP SCHEMA IF EXISTS ${SCHEMA} CASCADE`);

async function planned(stage: Stage) {
  const { page } = stage;
  await dropSchema();
  await asSuperuser(STAGING, `CREATE SCHEMA ${SCHEMA} AUTHORIZATION acme`);
  await register(stage);
  await stage.workspace("acme-staging");
  const staging = new URL(page.url()).pathname.split("/")[2]!;
  await openRegister(stage);
  await page.waitForURL((url) => /^\/c\//.test(url.pathname) && !url.pathname.includes(staging));
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await connectionMenu(page, "Convert to a database…");
  const dialog = openDialog(page, "Convert main to another database");
  await dialog.getByRole("combobox", { name: "Target" }).click();
  await dialog.locator(`wa-option[value="${staging}"]`).click();
  await dialog.getByRole("button", { name: "Continue" }).click();
  await page.waitForURL(new RegExp(`/c/${staging}/convert`));
  await pick(page, "Target schema", SCHEMA);
  const bar = page.getByRole("region", { name: "What is converted" });
  await bar.getByRole("button", { name: "Check the values" }).click();
  await bar
    .getByRole("button", { name: /^Convert \d+ tables/ })
    .and(page.locator(":enabled"))
    .waitFor({ timeout: 60_000 });
  await page.getByText("2 saved queries", { exact: true }).click();
  await page.getByText("Left behind", { exact: true }).scrollIntoViewIfNeeded();
  await unfocus(page);
}

const PRICES = "Documents/plans.xlsx";

// The dialog that exports billing.plans to be edited in Excel.
async function exporting(stage: Stage) {
  const { page, app } = stage;
  mkdirSync(join(app.dir, "Documents"), { recursive: true });
  await stage.workspace("acme-eu", "billing");
  await stage.table("billing", "plans");
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Export to edit in Excel/ }).click();
  const saving = openDialog(page, "Export to edit in Excel");
  await saving.getByRole("textbox", { name: "File" }).fill(join(HOME, PRICES));
  return saving;
}

// Next year's prices, as a person types them in Excel: two worked out by a formula, one typed, more seats for a plan,
// and a plan that is new.
function newPrices(path: string, numbered: boolean) {
  const sheet = "xl/worksheets/sheet1.xml";
  const parts = unzipped(readFileSync(path));
  let text = parts[sheet]!;
  const cell = (at: string, inner: string, kind = "") => {
    const old = new RegExp(`<c r="${at}"[^>]*?(/>|>.*?</c>)`, "s");
    if (!old.test(text)) throw new Error(`the export has no cell ${at}`);
    text = text.replace(old, `<c r="${at}"${kind}>${inner}</c>`);
  };
  cell("D3", "<f>ROUND(2900*1.1,0)</f><v>3190</v>");
  cell("D4", "<f>ROUND(9900*1.1,0)</f><v>10890</v>");
  cell("D5", "<v>32900</v>");
  cell("G6", "<v>100</v>");
  const word = (at: string, value: string) =>
    `<c r="${at}" t="inlineStr"><is><t>${value}</t></is></c>`;
  const number = (at: string, value: number) => `<c r="${at}"><v>${value}</v></c>`;
  if (numbered)
    text = text.replace(
      "</sheetData>",
      `<row r="7">${word("B7", "nonprofit")}${word("C7", "Nonprofit")}${number("D7", 1900)}${word("E7", "month")}${number("F7", 50)}${number("G7", 5)}${number("H7", 0)}</row></sheetData>`,
    );
  else text = text.replaceAll(/<c r="I\d+"[^>]*?(\/>|>.*?<\/c>)/gs, "");
  parts[sheet] = text;
  writeFileSync(path, zipped(parts));
}

const priceBack = () =>
  asSuperuser("acme_eu", "UPDATE billing.plans SET price_cents = 29900 WHERE code = 'business'");

// The export edited and compared with its table, whose Business plan was changed meanwhile.
async function broughtBack(stage: Stage, numbered: boolean) {
  const { page, app } = stage;
  const saving = await exporting(stage);
  await saving.getByRole("button", { name: "Save", exact: true }).click();
  await saving.getByText("Wrote 5 rows.").waitFor();
  await saving.getByRole("button", { name: "Close", exact: true }).last().click();
  newPrices(join(app.dir, PRICES), numbered);
  await asSuperuser(
    "acme_eu",
    "UPDATE billing.plans SET price_cents = 31900 WHERE code = 'business'",
  );
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Compare with a file/ }).click();
  const comparing = openDialog(page, "Compare plans with a file");
  await comparing.getByRole("textbox", { name: "Path" }).fill(join(HOME, PRICES));
  await comparing.getByRole("button", { name: "Compare", exact: true }).click();
  await page.getByRole("button", { name: "Compare 1 table" }).click();
  await page.getByRole("button", { name: "Rows of plans" }).click();
  const rows = page.getByRole("group", { name: "Rows of plans", exact: true });
  await rows.getByText("Updates", { exact: true }).click();
  await rows.getByRole("table").first().waitFor();
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    name: "access-file-window",
    viewport: { width: 1280, height: 728 },
    home: true,
    scene: opened,
  },
  {
    name: "access-file",
    viewport: { width: 1024, height: 640 },
    home: true,
    scene: opened,
  },
  {
    name: "access-file-about",
    viewport: { width: 1024, height: 1000 },
    home: true,
    scene: about,
    clip: dialogBox,
  },
  {
    name: "access-password",
    viewport: { width: 1024, height: 720 },
    home: true,
    scene: locked,
    clip: (page) => dialogNamed(page, "Password for equipment.accdb"),
  },
  {
    name: "access-convert-window",
    viewport: { width: 1280, height: 860 },
    home: true,
    config: onStaging,
    scene: planned,
    after: dropSchema,
  },
  {
    name: "excel-updates-window",
    viewport: { width: 1280, height: 720 },
    home: true,
    config: europe,
    scene: (stage) => broughtBack(stage, true),
    after: priceBack,
  },
  {
    name: "excel-updates",
    viewport: { width: 1024, height: 740 },
    home: true,
    config: europe,
    scene: (stage) => broughtBack(stage, true),
    after: priceBack,
  },
  {
    name: "excel-unproven-window",
    viewport: { width: 1280, height: 788 },
    home: true,
    config: europe,
    scene: (stage) => broughtBack(stage, false),
    after: priceBack,
  },
  {
    name: "excel-export",
    viewport: { width: 1024, height: 900 },
    home: true,
    config: europe,
    scene: async (stage) => {
      await exporting(stage);
      await unfocus(stage.page);
    },
    clip: dialogBox,
  },
];
