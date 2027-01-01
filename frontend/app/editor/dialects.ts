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
import { parseMixed } from "@lezer/common";

import { ClickHouse } from "./clickhouse";
import { Elasticsearch, OpenSearch } from "./elasticsearch";
import { Firebird } from "./firebird";
import { PartiQL } from "./partiql";
import { Trino } from "./trino";

/** programs reads the body of a function or a DO block as SQL, which PostgreSQL takes as a string between dollars. */
const programs = parseMixed((node, input) => {
  const before = node.name === "String" ? node.node.prevSibling : null;
  if (!before || !/^(as|do)$/i.test(input.read(before.from, before.to))) {
    return null;
  }
  const text = input.read(node.from, node.to);
  const tag = /^\$[^$]*\$/.exec(text)?.[0] ?? "";
  const from = node.from + tag.length;
  const to = text.length >= 2 * tag.length && text.endsWith(tag) ? node.to - tag.length : node.to;
  return tag && from < to ? { parser: PostgreSQL.language.parser, overlay: [{ from, to }] } : null;
});

const dialects: Record<string, SQLDialect> = {
  PostgreSQL: PostgreSQL.configureLanguage({ wrap: programs }),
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
