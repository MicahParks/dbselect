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

/** sqlplusLine starts with a command of SQL*Plus's, whose end is its line's, and not with what PL/SQL or SQL has. */
const sqlplusLine =
  /^\s*(?:@|(?:acc(?:ept)?|break|btitle|clear|col(?:umn)?|comp(?:ute)?|conn(?:ect)?|def(?:ine)?|desc(?:ribe)?|exec|execute(?!\s+immediate)|host|pau(?:se)?|print|pro(?:mpt)?|rem(?:ark)?|set(?!\s+(?:transaction|role|constraints?)\b)|sho(?:w)?|spo(?:ol)?|start|timing|ttitle|undef(?:ine)?|var(?:iable)?|whenever)(?=\s|$)(?!\s*:=))/i;

/** sqlplusCommand is the first word of a SQL*Plus command that stands where a statement would start. */
function sqlplusCommand(text: string): string | undefined {
  let starts = true;
  for (const line of text.split("\n")) {
    if (line.trim() === "" || /^\s*--/.test(line)) {
      continue;
    }
    if (starts && sqlplusLine.test(line)) {
      return line.trim().split(/\s/)[0];
    }
    starts = /;\s*(?:--.*)?$/.test(line) || slashLine.test(line);
  }
  return undefined;
}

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
  const command = dialect === "plsql" ? sqlplusCommand(text) : undefined;
  if (command) {
    throw new Error(
      `${command} is a SQL*Plus command, which ends with its line: select the statements to format`,
    );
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
