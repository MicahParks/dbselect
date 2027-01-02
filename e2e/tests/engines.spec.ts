import { randomBytes } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";

import { expect, type Locator, type Page, test } from "@playwright/test";
import { createConnection } from "mysql2/promise";

import {
  clickhouseHTTP,
  clickhouseURL,
  cockroachdbURL,
  elasticsearchURL,
  engineOf,
  firebirdURL,
  mariadbURL,
  mariadbVersions,
  mongodbURL,
  mysqlURL,
  mysqlVersions,
  type OlderVersion,
  opensearchURL,
  oracleVersions,
  databaseURL,
  dynamodbURL,
  oracleTNS,
  oracleURL,
  poolers,
  postgresVersions,
  savedClickHouseName,
  savedCockroachDBName,
  savedDynamoDBName,
  savedElasticsearchName,
  savedFirebirdName,
  savedMariaDBName,
  savedMongoDBName,
  savedMySQLName,
  savedOpenSearchName,
  savedOracleName,
  savedSQLiteName,
  savedSQLServerName,
  sqlserverURL,
  sqlserverVersions,
  savedTrinoName,
  sqliteFile,
  tlsDir,
  savedRedisName,
  savedValkeyName,
  redisURL,
  trinoURL,
  valkeyURL,
} from "../playwright.config";
import {
  browseCustomers,
  cascadeRoundTrip,
  checkedChanges,
  chooseEngine,
  cockroachLocks,
  committed,
  connectOnce,
  connectionMenu,
  connectSaved,
  deleteGamma,
  discardPending,
  dropTable,
  editRoundTrip,
  expectAccessible,
  filterLastTwo,
  flip,
  importIntoNewTable,
  importJSONIntoNewTable,
  importParquetIntoNewTable,
  importRefused,
  importRoundTrip,
  inConnectionMenu,
  insertRoundTrip,
  moreOptions,
  openDependency,
  openDialog,
  openSchema,
  openTable,
  pendingBar,
  pick,
  runQuery,
  searchPalette,
  serverActivity,
  type Structure,
  stageEdit,
  stageInsert,
  statusLine,
  structureBar,
  structureMenu,
  structureRoundTrip,
  toast,
  toastGone,
  typeOut,
  typeSql,
} from "./helpers";

const limited = "SELECT id, name FROM e2e_customers ORDER BY id LIMIT 3";

const mysqlWords = {
  schema: "dbselect",
  definition: "CREATE TABLE `e2e_customers`",
  query: limited,
  syntaxError: /SQL syntax/,
  errorCode: "42000",
  bytes: "WHERE `id` = UNHEX(SUBSTRING_INDEX('\\x",
};

// A schema change is committed a statement at a time, and a column, a key, and a trigger can change on a table that
// exists.
const mysqlShapes = {
  shapes: { type: "varchar(20)", rollsBack: false, alters: true },
  triggers: {},
};

/**
 * Triggers is a table's triggers changed in the Structure tab, for triggerRoundTrip: uncompiled is a trigger whose
 * body does not compile, which the database makes invalid and the app refuses, where it is set.
 */
type Triggers = { uncompiled?: string };

// A statement that runs until it is stopped, named by marker in the server's activity, where the engine has one.
// unprivileged is a test login that sees every session and may end or cancel none: its query tab stops its own
// statement. terminates ends a session, where it is not false.
type Activity = {
  sleep?: (marker: string) => string;
  cancels: boolean;
  unprivileged?: boolean;
  terminates?: boolean;
};
const mysqlActivity: Activity = { sleep: (m) => `SELECT SLEEP(30) AS ${m}`, cancels: true };

/** mysqlTyped is the EXPLAIN each of the two draws as a plan when it is typed. */
const mysqlTyped = { MySQL: "EXPLAIN ANALYZE", MariaDB: "ANALYZE FORMAT=JSON" };

/** mysqlKin is MySQL's or MariaDB's entry on one of its older servers. */
const mysqlKin =
  (engine: keyof typeof mysqlTyped) =>
  ({ version, saved }: OlderVersion) => ({
    name: `${engine} ${version}`,
    saved,
    version: new RegExp(`${engine} ${version.replaceAll(".", "\\.")}\\.`),
    ...mysqlWords,
    ...mysqlShapes,
    activity: mysqlActivity,
    typed: mysqlTyped[engine],
  });

const sqlserver = {
  name: "SQL Server",
  saved: savedSQLServerName,
  version: /SQL Server 2025/,
  schema: "dbo",
  // A table has no text of its own: its primary key's index is shown.
  definition: "PRIMARY KEY CLUSTERED ([id])",
  // It ends in a number, as the others do, so no completion is left open over the editor.
  query: "SELECT TOP 3 id, name FROM e2e_customers WHERE id < 4",
  // A word alone at a batch's start is a procedure to run.
  syntaxError: /Could not find stored procedure 'SELEC'/,
  errorCode: "2812",
  bytes: "WHERE [id] = CONVERT(VARBINARY(MAX), REPLACE(N'\\x",
  // A schema change is taken back whole, and a column and a key change on a table that exists.
  shapes: {
    type: "nvarchar(20)",
    rollsBack: true,
    alters: true,
    statements: ["DROP COLUMN", "EXEC sp_rename", "ADD [note]", "CREATE INDEX"],
  },
  triggers: {},
  // KILL ends a session; nothing cancels its statement alone.
  activity: { sleep: (m: string) => `/* ${m} */ WAITFOR DELAY '00:00:30'`, cancels: false },
};

/** postgres is PostgreSQL's entry for its older versions, whose tables are in schema e2e: the newest runs every spec. */
const postgres = {
  schema: "e2e",
  definition: 'CREATE TABLE "e2e"."e2e_customers"',
  query: "SELECT id, name FROM e2e.e2e_customers ORDER BY id LIMIT 3",
  syntaxError: /syntax error at or near "SELEC"/,
  errorCode: "42601",
  // A schema change is taken back whole, and a column and a key change on a table that exists.
  shapes: { type: "text", rollsBack: true, alters: true },
  activity: { sleep: (m: string) => `SELECT pg_sleep(30) AS ${m}`, cancels: true },
  typed: "EXPLAIN (ANALYZE, BUFFERS)",
};

/** oracle is Oracle's entry, on 26ai and its older versions' Express Editions. */
const oracle = {
  name: "Oracle",
  saved: savedOracleName,
  version: /Oracle 26ai/,
  schema: "DBSELECT",
  // Oracle Free runs on two CPU threads, and a table's first description parses its dictionary queries cold:
  // six tests opening tables at once took 12 to 25 seconds each, and one past an expect.
  inOrder: true,
  // The seed quotes its names in lower case, so its SQL does too.
  definition: 'CREATE TABLE "DBSELECT"."e2e_customers"',
  where: '"id" > 118',
  query: 'SELECT "id", "name" FROM "e2e_customers" WHERE "id" < 4 ORDER BY 1',
  syntaxError: /invalid SQL statement/i,
  errorCode: "ORA-00900",
  bytes: `WHERE "id" = HEXTORAW(REPLACE('\\x`,
  // Oracle commits each DDL statement, and a column and a key change on a table that exists.
  shapes: {
    type: "VARCHAR2(20)",
    rollsBack: false,
    alters: true,
    statements: ["DROP COLUMN", "RENAME COLUMN", 'ADD "note"', "CREATE INDEX"],
  },
  triggers: {
    uncompiled:
      'CREATE TRIGGER e2e_uncompiled AFTER INSERT ON "e2e_triggered" FOR EACH ROW BEGIN no_such_call; END;',
  },
  activity: {
    sleep: (m: string) =>
      `SELECT /* ${m} */ COUNT(*) FROM all_objects a, all_objects b, all_objects c`,
    cancels: true,
    unprivileged: true,
  },
};

// The engines beside PostgreSQL, and its older versions, get the core: the same screens, less what a connection's
// capabilities leave out.
// edits are a table's rows changed by row key, and their cascade, where it is not false. refused is a CSV file
// whose third row the table refuses, where a unique key does not; imports is false where the engine imports
// nothing.
const engines: {
  name: string;
  saved: string;
  version: RegExp;
  schema: string;
  definition: string;
  where?: string;
  /** sorts pages a table sorted, where its rows have no order of their own from page to page. */
  sorts?: boolean;
  query: string;
  syntaxError: RegExp;
  errorCode: string;
  shapes: Structure | null;
  activity: Activity | null;
  /** edits is false for an engine that changes no row; inserts is true where it still takes new ones. */
  edits?: boolean;
  inserts?: boolean;
  /** analyzes is false for an engine whose EXPLAIN runs nothing. */
  analyzes?: boolean;
  /** expands is false for an engine whose catalog does not hold every column a * returns. */
  expands?: boolean;
  /** typed is an EXPLAIN that, typed before a statement, is drawn as its plan and not returned as rows. */
  typed?: string;
  imports?: boolean;
  refused?: string;
  /** inOrder runs the engine's tests one at a time, for a server that several at once slow past an expect, or fail. */
  inOrder?: boolean;
  /** bytes begins the commit's match of e2e_uuids' key, 16 bytes the grid shows as \x and their hex. */
  bytes?: string;
  /** triggers changes a table's triggers, where it is set. */
  triggers?: Triggers;
}[] = [
  // First, so a worker takes each one's tests, which run in order, before the rest.
  oracle,
  ...oracleVersions.map(({ version, saved }) => ({
    ...oracle,
    name: `Oracle ${version}`,
    saved,
    version: new RegExp(`Oracle ${version} `),
  })),
  ...postgresVersions.map(({ version, saved }) => ({
    ...postgres,
    name: `PostgreSQL ${version}`,
    saved,
    version: new RegExp(`PostgreSQL ${version}\\.`),
  })),
  // PostgreSQL 19 through each pooler in transaction mode, saved through a pooler.
  ...poolers.map(({ name, saved }) => ({
    ...postgres,
    name: `PostgreSQL 19 through ${name}`,
    saved,
    version: /PostgreSQL 19\./,
  })),
  {
    name: "MySQL",
    saved: savedMySQLName,
    version: /MySQL 8\.\d/,
    ...mysqlWords,
    ...mysqlShapes,
    activity: mysqlActivity,
    typed: mysqlTyped.MySQL,
  },
  {
    name: "MariaDB",
    saved: savedMariaDBName,
    version: /MariaDB 11\.\d/,
    ...mysqlWords,
    ...mysqlShapes,
    activity: mysqlActivity,
    typed: mysqlTyped.MariaDB,
  },
  ...mysqlVersions.map(mysqlKin("MySQL")),
  ...mariadbVersions.map(mysqlKin("MariaDB")),
  {
    name: "CockroachDB",
    saved: savedCockroachDBName,
    version: /CockroachDB 26\.4/,
    schema: "e2e",
    definition: "CREATE TABLE e2e.e2e_customers",
    // The e2e tables are in a schema of their own, off the search path.
    query: "SELECT id, name FROM e2e.e2e_customers ORDER BY id LIMIT 3",
    syntaxError: /at or near "selec": syntax error/,
    errorCode: "42601",
    // Each statement is applied as it runs, and a column and a key change on a table that exists.
    shapes: { type: "STRING", rollsBack: false, alters: true },
    activity: { sleep: (m) => `SELECT pg_sleep(30) AS ${m}`, cancels: true },
    typed: "EXPLAIN ANALYZE",
  },
  {
    name: "SQLite",
    saved: savedSQLiteName,
    version: /SQLite 3\.\d+/,
    schema: "main",
    definition: "CREATE TABLE e2e_customers",
    query: limited,
    syntaxError: /near "SELEC": syntax error/,
    errorCode: "SQLITE_ERROR",
    bytes: `WHERE "id" IN (unhex(replace('\\x`,
    // A schema change is taken back whole, and a column's type and a key change by making the table again.
    shapes: { type: "TEXT", rollsBack: true, alters: true },
    triggers: {},
    activity: null,
  },
  sqlserver,
  // The older versions most servers run, each its own describe.
  ...sqlserverVersions.map(({ version, saved }) => ({
    ...sqlserver,
    name: `SQL Server ${version}`,
    saved,
    version: new RegExp(`SQL Server ${version} `),
  })),
  {
    name: "ClickHouse",
    saved: savedClickHouseName,
    version: /ClickHouse 26\.8/,
    schema: "dbselect",
    definition: "CREATE TABLE dbselect.e2e_customers",
    query: limited,
    syntaxError: /Syntax error: failed at position 1/,
    errorCode: "62",
    // Each statement is applied as it runs; a column changes in place, and a table takes checks alone.
    shapes: {
      type: "String",
      rollsBack: false,
      alters: true,
      checks: true,
      indexes: false,
      statements: ["DROP COLUMN", "RENAME COLUMN", "ADD COLUMN"],
      retyped: { type: "LowCardinality(String)", shown: /LowCardinality\(Nullable\(String\)\)/ },
    },
    // KILL QUERY stops a statement; nothing ends a connection.
    activity: {
      sleep: (m: string) =>
        `SELECT sleepEachRow(0.5) AS ${m} FROM numbers(60) SETTINGS max_block_size = 1`,
      cancels: true,
      terminates: false,
    },
    edits: false,
    inserts: true,
    refused: "label;qty\nrefused-1;1\nrefused-2;2\nrefused-3;three\n",
  },
  {
    name: "Trino",
    saved: savedTrinoName,
    version: /Trino 484/,
    schema: "e2e",
    definition: "CREATE TABLE hive.e2e.e2e_customers",
    sorts: true,
    query: limited,
    syntaxError: /mismatched input 'SELEC'/,
    errorCode: "SYNTAX_ERROR",
    // Each statement is applied as it runs. The Hive catalog adds, renames, and drops a column, and changes no
    // column's type; Trino has no keys, checks, or indexes.
    shapes: {
      type: "varchar",
      rollsBack: false,
      alters: false,
      retypes: true,
      indexes: false,
      statements: ["DROP COLUMN", "RENAME COLUMN", "ADD COLUMN"],
    },
    // Killing a query stops it; Trino holds no connection to end. Its statement scans rows tpch makes as it reads.
    activity: {
      sleep: (m: string) =>
        `SELECT count(*) AS ${m} FROM tpch.sf100.lineitem WHERE comment LIKE '%${m}%'`,
      cancels: true,
      terminates: false,
    },
    edits: false,
    imports: false,
  },
  {
    name: "Elasticsearch",
    saved: savedElasticsearchName,
    version: /Elasticsearch 9\.\d+/,
    schema: "docker-cluster",
    definition: "PUT /e2e_customers",
    sorts: true,
    query: limited,
    syntaxError: /mismatched input 'SELEC'/,
    errorCode: "parsing_exception",
    // Its SQL cannot write: documents are the REST API's.
    shapes: null,
    // A sum of a runtime field that loops before each value runs long enough to list and cancel its task.
    activity: {
      sleep: (m: string) => `SELECT SUM(slow) AS ${m} FROM e2e_slow`,
      cancels: true,
      terminates: false,
    },
    edits: false,
    imports: false,
    analyzes: false,
    expands: false,
  },
  {
    name: "OpenSearch",
    saved: savedOpenSearchName,
    version: /OpenSearch 3\.\d+/,
    schema: "docker-cluster",
    definition: "PUT /e2e_customers",
    sorts: true,
    query: limited,
    syntaxError: /Query must start with SELECT/,
    errorCode: "SQLFeatureNotSupportedException",
    shapes: null,
    // The task API lists its SQL's searches: a backreference its plugin's regular expression evaluates for each
    // document, backtracking through every split of fifteen a's, runs long enough to list and cancel.
    activity: {
      sleep: (m: string) =>
        `SELECT COUNT(*) AS ${m} FROM e2e_slow WHERE (CONCAT('aaaaaaaaaaaaaaa', CAST(n AS STRING)) REGEXP '(a*)*\\1b') = 1`,
      cancels: true,
      terminates: false,
    },
    edits: false,
    imports: false,
    analyzes: false,
    expands: false,
  },
  {
    name: "Firebird",
    saved: savedFirebirdName,
    // It refuses one of two schema changes made at once: "update conflicts with concurrent update".
    inOrder: true,
    version: /Firebird 5\.0/,
    schema: "PUBLIC",
    // The seed quotes its names in lower case, so its SQL does too.
    definition: 'CREATE TABLE "e2e_customers"',
    where: '"id" > 118',
    query: 'SELECT FIRST 3 "id", "name" FROM "e2e_customers" WHERE "id" < 4 ORDER BY 1',
    syntaxError: /Token unknown - line 1, column 1: SELEC/,
    errorCode: "42000",
    bytes: `WHERE "id" = HEX_DECODE(TRIM(LEADING '\\x' FROM CAST('\\x`,
    // A schema change is taken back whole, and a column and a key change on a table that exists; Firebird
    // renames no table, so Rename table is not drawn.
    shapes: {
      type: "varchar(20)",
      rollsBack: true,
      alters: true,
      statements: [
        'DROP "legacy"',
        'ALTER COLUMN "qty" TO "quantity"',
        'ADD "note"',
        "CREATE INDEX",
      ],
      renames: false,
    },
    activity: {
      sleep: (m: string) =>
        `EXECUTE BLOCK AS DECLARE i BIGINT = 0; BEGIN /* ${m} */ WHILE (i < 3000000000) DO i = i + 1; END`,
      cancels: true,
    },
  },
];

