import {
  MariaSQL,
  MSSQL,
  MySQL,
  PLSQL,
  PostgreSQL,
  SQLite,
  SQLDialect,
  StandardSQL,
} from "@codemirror/lang-sql";

import { ClickHouse } from "./clickhouse";
import { Elasticsearch, OpenSearch } from "./elasticsearch";
import { Firebird } from "./firebird";
import { PartiQL } from "./partiql";
import { Trino } from "./trino";

const dialects: Record<string, SQLDialect> = {
  PostgreSQL,
  // CodeMirror's own take a string to end at a \' in it.
  MySQL: SQLDialect.define({ ...MySQL.spec, backslashEscapes: true }),
  MariaSQL: SQLDialect.define({ ...MariaSQL.spec, backslashEscapes: true }),
  // SQLite takes a name in brackets as well.
  SQLite: SQLDialect.define({ ...SQLite.spec, identifierQuotes: '`"[' }),
  MSSQL,
  // CodeMirror's own takes a name in double quotes for a string.
  PLSQL: SQLDialect.define({ ...PLSQL.spec, doubleQuotedStrings: false }),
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
