import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";

import { defineConfig, devices } from "@playwright/test";

import type { StandInSite } from "./stand-in";
import { steadyNetwork } from "./steady-network.ts";

// The repository's docker-compose.yml provides these databases.
export const databaseURL =
  process.env.DBSELECT_TEST_DATABASE_URL ?? "postgres://dbselect:dbselect@localhost:5433/dbselect";
export const mysqlURL =
  process.env.DBSELECT_TEST_MYSQL_URL ?? "mysql://dbselect:dbselect@localhost:3307/dbselect";
export const mariadbURL =
  process.env.DBSELECT_TEST_MARIADB_URL ?? "mariadb://dbselect:dbselect@localhost:3308/dbselect";
export const sqlserverURL =
  process.env.DBSELECT_TEST_SQLSERVER_URL ??
  "sqlserver://dbselect:Dbselect-1@localhost:1434?database=dbselect&encrypt=true&trustservercertificate=true";

/**
 * engineWords are each engine's, a package under internal/engine/ and dev/db.sh's name for its servers, and the
 * words its tests in engines.spec.ts begin with: its databases' names.
 */
const engineWords = {
  postgres: ["PostgreSQL", "CockroachDB"],
  mysql: ["MySQL", "MariaDB"],
  sqlserver: ["SQL Server"],
  oracle: ["Oracle"],
  clickhouse: ["ClickHouse"],
  trino: ["Trino"],
  firebird: ["Firebird"],
  dynamodb: ["DynamoDB"],
  mongodb: ["MongoDB"],
  redis: ["Redis", "Valkey"],
  elasticsearch: ["Elasticsearch", "OpenSearch"],
  sqlite: ["SQLite", "a SQLite file"],
};
export type Engine = keyof typeof engineWords;
const allEngines = Object.keys(engineWords) as Engine[];

/** engineOf is the engine an engines.spec.ts test belongs to, by the first words of its title. */
export function engineOf(title: string): Engine | undefined {
  return allEngines.find((e) =>
    engineWords[e].some((w) => title.startsWith(w) && !/\w/.test(title.charAt(w.length))),
  );
}

/**
 * chosen are the engines this run seeds and runs engines.spec.ts on, DBSELECT_E2E_ENGINES's: named by commas, all
 * (or unset) for every engine, or empty for none. Every run seeds PostgreSQL 19 and the SQLite file, which the app's
 * own specs use.
 */
const chosen = ((names) => {
  if (names === "all") {
    return allEngines;
  }
  const engines = names.split(",").filter(Boolean);
  const unknown = engines.filter((e) => !allEngines.includes(e as Engine));
  if (unknown.length > 0) {
    throw new Error(`DBSELECT_E2E_ENGINES names no engine ${unknown.join(", ")}`);
  }
  return engines as Engine[];
})(process.env.DBSELECT_E2E_ENGINES ?? "all");
export const selected = (engine: Engine) => chosen.includes(engine);

/** An OlderVersion is a server of an engine's older version, saved as e2e-<name>-<version>. */
export type OlderVersion = { version: string; url: string; saved: string };

/**
 * olderVersions are the servers of a database's older versions, under the compose profile versions, each where its
 * engine is selected and its variable, DBSELECT_TEST_<NAME><VERSION>_URL with its version's digits alone (Oracle
 * 21c's ORACLE21), is set.
 */
function olderVersions(engine: Engine, name: string, versions: string[]): OlderVersion[] {
  if (!selected(engine)) {
    return [];
  }
  return versions.flatMap((version) => {
    const url = process.env[`DBSELECT_TEST_${name.toUpperCase()}${version.replace(/\D/g, "")}_URL`];
    return url ? [{ version, url, saved: `e2e-${name}-${version}` }] : [];
  });
}
export const sqlserverVersions = olderVersions("sqlserver", "sqlserver", ["2019", "2022"]);
export const postgresVersions = olderVersions("postgres", "postgres", [
  "14",
  "15",
  "16",
  "17",
  "18",
]);
/**
 * poolers are the compose poolers in transaction mode before a database of PostgreSQL 19's own, under the compose
 * profile poolers, each where PostgreSQL is selected and its variable, DBSELECT_TEST_<NAME>_URL, is set: saved
 * through a pooler, and seeded on the database itself, since the seed's SET would reach whichever server connection
 * the pooler lent it.
 */