/**
 * triggerRoundTrip adds Add trigger's template to e2e_triggered as it stands, then edits the statement the database
 * gives back for it in the SQL drawer, to fire after an update, and applies that. uncompiled, where it is set, is
 * added after and refused in the bar, the database keeping none of it.
 */
async function triggerRoundTrip(page: Page, schema: string, uncompiled?: string) {
  await openTable(page, schema, "e2e_triggered");
  await page.getByRole("tab", { name: "Structure" }).click();
  const bar = structureBar(page);
  const drawer = page.locator("wa-drawer[open]");
  const editor = drawer.locator(".cm-content");
  const triggers = page.getByRole("grid", { name: "Triggers" });
  const applied = toast(page, "Applied 1 structure change");
  const apply = () => bar.getByRole("button", { name: "Apply", exact: true }).click();

  await page.getByRole("button", { name: "Add trigger" }).click();
  await expect(drawer).toHaveAttribute("label", `New trigger on ${schema}.e2e_triggered`);
  await expect(editor).toContainText("AFTER INSERT");
  await drawer.getByRole("button", { name: "Add trigger" }).click();
  await expect(drawer).not.toBeVisible();
  await apply();
  await expect(applied).toBeVisible();
  await expect(bar).not.toBeVisible();

  // Its statement as the database gives it back, its event changed.
  await page.getByRole("button", { name: "Edit trigger new_trigger" }).click();
  await expect(drawer).toHaveAttribute("label", /^Trigger new_trigger on \w+\.e2e_triggered$/i);
  await expect(editor).toContainText("AFTER INSERT");
  const read = await editor.innerText();
  await typeSql(page, drawer, read.replace("AFTER INSERT", "AFTER UPDATE"));
  await drawer.getByRole("button", { name: "Save trigger" }).click();
  await expect(drawer).not.toBeVisible();
  await bar.getByRole("button", { name: "SQL" }).click();
  const statements = bar.getByLabel("Statements of the pending structure changes");
  await expect(statements).toContainText("AFTER UPDATE");
  // A PL/SQL block's END; is its statement's end.
  await expect(statements).not.toContainText(";;");
  await toastGone(page, "Applied 1 structure change");
  await apply();
  await expect(applied).toBeVisible();
  await expect(bar).not.toBeVisible();
  await expect(triggers.getByText(/AFTER UPDATE/)).toBeVisible();
  await expect(triggers.getByText(/AFTER INSERT/)).toHaveCount(0);
  if (!uncompiled) {
    return;
  }

  await page.getByRole("button", { name: "Add trigger" }).click();
  await typeSql(page, drawer, uncompiled);
  await drawer.getByRole("button", { name: "Add trigger" }).click();
  await expect(drawer).not.toBeVisible();
  await apply();
  await expect(bar.getByText("0 of 1 changes were applied and stay.")).toBeVisible();
  await expect(
    bar.getByText(/The trigger did not compile, so it was dropped: line \d+/),
  ).toBeVisible();
  await discardPending(page, bar);
  await expect(triggers.getByText(/e2e_uncompiled/i)).toHaveCount(0);
}

/**
 * cancelListed cancels a running statement from its session's row in the server activity, then sees in its query
 * tab that it stopped.
 */
async function cancelListed(page: Page, session: Locator) {
  await session.getByRole("button", { name: "Cancel" }).click();
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Cancel the query" }).click();
  await page.getByRole("link", { name: /Query \d+/ }).click();
  await expect(page.getByText("running…", { exact: true })).toHaveCount(0);
}

// `just e2e-engines <engine>` runs an engine's tests by the words their titles begin with, so a test that names no
// engine first would run in no engine's run.
test.beforeEach(({}, info) => {
  expect(
    engineOf(info.titlePath[1] ?? ""),
    "a test here begins with its database's name",
  ).toBeDefined();
});

for (const engine of engines) {
  test.describe(engine.name, () => {
    if (engine.inOrder) {
      test.describe.configure({ mode: "default" });
    }
    test.beforeEach(async ({ page }) => {
      await connectSaved(page, engine.saved);
    });

    test("names the engine and hides what it does not do", async ({ page }) => {
      await expect(statusLine(page).getByText(engine.version)).toBeVisible();
      await expect(page.getByRole("button", { name: "Run", exact: true })).toBeVisible();
      expect(await inConnectionMenu(page, "Server activity")).toBe(engine.activity ? 1 : 0);
    });

    test("explains a statement as a plan tree", async ({ page }) => {
      await typeSql(page, page.locator(".query-pane"), engine.query);
      await page.getByRole("button", { name: "Explain" }).click();
      const plan = page.locator(".plan-view");
      if (engine.analyzes === false) {
        // Explain plans at once, with no Explain analyze offered on the toolbar or in the palette.
        await expect(plan.getByText(/e2e_customers/).first()).toBeVisible();
        await searchPalette(page, "explain");
        await expect(page.getByRole("option", { name: /^Explain\sthe plan/ })).toBeVisible();
        await expect(page.getByRole("option", { name: /^Explain analyze/ })).toHaveCount(0);
        return;
      }
      await page.getByRole("menuitem", { name: "Explain analyze" }).click();
      await expect(plan.getByText(/execution [\d.,]+ ms/)).toBeVisible();
      await expect(plan.getByText(/e2e_customers/).first()).toBeVisible();
    });

    test("draws a typed EXPLAIN as its plan", async ({ page }) => {
      const typed = engine.typed;
      test.skip(typed === undefined, "its typed EXPLAIN answers rows");
      await runQuery(page, `${typed} ${engine.query}`);
      const plan = page.locator(".plan-view");
      await expect(plan.getByRole("table", { name: "Plan" })).toBeVisible();
      await expect(plan.getByText(/e2e_customers/).first()).toBeVisible();
      await expect(plan.getByRole("columnheader", { name: "own time" })).toBeVisible();
    });

    test("lists a running statement in the server activity", async ({ page }) => {
      const activity = engine.activity;
      test.skip(activity === null, "a file has no server");
      test.skip(!activity?.sleep, "no statement of the engine's runs long enough to list");
      if (!activity?.sleep) {
        return;
      }
      const marker = `e2e_activity_${test.info().workerIndex}_${Date.now()}`;
      await runQuery(page, activity.sleep(marker));
      await expect(page.getByText("running…", { exact: true })).toBeVisible();

      await serverActivity(page);
      await flip(page, "Active only");
      const session = page.getByRole("row").filter({ hasText: marker });
      // A Trino query is queued or planning before it runs, which Active only hides until a refresh.
      await expect(session).toContainText("active", { timeout: 15_000 });
      await expect(session.getByRole("button", { name: "Terminate" })).toHaveCount(
        activity.terminates === false ? 0 : 1,
      );
      if (!activity.cancels) {
        await expect(session.getByRole("button", { name: "Cancel" })).toHaveCount(0);
        return;
      }
      if (activity.unprivileged) {
        await expect(session.getByRole("button", { name: "Cancel" })).toBeVisible();
        await page.getByRole("link", { name: /Query \d+/ }).click();
        await page.locator(".query-toolbar").getByRole("button", { name: "Cancel" }).click();
        await expect(page.getByText("running…", { exact: true })).toHaveCount(0);
        return;
      }
      await cancelListed(page, session);
    });

    test("browses a table with paging, a WHERE box, and its structure", async ({ page }) => {
      await browseCustomers(page, engine.schema, "e2e_customers", engine.where, engine.sorts);

      await page.getByRole("tab", { name: "Structure" }).click();
      await expect(page.getByRole("heading", { name: /Columns/ })).toBeVisible();
      await expect(page.getByText(engine.definition)).toBeVisible();
    });

    test("stages edits, a new row, and a deletion, and commits them", async ({ page }) => {
      if (engine.edits === false && engine.inserts) {
        await insertRoundTrip(page, engine.schema, "e2e_appended");
        return;
      }
      if (engine.edits === false) {
        await openTable(page, engine.schema, "e2e_customers");
        await expect(page.getByRole("button", { name: "Insert", exact: true })).toBeDisabled();
        return;
      }
      await editRoundTrip(page, engine.schema, "e2e_editable");
    });

    test("edits a table without a primary key", async ({ page }) => {
      test.skip(engine.edits === false, "the engine edits no row");
      await editRoundTrip(page, engine.schema, "e2e_keyless");
    });

    test("deletes a referenced row with the rows that reference it", async ({ page }) => {
      test.skip(engine.edits === false, "the engine edits no row");
      await cascadeRoundTrip(page, engine.schema, "e2e_owners", "e2e_owned", 3);
    });

    test("edits and deletes rows keyed by bytes, shown as \\x and their hex", async ({ page }) => {
      const bytes = engine.bytes;
      test.skip(!bytes, "the seed keys no table by bytes");
      if (!bytes) {
        return;
      }
      await openTable(page, engine.schema, "e2e_uuids");
      await stageEdit(page, "alpha", "alpha-edited");
      const bar = pendingBar(page);
      await bar.getByRole("button", { name: "SQL" }).click();
      await expect(bar.getByLabel("Statements of the pending changes")).toContainText(bytes);
      await bar.getByRole("button", { name: "Commit", exact: true }).click();
      await expect(committed(page, 1)).toBeVisible();
      await expect(page.getByText("alpha-edited", { exact: true })).toBeVisible();
      await cascadeRoundTrip(page, engine.schema, "e2e_uuids", "e2e_uuid_kids", 3);
    });

    test("imports a CSV file, and keeps nothing of one the database refuses", async ({ page }) => {
      if (engine.imports === false) {
        await openTable(page, engine.schema, "e2e_customers");
        await importRefused(page);
        return;
      }
      await importRoundTrip(page, engine.schema, "e2e_imports", engine.refused);
    });

    test("imports a JSON file into a new table", async ({ page }) => {
      test.skip(engine.imports === false, "the engine imports nothing");
      await importJSONIntoNewTable(page, engine.schema, "e2e_from_json");
      await page.getByRole("tab", { name: "Structure" }).click();
      await dropTable(page, engine.schema, "e2e_from_json");
    });

    test("imports a CSV file into a new table, and leaves none where a row is refused", async ({
      page,
    }) => {
      test.skip(engine.imports === false, "the engine imports nothing");
      await importIntoNewTable(page, engine.schema, "e2e_from_file");
      await page.getByRole("tab", { name: "Structure" }).click();
      await dropTable(page, engine.schema, "e2e_from_file");
    });

    test("imports a Parquet file into a new table", async ({ page }) => {
      test.skip(engine.imports === false, "the engine imports nothing");
      await importParquetIntoNewTable(page, engine.schema, "e2e_parquet");
      await page.getByRole("tab", { name: "Structure" }).click();
      await dropTable(page, engine.schema, "e2e_parquet");
    });

    test("changes a table's structure, renames it, and drops it", async ({ page }) => {
      if (engine.shapes === null) {
        await openTable(page, engine.schema, "e2e_customers");
        await page.getByRole("tab", { name: "Structure" }).click();
        await expect(page.getByRole("button", { name: "Add column" })).toBeDisabled();
        return;
      }
      await structureRoundTrip(page, engine.schema, "e2e_shaped", engine.shapes);
    });

    test("lists what uses a table, and opens it", async ({ page }) => {
      if (!/^(PostgreSQL|MySQL|MariaDB|SQLite|SQL Server|Oracle)\b/.test(engine.name)) {
        await openTable(page, engine.schema, "e2e_customers");
        await page.getByRole("tab", { name: "Structure" }).click();
        await expect(page.getByRole("heading", { name: /Columns/ })).toBeVisible();
        await expect(page.getByRole("heading", { name: "Used by" })).toHaveCount(0);
        return;
      }
      await openTable(page, engine.schema, "e2e_owners");
      await page.getByRole("tab", { name: "Structure" }).click();
      await page.getByRole("button", { name: "Used by", exact: true }).click();
      const used = page.getByRole("region", { name: "Used by", exact: true });
      const key = used.getByRole("treeitem", { name: /^foreign key .*e2e_owned.* recorded/ });
      await expect(key).toBeVisible({ timeout: 20_000 });
      await expect(used.getByText(/^Not seen: /)).toBeVisible();
      await openDependency(key);
      await used.getByRole("button", { name: /^Open e2e_owned/ }).click();
      await page.waitForURL(new RegExp(`/t/${engine.schema}/e2e_owned$`));
    });

    test("edits a trigger's statement read back into the SQL drawer, and applies it", async ({
      page,
    }) => {
      test.skip(!engine.triggers, "the engine changes no trigger");
      await triggerRoundTrip(page, engine.schema, engine.triggers?.uncompiled);
    });

    test("expands a * to its table's columns, and writes a JOIN from a foreign key", async ({
      page,
    }) => {
      test.skip(engine.expands === false, "its catalog does not hold every column a * returns");
      await openSchema(page, engine.schema);
      const editor = page.getByRole("textbox", { name: "SQL editor" });
      const offers = page.locator(".cm-tooltip-autocomplete").getByRole("option");
      const named = (table: string) =>
        /\S*e2e_customers\S*/.exec(engine.query)![0].replace("e2e_customers", table);
      const expand = async () => {
        await page.keyboard.press("ControlOrMeta+Home");
        for (let i = 0; i < "SELECT *".length; i++) await page.keyboard.press("ArrowRight");
        await offers.filter({ hasText: "Expand * to columns" }).click();
        await expect(editor).not.toContainText("*");
        await page.keyboard.press("ControlOrMeta+Enter");
      };

      await typeOut(page, editor, `SELECT * FROM ${named("e2e_customers")} WHERE 1 = 1`);
      await expand();
      await expect(page.getByText("customer_001")).toBeVisible();
      if (engine.edits === false) {
        return;
      }

      await typeOut(page, editor, `SELECT * FROM ${named("e2e_owned")} d JOIN `);
      await offers.filter({ hasText: "foreign key" }).filter({ hasText: "e2e_owners" }).click();
      await expand();
      // Not beta's, which another test deletes meanwhile.
      await expect(page.getByRole("gridcell", { name: "gamma", exact: true })).toHaveCount(2);
    });

    test("runs statements and shows the database's error with its code", async ({ page }) => {
      await runQuery(page, engine.query);
      await expect(page.getByText("customer_001")).toBeVisible();
      await expect(page.getByText("SELECT 3")).toBeVisible();

      await runQuery(page, "SELEC oops");
      await expect(page.getByText(engine.syntaxError)).toBeVisible();
      await expect(page.getByText(engine.errorCode)).toBeVisible();
    });
  });
}

