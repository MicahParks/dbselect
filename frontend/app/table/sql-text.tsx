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
import { highlightCode } from "@lezer/highlight";
import { type ReactNode, useMemo } from "react";

import { sqlHighlightStyle } from "~/editor/theme";
import { speaksSql } from "~/lib/engine";
import { useWorkspace } from "~/workspace/context";

const dialects: Record<string, SQLDialect> = { PostgreSQL, MySQL, MariaSQL, SQLite, MSSQL, PLSQL };

/** colored is SQL as spans of the editor's token classes, so a statement read is colored as one typed is. */
function colored(text: string, dialect: SQLDialect): ReactNode[] {
  const parts: ReactNode[] = [];
  highlightCode(
    text,
    dialect.language.parser.parse(text),
    sqlHighlightStyle,
    (code, classes) =>
      parts.push(
        classes === "" ? (
          code
        ) : (
          <span key={parts.length} className={classes}>
            {code}
          </span>
        ),
      ),
    () => parts.push("\n"),
  );
  return parts;
}

/**
 * SqlText is SQL to read: a definition the database gave, or a statement that will run. It is drawn as the editor
 * colors it, in the connection's dialect, and is never edited. An engine that speaks no SQL gets its text as it is.
 */
export function SqlText({
  text,
  label,
  className = "",
}: {
  text: string;
  /** label names the block for assistive technology and for a spec. */
  label?: string;
  className?: string;
}) {
  const { connection, traits } = useWorkspace();
  const dialect = traits?.editorDialect ?? "";
  const sql = speaksSql(connection.engine);
  const shown = useMemo(
    () => (sql ? colored(text, dialects[dialect] ?? StandardSQL) : text),
    [text, dialect, sql],
  );
  return (
    <pre className={`ddl ${className}`.trim()} aria-label={label} tabIndex={0}>
      {shown}
    </pre>
  );
}
