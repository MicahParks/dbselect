// The shots of a SQL Server backup opened with no server: what it says it is, its rows, the certificate an encrypted
// one asks for, and contacts deleted from the live CRM brought back from it. The compose SQL Server holds the CRM, filled
// from the demo's accounts and people, and takes the backup itself.
import { execFile } from "node:child_process";
import { copyFileSync, mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { openDialog, openFiles, openTable } from "../tests/screens.ts";
import { pick } from "./charts.ts";
import { asSuperuser, owner, STAGING } from "./demo.ts";
import { convertTo } from "./files.ts";
import { CRM, crm, dropCRM, sqlcmd } from "./fleet.ts";
import { staging } from "./tools.ts";
import { dialogNamed, type Shot, type Stage, unfocus } from "./stage.ts";

const ROOT = fileURLToPath(new URL("../..", import.meta.url));
const ON_SERVER = "/var/opt/mssql/data/acme_crm.bak";
const FILE = "backups/acme_crm.bak";
const ENCRYPTED = "This backup is encrypted";

const inServer = (...command: string[]) =>
  promisify(execFile)(
    "docker",
    ["compose", "-f", join(ROOT, "docker-compose.yml"), "exec", "-T", "sqlserver", ...command],
    { encoding: "buffer", maxBuffer: 256 * 1024 * 1024 },
  );

// The rows of a query of the demo as INSERTs, a thousand rows each, which is SQL Server's most.
async function inserts(table: string, query: string) {
  const client = owner();
  await client.connect();
  try {
    const { rows } = await client.query({ text: query, rowMode: "array" });
    const values = (rows as (string | number | null)[][]).map(
      (row) =>
        `(${row.map((v) => (v === null ? "NULL" : typeof v === "number" ? v : `N'${v.replaceAll("'", "''")}'`)).join(", ")})`,
    );
    const batches = [];
    for (let i = 0; i < values.length; i += 1000) {
      batches.push(`INSERT INTO ${table} VALUES ${values.slice(i, i + 1000).join(",\n")};\nGO`);
    }
    return batches.join("\n");
  } finally {
    await client.end();
  }
}

const BACKUP = `BACKUP DATABASE acme_crm TO DISK = '${ON_SERVER}' WITH COMPRESSION, CHECKSUM, INIT;\nGO`;

// The CRM made and backed up, and the backup in the instance's directory. busy has its deals written to meanwhile.
async function backup(stage: Stage, busy = false) {
  await dropCRM();
  await sqlcmd(`CREATE DATABASE acme_crm;
ALTER DATABASE acme_crm SET ALLOW_SNAPSHOT_ISOLATION ON;
CREATE LOGIN ${CRM.username} WITH PASSWORD = '${CRM.password}', CHECK_POLICY = OFF, DEFAULT_DATABASE = acme_crm;
GO
USE acme_crm;
CREATE USER ${CRM.username} FOR LOGIN ${CRM.username};
ALTER ROLE db_owner ADD MEMBER ${CRM.username};
GO
CREATE SCHEMA sales;
GO
CREATE TABLE sales.companies (
  id int NOT NULL PRIMARY KEY, name nvarchar(120) NOT NULL, country char(2) NOT NULL,
  billing_email nvarchar(200) NOT NULL, customer_since date NOT NULL);
CREATE TABLE sales.contacts (
  id int NOT NULL PRIMARY KEY, company_id int NOT NULL REFERENCES sales.companies, name nvarchar(120) NOT NULL,
  email nvarchar(200) NOT NULL, role varchar(20) NOT NULL, added_on date NOT NULL);
CREATE TABLE sales.deals (
  id int NOT NULL PRIMARY KEY, company_id int NOT NULL REFERENCES sales.companies, stage varchar(20) NOT NULL,
  seats int NOT NULL, monthly_usd decimal(10,2) NOT NULL, opened_on date NOT NULL);
GO
CREATE VIEW sales.open_deals AS SELECT id, company_id, seats, monthly_usd FROM sales.deals WHERE stage = 'open';
GO
CREATE PROCEDURE sales.company_contacts @company int AS SELECT name, email, role FROM sales.contacts WHERE company_id = @company;
GO
SET NOCOUNT ON;
${await inserts("sales.companies", "SELECT id::int, name, country, billing_email, created_at::date::text FROM app.accounts ORDER BY id")}
${await inserts("sales.contacts", "SELECT id::int, account_id::int, name, email, role::text, created_at::date::text FROM app.users ORDER BY id")}
${await inserts("sales.deals", "SELECT id::int, account_id::int, CASE WHEN canceled_at IS NULL THEN 'won' ELSE 'lost' END, seats, (mrr_cents / 100.0)::numeric(10,2)::text, started_at::date::text FROM billing.subscriptions ORDER BY id")}
`);
  const writes = busy
    ? sqlcmd(`USE acme_crm;
GO
SET NOCOUNT ON;
DECLARE @until datetime2 = DATEADD(second, 5, SYSDATETIME()), @id int = 1;
WHILE SYSDATETIME() < @until
BEGIN
  UPDATE sales.deals SET seats = seats % 40 + 1 WHERE id = @id;
  SET @id = @id % 2000 + 1;
END;
GO`)
    : undefined;
  if (busy) await stage.page.waitForTimeout(2000);
  await sqlcmd(BACKUP);
  await writes;
  const { stdout } = await inServer("cat", ON_SERVER);
  mkdirSync(join(stage.app.dir, "backups"), { recursive: true });
  writeFileSync(join(stage.app.dir, FILE), stdout);
}

async function open(stage: Stage, file: string) {
  const { page } = stage;
  await page.goto("/connect");
  await openFiles(page, [`~/${file}`]);
}

async function opened(stage: Stage, says = /^Whole, and of one moment/) {
  const { page } = stage;
  await open(stage, FILE);
  await page.waitForURL(/\/c\/[^/]+\/dump$/);
  await page.getByText(says).first().waitFor({ timeout: 60_000 });
}

async function looked(stage: Stage, busy = false) {
  await backup(stage, busy);
  await opened(stage, busy ? /may hold other rows/ : undefined);
  await stage.page.getByRole("treeitem", { name: /^sales/ }).click();
  await stage.page.getByRole("treeitem", { name: "contacts", exact: true }).waitFor();
  await unfocus(stage.page);
}

async function rows(stage: Stage) {
  await backup(stage);
  await opened(stage);
  await openTable(stage.page, "sales", "contacts");
  await stage.page.getByRole("gridcell").first().waitFor();
  await unfocus(stage.page);
}

// A backup encrypted by a certificate, whose files and password the dialog takes.
async function sealed(stage: Stage) {
  const { page, app } = stage;
  mkdirSync(join(app.dir, "backups"), { recursive: true });
  copyFileSync(
    join(ROOT, "internal/bakfile/testdata/sealed.bak"),
    join(app.dir, "backups/payroll.bak"),
  );
  await open(stage, "backups/payroll.bak");
  const dialog = openDialog(page, ENCRYPTED);
  await dialog.getByLabel("Certificate", { exact: true }).fill("/home/dana/backups/backups.cer");
  await dialog.getByLabel("Private key", { exact: true }).fill("/home/dana/backups/backups.pvk");
  await dialog.getByLabel("Private key's password").fill("cutlers-yard");
  await unfocus(page);
}

// Hartwell Freight's contacts deleted from the CRM after the backup, found in it, and checked to be written again.
async function lost(stage: Stage) {
  const { page } = stage;
  await backup(stage);
  await sqlcmd(`USE acme_crm;
GO
DELETE FROM sales.contacts WHERE company_id = 1;
GO`);
  await stage.workspace("crm");
  const live = new URL(page.url()).pathname.split("/")[2]!;
  await opened(stage);
  await openTable(page, "sales", "contacts");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await page.getByRole("button", { name: "Table actions" }).click();
  await page.getByRole("menuitem", { name: /^Compare with a table…/ }).click();
  await page.getByRole("combobox", { name: "Target connection" }).click();
  await page.locator(`wa-option[value="${live}"]:visible`).click();
  await page.waitForURL(new RegExp(`/c/${live}/compare`));
  await pick(page, "Target schema", "sales");
  await page.getByRole("button", { name: "Compare 1 table" }).click();
  await page.getByRole("button", { name: "Rows of contacts" }).click();
  await page
    .getByRole("group", { name: "Rows of contacts", exact: true })
    .getByRole("table")
    .first()
    .waitFor();
  await unfocus(page);
}

// The backup's tables made in a schema of staging's own, every row proved.
const RECOVERED = "crm_recovered";
const dropRecovered = () => asSuperuser(STAGING, `DROP SCHEMA IF EXISTS ${RECOVERED} CASCADE`);

async function converted(stage: Stage) {
  const { page } = stage;
  await dropRecovered();
  await asSuperuser(STAGING, `CREATE SCHEMA ${RECOVERED} AUTHORIZATION acme`);
  await backup(stage);
  await stage.workspace("acme-staging");
  const target = new URL(page.url()).pathname.split("/")[2]!;
  await opened(stage);
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await convertTo(page, { target, source: "sales", schema: RECOVERED });
}

const onServer = { home: true, engines: ["sqlserver"], after: clean };

async function clean() {
  await dropCRM();
  await inServer("rm", "-f", ON_SERVER);
}

export const shots: Shot[] = [
  {
    ...onServer,
    name: "bak-convert-window",
    viewport: { width: 1280, height: 900 },
    config: staging,
    scene: converted,
    after: async () => {
      await dropRecovered();
      await clean();
    },
  },
  {
    ...onServer,
    name: "bak-written-to-window",
    viewport: { width: 1280, height: 880 },
    scene: (stage) => looked(stage, true),
  },
  {
    ...onServer,
    name: "bak-file-window",
    viewport: { width: 1280, height: 720 },
    scene: (stage) => looked(stage),
  },
  {
    ...onServer,
    name: "bak-file",
    viewport: { width: 1024, height: 780 },
    scene: (stage) => looked(stage),
  },
  { ...onServer, name: "bak-rows-window", viewport: { width: 1280, height: 728 }, scene: rows },
  {
    name: "bak-certificate",
    viewport: { width: 1024, height: 900 },
    home: true,
    scene: sealed,
    clip: (page) => dialogNamed(page, ENCRYPTED),
  },
  {
    ...onServer,
    name: "bak-lost-rows-window",
    viewport: { width: 1280, height: 720 },
    config: crm,
    scene: lost,
  },
  {
    ...onServer,
    name: "bak-lost-rows",
    viewport: { width: 1024, height: 720 },
    config: crm,
    scene: lost,
  },
];