// Redis and Valkey hold keys, not tables: each logical database is a schema of one table, keys, a row a key, and the
// query editor takes Redis's commands. The specs read logical database 1, which global-setup.ts fills with the same
// keys on both; Valkey's spec connects and browses alone, since its edits are Redis's.
const redisFamily = [
  { name: "Redis", saved: savedRedisName, version: /Redis 8\.12/ },
  { name: "Valkey", saved: savedValkeyName, version: /Valkey 9\.2/ },
];

/** keyRow is the row of the open keys table whose key is key. */
function keyRow(page: Page, key: string) {
  return page
    .getByRole("row")
    .filter({ has: page.getByRole("gridcell", { name: key, exact: true }) });
}

/** findKeys applies a pattern to the condition box over the rows, which takes one as SCAN's MATCH does. */
async function findKeys(page: Page, pattern: string) {
  await page.getByRole("textbox", { name: /^Key pattern/ }).fill(pattern);
  await page.getByRole("button", { name: "Apply" }).click();
}

for (const engine of redisFamily) {
  test.describe(engine.name, () => {
    test.beforeEach(async ({ page }) => {
      await connectSaved(page, engine.saved);
    });

    test("names the engine and hides what it does not do", async ({ page }) => {
      await expect(statusLine(page).getByText(engine.version)).toBeVisible();
      expect(await inConnectionMenu(page, "Server activity")).toBe(1);
      await expect(page.getByRole("button", { name: "Run", exact: true })).toBeVisible();
      // Redis plans no command and its commands have no layout to format, and a logical database's one table is
      // made by none.
      await expect(page.getByRole("button", { name: "Explain" })).toHaveCount(0);
      await expect(page.getByRole("button", { name: "Format" })).toHaveCount(0);
      await expect(page.getByRole("button", { name: "New table" })).toBeDisabled();
    });

    test("browses a logical database's keys, a row a key, and finds them by a pattern", async ({
      page,
    }) => {
      await openTable(page, "1", "keys");
      // The seed's twelve keys: Redis's edit test commits a new key and a deleted one in one MULTI/EXEC, so the
      // count holds while it runs beside this one.
      await expect(page.getByText("12 rows").first()).toBeVisible();
      for (const header of ["key", "type", "ttl", "size", "value"]) {
        await expect(
          page.getByRole("columnheader", { name: new RegExp(`^${header}`) }),
        ).toBeVisible();
      }
      const shown: [string, string, string][] = [
        ["note:1", "string", "hello"],
        ["customer:1", "hash", '{"email":"ada@example.com","name":"Ada"}'],
        ["queue", "list", '["first","second","third"]'],
        ["tags", "set", '["blue","green","red"]'],
        ["scores", "zset", '{"alice":1,"bob":2,"carol":3}'],
      ];
      for (const [key, type, value] of shown) {
        const row = keyRow(page, key);
        await expect(row.getByRole("gridcell", { name: type, exact: true })).toBeVisible();
        await expect(row.getByRole("gridcell", { name: value, exact: true })).toBeVisible();
      }
      await expect(
        keyRow(page, "queue").getByRole("gridcell", { name: "3", exact: true }),
      ).toBeVisible();
      await expect(
        keyRow(page, "session:1").getByRole("gridcell", { name: /^[23],\d\d\d$/ }),
      ).toBeVisible();
      await expect(
        keyRow(page, "note:1").getByRole("gridcell", { name: "NULL", exact: true }),
      ).toBeVisible();

      await findKeys(page, "customer:*");
      await expect(page.getByText("3 rows").first()).toBeVisible();
      for (const key of ["customer:1", "customer:2", "customer:3"]) {
        await expect(keyRow(page, key)).toBeVisible();
      }
      await expect(keyRow(page, "note:1")).toHaveCount(0);
    });
  });
}

test.describe("Redis edits and commands", () => {
  test.beforeEach(async ({ page }) => {
    await connectSaved(page, savedRedisName);
  });

  test("imports nothing and changes no table's structure: a database's keys are its one table", async ({
    page,
  }) => {
    await openTable(page, "1", "keys");
    await importRefused(page);
    await page.getByRole("tab", { name: "Structure" }).click();
    await expect(page.getByRole("button", { name: "Add column" })).toBeDisabled();
    await structureMenu(page);
    await expect(page.getByRole("menuitem", { name: "Rename table" })).toHaveCount(0);
    await expect(page.getByRole("menuitem", { name: "Drop table" })).toBeDisabled();
  });

  test("commits a string's value, a hash's JSON, a TTL, a new key, and a deletion as commands", async ({
    page,
  }) => {
    await openTable(page, "1", "keys");
    // The edit: keys are this test's alone.
    await findKeys(page, "edit:*");
    await expect(page.getByText("4 rows").first()).toBeVisible();
    const bar = pendingBar(page);
    const drawer = page.locator("wa-drawer.cell-viewer");

    await stageEdit(page, "before", "after");

    // A collection's value opens in the JSON editor, its fields read back as text.
    await page
      .getByRole("gridcell", { name: '{"plan":"free","seats":"1"}', exact: true })
      .click({ button: "right" });
    await page.getByRole("menuitem", { name: "Edit value…" }).click();
    await drawer.getByRole("textbox", { name: "value" }).click();
    await page.keyboard.press("ControlOrMeta+a");
    await page.keyboard.insertText('{"plan": "team", "seats": 10}');
    await drawer.getByRole("button", { name: "Save" }).click();

    // A TTL from none: the cell starts as NULL.
    await keyRow(page, "edit:ttl")
      .getByRole("gridcell", { name: "NULL", exact: true })
      .click({ button: "right" });
    await page.getByRole("menuitem", { name: "Edit value…" }).click();
    await drawer.getByRole("switch", { name: "NULL" }).press("Space");
    await drawer.getByRole("textbox").fill("600");
    await drawer.getByRole("button", { name: "Save" }).click();

    // A new key: its name, its type, its value as JSON, and a TTL.
    await page.getByRole("button", { name: "Insert", exact: true }).click();
    const insert = page.locator("wa-drawer").filter({ hasText: "Insert into 1.keys" });
    const text = insert.locator("wa-textarea");
    await text.nth(0).getByRole("textbox").fill("edit:new");
    // Each select's menu is let close before the next opens: one still closing shows its options too. A type
    // starts at its default, string.
    const valueOption = page.getByRole("option", { name: "Value", exact: true });
    for (const column of ["type", "value", "ttl"]) {
      await insert.getByRole("combobox", { name: `How ${column} is filled` }).click();
      await valueOption.click();
      await expect(valueOption).toHaveCount(0);
    }
    await text.nth(1).getByRole("textbox").fill("list");
    await text.nth(2).getByRole("textbox").fill('["one","two"]');
    await insert.locator("wa-input").getByRole("textbox").fill("300");
    await insert.getByRole("button", { name: "Insert row" }).click();

    await keyRow(page, "edit:doomed").locator("wa-checkbox").click();
    await page.getByRole("button", { name: /Delete 1/ }).click();
    await expect(bar.getByText("5 pending changes", { exact: true })).toBeVisible();

    // The commands run in one MULTI/EXEC after a SELECT of the logical database.
    await bar.getByRole("button", { name: "Commands" }).click();
    const commands = bar.getByLabel("Statements of the pending changes");
    for (const command of [
      "SELECT 1",
      "DEL edit:doomed",
      "SET edit:string after KEEPTTL",
      "DEL edit:hash",
      "HSET edit:hash plan team seats 10",
      "EXPIRE edit:ttl 600",
      "RPUSH edit:new one two",
      "EXPIRE edit:new 300",
    ]) {
      await expect(commands).toContainText(command);
    }
    await bar.getByRole("button", { name: "Commit", exact: true }).click();
    await expect(committed(page, 5)).toBeVisible();
    await expect(bar).not.toBeVisible();

    await expect(page.getByText("4 rows").first()).toBeVisible();
    await expect(
      keyRow(page, "edit:string").getByRole("gridcell", { name: "after", exact: true }),
    ).toBeVisible();
    await expect(
      keyRow(page, "edit:hash").getByRole("gridcell", {
        name: '{"plan":"team","seats":"10"}',
        exact: true,
      }),
    ).toBeVisible();
    await expect(
      keyRow(page, "edit:ttl").getByRole("gridcell", { name: /^(59\d|600)$/ }),
    ).toBeVisible();
    const made = keyRow(page, "edit:new");
    await expect(made.getByRole("gridcell", { name: "list", exact: true })).toBeVisible();
    await expect(made.getByRole("gridcell", { name: '["one","two"]', exact: true })).toBeVisible();
    await expect(made.getByRole("gridcell", { name: /^(29\d|300)$/ })).toBeVisible();
    await expect(keyRow(page, "edit:doomed")).toHaveCount(0);
  });

  test("runs a command a line in a query tab, each reply a table, and shows Redis's error with its code", async ({
    page,
  }) => {
    // A query tab starts on the connection's logical database.
    await runQuery(page, "HGETALL customer:1");
    await expect(page.getByText("2 rows").first()).toBeVisible();
    await expect(page.getByRole("columnheader", { name: /^field/ })).toBeVisible();
    await expect(page.getByRole("columnheader", { name: /^value/ })).toBeVisible();
    await expect(page.getByRole("gridcell", { name: "Ada", exact: true })).toBeVisible();
    await expect(
      page.getByRole("gridcell", { name: "ada@example.com", exact: true }),
    ).toBeVisible();

    await runQuery(page, "GET note:1");
    await expect(page.getByRole("gridcell", { name: "hello", exact: true })).toBeVisible();

    await runQuery(page, "HGETALL note:1");
    await expect(
      page.getByText(/Operation against a key holding the wrong kind of value/),
    ).toBeVisible();
    await expect(page.getByText("WRONGTYPE", { exact: true })).toBeVisible();
  });

  test("highlights its commands and completes a command, a key after GET, and a database after SELECT", async ({
    page,
  }) => {
    const editor = page.getByRole("textbox", { name: "Command editor" });
    const list = page.locator(".cm-tooltip-autocomplete");
    const labels = list.locator(".cm-completionLabel");
    const retype = (text: string) => typeOut(page, editor, text);

    // A command and a container's subcommand are keywords, a quoted word a string, and a line whose first word
    // begins with # a comment, each in a color of its own.
    await editor.click();
    await page.keyboard.insertText(
      '# the seed\nCLIENT LIST\nHSET customer:9 name "Ada Lovelace" visits 3',
    );
    await page.keyboard.press("Escape");
    await expect(editor.locator(".tok-keyword")).toHaveText(["CLIENT", "LIST", "HSET"]);
    await expect(editor.locator(".tok-comment")).toHaveText(["# the seed"]);
    await expect(editor.locator(".tok-string")).toHaveText(['"Ada Lovelace"']);
    await expect(editor.locator(".tok-number")).toHaveText(["3"]);
    const colors = await Promise.all(
      [".tok-keyword", ".tok-string", ".tok-number", ".cm-line:last-child"].map((s) =>
        editor
          .locator(s)
          .first()
          .evaluate((el) => getComputedStyle(el).color),
      ),
    );
    expect(new Set(colors).size).toBe(4);

    // A command by its first letters, with its summary, and a container's subcommand after it.
    await retype("HGETA");
    await expect(labels.first()).toHaveText("HGETALL");
    await expect(list.getByRole("option").first()).toContainText(
      "Returns every field and value of a hash",
    );
    await retype("CLIENT LI");
    await expect(labels).toContainText(["LIST"]);

    // The keys a prefix begins, looked up on the connection's logical database, each with its type.
    await retype("GET cu");
    await expect(labels).toHaveText(["customer:1", "customer:2", "customer:3"]);
    await expect(list.getByRole("option").first()).toContainText("hash");
    await retype("GET no");
    await expect(labels).toHaveText(["note:1"]);
    await page.keyboard.press("Enter");
    await expect(editor).toHaveText("GET note:1");
    await page.keyboard.press("ControlOrMeta+Enter");
    await expect(page.getByRole("gridcell", { name: "hello", exact: true })).toBeVisible();

    // The server's logical databases, which SELECT takes, in its order, asked for with nothing typed.
    await retype("SELECT ");
    await page.keyboard.press("Control+Space");
    await expect(labels).toHaveText(Array.from({ length: 16 }, (_, i) => String(i)));
    await page.keyboard.type("1");
    await expect(labels).toHaveText(["1", "10", "11", "12", "13", "14", "15"]);
  });
});

/**
 * redisForm opens the form on Redis's choice, sees its port, and fills it in for the server url names and its
 * logical database.
 */
async function redisForm(page: Page, url: string) {
  await page.goto("/connect/new");
  await chooseEngine(page, "Redis");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  const port = fields.getByRole("spinbutton", { name: "Port" });
  await expect(port).toHaveValue("6379");
  const u = new URL(url);
  await fields.getByRole("textbox", { name: "Host" }).fill(u.hostname);
  await port.fill(u.port);
  await fields.getByRole("textbox", { name: "Database" }).fill(u.pathname.slice(1));
  await fields.getByRole("textbox", { name: "Username" }).fill(decodeURIComponent(u.username));
  await fields.getByRole("textbox", { name: "Password" }).fill(decodeURIComponent(u.password));
  return { fields, port };
}

test("Redis's form: its port, its TLS, no read-only session, and a logical database over TLS", async ({
  page,
}) => {
  const { fields, port } = await redisForm(page, redisURL);
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeDisabled();
  // The compose Redis's TLS port, on the test CA's certificate, which require does not verify.
  await fields.getByRole("combobox", { name: /^TLS/ }).click();
  await page.getByRole("option", { name: "require" }).click();
  await port.fill("6390");
  await connectOnce(page);
  await expect(statusLine(page).getByText(/Redis 8\.12/)).toBeVisible();
  await openTable(page, "1", "keys");
  await expect(keyRow(page, "note:1")).toBeVisible();
});

test("Valkey reached by Redis's choice is detected as Valkey", async ({ page }) => {
  await redisForm(page, valkeyURL);
  await connectOnce(page);
  await expect(statusLine(page).getByText(/Valkey 9\.2/)).toBeVisible();
});

