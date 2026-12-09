import {
  clickhouse,
  formatDialect,
  mariadb,
  mysql,
  plsql,
  postgresql,
  sqlite,
  transactsql,
  trino,
  type DialectOptions,
} from "sql-formatter";

/** dialects are sql-formatter's, by the name an engine's traits give. Only these are bundled. */
const dialects: Record<string, DialectOptions> = {
  postgresql,
  mysql,
  mariadb,
  sqlite,
  transactsql,
  plsql,
  clickhouse,
  trino,
};

/** slashLine is a line holding / alone: SQL*Plus's end of a statement, which Oracle's splitter keeps. */
const slashLine = /^[ \t]*\/[ \t]*$/m;

/** canFormat reports a dialect Format can lay out. */
export function canFormat(dialect: string): boolean {
  return Object.hasOwn(dialects, dialect);
}

/**
 * formatSql lays SQL out in sql-formatter's dialect of that name, its keywords in upper case, as completion
 * inserts them, and the rest as typed. On a dialect it lacks, or text it cannot read, it throws, with the reason
 * on one line.
 */
export function formatSql(text: string, dialect: string): string {
  if (!canFormat(dialect)) {
    throw new Error("there is no formatter for this database's SQL");
  }
  const format = (part: string) =>
    formatDialect(part, { dialect: dialects[dialect]!, keywordCase: "upper", tabWidth: 2 });
  try {
    if (dialect !== "plsql") {
      return format(text);
    }
    // sql-formatter would join a lone slash, which ends Oracle's statement, to the line before it.
    return text
      .split(slashLine)
      .map((part) => (part.trim() === "" ? "" : format(part)))
      .join("\n/\n");
  } catch (err) {
    // The parser's message goes on to list every token it would have taken.
    const [reason = "the text is not SQL it can read"] = String(
      err instanceof Error ? err.message : err,
    ).split("\n");
    throw new Error(reason.replace(/\.$/, ""), { cause: err });
  }
}
