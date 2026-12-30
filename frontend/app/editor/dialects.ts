import {
  MariaSQL,
  MSSQL,
  MySQL,
  PLSQL,
  PostgreSQL,
  SQLite,
  StandardSQL,
  type SQLDialect,
} from "@codemirror/lang-sql";

import { ClickHouse } from "./clickhouse";
import { Elasticsearch, OpenSearch } from "./elasticsearch";
import { Firebird } from "./firebird";
import { PartiQL } from "./partiql";
import { Trino } from "./trino";

const dialects: Record<string, SQLDialect> = {
  PostgreSQL,
  MySQL,
  MariaSQL,
  SQLite,
  MSSQL,
  PLSQL,
  ClickHouse,
  Trino,
  PartiQL,
  Firebird,
  Elasticsearch,
  OpenSearch,
};

/** sqlDialect is CodeMirror's dialect by the name an engine's traits give; another name is standard SQL. */
export function sqlDialect(name: string): SQLDialect {
  return dialects[name] ?? StandardSQL;
}