/** fillLocalhost fills the form's fields for a compose server on localhost by its port: dbselect signs in to dbselect. */
async function fillLocalhost(fields: Locator, port: string) {
  await fields.getByRole("textbox", { name: "Host" }).fill("localhost");
  await fields.getByRole("spinbutton", { name: "Port" }).fill(port);
  await fields.getByRole("textbox", { name: "Database" }).fill("dbselect");
  await fields.getByRole("textbox", { name: "Username" }).fill("dbselect");
  await fields.getByRole("textbox", { name: "Password" }).fill("dbselect");
}

/**
 * urlTabs are each engine's URL tab: the choice that shows it, the example it shows, and a URL of that kind for the
 * compose server, named by the status line once it connects. An http:// or https:// URL names no engine, so it
 * connects as the choice; a scheme that names one connects as that engine, as MariaDB's does under MySQL's choice.
 */
const urlTabs: { name: string; choice?: string; example: string; url: string; version: RegExp }[] =
  [
    {
      name: "PostgreSQL",
      example: "postgres://user:password@localhost:5432/database",
      url: databaseURL,
      version: /PostgreSQL 19\./,
    },
    {
      name: "MySQL",
      choice: "MySQL or MariaDB",
      example: "mysql://user:password@localhost:3306/database",
      url: mysqlURL,
      version: /MySQL 8\.\d/,
    },
    {
      name: "MariaDB",
      choice: "MySQL or MariaDB",
      example: "mysql://user:password@localhost:3306/database",
      url: mariadbURL,
      version: /MariaDB 11\.\d/,
    },
    {
      name: "SQL Server",
      example: "sqlserver://user:password@localhost:1433?database=name",
      url: sqlserverURL,
      version: /SQL Server 2025/,
    },
    {
      name: "Oracle",
      example: "oracle://user:password@localhost:1521/FREEPDB1",
      url: oracleURL,
      version: /Oracle 26ai/,
    },
    {
      name: "ClickHouse",
      example: "clickhouse://user:password@localhost:9000/default",
      url: clickhouseURL,
      version: /ClickHouse 26\.8/,
    },
    {
      name: "Trino",
      example: "trino://user@localhost:8080/catalog/schema",
      url: trinoURL,
      version: /Trino 484/,
    },
    {
      name: "Firebird",
      example: "firebird://user:password@localhost:3050/var/lib/firebird/data/employee.fdb",
      url: firebirdURL,
      version: /Firebird 5\.0/,
    },
    {
      name: "CockroachDB",
      example: "cockroachdb://user:password@localhost:26257/defaultdb",
      url: cockroachdbURL.replace(/^postgres(ql)?:/, "cockroachdb:"),
      version: /CockroachDB 26\.4/,
    },
    {
      name: "DynamoDB",
      example: "dynamodb://AKIA…:secret@?region=us-east-1",
      url: dynamodbURL,
      version: /API 2012-08-10/,
    },
    {
      name: "MongoDB",
      example: "mongodb://user:password@localhost:27017/database?authSource=admin",
      url: mongodbURL,
      version: /MongoDB 9\.\d/,
    },
    {
      name: "Redis",
      example: "redis://user:password@localhost:6379/0",
      url: redisURL,
      version: /Redis 8\.12/,
    },
    {
      name: "Valkey",
      example: "valkey://user:password@localhost:6379/0",
      url: valkeyURL,
      version: /Valkey 9\.2/,
    },
    {
      name: "Elasticsearch",
      example: "https://elastic:password@localhost:9200",
      url: elasticsearchURL,
      version: /Elasticsearch 9\.\d+/,
    },
    {
      name: "OpenSearch",
      example: "https://admin:password@localhost:9200",
      url: opensearchURL,
      version: /OpenSearch 3\.\d+/,
    },
  ];

for (const tab of urlTabs) {
  test(`${tab.name} by the URL tab: its choice's example, and a URL of that kind connects`, async ({
    page,
  }) => {
    await page.goto("/connect/new");
    await chooseEngine(page, tab.choice ?? tab.name);
    await page.getByRole("tab", { name: "URL" }).click();
    const url = page.getByRole("textbox", { name: "Connection URL" });
    await expect(url).toHaveAttribute("placeholder", tab.example);
    await url.fill(tab.url);
    await connectOnce(page);
    await expect(statusLine(page).getByText(tab.version)).toBeVisible();
  });
}

test("CockroachDB ties a lock's waiters to the session that blocks them, and ends it", async ({
  page,
}) => {
  const locks = await cockroachLocks();
  try {
    await connectSaved(page, savedCockroachDBName);
    await serverActivity(page);
    const session = (id: string) =>
      page.getByRole("row").filter({ has: page.getByRole("cell", { name: id, exact: true }) });
    const holder = session(locks.holder);
    await expect(holder).toContainText("idle in transaction");
    await expect(holder).toContainText("Blocking 2");
    await expect(page.getByText(/^\d+ in transaction$/)).toBeVisible();
    await expect(page.getByText(/^\d+ blocked$/)).toBeVisible();
    for (const id of locks.waiters) {
      await expect(session(id)).toContainText(`Waiting for ${locks.holder}`);
    }

    // An id of 32 digits is drawn cut, and is whole to a copy and in its title. At a width of 1234 the pane is
    // 60rem, the narrowest that is a table, and at 1100 it is cards.
    const id = holder.getByTitle(locks.holder, { exact: true });
    await id.dblclick();
    expect(await page.evaluate(() => getSelection()?.toString().trim())).toBe(locks.holder);
    const own = page.getByRole("row").filter({ hasText: "yours" }).first();
    for (const width of [1280, 1234, 1100]) {
      await page.setViewportSize({ width, height: 720 });
      for (const row of [holder, ...locks.waiters.map(session), own]) {
        await row.scrollIntoViewIfNeeded();
        await expect(row.getByRole("button", { name: "Terminate" })).toBeInViewport({ ratio: 1 });
      }
    }
    await flip(page, "Active only");
    await expect(holder).toBeVisible();

    const link = { name: `Show session ${locks.holder}` };
    await session(locks.waiters[0]!).getByRole("button", link).click();
    await expect(holder).toBeFocused();
    await expect(holder).toHaveAttribute("data-marked");

    // A narrow window's card holds its own id and the one it waits for.
    await page.setViewportSize({ width: 390, height: 844 });
    const waiter = session(locks.waiters[1]!);
    await waiter.scrollIntoViewIfNeeded();
    expect(await waiter.evaluate((row) => row.scrollWidth <= row.clientWidth)).toBe(true);
    await waiter.getByRole("button", link).click();
    await expect(holder).toBeInViewport();

    await holder.getByRole("button", { name: "Terminate" }).click();
    await page
      .locator("wa-dialog[open]")
      .getByRole("button", { name: "Terminate", exact: true })
      .click();
    await expect(toast(page, `Terminated session ${locks.holder}`)).toBeVisible();
    await expect(page.getByText(`Waiting for ${locks.holder}`)).toHaveCount(0, { timeout: 15_000 });
  } finally {
    await locks.release();
  }
});

/** designable are the engines whose tables the ER diagram designs, by their saved connections: PostgreSQL's are design.spec.ts's. */
const designable = {
  MySQL: savedMySQLName,
  MariaDB: savedMariaDBName,
  SQLite: savedSQLiteName,
  "SQL Server": savedSQLServerName,
  Oracle: savedOracleName,
};

/** design opens a saved connection's diagram with Design on, and gives names no other run's tables have. */
async function design(page: Page, saved: string) {
  await connectSaved(page, saved);
  await connectionMenu(page, "ER diagram");
  await flip(page, "Design");
  const tag = Date.now().toString(36);
  return {
    names: [`parents_${tag}`, `children_${tag}`] as const,
    panel: page.getByRole("complementary", { name: "Table design" }),
    bar: page.getByRole("region", { name: "Pending diagram changes" }),
    diagram: page.getByRole("group", { name: /^ER diagram of/ }),
  };
}

type Designed = Awaited<ReturnType<typeof design>>;

/** designTable adds a table to the diagram, with a column where one is given. */
async function designTable(page: Page, { panel }: Designed, name: string, column?: string) {
  await page.getByRole("button", { name: "Add table" }).click();
  await expect(panel.getByLabel("Table name")).toBeFocused();
  await page.keyboard.type(name);
  if (column !== undefined) {
    const type = await panel.getByLabel("Type of id").inputValue();
    await panel.getByLabel("Name of new column").fill(column);
    // The id's own type, without how its value is made.
    await panel.getByLabel(`Type of ${column}`).fill(type.split(" ")[0]!);
  }
}

/** dropDesigned drops tables from the diagram's own form. */
async function dropDesigned(page: Page, { diagram, panel, bar }: Designed, names: string[]) {
  for (const name of names) {
    await diagram.getByRole("button", { name: new RegExp(`^Design ${name}`) }).focus();
    await page.keyboard.press("Enter");
    await panel.getByRole("button", { name: "Drop table" }).click();
    await expect(diagram.getByRole("button", { name: `Design ${name}, dropped` })).toBeVisible();
  }
  await bar.getByRole("button", { name: "Apply", exact: true }).click();
  const ask = page.locator("wa-dialog[open]");
  const schema = (await diagram.getAttribute("aria-label"))!.replace("ER diagram of ", "");
  await ask.getByRole("textbox", { name: /, the schema, to drop these 2 tables/ }).fill(schema);
  await ask.getByRole("button", { name: "Apply", exact: true }).click();
  await expect(bar).toHaveCount(0);
  for (const name of names) {
    await expect(diagram.locator(`[data-table="${name}"]`)).toHaveCount(0, { timeout: 20_000 });
  }
}

for (const [engine, saved] of Object.entries(designable)) {
  test(`${engine} makes two tables and the key between them from the ER diagram, and drops them there`, async ({
    page,
  }) => {
    test.slow();
    const designed = await design(page, saved);
    const { diagram, bar, names } = designed;
    const [parents, children] = names;
    await designTable(page, designed, parents);
    await designTable(page, designed, children, "parent_id");
    await page.keyboard.press("Escape");
    await diagram.getByRole("button", { name: `Design ${children}, new` }).focus();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("f");
    await page.keyboard.type(parents);
    await page.keyboard.press("Enter");
    await expect(bar).toContainText("2 new tables · 1 key");
    await bar.getByRole("button", { name: "Apply", exact: true }).click();
    await expect(toast(page, "Applied 3 structure changes")).toBeVisible();
    // The schema is read again first, which takes Oracle's catalog some seconds.
    await expect(diagram.locator(`[data-table="${children}"]`)).not.toContainText("NEW", {
      timeout: 20_000,
    });
    await expect(
      diagram.locator(".er-edge title", {
        hasText: `${children} (parent_id) references ${parents}`,
      }),
    ).toBeAttached();
    await dropDesigned(page, designed, [parents, children]);
  });
}

test("MySQL keeps the part of a design it applied before a refusal, says which, and leaves the rest pending", async ({
  page,
}) => {
  const designed = await design(page, savedMySQLName);
  const { diagram, panel, bar, names } = designed;
  const [parents, children] = names;
  await designTable(page, designed, parents);
  await designTable(page, designed, children, "parent_id");
  await panel.getByLabel("Type of parent_id").fill("varchar(20)");
  await panel.getByRole("button", { name: "Add foreign key" }).click();
  const dialog = page.locator("wa-dialog[open]");
  await dialog.getByRole("textbox", { name: "Columns", exact: true }).fill("parent_id");
  await dialog.getByRole("combobox", { name: "References" }).click();
  await page.getByRole("option", { name: new RegExp(`\\.${parents}$`) }).click();
  await dialog.getByRole("button", { name: "Add key" }).click();
  await expect(panel).toContainText("types differ: varchar(20), int AUTO_INCREMENT");

  await bar.getByRole("button", { name: "Apply", exact: true }).click();
  const refused = bar.getByRole("alert");
  await expect(refused).toContainText("2 of 3 changes were applied and stay. The next was refused");
  await expect(
    refused.getByRole("list", { name: "Statements that were applied" }).getByRole("listitem"),
  ).toHaveCount(2);
  await expect(bar).toContainText("1 pending change");
  await expect(diagram.locator(`[data-table="${parents}"]`)).not.toContainText("NEW");
  await expect(diagram.locator(`[data-table="${children}"]`)).toContainText("CHANGED");
  await dropDesigned(page, designed, [parents, children]);
});

test("MySQL picked in the engine picker changes the form, and connects by fields", async ({
  page,
}) => {
  await page.goto("/connect/new");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("5432");
  await expect(fields.getByRole("combobox", { name: "SSL mode" })).toBeVisible();

  await chooseEngine(page, "MySQL or MariaDB");
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("3306");
  await expect(fields.getByRole("combobox", { name: "TLS mode" })).toBeVisible();

  await fillLocalhost(fields, "3307");
  await connectOnce(page);
  await expect(statusLine(page).getByText(/MySQL 8\.\d/)).toBeVisible();
});

/** chooseKerberos picks Kerberos under Sign in with, on an engine whose traits take it. */
async function chooseKerberos(page: Page, fields: Locator) {
  await fields.getByRole("combobox", { name: "Sign in with" }).click();
  await page.getByRole("option", { name: "Kerberos" }).click();
}

/**
 * kerberosPassword signs in by the principal's password, in place of kinit's cache, the default: the compose KDC's
 * principal unless another realm's is named. Both realms' passwords are dbselect.
 */
async function kerberosPassword(
  page: Page,
  fields: Locator,
  principal = "dbselect@DBSELECT.TEST",
  kdc = "localhost:1088",
) {
  await fields.getByRole("combobox", { name: "Credentials" }).click();
  await page.getByRole("option", { name: "The principal's password" }).click();
  await fields.getByRole("textbox", { name: "Principal", exact: true }).fill(principal);
  await fields.getByRole("textbox", { name: "KDC" }).fill(kdc);
  await fields.getByRole("textbox", { name: "Kerberos password" }).fill("dbselect");
}

test("PostgreSQL signs in with Kerberos from the form, as the role it names", async ({ page }) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "PostgreSQL");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  const pg = new URL(databaseURL);
  await fields.getByRole("textbox", { name: "Host" }).fill(pg.hostname);
  await fields.getByRole("spinbutton", { name: "Port" }).fill(pg.port);
  // The compose pg_hba.conf signs in to this database by Kerberos alone.
  await fields.getByRole("textbox", { name: "Database" }).fill("kerberos");
  await chooseKerberos(page, fields);
  await kerberosPassword(page, fields);
  const username = fields.getByRole("textbox", { name: "Username" });
  await expect(username).toHaveAttribute("placeholder", "dbselect");
  await expect(fields.getByRole("textbox", { name: "Server principal" })).toHaveAttribute(
    "placeholder",
    `postgres/${pg.hostname}`,
  );
  // pg_ident.conf maps the principal to this role too.
  await username.fill("kerberos_reader");
  await connectOnce(page);
  await runQuery(page, "SELECT current_user AS signed_in");
  await expect(page.getByText("kerberos_reader", { exact: true })).toBeVisible();
});