export const poolers = ["PgBouncer", "Supavisor"].flatMap((name) => {
  const url = process.env[`DBSELECT_TEST_${name.toUpperCase()}_URL`];
  if (!url || !selected("postgres")) {
    return [];
  }
  const seed = new URL(databaseURL);
  seed.pathname = new URL(url).pathname;
  return [{ name, url, seed: seed.toString(), saved: `e2e-postgres-${name.toLowerCase()}` }];
});
export const mysqlVersions = olderVersions("mysql", "mysql", ["8.0"]);
export const mariadbVersions = olderVersions("mysql", "mariadb", ["10.6", "10.11", "11.4"]);
export const oracleVersions = olderVersions("oracle", "oracle", ["21c", "18c"]);
export const oracleURL =
  process.env.DBSELECT_TEST_ORACLE_URL ?? "oracle://dbselect:dbselect@localhost:1522/FREEPDB1";
/** oracleTNS is the directory `just db` copies the compose Oracle's client wallet and its tnsnames.ora to. */
export const oracleTNS =
  process.env.DBSELECT_TEST_ORACLE_TNS ?? join(import.meta.dirname, "..", ".dev", "oracle");
/** elasticsearchURL is the compose Elasticsearch, over HTTPS on the test CA's certificate, as elastic. */
export const elasticsearchURL =
  process.env.DBSELECT_TEST_ELASTICSEARCH_URL ?? "https://elastic:dbselect@localhost:9201";
/** opensearchURL is the compose OpenSearch, over HTTP with no security. */
export const opensearchURL = process.env.DBSELECT_TEST_OPENSEARCH_URL ?? "http://localhost:9202";
export const clickhouseURL =
  process.env.DBSELECT_TEST_CLICKHOUSE_URL ??
  "clickhouse://dbselect:dbselect@localhost:9001/dbselect";
/** clickhouseHTTP is the same server's HTTP interface, which the seed's client speaks. */
export const clickhouseHTTP = "http://localhost:8124";
export const firebirdURL =
  process.env.DBSELECT_TEST_FIREBIRD_URL ??
  "firebird://dbselect:dbselect@localhost:3051/var/lib/firebird/data/dbselect.fdb";
/** tlsDir is the directory `just db` copies the test CA to, with Trino's client certificate, its key, and its JWT. */
export const tlsDir =
  process.env.DBSELECT_TEST_TLS ?? join(import.meta.dirname, "..", ".dev", "tls");
/** trinoURL is the compose Trino's Hive catalog, in a schema of the e2e specs' own. */
export const trinoURL =
  process.env.DBSELECT_E2E_TRINO_URL ?? "trino://dbselect@localhost:8098/hive/e2e";

/** cockroachdbURL is the compose CockroachDB, whose e2e tables are in a schema of the e2e specs' own. */
export const cockroachdbURL =
  process.env.DBSELECT_TEST_COCKROACHDB_URL ??
  "postgresql://dbselect@localhost:26258/dbselect?sslmode=disable";
/** mongodbURL is the compose replica set's database of the e2e specs' own, dbselect_e2e, which the seed fills. */
export const mongodbURL = (() => {
  const u = new URL(
    process.env.DBSELECT_TEST_MONGODB_URL ??
      "mongodb://dbselect:dbselect@localhost:27018/dbselect?authSource=admin&replicaSet=rs0",
  );
  u.pathname = "/dbselect_e2e";
  return u.toString();
})();

