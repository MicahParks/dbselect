// The config file the photographed instance starts on: Acme's saved connections, the MCP server on, a license key so
// no badge shows, the reporting screen answered, and what saved.ts holds. Its keys are the app's config file's.
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { organizationKey } from "../tests/keys.ts";
import { MONGODB, POSTGRES, REDIS } from "./demo.ts";
import { charts, dashboards, savedQueries } from "./saved.ts";

type Connection = {
  name: string;
  engine: string;
  host?: string;
  port?: number;
  database?: string;
  username?: string;
  password?: string;
  file?: string;
  readOnly?: boolean;
  ssh?: { host: string; user: string };
  mcp?: "readOnly" | "readWrite" | "approveWrites";
};

const elsewhere = { password: "never-opened" };

// Only the first two, sessions, and events are ever opened: the rest are cards, and rows of the AI clients page.
// A card draws where it goes on one line up to some 36 characters.
const CONNECTIONS = [
  { name: "acme-prod", engine: "postgresql", ...POSTGRES, mcp: "readOnly" },
  { name: "acme-staging", engine: "postgresql", ...POSTGRES, mcp: "readWrite" },
  {
    ...elsewhere,
    name: "billing-legacy",
    engine: "mysql",
    host: "10.20.4.17",
    port: 3306,
    database: "billing",
    username: "billing",
    readOnly: true,
    ssh: { host: "bastion", user: "deploy" },
  },
  { name: "sessions", engine: "redis", ...REDIS },
  { name: "events", engine: "mongodb", ...MONGODB },
  {
    ...elsewhere,
    name: "search",
    engine: "elasticsearch",
    host: "search.acme.internal",
    port: 9200,
    username: "reader",
  },
  {
    ...elsewhere,
    name: "analytics",
    engine: "clickhouse",
    host: "ch1.acme.internal",
    port: 9440,
    database: "logs",
    username: "analyst",
  },
  {
    ...elsewhere,
    name: "erp",
    engine: "oracle",
    host: "ora1.acme.internal",
    port: 1521,
    database: "ERPPDB1",
    username: "erp",
  },
  {
    ...elsewhere,
    name: "crm",
    engine: "sqlserver",
    host: "mssql.acme.internal",
    port: 1433,
    database: "crm",
    username: "crm",
  },
  {
    ...elsewhere,
    name: "lakehouse",
    engine: "trino",
    host: "trino.acme.internal",
    port: 8443,
    database: "hive",
    username: "etl",
  },
  { name: "edge-cache", engine: "sqlite", file: "/var/lib/acme/edge-cache.sqlite3" },
] as const satisfies readonly Connection[];

// A connection more on the instance a shot starts, first among the saved ones.
export function withConnection(connection: Connection) {
  return (config: Config): Config => ({
    ...config,
    connections: [connection, ...config.connections],
  });
}

export type ConnectionName = (typeof CONNECTIONS)[number]["name"];

type NumberFormat = {
  style?: "currency" | "percent" | "unit";
  currency?: string;
  unit?: string;
  decimals?: number;
  compact?: boolean;
};

type Axis = { title?: string; min?: number; max?: number; log?: boolean };

export type SavedQuery = { id: string; name: string; connection?: ConnectionName; sql: string };

export type Chart = {
  id: string;
  title: string;
  connection: ConnectionName;
  sql: string;
  type: "bar" | "line" | "area" | "scatter" | "pie" | "doughnut" | "radar" | "polarArea" | "bubble";
  x: string;
  y: string[];
  series?: string;
  stacked?: boolean;
  horizontal?: boolean;
  size?: string;
  columns?: {
    column: string;
    type?: "bar" | "line" | "area";
    rightAxis?: boolean;
    format?: NumberFormat;
  }[];
  tooltip?: string[];
  xAxis?: Axis;
  leftAxis?: Axis;
  rightAxis?: Axis;
  references?: { label?: string; rightAxis?: boolean; value: number; to?: number }[];
  legend?: "top" | "bottom" | "left" | "right" | "none";
  lineShape?: "smooth" | "stepped";
};

export type Dashboard = {
  id: string;
  title: string;
  connection: ConnectionName;
  refresh?: "30s" | "1m" | "5m" | "15m" | "1h";
  tiles: { chart: string; size?: "wide" | "tall" | "large" }[];
};

// The config file an instance starts on, as JSON: a shot's own change is made to it before it is written.
export type Config = { [key: string]: unknown; connections: readonly Connection[] };

export function writeConfig(
  dir: string,
  mcp: string,
  token: string,
  change: (config: Config) => Config = (config) => config,
): string {
  const file = "~/.config/dbselect/config.json";
  const config = change({
    mcpEnabled: true,
    mcpListenAddr: mcp,
    mcpToken: token,
    connections: CONNECTIONS,
    charts,
    dashboards,
    savedQueries,
    license: { key: organizationKey },
    reporting: {
      crashReports: false,
      usageAnalytics: false,
      updateCheck: false,
      chosen: "2026-10-31",
    },
  });
  mkdirSync(dirname(join(dir, file)), { recursive: true });
  writeFileSync(join(dir, file), JSON.stringify(config, null, 2), { mode: 0o600 });
  return file;
}