test("PostgreSQL through PgBouncer from the form: the pooler's switch on by its host, and a SET refused", async ({
  page,
}) => {
  const pgbouncer = poolers.find((p) => p.name === "PgBouncer");
  test.skip(!pgbouncer, "DBSELECT_TEST_PGBOUNCER_URL is not set");
  const pooler = new URL(pgbouncer?.url ?? "");
  await page.goto("/connect/new");
  await chooseEngine(page, "PostgreSQL");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await moreOptions(page);
  await flip(page, "Read-only");
  // Supabase's shared pooler on 6543 is in transaction mode: the switch turns on, and the read-only session off.
  await fields.getByRole("spinbutton", { name: "Port" }).fill("6543");
  await fields.getByRole("textbox", { name: "Host" }).fill("aws-0-us-east-1.pooler.supabase.com");
  const switched = page.getByRole("switch", { name: /^Through a connection pooler/ });
  await expect(switched).toBeChecked();
  await expect(page.getByText("On: the host is Supabase's pooler on port 6543")).toBeVisible();
  await expect(page.getByRole("switch", { name: "Read-only" })).not.toBeChecked();
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeDisabled();
  await fields.getByRole("textbox", { name: "Host" }).fill(pooler.hostname);
  await fields.getByRole("spinbutton", { name: "Port" }).fill(pooler.port);
  await fields.getByRole("textbox", { name: "Database" }).fill(pooler.pathname.slice(1));
  await fields.getByRole("textbox", { name: "Username" }).fill(pooler.username);
  await fields.getByRole("textbox", { name: "Password" }).fill(pooler.password);
  await expect(switched).toBeChecked();
  await connectOnce(page);
  await runQuery(page, "SET search_path = pg_catalog");
  await expect(page.getByText(/through a connection pooler, SET changes/)).toBeVisible();
  await expect(page.getByText("Use SET LOCAL inside a transaction")).toBeVisible();
});

test("ClickHouse signs in with Kerberos over HTTP from the form, and offers none natively", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "ClickHouse");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("combobox", { name: "Sign in with" })).toHaveCount(0);
  await fields.getByRole("combobox", { name: "Protocol" }).click();
  await page.getByRole("option", { name: "HTTP" }).click();
  await fields.getByRole("textbox", { name: "Host" }).fill("localhost");
  await fields.getByRole("spinbutton", { name: "Port" }).fill(new URL(clickhouseHTTP).port);
  await fields.getByRole("textbox", { name: "Database" }).fill("dbselect");
  await chooseKerberos(page, fields);
  await expect(fields.getByRole("textbox", { name: "Username" })).toHaveCount(0);
  await expect(fields.getByRole("textbox", { name: "Server principal" })).toHaveAttribute(
    "placeholder",
    "HTTP/localhost",
  );
  await kerberosPassword(page, fields);
  await connectOnce(page);
  await expect(statusLine(page).getByText(/ClickHouse 26\.8/)).toBeVisible();
  await runQuery(page, "SELECT concat('signed in as ', currentUser()) AS signed_in");
  await expect(page.getByText("signed in as dbselect", { exact: true })).toBeVisible();
});

test("SQL Server signs in with Kerberos from the form, to the server principal named", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "SQL Server");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  // The compose's sqlserver-ad, in the AD realm; its SPN names its host, not this address.
  await fields.getByRole("textbox", { name: "Host" }).fill("127.0.0.1");
  await fields.getByRole("spinbutton", { name: "Port" }).fill("1435");
  await chooseKerberos(page, fields);
  await expect(fields.getByRole("textbox", { name: "Username" })).toHaveCount(0);
  const server = fields.getByRole("textbox", { name: "Server principal" });
  await expect(server).toHaveAttribute("placeholder", "MSSQLSvc/127.0.0.1:1435");
  await server.fill("MSSQLSvc/sqlserver-ad.ad.dbselect.test:1433");
  await kerberosPassword(page, fields, "alice@AD.DBSELECT.TEST", "localhost:1089");
  await connectOnce(page);
  await runQuery(page, "SELECT SUSER_SNAME() AS signed_in");
  await expect(page.getByText("DBSELECT\\alice", { exact: true })).toBeVisible();
});

/** switchDatabase opens a saved connection and switches it to another database of its server from its menu. */
async function switchDatabase(page: Page, saved: string, database: string) {
  await connectSaved(page, saved);
  await page.getByRole("button", { name: saved }).click();
  await page.getByRole("menuitem", { name: "Switch database" }).hover();
  await page.getByRole("menuitem", { name: new RegExp(`^${database}\\b`) }).click();
  await expect(
    page.getByRole("button", { name: new RegExp(`^${database} @ localhost`) }),
  ).toBeVisible();
}

test("SQL Server switches to another database on the same server", async ({ page }) => {
  await switchDatabase(page, savedSQLServerName, "master");
});

test("SQL Server shows each result set of a batch in a tab of its own", async ({ page }) => {
  await connectSaved(page, savedSQLServerName);
  await runQuery(
    page,
    "SELECT 'first' AS a\nSELECT 'second' AS b UNION ALL SELECT 'third'\nGO\nSELECT 4 AS c",
  );
  await expect(page.getByRole("tab", { name: /^1\.1 1 row$/ })).toBeVisible();
  const second = page.getByRole("tab", { name: /^1\.2 2 rows$/ });
  await expect(second).toBeVisible();
  await expect(page.getByRole("tab", { name: /^2 SELECT 1$/ })).toBeVisible();
  await second.click();
  await expect(page.getByRole("grid", { name: "Result 2 of statement 1" })).toContainText("third");
  await page.getByRole("radio", { name: "Chart" }).click();
  await expect(
    page.getByText(
      "A saved chart draws a statement of one result set, and this one returns several.",
    ),
  ).toBeVisible();
});

test("MySQL changes a procedure from a snapshot, once it has said that its grants are lost where they cannot be read", async ({
  page,
}, testInfo) => {
  const path = testInfo.outputPath("procedures.schema.json");
  const made = (body: string) =>
    `DROP PROCEDURE IF EXISTS e2e_compared;\nCREATE PROCEDURE e2e_compared(IN a int) SELECT ${body} AS given`;
  await connectSaved(page, savedMySQLName);
  await runQuery(page, made("a * 2"));
  await connectionMenu(page, "Save schema snapshot…");
  const saving = openDialog(page, "Save a schema snapshot");
  await saving.getByRole("textbox", { name: "File" }).fill(path);
  await saving.getByRole("button", { name: "Save snapshot" }).click();
  await expect(toast(page, "Saved a snapshot")).toBeVisible();
  await page.getByRole("link", { name: /^Query 1/ }).click();
  await runQuery(page, made("a + a"));

  await searchPalette(page, "Compare with a schema snapshot");
  await page.keyboard.press("Enter");
  const asking = openDialog(page, "Compare with a schema snapshot");
  await asking.getByRole("textbox", { name: "schema snapshot's path" }).fill(path);
  await asking.getByRole("button", { name: "Compare", exact: true }).click();
  await pick(page, "Target schema", "dbselect");
  const changed = page.getByRole("checkbox", { name: "Change procedure e2e_compared" });
  await expect(changed).toBeChecked();
  // Other specs make and drop tables of this database meanwhile.
  await page.getByRole("button", { name: "Check none" }).click();
  await flip(page, /^Change procedure e2e_compared$/, "checkbox");
  await checkedChanges(page).getByRole("button", { name: "Apply 1 change" }).click();
  const confirm = openDialog(page, "Apply to dbselect");
  await expect(confirm).toContainText("This login may not read them (mysql.procs_priv)");
  await expect(confirm.getByLabel("Every statement that will run")).toContainText("DROP PROCEDURE");
  await expectAccessible(page, "what a changed procedure loses");
  await confirm.getByRole("button", { name: "Apply 1 change" }).click();
  await expect(toast(page, "Applied 1 change to dbselect")).toBeVisible();
  await expect(changed).toHaveCount(0);
  await page.getByRole("link", { name: /^Query 1/ }).click();
  await runQuery(page, "DROP PROCEDURE e2e_compared");
});

/** openRoutine opens the tab of a routine the run before it made, a packaged one's from its package's branch. */
async function openRoutine(page: Page, schema: string, branches: string[], label: string) {
  await expect(page.locator(".query-status").getByRole("status")).toBeVisible();
  // The tree's menu opens once the tree is read.
  const tree = await openSchema(page, schema);
  await page.getByRole("button", { name: "Catalog options" }).click();
  await page.getByRole("menuitem", { name: "Refresh" }).click();
  const item = tree.locator("wa-tree-item[data-routine]", { hasText: label });
  // The tree takes a click on an item it has only just been given as focus alone, a time in a few hundred.
  await expect(async () => {
    for (const branch of branches) {
      if (!(await item.isVisible())) {
        await tree.getByText(branch, { exact: true }).click({ timeout: 2_000 });
      }
    }
    await item.click({ timeout: 2_000 });
    await page.waitForURL(/\/r\//, { timeout: 2_000 });
  }).toPass();
}

for (const routine of [
  {
    title: "MySQL runs and saves a procedure, dropped and made again",
    saved: savedMySQLName,
    schema: "dbselect",
    drop: "DROP PROCEDURE IF EXISTS e2e_routine",
    make: "CREATE PROCEDURE e2e_routine(IN a int, OUT b int) BEGIN SET b = a + 1; SELECT a AS given; END",
    change:
      "CREATE PROCEDURE e2e_routine(IN a int, OUT b int) BEGIN SET b = a + 100; SELECT a AS given; END",
    a: "a",
    plan: /DROP PROCEDURE/,
    save: "Drop and save",
  },
  {
    title: "MariaDB runs and saves a procedure, replaced where it is",
    saved: savedMariaDBName,
    schema: "dbselect",
    drop: "DROP PROCEDURE IF EXISTS e2e_routine",
    make: "CREATE PROCEDURE e2e_routine(IN a int, OUT b int) BEGIN SET b = a + 1; SELECT a AS given; END",
    change:
      "CREATE PROCEDURE e2e_routine(IN a int, OUT b int) BEGIN SET b = a + 100; SELECT a AS given; END",
    a: "a",
    plan: /CREATE OR REPLACE/,
    save: "Save",
  },
  {
    title: "SQL Server runs and saves a procedure, replaced where it is",
    saved: savedSQLServerName,
    schema: "dbo",
    drop: "DROP PROCEDURE IF EXISTS dbo.e2e_routine",
    make: "GO\nCREATE PROCEDURE dbo.e2e_routine @a int, @b int OUTPUT AS SET @b = @a + 1; SELECT @a AS given;",
    change:
      "CREATE PROCEDURE dbo.e2e_routine @a int, @b int OUTPUT AS SET @b = @a + 100; SELECT @a AS given;",
    a: "@a",
    plan: /ALTER/,
    save: "Save",
  },
]) {
  test(routine.title, async ({ page }) => {
    await connectSaved(page, routine.saved);
    await runQuery(page, `${routine.drop};\n${routine.make}`);
    await openRoutine(page, routine.schema, ["Functions"], "e2e_routine");
    const run = page.getByRole("toolbar", { name: "Routine" }).getByRole("button", { name: "Run" });
    const ran = async (b: string) => {
      await page.getByRole("tab", { name: /^Arguments/ }).click();
      await page.getByRole("textbox", { name: `${routine.a} value` }).fill("7");
      await run.click();
      await expect(page.getByRole("tab", { name: /^1 1 row$/ })).toBeVisible();
      await page.getByRole("tab", { name: "Output" }).click();
      await expect(
        page.getByRole("tabpanel", { name: "Output" }).locator("dd", { hasText: b }),
      ).toBeVisible();
    };
    await ran("8");
    await typeOut(page, page.locator(".routine-pane .cm-content"), routine.change);
    await page.keyboard.press("ControlOrMeta+s");
    const dialog = page.locator("wa-dialog[open]");
    await expect(dialog.getByLabel("What will run")).toContainText(routine.plan);
    await dialog.getByRole("button", { name: routine.save }).click();
    await expect(toast(page, `Saved ${routine.schema}.e2e_routine`)).toBeVisible();
    await ran("107");
    await page.getByRole("button", { name: "New query" }).click();
    await runQuery(page, routine.drop);
  });
}

test("Oracle opens a package, runs its function, and lists the errors of a source that does not compile", async ({
  page,
}) => {
  await connectSaved(page, savedOracleName);
  await runQuery(
    page,
    `CREATE OR REPLACE PACKAGE e2e_pkg AS
  FUNCTION twice(n NUMBER) RETURN NUMBER;
END e2e_pkg;
/
CREATE OR REPLACE PACKAGE BODY e2e_pkg AS
  FUNCTION twice(n NUMBER) RETURN NUMBER IS
  BEGIN
    DBMS_OUTPUT.PUT_LINE('doubling ' || n);
    RETURN n * 2;
  END;
END e2e_pkg;
/`,
  );
  await openRoutine(page, "DBSELECT", ["Packages", "E2E_PKG"], "TWICE");
  await page.getByRole("textbox", { name: "N value" }).fill("21");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("tabpanel", { name: "Output" }).locator("dd")).toHaveText("42");
  await page.getByRole("tab", { name: "Messages" }).click();
  await expect(page.getByRole("list", { name: "Messages" })).toHaveText("doubling 21");

  const editor = page.locator(".routine-pane .cm-content");
  await expect(editor).toContainText("PACKAGE BODY");
  await typeOut(
    page,
    editor,
    `CREATE OR REPLACE PACKAGE BODY e2e_pkg AS
  FUNCTION twice(n NUMBER) RETURN NUMBER IS
  BEGIN
    RETURN nothing_here;
  END;
END e2e_pkg;`,
  );
  await page.keyboard.press("ControlOrMeta+s");
  await page.locator("wa-dialog[open]").getByRole("button", { name: "Save", exact: true }).click();
  const errors = page.getByRole("list", { name: "Compile errors" });
  await expect(errors).toContainText("NOTHING_HERE");
  await errors.getByRole("button", { name: "Body, line 4, column 12" }).click();
  await expect(page.locator(".routine-pane .cm-activeLine")).toContainText("RETURN nothing_here");
  await expect(
    page.getByRole("toolbar", { name: "Routine" }).getByRole("button", { name: "Run" }),
  ).toBeDisabled();
  await page.getByRole("button", { name: "New query" }).click();
  await runQuery(page, "DROP PACKAGE e2e_pkg");
});

test("SQL Server's form: its port, its encryption, and no read-only session", async ({ page }) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "SQL Server");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("1433");
  await expect(fields.getByRole("combobox", { name: "Encryption" })).toBeVisible();
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeDisabled();
  await expect(page.getByText("SQL Server cannot hold a session read-only")).toBeVisible();
});

test("Oracle's form: its port, its service name, its TLS, and a read-only session", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "Oracle");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("1521");
  await expect(fields.getByRole("textbox", { name: "Service name" })).toBeVisible();
  // The form opened on PostgreSQL, whose default is prefer.
  await expect(fields.getByRole("combobox", { name: "TLS" })).toHaveValue("default (disable)");
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeEnabled();
});

test("Oracle signs in with Kerberos from the form", async ({ page }) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "Oracle");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  const oracle = new URL(oracleURL);
  await fields.getByRole("textbox", { name: "Host" }).fill(oracle.hostname);
  await fields.getByRole("spinbutton", { name: "Port" }).fill(oracle.port);
  await fields.getByRole("textbox", { name: "Service name" }).fill(oracle.pathname.slice(1));
  await chooseKerberos(page, fields);
  await expect(fields.getByRole("textbox", { name: "Username" })).toHaveCount(0);
  await kerberosPassword(page, fields);
  await connectOnce(page);
  await expect(statusLine(page).getByText(/Oracle 26ai/)).toBeVisible();
  await runQuery(page, "SELECT USER AS signed_in FROM dual");
  await expect(
    page.getByRole("gridcell", { name: "DBSELECT_KERBEROS", exact: true }),
  ).toBeVisible();
});