/** dynamodbURL is the compose DynamoDB Local, which signs in any access key; the e2e tables are named e2e_. */
export const dynamodbURL =
  process.env.DBSELECT_TEST_DYNAMODB_URL ??
  "dynamodb://dbselect:dbselect@localhost:8002?region=us-east-1&tls=disable";
/** logicalOne is a Redis or Valkey URL moved to logical database 1, the specs' own: the Go suite's is 9. */
function logicalOne(raw: string): string {
  const u = new URL(raw);
  u.pathname = "/1";
  return u.toString();
}
export const redisURL = logicalOne(
  process.env.DBSELECT_TEST_REDIS_URL ?? "redis://dbselect:dbselect@localhost:6380/0",
);
export const valkeyURL = logicalOne(
  process.env.DBSELECT_TEST_VALKEY_URL ?? "valkey://dbselect:dbselect@localhost:6381/0",
);

export const savedConnectionName = "e2e-plain";
export const savedReadOnlyName = "e2e-locked";
export const savedMySQLName = "e2e-mysql";
export const savedMariaDBName = "e2e-mariadb";
export const savedSQLiteName = "e2e-sqlite";
export const savedSQLServerName = "e2e-sqlserver";
export const savedOracleName = "e2e-oracle";
export const savedClickHouseName = "e2e-clickhouse";
export const savedTrinoName = "e2e-trino";
export const savedFirebirdName = "e2e-firebird";
export const savedCockroachDBName = "e2e-cockroachdb";
export const savedDynamoDBName = "e2e-dynamodb";
export const savedMongoDBName = "e2e-mongodb";
export const savedRedisName = "e2e-redis";
export const savedValkeyName = "e2e-valkey";
export const savedElasticsearchName = "e2e-elasticsearch";
export const savedOpenSearchName = "e2e-opensearch";

/** ports is the first of the ten ports a run takes: another set lets two runs share a machine. */
const ports = Number(process.env.DBSELECT_E2E_PORTS ?? 8093);
const port = ports + 2;
/** desktopPort is the MCP listener of the desktop shell's binary, which serves its window through a pipe. */
export const desktopPort = ports;
export const configPort = ports + 1;
/** mcpURL is the MCP server of the config project's server. */
export const mcpURL = `http://localhost:${ports + 3}/mcp`;
const chartsPort = ports + 4;
const chartsMcpURL = `http://localhost:${ports + 7}/mcp`;
/** standInPort is the stand-in for dbselect.app that globalSetup serves, every server's -site. */
export const standInPort = ports + 8;
/** reportingPort is the dev build reporting.spec.ts starts for each test, on a folder of its own. */
export const reportingPort = ports + 9;
/** siteOf is the -site a server sends its reports to: the stand-in, under the server's own path. */
export const siteOf = (site: StandInSite) => `http://localhost:${standInPort}/${site}/api`;

// Every worker loads this file, so the directory is made once and handed down through the environment, and the
// configs are written only by the run's first load: a worker started later, as each project's are, wrote every config
// back over what its server had saved, and the specs that read the file read the first one.
const first = process.env.DBSELECT_E2E_DIR === undefined;
const dir = (process.env.DBSELECT_E2E_DIR ??= mkdtempSync(join(tmpdir(), "dbselect-e2e-")));

/** sqliteFile is the SQLite database globalSetup makes. */
export const sqliteFile = join(dir, "e2e.db");

/**
 * toolsDir holds each database's own tool as a shim that runs it from its server's image (dev/tools/.shim), so the
 * dump and restore specs need none installed; toolPaths names PostgreSQL's and SQLite's, which the specs run, to a
 * server, in place of its search.
 */
export const toolsDir =
  process.env.DBSELECT_TEST_TOOLS ?? join(import.meta.dirname, "..", "dev", "tools");
export const toolPaths = Object.fromEntries(
  ["pg_dump", "pg_restore", "psql", "sqlite3"].map((name) => [name, join(toolsDir, name)]),
);

