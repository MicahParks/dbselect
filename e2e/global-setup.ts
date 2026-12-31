import { execFile } from "node:child_process";
import { promisify } from "node:util";

import {
  clickhouseURL,
  cockroachdbURL,
  databaseURL,
  dynamodbURL,
  elasticsearchURL,
  type Engine,
  firebirdURL,
  mariadbURL,
  mariadbVersions,
  mongodbURL,
  mysqlURL,
  mysqlVersions,
  opensearchURL,
  oracleURL,
  oracleVersions,
  poolers,
  postgresVersions,
  redisURL,
  selected,
  sqliteFile,
  sqlserverURL,
  sqlserverVersions,
  standInPort,
  toolPaths,
  trinoURL,
  valkeyURL,
} from "./playwright.config";
import { seedClickHouse } from "./seeds/clickhouse";
import { seedDynamoDB } from "./seeds/dynamodb";
import { seedSearch } from "./seeds/elasticsearch";
import { seedFirebird } from "./seeds/firebird";
import { seedMongoDB } from "./seeds/mongodb";
import { seedMySQL } from "./seeds/mysql";
import { seedOracle } from "./seeds/oracle";
import { cockroachTables, postgresTables, seedPostgres, seedPostgresKin } from "./seeds/postgres";
import { seedRedis } from "./seeds/redis";
import { seedSQLite } from "./seeds/sqlite";
import { seedSQLServer } from "./seeds/sqlserver";
import { seedTrino } from "./seeds/trino";
import { startStandIn } from "./stand-in";

/**
 * seeds are each engine's servers' e2e tables, beside PostgreSQL 19's and the SQLite file's, which the app's own specs
 * use; a version list holds an engine's older servers only while it is selected (playwright.config.ts).
 */
const seeds: Record<Engine, () => Promise<unknown>[]> = {
  postgres: () => [
    seedPostgresKin(cockroachdbURL, cockroachTables),
    ...postgresVersions.map(({ url }) => seedPostgresKin(url, postgresTables)),
    ...poolers.map(({ seed }) => seedPostgresKin(seed, postgresTables)),
  ],
  mysql: () =>
    [mysqlURL, mariadbURL, ...[...mysqlVersions, ...mariadbVersions].map(({ url }) => url)].map(
      seedMySQL,
    ),
  sqlserver: () => [sqlserverURL, ...sqlserverVersions.map(({ url }) => url)].map(seedSQLServer),
  oracle: () => [oracleURL, ...oracleVersions.map(({ url }) => url)].map(seedOracle),
  clickhouse: () => [seedClickHouse(clickhouseURL)],
  trino: () => [seedTrino(trinoURL)],
  firebird: () => [seedFirebird(firebirdURL)],
  dynamodb: () => [seedDynamoDB(dynamodbURL)],
  mongodb: () => [seedMongoDB(mongodbURL)],
  redis: () => [seedRedis(redisURL), seedRedis(valkeyURL)],
  elasticsearch: () => [seedSearch(elasticsearchURL, false), seedSearch(opensearchURL, true)],
  sqlite: () => [],
};

/**
 * Seeds the e2e schema the tests browse, query, and edit, on PostgreSQL 19, the SQLite file, and the chosen engines,
 * and serves the stand-in for dbselect.app the servers send their reports to; its close is the teardown.
 */
export default async function globalSetup() {
  seedSQLite(sqliteFile);
  await Promise.all([
    seedPostgres(databaseURL),
    // The shims keep a tool's version once asked, so no spec waits for a container to start before a dialog lists it.
    ...Object.values(toolPaths).map((tool) => promisify(execFile)(tool, ["--version"])),
    ...(Object.keys(seeds) as Engine[]).filter(selected).flatMap((e) => seeds[e]()),
  ]);
  return startStandIn(standInPort);
}