test("Oracle connects by a TNS alias over TCPS with its wallet, from the form", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "Oracle");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await fields.getByRole("combobox", { name: "Connect by" }).click();
  await page.getByRole("option", { name: "A TNS alias" }).click();
  await expect(fields.getByRole("textbox", { name: "Host" })).toHaveCount(0);
  await fields.getByRole("textbox", { name: "Wallet directory" }).fill(oracleTNS);
  await expect(fields.getByText(`Read from ${oracleTNS}/tnsnames.ora.`)).toBeVisible();
  await fields.getByRole("combobox", { name: "Alias" }).click();
  await page.getByRole("option", { name: /dbselect_tcps/ }).click();
  await expect(fields.getByRole("combobox", { name: "TLS" })).toHaveValue("verify");
  await fields.getByRole("textbox", { name: "Username" }).fill("dbselect");
  await fields.getByRole("textbox", { name: "Password" }).fill("dbselect");
  await connectOnce(page);
  await expect(statusLine(page).getByText(/Oracle 26ai/)).toBeVisible();
  await runQuery(page, "SELECT SYS_CONTEXT('USERENV', 'NETWORK_PROTOCOL') AS protocol FROM dual");
  await expect(page.getByText("tcps", { exact: true })).toBeVisible();
});

test("ClickHouse's form: its protocols' ports, its TLS, a read-only session, and HTTP connecting", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "ClickHouse");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  const port = fields.getByRole("spinbutton", { name: "Port" });
  await expect(port).toHaveValue("9000");
  await expect(fields.getByRole("combobox", { name: "TLS" })).toBeVisible();
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeEnabled();

  // A port left at its default follows the TLS mode, then the protocol. Each select opens once: one opened
  // again could wait out the test's timeout for its option to settle.
  await fields.getByRole("combobox", { name: "TLS" }).click();
  await page.getByRole("option", { name: "verify" }).click();
  await expect(port).toHaveValue("9440");
  await fields.getByRole("combobox", { name: "Protocol" }).click();
  await page.getByRole("option", { name: "HTTP" }).click();
  await expect(port).toHaveValue("8443");

  await page.goto("/connect/new");
  await chooseEngine(page, "ClickHouse");
  await fields.getByRole("combobox", { name: "Protocol" }).click();
  await page.getByRole("option", { name: "HTTP" }).click();
  await expect(port).toHaveValue("8123");
  await fillLocalhost(fields, new URL(clickhouseHTTP).port);
  await connectOnce(page);
  await expect(statusLine(page).getByText(/ClickHouse 26\.8/)).toBeVisible();
});

test("Firebird's form: its port, its database's path, its wire encryption, and no read-only session", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "Firebird");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("3050");
  await expect(fields.getByRole("textbox", { name: "Database path or alias" })).toBeVisible();
  await expect(fields.getByRole("combobox", { name: "Wire encryption" })).toBeVisible();
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeDisabled();
});

test("Trino's form: its port under TLS, its catalog, and a read-only session", async ({ page }) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "Trino");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  const port = fields.getByRole("spinbutton", { name: "Port" });
  await expect(port).toHaveValue("8080");
  await expect(fields.getByRole("textbox", { name: "Catalog" })).toBeVisible();
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeEnabled();

  // A port left at its default follows the TLS mode; a port typed stays. The select opens once a page, as on
  // ClickHouse's form.
  await fields.getByRole("combobox", { name: "TLS" }).click();
  await page.getByRole("option", { name: "verify", exact: true }).click();
  await expect(port).toHaveValue("8443");

  await page.goto("/connect/new");
  await chooseEngine(page, "Trino");
  await port.fill("8099");
  await fields.getByRole("combobox", { name: "TLS" }).click();
  await page.getByRole("option", { name: "verify", exact: true }).click();
  await expect(port).toHaveValue("8099");
});

for (const [name, saved] of [
  ["Elasticsearch", savedElasticsearchName],
  ["OpenSearch", savedOpenSearchName],
] as const) {
  test(`${name}'s rows are copied and saved as no INSERT, which its SQL lacks`, async ({
    page,
    context,
  }) => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    await connectSaved(page, saved);
    await runQuery(page, "SELECT id FROM e2e_customers WHERE id = 7");
    await expect(page.getByText("1 row", { exact: true })).toBeVisible();
    await page.getByRole("gridcell", { name: "7", exact: true }).click({ button: "right" });
    await expect(page.getByRole("menuitem", { name: "Copy row as JSON" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: /INSERT/ })).toHaveCount(0);
    await page.getByRole("menuitem", { name: "Copy as SQL literal" }).click();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("7");
    await page.getByRole("button", { name: "Export", exact: true }).click();
    await expect(page.getByRole("menuitem", { name: "Download CSV" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: /SQL/ })).toHaveCount(0);
  });
}

test("Elasticsearch's form: no database, an API key, a Cloud ID, and the cluster opened", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "Elasticsearch");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("9200");
  await expect(fields.getByRole("textbox", { name: "Database" })).toHaveCount(0);
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeEnabled();

  await fields.getByRole("combobox", { name: "Sign in with" }).click();
  await page.getByRole("option", { name: "An API key" }).click();
  await expect(fields.getByRole("textbox", { name: "Username" })).toHaveCount(0);
  await expect(fields.getByLabel("API key")).toBeVisible();

  // A Cloud ID names the deployment's Elasticsearch under its domain, over HTTPS.
  const cloudID = `prod:${Buffer.from("us-east-1.aws.found.io$abc123$def456").toString("base64")}`;
  await fields.getByRole("textbox", { name: "Host" }).fill(cloudID);
  await expect(fields.getByRole("textbox", { name: "Host" })).toHaveValue(
    "abc123.us-east-1.aws.found.io",
  );
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("443");
  await expect(fields.getByRole("combobox", { name: "TLS" })).toHaveValue("verify");

  await fields.getByRole("combobox", { name: "Sign in with" }).click();
  await page.getByRole("option", { name: "A user and a password" }).click();
  await fields.getByRole("textbox", { name: "Host" }).fill("localhost");
  await fields.getByRole("spinbutton", { name: "Port" }).fill("9201");
  await fields.getByRole("textbox", { name: "Username" }).fill("elastic");
  await fields.getByLabel("Password", { exact: true }).fill("dbselect");
  await connectOnce(page);
  await expect(statusLine(page).getByText(/Elasticsearch 9\.\d+/)).toBeVisible();
});

/**
 * newTable opens New table on a saved connection and fills in e2e_made, with a second column beside the dialog's id
 * key, in the schema given where the login sees more than one: the dialog asks for none where it sees one.
 */
async function newTable(page: Page, saved: string, column: string, type: string, schema?: string) {
  await connectSaved(page, saved);
  await page.getByRole("button", { name: "New table" }).click();
  const dialog = page.locator("wa-dialog[open]");
  if (schema !== undefined) {
    await dialog.getByRole("combobox", { name: "Schema" }).click();
    await page.getByRole("option", { name: schema, exact: true }).click();
  }
  await dialog.getByRole("textbox", { name: "Table name" }).fill("e2e_made");
  await dialog.getByRole("button", { name: "Add column" }).click();
  await dialog.getByRole("textbox", { name: "Name of column 2" }).fill(column);
  await dialog.getByRole("textbox", { name: "Type of column 2" }).fill(type);
  return { dialog, statement: dialog.getByLabel("Statement") };
}

/** trinoHTTPS fills Trino's form for the compose Trino's HTTPS, on the test CA's certificate, unverified. */
async function trinoHTTPS(page: Page): Promise<Locator> {
  await page.goto("/connect/new");
  await chooseEngine(page, "Trino");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await fields.getByRole("combobox", { name: "TLS" }).click();
  await page.getByRole("option", { name: "require" }).click();
  await fields.getByRole("textbox", { name: "Host" }).fill("localhost");
  await fields.getByRole("spinbutton", { name: "Port" }).fill("8099");
  await fields.getByRole("textbox", { name: "Catalog" }).fill("tpch.tiny");
  return fields;
}

/** signedInToTrino connects once with the form as filled, and sees Trino take the login as dbselect. */
async function signedInToTrino(page: Page) {
  await connectOnce(page);
  await expect(statusLine(page).getByText(/Trino 484/)).toBeVisible();
  await runQuery(page, "SELECT concat('as ', current_user) AS signed_in");
  await expect(page.getByText("as dbselect", { exact: true })).toBeVisible();
}

test("Trino signs in with Kerberos from the form, over HTTPS", async ({ page }) => {
  // The compose Trino's HTTPS takes Kerberos as trino/localhost.
  const fields = await trinoHTTPS(page);
  await chooseKerberos(page, fields);
  await expect(fields.getByRole("textbox", { name: "Username" })).toHaveCount(0);
  await expect(fields.getByRole("textbox", { name: "Server principal" })).toHaveAttribute(
    "placeholder",
    "trino/localhost",
  );
  await kerberosPassword(page, fields);
  await connectOnce(page);
  await expect(statusLine(page).getByText(/Trino 484/)).toBeVisible();
  await runQuery(page, "SELECT current_user AS signed_in");
  await expect(page.getByText("dbselect@DBSELECT.TEST", { exact: true })).toBeVisible();
});

test("Trino signs in with a JWT from the form, as the token's subject", async ({ page }) => {
  const fields = await trinoHTTPS(page);
  await fields.getByRole("combobox", { name: "Sign in with" }).click();
  await page.getByRole("option", { name: "A JWT" }).click();
  await expect(fields.getByRole("textbox", { name: "Username" })).toHaveAttribute(
    "placeholder",
    "the token's subject",
  );
  const token = readFileSync(join(tlsDir, "trino.jwt"), "utf8").trim();
  await fields.getByRole("textbox", { name: "JWT" }).fill(token);
  await signedInToTrino(page);
});

test("Trino signs in with a client certificate alone from the form", async ({ page }) => {
  const fields = await trinoHTTPS(page);
  await fields
    .getByRole("textbox", { name: "Client certificate" })
    .fill(join(tlsDir, "client.pem"));
  await fields.getByRole("textbox", { name: "Client key" }).fill(join(tlsDir, "client.key"));
  await signedInToTrino(page);
});

test("Trino switches to another catalog of the same server", async ({ page }) => {
  await switchDatabase(page, savedTrinoName, "tpch");
});

/**
 * expectMergedByMonth sees the open Structure tab's Overview name a ReplacingMergeTree partitioned by day's month,
 * and is the tab's panel: New table's dialog, closed, still holds the engines it suggests.
 */
async function expectMergedByMonth(page: Page) {
  const structure = page.getByRole("tabpanel", { name: "Structure" });
  // The Overview's fact: the definition names the engine too.
  await expect(
    structure.getByRole("definition").filter({ hasText: /^ReplacingMergeTree$/ }),
  ).toBeVisible();
  await expect(structure.getByText("toYYYYMM(day)", { exact: true })).toBeVisible();
  return structure;
}

test("ClickHouse reads a merging table's rows with FINAL, and lists its partitions", async ({
  page,
}) => {
  await connectSaved(page, savedClickHouseName);
  await openTable(page, "dbselect", "e2e_replaced");
  const rows = page.getByRole("grid", { name: "Rows of dbselect.e2e_replaced" });
  await expect(rows.getByText("old", { exact: true })).toBeVisible();
  await expect(rows.getByText("new", { exact: true })).toBeVisible();
  await flip(page, "FINAL");
  await expect(rows.getByText("old", { exact: true })).toHaveCount(0);
  await expect(rows.getByText("new", { exact: true })).toBeVisible();
  await expect(rows.getByText("other", { exact: true })).toBeVisible();

  await page.getByRole("tab", { name: "Structure" }).click();
  await expect(page.getByRole("heading", { name: /Partitions/ })).toBeVisible();
  const partitions = page.getByRole("grid", { name: "Partitions" });
  await expect(partitions.getByText("202610", { exact: true })).toBeVisible();
  await expect(partitions.getByText("202611", { exact: true })).toBeVisible();
  await expectMergedByMonth(page);
});

test("ClickHouse's New table takes an engine, an Order by, and a Partition by", async ({
  page,
}) => {
  const { dialog, statement } = await newTable(page, savedClickHouseName, "day", "Date");
  // A type with a comma inside its parentheses is one suggestion.
  const types = dialog.getByRole("group", { name: /^Types for / });
  await expect(types.getByRole("button", { name: "Decimal(10, 2)", exact: true })).toBeVisible();
  // ClickHouse partitions by no column that takes NULL.
  await dialog.locator("wa-checkbox", { hasText: "NULL" }).nth(1).click();
  await expect(statement).toContainText("`day` Date NOT NULL");
  // A MergeTree sorted by its primary key is the default.
  await expect(statement).toContainText("ENGINE = MergeTree");
  await expect(statement).toContainText("ORDER BY `id`");

  // The engine's own options are folded under the columns, and say what they hold while shut.
  await dialog.getByText("Create options", { exact: true }).click();
  // Log takes no key, which the dialog's id column is.
  const tableEngine = dialog.getByRole("combobox", { name: "Engine" });
  await tableEngine.fill("Log");
  await expect(
    dialog.getByText(
      "the Log engine takes no primary key, which only the MergeTree family's engines take",
    ),
  ).toBeVisible();

  // A suggestion picked counts as typed.
  await tableEngine.fill("Replacing");
  await page.getByRole("option", { name: "ReplacingMergeTree", exact: true }).click();
  await expect(statement).toContainText("ENGINE = ReplacingMergeTree");
  await dialog.getByRole("textbox", { name: "Partition by" }).fill("toYYYYMM(day)");
  await expect(statement).toContainText("PARTITION BY toYYYYMM(day)");
  await dialog.getByRole("textbox", { name: "Order by" }).fill("(id, day)");
  await expect(statement).toContainText("PRIMARY KEY `id`");
  await expect(statement).toContainText("ORDER BY (id, day)");
  await dialog.getByRole("button", { name: "Create table" }).click();
  await expect(toast(page, "Created dbselect.e2e_made")).toBeVisible();

  await page.getByRole("tab", { name: "Structure" }).click();
  const structure = await expectMergedByMonth(page);
  await expect(structure.getByText("id, day", { exact: true })).toBeVisible();
  await dropTable(page, "dbselect", "e2e_made");
});

test.describe("a SQLite file", () => {
  const chooseSQLite = async (page: Page) => {
    await page.goto("/connect/new");
    await chooseEngine(page, "SQLite");
    return page.locator("form.connection-form");
  };

  test("opens by its path, and shows a value as the file holds it", async ({ page }) => {
    const form = await chooseSQLite(page);
    await expect(page.getByRole("tab", { name: "URL" })).toHaveCount(0);
    await expect(form.getByRole("textbox", { name: "Host" })).toHaveCount(0);
    // The OS file dialog is the desktop shell's: a browser cannot hand the server a path.
    await expect(form.getByRole("button", { name: "Browse…" })).toHaveCount(0);

    await form.getByRole("textbox", { name: "Database file" }).fill(sqliteFile);
    await connectOnce(page);
    await expect(statusLine(page).getByText(/SQLite 3\.\d+/)).toBeVisible();
    await expect(statusLine(page).getByText(sqliteFile)).toBeVisible();

    await openTable(page, "main", "e2e_customers");
    await expect(page.getByText("2024-01-15 10:30:00").first()).toBeVisible();
    await expect(page.getByText("120 rows").first()).toBeVisible();
  });

  test("refuses a path with no file, and makes none", async ({ page }) => {
    const form = await chooseSQLite(page);
    await form.getByRole("textbox", { name: "Database file" }).fill(`${sqliteFile}.typo`);
    await page.getByRole("button", { name: "Connect once" }).click();
    await expect(page.getByText(`there is no file at ${sqliteFile}.typo`)).toBeVisible();
    expect(existsSync(`${sqliteFile}.typo`)).toBe(false);
  });
});

