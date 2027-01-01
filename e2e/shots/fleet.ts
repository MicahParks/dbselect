// The shots of more than one server, and of what a server does by itself: one query run on Acme's regional databases,
// one statement that joins Europe's with production's, SQL Server's jobs with one that failed, a SQLite file opened where it sits on a server over SSH, and the connections
// another tool saved being imported. Each scene makes what it needs on the compose servers, and takes it back.
import { execFile } from "node:child_process";
import { copyFileSync, mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { connectionMenu, openDialog } from "../tests/screens.ts";
import { split } from "./charts.ts";
import { expect } from "@playwright/test";
import { type Config, withConnection } from "./config.ts";
import { POSTGRES, REGIONS } from "./demo.ts";
import { closeUp } from "./editor.ts";
import { type Shot, type Stage, unfocus } from "./stage.ts";

const ROOT = fileURLToPath(new URL("../..", import.meta.url));

async function compose(service: string, command: string[], input = "", env: string[] = []) {
  const run = promisify(execFile)("docker", [
    "compose",
    "-f",
    join(ROOT, "docker-compose.yml"),
    "exec",
    "-T",
    ...env.flatMap((pair) => ["-e", pair]),
    service,
    ...command,
  ]);
  run.child.stdin?.end(input);
  return (await run).stdout;
}

// The regions' databases and staging, each a saved connection.
const DATABASES = [...REGIONS, "acme_staging"];
const regions = (config: Config): Config => ({
  ...config,
  connections: [
    ...REGIONS.map((database) => ({
      name: database.replace("_", "-"),
      engine: "postgresql",
      ...POSTGRES,
      database,
    })),
    ...config.connections,
  ],
});

// How many monitors each region has paused: Asia-Pacific's database has no such column yet.
const PAUSED = `-- Monitors paused in each region, by kind
SELECT kind, count(*) AS monitors,
       count(*) FILTER (WHERE paused) AS paused
FROM app.monitors
GROUP BY kind
ORDER BY kind;`;

async function onEveryRegion(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await stage.query(PAUSED, false);
  const toolbar = page.getByRole("toolbar", { name: "Query" });
  await toolbar.getByRole("button", { name: "More" }).click();
  await page.getByRole("menuitem", { name: "Run on many databases…" }).click();
  const picker = openDialog(page, "Run on");
  await picker.getByRole("button", { name: "Check none" }).click();
  await picker.getByRole("tab", { name: /^Databases of / }).click();
  await picker.getByRole("searchbox", { name: "Filter the databases" }).fill("acme_");
  for (const database of DATABASES) {
    await picker.getByRole("checkbox", { name: new RegExp(`^${database}\\b`) }).press("Space");
  }
  await picker.getByRole("button", { name: `Use ${DATABASES.length} databases` }).click();
  await picker.waitFor({ state: "detached" });
  await page
    .locator(".query-pane")
    .getByRole("textbox", { name: /editor$/ })
    .focus();
  await page.keyboard.press("ControlOrMeta+Enter");
  await page.locator(".many-count").getByText("3 of 4 databases").waitFor();
  await split(page, 190);
  await unfocus(page);
}

// Europe's accounts, which its own database keeps, with what production billed them. Each table's columns are of
// types every database writes alike, so the plan is of the join and says nothing of a value.
const BILLED = `-- What Europe's accounts were billed this year
SELECT a.name, count(*) AS invoices, sum(i.amount_cents) / 100.0 AS billed
FROM acme_eu.accounts a
JOIN acme_prod.billing.invoices i ON i.account_id = a.id
WHERE i.issued_at >= '2026-01-01'
GROUP BY a.name
ORDER BY billed DESC
LIMIT 12;`;

// The sidebar is shut so that the plan stands beside the statement at the docs' width.
async function acrossRegions(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod");
  await stage.workspace("acme-eu");
  await connectionMenu(page, "Query across connections");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await stage.query(BILLED, false);
  await page.getByRole("region", { name: "Plan" }).getByText("2 tables of 2 connections").waitFor();
  await stage.run();
  await split(page, 380);
  await unfocus(page);
}

// SQL Server's own login for Acme's CRM, which owns the jobs and may see and run any.
export const CRM = { username: "acme_crm", password: "Acme-crm-1" };
export const crm = (config: Config): Config => ({
  ...config,
  connections: config.connections.map((c) =>
    c.name === "crm"
      ? {
          name: "crm",
          engine: "sqlserver",
          host: "localhost",
          port: 1434,
          database: "acme_crm",
          ...CRM,
        }
      : c,
  ),
});

export const sqlcmd = (batch: string) =>
  compose(
    "sqlserver",
    [
      "/opt/mssql-tools18/bin/sqlcmd",
      ..."-C -S localhost -U sa -P Dbselect-sa-1 -b -i /dev/stdin".split(" "),
    ],
    batch,
  );

type Job = {
  name: string;
  about: string;
  steps: [name: string, command: string][];
  schedule: string;
  // How long each of its last runs took, in seconds, the newest first: a run of zero failed.
  runs: number[];
  every: number;
  at: string;
};

const DAILY = "@freq_type = 4, @freq_interval = 1";
const JOBS: Job[] = [
  {
    name: "Sync contacts to the warehouse",
    about: "Copies the day's changed contacts to the warehouse.",
    steps: [
      ["Collect changed contacts", "EXEC dbo.collect_changed_contacts;"],
      ["Send them to the warehouse", "EXEC dbo.send_to_warehouse @table = N'contacts';"],
    ],
    schedule: `${DAILY}, @active_start_time = 030000`,
    runs: [0, 214, 208, 221, 199],
    every: 1,
    at: "030000",
  },
  {
    name: "Back up acme_crm",
    about: "A full backup each night, kept for two weeks.",
    steps: [
      [
        "Back up",
        "BACKUP DATABASE acme_crm TO DISK = N'/backups/acme_crm.bak' WITH COMPRESSION, CHECKSUM;",
      ],
    ],
    schedule: `${DAILY}, @active_start_time = 010000`,
    runs: [642, 638, 629, 633, 620],
    every: 1,
    at: "010000",
  },
  {
    name: "Rebuild fragmented indexes",
    about: "Rebuilds the indexes that are more than 30% fragmented.",
    steps: [["Rebuild", "EXEC dbo.rebuild_indexes @above_percent = 30;"]],
    schedule:
      "@freq_type = 8, @freq_interval = 1, @freq_recurrence_factor = 1, @active_start_time = 040000",
    runs: [1284, 1310, 1262],
    every: 7,
    at: "040000",
  },
  {
    name: "Expire stale quotes",
    about: "Closes quotes nobody has answered in 60 days.",
    steps: [
      [
        "Close them",
        "UPDATE dbo.quotes SET status = 'expired' WHERE sent_at < DATEADD(day, -60, SYSUTCDATETIME()) AND status = 'sent';",
      ],
    ],
    schedule: `${DAILY}, @active_start_time = 050000`,
    runs: [3, 2, 3, 4],
    every: 1,
    at: "050000",
  },
];

const FAILURE =
  "Executed as user: acme_crm. Could not connect to the warehouse: Login failed for user ''etl_loader''. Reason: The password of the account has expired. [SQLSTATE 42000] (Error 18487). The step failed.";

const duration = (seconds: number) =>
  Math.floor(seconds / 3600) * 10000 + Math.floor((seconds % 3600) / 60) * 100 + (seconds % 60);

// A job of the Agent's, enabled, with a history as the Agent would have written it, up to last night.
function jobSQL(job: Job) {
  const text = (value: string) => `N'${value.replaceAll("'", "''")}'`;
  const steps = job.steps.map(
    ([name, command], i) =>
      `EXEC msdb.dbo.sp_add_jobstep @job_id = @id, @step_name = ${text(name)}, @database_name = N'acme_crm', @command = ${text(command)}, @on_success_action = ${i + 1 < job.steps.length ? 3 : 1};`,
  );
  // The history is read back in the order it was written, so the oldest run goes in first.
  const runs = [...job.runs.entries()].reverse().flatMap(([i, seconds]) => {
    const failed = seconds === 0;
    // The latest time its hour came round, on the server's clock, and for a weekly job the last Sunday then.
    const latest = `DATEADD(hour, -${Number(job.at.slice(0, 2))}, GETDATE())`;
    const sunday = `(DATEPART(weekday, ${latest}) + @@DATEFIRST - 1) % 7`;
    const back = `${i * job.every}${job.every === 7 ? ` + ${sunday}` : ""}`;
    const day = `CONVERT(int, CONVERT(char(8), DATEADD(day, -(${back}), ${latest}), 112))`;
    const row = (step: number, name: string, message: string) =>
      `INSERT msdb.dbo.sysjobhistory (job_id, step_id, step_name, sql_message_id, sql_severity, message, run_status, run_date, run_time, run_duration, operator_id_emailed, operator_id_netsent, operator_id_paged, retries_attempted, server) VALUES (@id, ${step}, ${name}, 0, 0, N'${message}', ${failed && step !== 1 ? 0 : 1}, ${day}, ${job.at}, ${duration(failed ? 47 : seconds)}, 0, 0, 0, 0, @@SERVERNAME);`;
    const last = job.steps.length;
    return [
      ...job.steps.map(([name], n) =>
        row(
          n + 1,
          text(name),
          failed && n + 1 === last ? FAILURE : "Executed as user: acme_crm. The step succeeded.",
        ),
      ),
      row(
        0,
        "N'(Job outcome)'",
        failed
          ? `The job failed.  The Job was invoked by Schedule.  The last step to run was step ${last} (${job.steps[last - 1]![0]}).`
          : "The job succeeded.  The Job was invoked by Schedule.",
      ),
      ...(i === 0
        ? [
            `UPDATE msdb.dbo.sysjobservers SET last_run_outcome = ${failed ? 0 : 1}, last_run_date = ${day}, last_run_time = ${job.at}, last_run_duration = ${duration(failed ? 47 : seconds)} WHERE job_id = @id;`,
          ]
        : []),
    ];
  });
  return `DECLARE @id uniqueidentifier;
EXEC msdb.dbo.sp_add_job @job_name = ${text(job.name)}, @description = ${text(job.about)}, @owner_login_name = N'${CRM.username}', @job_id = @id OUTPUT;
${steps.join("\n")}
EXEC msdb.dbo.sp_add_jobserver @job_id = @id;
EXEC msdb.dbo.sp_add_jobschedule @job_id = @id, @name = ${text(job.name)}, ${job.schedule};
${runs.join("\n")}
GO
`;
}

export const dropCRM = () =>
  sqlcmd(`${JOBS.map(
    ({ name }) =>
      `IF EXISTS (SELECT 1 FROM msdb.dbo.sysjobs WHERE name = N'${name}') EXEC msdb.dbo.sp_delete_job @job_name = N'${name}';`,
  ).join("\n")}
GO
USE msdb;
IF USER_ID('${CRM.username}') IS NOT NULL DROP USER ${CRM.username};
GO
USE master;
IF DB_ID('acme_crm') IS NOT NULL BEGIN ALTER DATABASE acme_crm SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE acme_crm; END
IF SUSER_ID('${CRM.username}') IS NOT NULL DROP LOGIN ${CRM.username};
GO
`);

async function jobs(stage: Stage) {
  const { page } = stage;
  await dropCRM();
  await sqlcmd(`CREATE DATABASE acme_crm;
CREATE LOGIN ${CRM.username} WITH PASSWORD = '${CRM.password}', CHECK_POLICY = OFF, DEFAULT_DATABASE = acme_crm;
GRANT VIEW SERVER STATE TO ${CRM.username};
GO
USE acme_crm;
CREATE USER ${CRM.username} FOR LOGIN ${CRM.username};
ALTER ROLE db_owner ADD MEMBER ${CRM.username};
GO
USE msdb;
CREATE USER ${CRM.username} FOR LOGIN ${CRM.username};
ALTER ROLE SQLAgentOperatorRole ADD MEMBER ${CRM.username};
GO
${JOBS.map(jobSQL).join("\n")}`);
  await stage.workspace("crm");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await connectionMenu(page, "Scheduled jobs");
  await page.waitForURL(/\/jobs$/);
  await page.getByRole("row").filter({ hasText: JOBS[0]!.name }).waitFor();
  // The Agent works out when a new job runs next a moment after it is made.
  await expect(async () => {
    await page.getByRole("button", { name: "Refresh" }).click();
    await expect(page.getByText("not known")).toHaveCount(0, { timeout: 1000 });
  }).toPass({ timeout: 60_000 });
  await unfocus(page);
}

// The cache Acme's edge server keeps beside its app, in SQLite.
const CACHE = "/var/lib/acme/edge-cache.sqlite3";
const CACHE_SQL = `CREATE TABLE origins (id INTEGER PRIMARY KEY, host TEXT NOT NULL UNIQUE, region TEXT NOT NULL);
INSERT INTO origins (host, region) VALUES ('status.hartwell-freight.example.com', 'eu-west'), ('status.calderwick-analytics.example.com', 'us-east'),
  ('status.umberfield-furniture.example.com', 'eu-central'), ('status.waterstead-farms.example.com', 'ap-south');
CREATE TABLE entries (
  id INTEGER PRIMARY KEY, origin_id INTEGER NOT NULL REFERENCES origins (id), path TEXT NOT NULL, status INTEGER NOT NULL,
  bytes INTEGER NOT NULL, hits INTEGER NOT NULL, expires_at TEXT NOT NULL);
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 640)
INSERT INTO entries (origin_id, path, status, bytes, hits, expires_at)
SELECT 1 + i * 7 % 4,
  CASE i * 5 % 6 WHEN 0 THEN '/' WHEN 1 THEN '/api/summary.json' WHEN 2 THEN '/incidents/' || (9000 + i) WHEN 3 THEN '/assets/app.css' WHEN 4 THEN '/history?page=' || (1 + i % 9) ELSE '/uptime/' || (100 + i) || '.svg' END,
  CASE WHEN i % 23 = 0 THEN 404 WHEN i % 31 = 0 THEN 502 ELSE 200 END,
  900 + i * 7919 % 48000, i * 104729 % 9000, datetime('2026-10-31 16:20:00', '+' || (i * 37 % 900) || ' seconds') FROM n;
CREATE TABLE purges (id INTEGER PRIMARY KEY, path TEXT NOT NULL, requested_by TEXT NOT NULL, done_at TEXT);
INSERT INTO purges (path, requested_by, done_at) VALUES ('/incidents/*', 'deploy hook', '2026-10-31 15:58:12'), ('/api/summary.json', 'tobias.engel', NULL);
`;

// The connection names the server by its alias in ~/.ssh/config, as a person who has one would.
const edge = (config: Config): Config => ({
  ...withConnection({
    name: "edge-cache",
    engine: "sqlite",
    file: CACHE,
    ssh: { host: "edge-fra-1", user: "dbselect" },
  })({ ...config, connections: config.connections.filter((c) => c.name !== "edge-cache") }),
});

async function overSSH(stage: Stage) {
  const { page, app } = stage;
  await promisify(execFile)(join(ROOT, "dev/db.sh"), ["-a", "sshtunnel"], { cwd: ROOT });
  await compose(
    "ssh-bastion",
    [
      "sh",
      "-c",
      `rm -rf /var/lib/acme && mkdir -p /var/lib/acme && sqlite3 ${CACHE} && chown -R dbselect /var/lib/acme`,
    ],
    CACHE_SQL,
  );
  const ssh = join(app.dir, ".ssh");
  mkdirSync(ssh, { mode: 0o700 });
  for (const file of ["id_rsa", "known_hosts"])
    copyFileSync(join(ROOT, ".dev/ssh", file), join(ssh, file));
  writeFileSync(
    join(ssh, "config"),
    "Host edge-fra-1\n  HostName localhost\n  Port 2231\n  User dbselect\n  IdentityFile ~/.ssh/id_rsa\n",
  );
  await stage.workspace("edge-cache");
  await stage.table("main", "entries");
  await page.getByRole("gridcell").first().waitFor();
}

// What another tool holds: two DBeaver projects' connections, one of them to a database dbSelect does not open.
const dbeaver = (provider: string, driver: string, name: string, configuration: object) => ({
  provider,
  driver,
  name,
  "save-password": true,
  configuration: { configurationType: "MANUAL", "auth-model": "native", ...configuration },
});

const DBEAVER = {
  folders: {},
  connections: {
    a: dbeaver("postgresql", "postgres-jdbc", "warehouse", {
      host: "warehouse.acme.internal",
      port: "5432",
      database: "warehouse",
      user: "analyst",
    }),
    b: dbeaver("postgresql", "postgres-jdbc", "acme-prod", {
      host: "db-1.acme.internal",
      port: "5432",
      database: "acme",
      user: "acme",
      properties: { prepareThreshold: "0" },
    }),
    c: dbeaver("mysql", "mysql8", "support-desk", {
      host: "10.20.4.31",
      port: "3306",
      database: "support",
      user: "support",
    }),
    d: dbeaver("snowflake", "snowflake_jdbc", "finance", { host: "acme.example.com" }),
  },
};

const GRIP = (
  sources: [name: string, driver: string, url: string][],
) => `<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="DataSourceManagerImpl" format="xml" multifile-model="true">
${sources
  .map(
    ([name, driver, url], i) => `    <data-source source="LOCAL" name="${name}" uuid="acme-${i}">
      <driver-ref>${driver}</driver-ref>
      <synchronize>true</synchronize>
      <jdbc-url>${url}</jdbc-url>
    </data-source>`,
  )
  .join("\n")}
  </component>
</project>`;

async function toolsConnections(stage: Stage) {
  const { page, app } = stage;
  const project = join(app.dir, ".local/share/DBeaverData/workspace6/General/.dbeaver");
  mkdirSync(project, { recursive: true });
  writeFileSync(join(project, "data-sources.json"), JSON.stringify(DBEAVER));
  const grip = join(app.dir, "DataGripProjects/acme/.idea");
  mkdirSync(grip, { recursive: true });
  writeFileSync(
    join(grip, "dataSources.xml"),
    GRIP([
      ["ledger", "oracle", "jdbc:oracle:thin:@//ora2.acme.internal:1521/LEDGER"],
      ["feature-flags", "redis", "jdbc:redis://cache-1.acme.internal:6379/0"],
    ]),
  );
  await page.goto("/connect");
  await page.getByRole("button", { name: "Import connections" }).click();
  await page.getByRole("checkbox", { name: /warehouse/ }).waitFor();
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    name: "many-databases-window",
    viewport: { width: 1280, height: 720 },
    config: regions,
    scene: onEveryRegion,
  },
  {
    // The docs' own width, where the list of databases still stands beside the grid.
    name: "many-databases",
    viewport: { width: 1024, height: 640 },
    config: regions,
    scene: onEveryRegion,
  },
  {
    name: "query-across",
    viewport: { width: 1024, height: 700 },
    config: regions,
    scene: acrossRegions,
  },
  {
    name: "scheduled-jobs-window",
    viewport: { width: 1280, height: 590 },
    engines: ["sqlserver"],
    config: crm,
    scene: jobs,
    after: async () => {
      await dropCRM();
    },
  },
  {
    name: "scheduled-jobs-history",
    viewport: { width: 1024, height: 860 },
    engines: ["sqlserver"],
    config: crm,
    scene: async (stage) => {
      await jobs(stage);
      await stage.page.getByRole("button", { name: JOBS[0]!.name, exact: true }).click();
      await stage.page
        .locator("wa-drawer[open]")
        .getByText(/expired/)
        .first()
        .waitFor();
      await unfocus(stage.page);
    },
    after: async () => {
      await dropCRM();
    },
  },
  {
    name: "sqlite-ssh-window",
    viewport: { width: 1280, height: 728 },
    home: true,
    config: edge,
    scene: overSSH,
    after: async () => {
      await compose("ssh-bastion", ["rm", "-r", "/var/lib/acme"]);
    },
  },
  {
    name: "import-connections-window",
    viewport: { width: 1280, height: 1100 },
    home: true,
    scene: toolsConnections,
  },
  // The two tools' files and what was found in each, without the page's head. The clip is set on this very object.
  Object.assign(
    closeUp("import-connections", { width: 1024, height: 1500 }, 8, async (stage) => {
      await toolsConnections(stage);
      const found = stage.page.getByRole("group", { name: /^(DataGrip|DBeaver)/ });
      return [found.first(), found.last()];
    }),
    { home: true },
  ),
];