// A server reads its config at startup, so each is written here rather than in globalSetup, which Playwright
// runs after the web servers. Each sits in its own directory and is the one file its server writes. Each runs
// under Noncommercial, so the License dialog does not open by itself; license.spec.ts changes the first's.
const noncommercial = { free: "noncommercial" };
// Each has answered the reporting screen with every switch off, so it does not open by itself either, and nothing
// reaches the stand-in but a spec's support message; reporting.spec.ts starts dev builds of its own that have not.
const reportingOff = {
  crashReports: false,
  usageAnalytics: false,
  updateCheck: false,
  chosen: "2026-11-26",
};
function writeConfig(name: string, config: object): string {
  const path = join(dir, name, "config.json");
  if (first) {
    mkdirSync(join(dir, name), { recursive: true });
    writeFileSync(path, JSON.stringify(config));
  }
  return path;
}

const configPath = writeConfig("app", {
  license: noncommercial,
  reporting: reportingOff,
  toolPaths,
  connections: [
    { name: savedConnectionName, url: databaseURL },
    { name: savedReadOnlyName, url: databaseURL, readOnly: true },
    { name: savedMySQLName, url: mysqlURL },
    { name: savedMariaDBName, url: mariadbURL },
    { name: savedSQLiteName, engine: "sqlite", file: sqliteFile },
    { name: savedSQLServerName, url: sqlserverURL },
    ...sqlserverVersions.map(({ saved, url }) => ({ name: saved, url })),
    { name: savedOracleName, url: oracleURL },
    { name: savedClickHouseName, url: clickhouseURL },
    { name: savedTrinoName, url: trinoURL },
    { name: savedFirebirdName, url: firebirdURL },
    { name: savedCockroachDBName, engine: "cockroachdb", url: cockroachdbURL },
    { name: savedDynamoDBName, url: dynamodbURL },
    ...postgresVersions.map(({ saved, url }) => ({ name: saved, url })),
    ...poolers.map(({ saved, url }) => ({ name: saved, url, pooler: true })),
    { name: savedMongoDBName, url: mongodbURL },
    ...[...mysqlVersions, ...mariadbVersions, ...oracleVersions].map(({ saved, url }) => ({
      name: saved,
      url,
    })),
    { name: savedRedisName, url: redisURL },
    { name: savedValkeyName, url: valkeyURL },
    { name: savedElasticsearchName, engine: "elasticsearch", url: elasticsearchURL },
    { name: savedOpenSearchName, engine: "opensearch", url: opensearchURL },
  ],
});
/** desktopConfigPath is the config the desktop spec hands the shell's binary. */
export const desktopConfigPath = writeConfig("desktop", {
  mcpEnabled: true,
  mcpListenAddr: `localhost:${desktopPort}`,
  license: noncommercial,
  reporting: reportingOff,
  toolPaths,
  connections: [{ name: savedSQLiteName, engine: "sqlite", file: sqliteFile }],
});

/** managedConfig writes the config of a server whose saved connections and settings its project's specs change. */
const managedConfig = (name: string, mcp: string) =>
  writeConfig(name, {
    mcpEnabled: true,
    mcpListenAddr: new URL(mcp).host,
    license: noncommercial,
    reporting: reportingOff,
    connections: [
      { name: savedSQLiteName, engine: "sqlite", file: sqliteFile },
      { name: savedConnectionName, url: databaseURL },
    ],
  });
/** managedConfigPath is the config project's server's config. */
export const managedConfigPath = managedConfig("config", mcpURL);
const chartsConfigPath = managedConfig("charts", chartsMcpURL);

/**
 * keyringOf is the file that stands in for the system keyring of the server on a config, so no spec reads or
 * writes the keyring of the machine it runs on.
 */
const keyringOf = (config: string) => join(dirname(config), "keyring.json");