// DynamoDB has no SQL schema: a region's tables, browsed by pages that follow one another, edited by their key in
// one transaction, and queried in PartiQL. The seed writes the customers into one partition, so a scan reads them
// in their sort key's order.
test.describe("DynamoDB", () => {
  const region = "us-east-1";
  test.beforeEach(async ({ page }) => {
    await connectSaved(page, savedDynamoDBName);
  });

  test("names the engine and hides what it does not do", async ({ page }) => {
    await expect(statusLine(page).getByText(/API 2012-08-10/)).toBeVisible();
    expect(await inConnectionMenu(page, "Server activity")).toBe(0);
    await expect(page.getByRole("button", { name: "Explain" })).toHaveCount(0);
    await openTable(page, region, "e2e_customers");
    await importRefused(page);
  });

  test("browses a table page after page, a WHERE box, and its structure", async ({ page }) => {
    await openTable(page, region, "e2e_customers");
    await expect(page.getByText("customer_001")).toBeVisible();
    // Every tenth customer has no note, which is no NULL.
    await expect(page.getByText("absent", { exact: true }).first()).toBeVisible();
    await page.getByRole("button", { name: "Next page" }).click();
    await expect(page.getByText("customer_026")).toBeVisible();
    await page.getByRole("button", { name: "Next page" }).click();
    await expect(page.getByText("customer_051")).toBeVisible();

    await filterLastTwo(page, "column_name = 'example'", '"id" > 118');
    await expect(page.getByText('"TableName": "e2e_customers"')).toBeVisible();
  });

  test("shows and copies an attribute, and a type, that only a later page's item holds", async ({
    page,
    context,
  }) => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    await openTable(page, region, "e2e_fields");
    await expect(page.getByText("text", { exact: true }).first()).toBeVisible();
    for (const first of [26, 51, 76, 101, 126]) {
      await page.getByRole("button", { name: "Next page" }).click();
      await expect(page.locator(".pager-range")).toContainText(`${first}–`);
    }
    await expect(page.getByRole("columnheader", { name: "seen" })).toBeVisible();
    await page.getByRole("gridcell", { name: "late", exact: true }).click({ button: "right" });
    await page.getByRole("menuitem", { name: /^Copy row as INSERT/ }).click();
    await expect(toast(page, "Copied the row as an INSERT")).toBeVisible();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain(
      `VALUE {'group': 'all', 'id': 130, 'v': 42, 'seen': 'late'};`,
    );
  });

  test("stages an edit, a new item, and a deletion, and commits them", async ({ page }) => {
    await openTable(page, region, "e2e_editable");
    const bar = pendingBar(page);
    await stageEdit(page, "alpha", "alpha-edited");

    await page.getByRole("button", { name: "Insert", exact: true }).click();
    const insert = page
      .locator("wa-drawer")
      .filter({ hasText: `Insert into ${region}.e2e_editable` });
    for (const [column, value] of [
      ["id", "c"],
      ["label", "gamma"],
      ["qty", "7"],
    ] as const) {
      const field = insert
        .locator(".insert-field")
        .filter({ has: page.getByText(column, { exact: true }) });
      await field.getByRole("combobox", { name: `How ${column} is filled` }).click();
      await page.getByRole("option", { name: "Value", exact: true }).click();
      await field.getByRole("textbox").fill(value);
    }
    await insert.getByRole("button", { name: "Insert row" }).click();
    await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();

    await bar.getByRole("button", { name: "SQL" }).click();
    const sql = bar.getByLabel("Statements of the pending changes");
    await expect(sql).toContainText(`SET "label" = 'alpha-edited' WHERE "id" = 'a'`);
    await expect(sql).toContainText(`VALUE {'id': 'c', 'label': 'gamma', 'qty': 7}`);
    await bar.getByRole("button", { name: "Commit", exact: true }).click();
    await expect(committed(page, 2)).toBeVisible();
    await expect(page.getByText("alpha-edited")).toBeVisible();
    await expect(page.getByText("gamma")).toBeVisible();

    await deleteGamma(page);

    // An attribute an item holds can be taken off it.
    await page
      .getByRole("row")
      .filter({ hasText: "beta" })
      .getByText("2", { exact: true })
      .click({ button: "right" });
    await page.getByRole("menuitem", { name: "Unset field" }).click();
    await expect(committed(page, 1)).toHaveCount(0);
    await page.keyboard.press("ControlOrMeta+s");
    await expect(committed(page, 1)).toBeVisible();
    await expect(
      page.getByRole("row").filter({ hasText: "beta" }).getByText("absent"),
    ).toBeVisible();
  });

  test("runs PartiQL and shows DynamoDB's error with its code", async ({ page }) => {
    await runQuery(
      page,
      `SELECT "id", "name" FROM "e2e_customers" WHERE "group" = 'all' AND "id" < 4`,
    );
    await expect(page.getByText("customer_001")).toBeVisible();
    await expect(page.getByText("SELECT 3")).toBeVisible();

    await runQuery(page, "SELEC oops");
    await expect(page.getByText(/wasn't well formed/)).toBeVisible();
    await expect(page.getByText("ValidationException")).toBeVisible();
  });
});

test("DynamoDB's form: a profile signs in with no key and no password", async ({ page }) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "DynamoDB");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("textbox", { name: "Username" })).toHaveCount(0);
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toBeDisabled();
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeDisabled();
  await expect(page.getByRole("combobox", { name: "Store password in" })).toBeVisible();

  await fields.getByRole("combobox", { name: "Sign in with" }).click();
  await page.getByRole("option", { name: "A profile of the AWS CLI" }).click();
  await expect(fields.getByRole("textbox", { name: "Profile" })).toBeVisible();
  await expect(fields.getByRole("textbox", { name: "Access key ID" })).toHaveCount(0);
  await expect(page.getByRole("combobox", { name: "Store password in" })).toHaveCount(0);
});

test("DynamoDB's form: an access key and DynamoDB Local's endpoint connect once", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "DynamoDB");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  const local = new URL(dynamodbURL);
  await fields.getByRole("textbox", { name: "Region" }).fill("us-east-1");
  await fields.getByRole("textbox", { name: "Access key ID" }).fill("dbselect");
  await fields.getByLabel("Secret access key").fill("dbselect");
  await fields.getByRole("textbox", { name: "Endpoint host" }).fill(local.hostname);
  await fields.getByRole("spinbutton", { name: "Port" }).fill(local.port);
  await fields.getByRole("combobox", { name: "TLS" }).click();
  await page.getByRole("option", { name: "disable", exact: true }).click();
  await connectOnce(page);
  await openTable(page, "us-east-1", "e2e_customers");
  await expect(page.getByText("customer_001")).toBeVisible();
});

// MongoDB's documents are rows, its console its own language: the same screens, read and written its way.
test.describe("MongoDB", () => {
  const schema = "dbselect_e2e";
  test.beforeEach(async ({ page }) => {
    await connectSaved(page, savedMongoDBName);
  });

  test("names the engine and browses a collection by a filter document", async ({ page }) => {
    await expect(statusLine(page).getByText(/MongoDB 9\.\d/)).toBeVisible();
    await openTable(page, schema, "e2e_customers");
    await expect(page.getByText("120 rows").first()).toBeVisible();
    await expect(page.getByText("customer_001")).toBeVisible();
    // Every tenth customer has no note, which is absent rather than null.
    await expect(page.getByText("absent", { exact: true }).first()).toBeVisible();
    await page.getByRole("button", { name: "Next page" }).click();
    await expect(page.getByText("customer_026")).toBeVisible();

    await filterLastTwo(page, '{status: "shipped"}', "{_id: {$gt: 118}}");
    await expect(page.getByText('db.createCollection("e2e_customers")')).toBeVisible();
    await expect(page.getByText("in 108 of 120 documents sampled")).toBeVisible();
  });

  test("runs its commands, completes a collection, and marks what it cannot read", async ({
    page,
  }) => {
    await runQuery(page, "db.e2e_customers.find({_id: {$lte: 3}}).sort({_id: -1})");
    await expect(page.getByText("customer_003")).toBeVisible();
    await expect(page.getByText("FIND 3").first()).toBeVisible();

    await runQuery(page, `db.e2e_customers.find({name: customer})`);
    await expect(page.getByText(/customer is not a value/)).toBeVisible();

    await typeOut(page, page.locator(".cm-content"), "db.e2e_c");
    await expect(page.locator(".cm-tooltip-autocomplete")).toContainText("e2e_customers");
  });

  test("explains a find as a plan tree", async ({ page }) => {
    await typeSql(
      page,
      page.locator(".query-pane"),
      `db.e2e_customers.find({name: "customer_005"})`,
    );
    await page.getByRole("button", { name: "Explain" }).click();
    await page.getByRole("menuitem", { name: "Explain analyze" }).click();
    const plan = page.locator(".plan-view");
    await expect(plan.getByText(/execution [\d.,]+ ms/)).toBeVisible();
    await expect(plan.getByText(/e2e_customers/).first()).toBeVisible();
  });

  test("stages an edit, a new document, an unset field, and a deletion, and commits them", async ({
    page,
  }) => {
    await openTable(page, schema, "e2e_editable");
    await expect(page.getByText("alpha")).toBeVisible();
    const bar = pendingBar(page);
    await stageEdit(page, "alpha", "alpha-edited");
    await stageInsert(page, schema, "e2e_editable");
    await expect(bar.getByText("2 pending changes", { exact: true })).toBeVisible();
    await bar.getByRole("button", { name: "Commands" }).click();
    const commands = bar.getByLabel("Statements of the pending changes");
    await expect(commands).toContainText(
      'db.e2e_editable.updateOne({_id: 1}, {$set: {label: "alpha-edited"}})',
    );
    await expect(commands).toContainText('db.e2e_editable.insertOne({label: "gamma", qty: 7})');
    await bar.getByRole("button", { name: "Commit", exact: true }).click();
    await expect(committed(page, 2)).toBeVisible();
    await expect(page.getByText("gamma")).toBeVisible();

    await page.getByText("beta", { exact: true }).click({ button: "right" });
    await page.getByRole("menuitem", { name: "Unset field" }).click();
    await expect(bar.getByText("1 pending change", { exact: true })).toBeVisible();
    await page.keyboard.press("ControlOrMeta+s");
    await expect(committed(page, 1)).toBeVisible();
    await expect(page.getByText("beta", { exact: true })).not.toBeVisible();
    await expect(page.getByText("absent", { exact: true })).toBeVisible();

    await deleteGamma(page);
  });

  test.describe("a pipeline's stages", () => {
    const pipeline = [
      "// The report.",
      "db.e2e_customers.aggregate([",
      "  {$match: {_id: {$lte: 100}}}, // the first",
      "  {$group: {_id: null, n: {$sum: 1}}},",
      "  {$project: {_id: 0, n: 1}}",
      "], {allowDiskUse: true})",
    ].join("\n");

    const stage = (page: Page, n: number) => page.locator(".stage-card").nth(n - 1);
    const out = (page: Page, n: number) => stage(page, n).locator(".stage-out");
    const text = async (page: Page) => {
      await page.getByRole("button", { name: "Back to the text" }).click();
      const lines = await page.locator(".query-editor > .sql-editor .cm-line").allTextContents();
      await page.getByRole("button", { name: "Stages", exact: true }).click();
      await expect(stage(page, 1)).toBeVisible();
      return lines.join("\n");
    };
    const leave = async (page: Page) => {
      const back = page.getByRole("button", { name: "Back to the text" }).first();
      if (await back.isVisible()) {
        await back.click();
      }
    };
    const open = async (page: Page, sql: string) => {
      await leave(page);
      await typeSql(page, page.locator(".query-pane"), sql);
      await page.getByRole("button", { name: "Stages", exact: true }).click();
    };
    const names = (page: Page) => page.locator(".stage-name");

    test("are edited, turned off, and undone in step with the text", async ({ page }) => {
      await open(page, pipeline);
      await expect(names(page)).toHaveText(["$match", "$group", "$project"]);
      await expect(out(page, 1)).toContainText(
        "100 documents of e2e_customers pass stage 1, all read. 10 of 100 out.",
      );
      await expect(out(page, 3).getByRole("button", { name: /^Document 1/ })).toContainText(
        '{"n": 100}',
      );

      await stage(page, 1).getByText("100", { exact: true }).dblclick();
      await page.keyboard.type("50");
      await expect(out(page, 3).getByRole("button", { name: /^Document 1/ })).toContainText(
        '{"n": 50}',
      );
      await expect.poll(() => text(page)).toBe(pipeline.replace("100", "50"));

      await stage(page, 2).getByRole("switch").press("Space");
      await expect(stage(page, 2).getByText("off", { exact: true })).toBeVisible();
      await expect(out(page, 3)).toContainText("10 of 50 out");
      await expect
        .poll(() => text(page))
        .toBe(pipeline.replace("100", "50").replace("  {$group", "  // {$group"));

      await stage(page, 1).locator(".cm-content").focus();
      await page.keyboard.press("ControlOrMeta+z");
      await expect(stage(page, 2).getByText("off", { exact: true })).toHaveCount(0);
      await page.keyboard.press("ControlOrMeta+z");
      await expect.poll(() => text(page)).toBe(pipeline);

      // Run is the whole pipeline's, and to a stage the ones down to it.
      await page.getByRole("button", { name: "Run", exact: true }).click();
      await expect(page.locator(".query-results").getByText("AGGREGATE 1").first()).toBeVisible();
      await out(page, 1).getByRole("button", { name: "Run to here" }).click();
      await expect(page.locator(".query-results").getByText("AGGREGATE 100").first()).toBeVisible();
    });

    test("are moved by the keyboard and the pointer, added, and removed", async ({ page }) => {
      // Tall enough for every stage: a drag does not begin on a grip that is scrolled as it is pressed.
      await page.setViewportSize({ width: 1280, height: 2400 });
      await open(page, pipeline);
      const grip = page.getByRole("button", { name: "Move stage 3, $project" });
      await grip.focus();
      await page.keyboard.press("Alt+ArrowUp");
      await expect(names(page)).toHaveText(["$match", "$project", "$group"]);
      await expect(page.getByRole("button", { name: "Move stage 2, $project" })).toBeFocused();
      await expect(page.getByText("$project is now stage 2 of 3.")).toBeAttached();

      await page
        .getByRole("button", { name: "Move stage 3, $group" })
        .dragTo(page.getByRole("button", { name: "Move stage 1, $match" }));
      await expect(names(page)).toHaveText(["$group", "$match", "$project"]);
      await expect
        .poll(() => text(page))
        .toBe(
          [
            "// The report.",
            "db.e2e_customers.aggregate([",
            "  {$group: {_id: null, n: {$sum: 1}}},",
            "  {$match: {_id: {$lte: 100}}}, // the first",
            "  {$project: {_id: 0, n: 1}}",
            "], {allowDiskUse: true})",
          ].join("\n"),
        );

      const add = page.getByRole("combobox", { name: "Add a stage" });
      await add.click();
      await add.fill("$lim");
      await page.getByRole("option", { name: /^\$limit/ }).click();
      await expect(names(page)).toHaveText(["$group", "$match", "$project", "$limit"]);
      // The new stage's place is selected, to be typed over.
      await page.keyboard.type("3");
      await expect.poll(() => text(page)).toContain("  { $limit: 3 }\n], {allowDiskUse");

      await stage(page, 4).getByRole("button", { name: "More for stage 4" }).click();
      await page.getByRole("menuitem", { name: "Remove" }).click();
      await expect(names(page)).toHaveText(["$group", "$match", "$project"]);
      await page
        .getByText("Removed stage 4, $limit.")
        .getByRole("button", { name: "Undo" })
        .click();
      await expect(names(page)).toHaveText(["$group", "$match", "$project", "$limit"]);
    });

    test("preview a sample that says it is one, or the whole, and never a write", async ({
      page,
    }) => {
      const many = "e2e_stages";
      await runQuery(
        page,
        `db.aggregate([{$documents: [{}]}, {$set: {_id: {$range: [0, 1500]}}}, {$unwind: "$_id"}, {$set: {third: {$mod: ["$_id", 3]}}}, {$out: "${many}"}])`,
      );
      await expect(page.getByText(/^AGGREGATE/).first()).toBeVisible();
      await open(
        page,
        `db.${many}.aggregate([{$group: {_id: "$third", n: {$sum: 1}}}, {$sort: {_id: 1}}, {$match: {_id: 7}}, {$out: "${many}_out"}, {$limit: 1}])`,
      );
      await expect(out(page, 2)).toContainText(
        `3 of 3 out, from the first 1,000 documents of ${many}.`,
      );
      await expect(out(page, 2)).toContainText(
        `Worked out from the 1,000 read, not from all of ${many}.`,
      );
      await expect(out(page, 2).getByRole("button", { name: /^Document 1/ })).toContainText(
        '{"_id": 0, "n": 334}',
      );
      await expect(out(page, 3)).toContainText("came out. All of e2e_stages may give some.");
      await expect(out(page, 4)).toContainText(
        `$out replaces ${many}_out with what reaches this stage. A preview never runs it: only Run does.`,
      );
      await expect(out(page, 5)).toContainText("Stage 4 writes, so a preview stops before it");

      await out(page, 3).getByRole("button", { name: "Read the whole collection" }).click();
      await expect(out(page, 2).getByRole("button", { name: /^Document 1/ })).toContainText(
        '{"_id": 0, "n": 500}',
      );
      await expect(out(page, 2)).not.toContainText("sample");

      await open(page, `db.${many}.aggregate([{$match: {}}])`);
      await expect(out(page, 1)).toContainText("The first 10 out.");
      await out(page, 1)
        .getByRole("button", { name: /^Count/ })
        .click();
      await expect(out(page, 1)).toContainText("10 of 1,500 out.");

      await out(page, 1)
        .getByRole("button", { name: /^Document 2 / })
        .click();
      await expect(page.locator(".cell-viewer")).toContainText('"third": 1');
      await page.keyboard.press("Escape");
      await leave(page);
      await runQuery(page, `db.${many}.drop()`);
    });

    test("say what is wrong with one, and keep the rest", async ({ page }) => {
      await open(page, pipeline.replace("$group", "$grup"));
      await expect(out(page, 1)).toContainText("10 of 100 out");
      await expect(out(page, 2)).toContainText("Stage 2 was refused");
      await expect(out(page, 2)).toContainText("Unrecognized pipeline stage name: '$grup'");
      await expect(out(page, 3)).toContainText("Stage 2 was refused, so nothing reaches this one.");

      const second = stage(page, 2).locator(".cm-content");
      await second.click();
      await page.keyboard.press("ControlOrMeta+End");
      await page.keyboard.press("Backspace");
      await expect(stage(page, 2).getByText("can’t be read")).toBeVisible();
      await expect(out(page, 1)).toContainText("10 of 100 out");
      await expect(out(page, 3)).toContainText("Waits on stage 2.");
      await expect(stage(page, 1).getByRole("switch")).toBeDisabled();
      await page.keyboard.press("ControlOrMeta+z");
      await expect(stage(page, 2).getByText("can’t be read")).toHaveCount(0);
      await expect.poll(() => text(page)).toBe(pipeline.replace("$group", "$grup"));

      // Never rewritten: a text that holds no pipeline, or one that cannot be read, says so.
      await open(page, "db.e2e_customers.find({})");
      await expect(page.getByText("No pipeline at the cursor")).toBeVisible();
      await open(page, "db.e2e_customers.aggregate([{$match: {a: 1}, {$limit: 1}])");
      await expect(page.getByText("This pipeline can’t be read")).toBeVisible();
      await page.getByRole("button", { name: "Show it in the text" }).click();
      await expect(page.locator(".query-editor > .sql-editor .cm-content")).toBeFocused();
    });

    test("begin from nothing, and from the pipeline picked of several", async ({ page }) => {
      await page.locator(".query-pane .cm-content").click();
      await page.getByRole("button", { name: "Stages", exact: true }).click();
      await page.getByRole("combobox", { name: "Collection" }).fill("e2e_customers");
      await page.getByRole("button", { name: "Start a pipeline" }).click();
      await expect(page.getByText("No stage yet: every document of e2e_customers")).toBeVisible();
      const add = page.getByRole("combobox", { name: "Add a stage" });
      await add.fill("$coun");
      await page.getByRole("option", { name: /^\$count/ }).click();
      await expect(out(page, 1)).toContainText('{"count": 120}');

      await open(
        page,
        "db.e2e_customers.aggregate([{$skip: 119}])\ndb.e2e_customers.aggregate([{$limit: 2}])",
      );
      await expect(names(page)).toHaveText(["$limit"]);
      await page.getByRole("combobox", { name: "Pipeline" }).click();
      await page.getByRole("option", { name: /^line 1 / }).click();
      await expect(names(page)).toHaveText(["$skip"]);
      await page.getByRole("button", { name: "Run", exact: true }).click();
      await expect(page.locator(".query-results").getByText("AGGREGATE 1").first()).toBeVisible();

      await page.setViewportSize({ width: 390, height: 844 });
      for (const name of ["Pipeline", "Previews read"]) {
        await expect(page.getByRole("combobox", { name })).toBeInViewport({ ratio: 1 });
      }
    });

    for (const colorScheme of ["light", "dark"] as const) {
      test(`are accessible in the ${colorScheme} scheme, wide and at 390 pixels`, async ({
        page,
      }) => {
        await page.emulateMedia({ colorScheme });
        await open(
          page,
          pipeline
            .replace("  {$group", "  // {$group")
            .replace("n: 1}}\n", 'n: 1}},\n  {$grup: 1},\n  {$out: "e2e_never"}\n'),
        );
        await expect(out(page, 4)).toContainText("Unrecognized pipeline stage name");
        // axe takes a label scrolled out of the list for a hidden one.
        const add = page.getByRole("combobox", { name: "Add a stage" });
        await add.scrollIntoViewIfNeeded();
        await expectAccessible(page, "the stages", ".stages");
        await page.setViewportSize({ width: 390, height: 844 });
        await expect(out(page, 1)).toContainText("10 of 100 out");
        await out(page, 1).getByText("10 documents").click();
        await expect(out(page, 1).getByRole("button", { name: /^Document 10 / })).toBeVisible();
        await add.scrollIntoViewIfNeeded();
        await expectAccessible(page, "the stages at 390 pixels", ".stages");
        const wider = await page.evaluate(
          () => document.documentElement.scrollWidth > document.documentElement.clientWidth,
        );
        expect(wider).toBe(false);
      });
    }
  });

  test("imports a CSV file, and keeps nothing of one the database refuses", async ({ page }) => {
    await importRoundTrip(page, schema, "e2e_imports");
  });

  test("lists a running command in the server activity and cancels it", async ({ page }) => {
    const marker = `e2e_activity_${test.info().workerIndex}_${Date.now()}`;
    await runQuery(
      page,
      `db.e2e_customers.find({name: {$ne: "${marker}"}, $where: "sleep(250) || true"})`,
    );
    await expect(page.getByText("running…", { exact: true })).toBeVisible();
    await serverActivity(page);
    const session = page.getByRole("row").filter({ hasText: marker });
    await expect(session).toContainText("active", { timeout: 15_000 });
    await expect(session.getByRole("button", { name: "Terminate" })).toHaveCount(0);
    await cancelListed(page, session);
  });
});