/**
 * managedServers are the servers whose config files their specs change, by the project that runs the specs: each
 * project's server is its own, so no other project's specs read or write its file.
 */
export const managedServers: Record<string, { config: string; keyring: string; mcp: string }> = {
  config: { config: managedConfigPath, keyring: keyringOf(managedConfigPath), mcp: mcpURL },
  charts: { config: chartsConfigPath, keyring: keyringOf(chartsConfigPath), mcp: chartsMcpURL },
};

/**
 * toolsHome is the home directory of the config project's server, where an import looks for other database tools' files:
 * a spec's own, never those of the machine it runs on.
 */
export const toolsHome = join(dir, "home");

const server = (listenPort: number, config: string, site: StandInSite, home?: string) => ({
  // The dev build, which also serves the app to a browser at -ui; `just build` produces it.
  command: `../bin/dbselect-dev -ui localhost:${listenPort} -keyring ${keyringOf(config)} -site ${siteOf(site)}`,
  url: `http://localhost:${listenPort}`,
  env: {
    DBSELECT_CONFIG: config,
    ...(home !== undefined && {
      HOME: home,
      XDG_CONFIG_HOME: join(home, ".config"),
      HOST_XDG_CONFIG_HOME: "",
      DBEAVER_DATA: "",
    }),
  },
  reuseExistingServer: false,
});

const configSpecs =
  /(across|folder|imports|many-lists|mcp|queries|reporting|saved|settings|snippets|transfer)\.spec\.ts$/;
const chartsSpec = /charts\.spec\.ts$/;
const engineSpec = /engines\.spec\.ts$/;
/**
 * chosenTests is the engines project's grep, matched against the project, file, and titles apart by spaces: the
 * chosen engines' tests, by the words their titles begin with, and with none chosen, no test.
 */
const chosenTests =
  chosen.length > 0
    ? new RegExp(`engines\\.spec\\.ts (${chosen.flatMap((e) => engineWords[e]).join("|")})\\b`)
    : /(?!)/;

export default defineConfig({
  testDir: "./tests",
  globalSetup: "./global-setup",
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  reporter: "list",
  use: {
    baseURL: `http://localhost:${port}`,
    trace: "on-first-retry",
    launchOptions: steadyNetwork,
  },
  webServer: [
    server(port, configPath, "app"),
    server(configPort, managedConfigPath, "config", toolsHome),
    server(chartsPort, chartsConfigPath, "charts"),
  ],
  // A worker takes the first test in this order that may run, so the projects whose tests run one at a time come
  // first: listed last, the config project's waited for the browser's queue to empty, and the run took 45s longer.
  // The browser's come before the engines', whose tests are shorter: after them, its accessibility scans ended the
  // run.
  projects: [
    // The specs that change the config file have a server to themselves and run one at a time: a saved
    // connection or a setting is the whole server's. The charts spec, half their time, has a server of its own.
    {
      name: "charts",
      use: { ...devices["Desktop Chrome"], baseURL: `http://localhost:${chartsPort}` },
      testMatch: chartsSpec,
      fullyParallel: false,
      workers: 1,
    },
    {
      name: "config",
      use: { ...devices["Desktop Chrome"], baseURL: `http://localhost:${configPort}` },
      testMatch: configSpecs,
      fullyParallel: false,
      workers: 1,
    },
    {
      name: "chromium",
      use: { ...devices["Desktop Chrome"] },
      testIgnore: [/desktop\.spec\.ts$/, configSpecs, chartsSpec, engineSpec],
    },
    // Each engine's own screens, the chosen engines' alone: `just e2e-engines`.
    {
      name: "engines",
      use: { ...devices["Desktop Chrome"] },
      testMatch: engineSpec,
      ...(chosen.length < allEngines.length && { grep: chosenTests }),
    },
    // The Electron shell, which starts its own binary: `just e2e-desktop`.
    { name: "desktop", testMatch: /desktop\.spec\.ts$/ },
  ],
});