test("MongoDB's form: its port, an optional login, its TLS, and no read-only session", async ({
  page,
}) => {
  await page.goto("/connect/new");
  await chooseEngine(page, "MongoDB");
  const fields = page.getByRole("tabpanel", { name: "Fields" });
  await expect(fields.getByRole("spinbutton", { name: "Port" })).toHaveValue("27017");
  await expect(fields.getByText("Empty connects without signing in")).toBeVisible();
  await expect(fields.getByRole("combobox", { name: "TLS" })).toBeVisible();
  await moreOptions(page);
  await expect(page.getByRole("switch", { name: "Read-only" })).toBeDisabled();
});

/** events runs statements on the compose MySQL. */
async function events(statements: string[]) {
  const url = new URL(mysqlURL);
  const connection = await createConnection({
    host: url.hostname,
    port: Number(url.port),
    user: url.username,
    password: url.password,
  });
  try {
    for (const sql of statements) await connection.query(sql);
  } finally {
    await connection.end();
  }
}

async function scheduledJobs(page: Page) {
  await connectionMenu(page, "Scheduled jobs");
  await page.waitForURL(/\/jobs$/);
}

test("MySQL: says what an edit of a JSON that holds a date changes, and nothing of one that holds its text", async ({
  page,
}) => {
  const table = `e2e_typed_${randomBytes(4).toString("hex")}`;
  await events([
    `CREATE TABLE dbselect.${table} (id INT PRIMARY KEY, doc JSON)`,
    `INSERT INTO dbselect.${table} VALUES (1, JSON_OBJECT('held', DATE'2026-01-02')), (2, '{"text": "2026-01-02"}')`,
  ]);
  try {
    await connectSaved(page, savedMySQLName);
    await openTable(page, "dbselect", table);
    const drawer = page.locator("wa-drawer.cell-viewer");
    const edit = async (doc: string) => {
      await page.getByRole("gridcell", { name: doc, exact: true }).click({ button: "right" });
      await page.getByRole("menuitem", { name: "Edit value…" }).click();
      await expect(drawer.getByRole("button", { name: "Save" })).toBeVisible();
    };
    await edit('{"held": "2026-01-02"}');
    await expect(drawer.getByRole("note")).toHaveText(
      "An edit changes more than you type: the JSON's dates become text.",
    );
    await expectAccessible(page, "the editor's note");
    await page.keyboard.press("Escape");
    await expect(drawer.getByRole("button", { name: "Save" })).toHaveCount(0);
    await edit('{"text": "2026-01-02"}');
    await expect(drawer.getByRole("note")).toHaveCount(0);
  } finally {
    await events([`DROP TABLE dbselect.${table}`]);
  }
});

test("MySQL: lists the server's events, and disables and enables one", async ({ page }) => {
  const name = `e2e_job_${randomBytes(4).toString("hex")}`;
  await events([
    `CREATE EVENT dbselect.${name}_ran ON SCHEDULE EVERY 1 SECOND ON COMPLETION PRESERVE DO DO 0`,
    `CREATE EVENT dbselect.${name}_ahead ON SCHEDULE EVERY 1 WEEK STARTS '2037-01-02 03:04:05' COMMENT 'ahead of its time' DO SELECT 'swept'`,
  ]);
  try {
    await connectSaved(page, savedMySQLName);
    await scheduledJobs(page);
    const filter = page.getByRole("searchbox", { name: "Filter the jobs" });
    await filter.fill(name);
    const row = (which: string) => page.getByRole("row").filter({ hasText: `${name}_${which}` });
    await expect(row("ahead")).toContainText("never ran");
    await expect(row("ahead")).toContainText("EVERY 1 WEEK STARTS '2037-01-02 03:04:05'");
    await expect(row("ahead")).toContainText("2037-01-02 03:04:05");
    await expect(async () => {
      await page.getByRole("button", { name: "Refresh" }).click();
      await expect(row("ran")).toContainText("result not kept", { timeout: 1000 });
    }).toPass();

    // The screen names the clock its times are on, and says that MySQL runs no event by hand.
    await expect(page.getByText(/Times are on the server's clock/)).toContainText(
      "MySQL cannot start a job outside its schedule",
    );
    await expect(page.getByRole("button", { name: /^Run now/ })).toHaveCount(0);
    // This login holds EVENT on one database, so it is told that the server may run others.
    await expect(page.getByText(/The server may run others/)).toBeVisible();
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme });
      await expectAccessible(page, `the list of jobs, ${colorScheme}`);
    }

    await row("ahead")
      .getByRole("button", { name: `dbselect.${name}_ahead`, exact: true })
      .click();
    const drawer = page.locator("wa-drawer[open]");
    await expect(drawer).toContainText("ahead of its time");
    await expect(drawer).toContainText("SELECT 'swept'");
    await expect(drawer).toContainText("MySQL keeps no history of an event");
    await expectAccessible(page, "a job's drawer");
    await page.keyboard.press("Escape");
    await expect(drawer).toHaveCount(0);

    // Nothing changes until the dialog is confirmed.
    const dialog = page.locator("wa-dialog[open]");
    await row("ahead")
      .getByRole("button", { name: /^Disable/ })
      .click();
    await expect(dialog).toContainText("Its next run would have been 2037-01-02 03:04:05");
    await expect(dialog.getByRole("button", { name: "Leave it enabled" })).toBeFocused();
    await expectAccessible(page, "the dialog that disables a job");
    await dialog.getByRole("button", { name: "Leave it enabled" }).click();
    await expect(dialog).toHaveCount(0);
    await expect(row("ahead").getByRole("button", { name: /^Disable/ })).toBeVisible();
    await row("ahead")
      .getByRole("button", { name: /^Disable/ })
      .click();
    await dialog.getByRole("button", { name: "Disable", exact: true }).click();
    await expect(toast(page, `Disabled dbselect.${name}_ahead`)).toBeVisible();
    await expect(row("ahead")).toContainText("not scheduled");
    await row("ahead")
      .getByRole("button", { name: /^Enable/ })
      .click();
    await dialog.getByRole("button", { name: "Enable", exact: true }).click();
    await expect(toast(page, `Enabled dbselect.${name}_ahead`)).toBeVisible();
    await expect(row("ahead")).toContainText("2037-01-02 03:04:05");

    // The database's own refusal stays in the dialog, over a job that is gone.
    await events([`DROP EVENT dbselect.${name}_ahead`]);
    await row("ahead")
      .getByRole("button", { name: /^Disable/ })
      .click();
    await dialog.getByRole("button", { name: "Disable", exact: true }).click();
    await expect(dialog.getByRole("alert")).toContainText("the server has no such job");
    await dialog.getByRole("button", { name: "Leave it enabled" }).click();
    await expect(dialog).toHaveCount(0);

    await flip(page, "Failed only");
    await filter.fill("");
    await expect(page.getByRole("heading", { name: "No job failed last time" })).toBeVisible();
  } finally {
    await events([
      `DROP EVENT IF EXISTS dbselect.${name}_ran`,
      `DROP EVENT IF EXISTS dbselect.${name}_ahead`,
    ]);
  }
});
