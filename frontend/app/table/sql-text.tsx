import type { SQLDialect } from "@codemirror/lang-sql";
import { highlightCode } from "@lezer/highlight";
import { type ReactNode, useMemo } from "react";

import { sqlDialect } from "~/editor/dialects";
import { sqlHighlightStyle } from "~/editor/theme";
import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import { speaksSql } from "~/lib/engine";
import { revealed } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";

/** colored is SQL as spans of the editor's token classes, so a statement read is colored as one typed is. */
function colored(
  text: string,
  dialect: SQLDialect,
  written: (code: string) => ReactNode = (code) => code,
): ReactNode[] {
  const parts: ReactNode[] = [];
  highlightCode(
    text,
    dialect.language.parser.parse(text),
    sqlHighlightStyle,
    (code, classes) =>
      parts.push(
        classes === "" ? (
          written(code)
        ) : (
          <span key={parts.length} className={classes}>
            {written(code)}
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
  unseen = false,
}: {
  text: string;
  /** label names the block for assistive technology and for a spec. */
  label?: string;
  className?: string;
  /** unseen writes out each character that does not show, for SQL that comes from a file. */
  unseen?: boolean;
}) {
  const { connection, traits } = useWorkspace();
  const dialect = traits?.editorDialect ?? "";
  const sql = speaksSql(connection.engine);
  const shown = useMemo(
    () => (sql ? colored(text, sqlDialect(dialect), unseen ? seen : undefined) : text),
    [text, dialect, sql, unseen],
  );
  return (
    <pre className={`ddl ${className}`.trim()} aria-label={label} tabIndex={0}>
      {shown}
    </pre>
  );
}

/** seen writes each character that does not show as its code point, marked, so a text cannot read as another. */
function seen(code: string): ReactNode {
  return revealed(code).map((run, i) =>
    run.unseen ? (
      <mark key={i} className="unseen">
        {run.text}
      </mark>
    ) : (
      <span key={i}>{run.text}</span>
    ),
  );
}

/**
 * AskedSql is what an AI client asks to run, whole, outside of a workspace: colored as SqlText is, with every
 * character that does not show written out.
 */
export default function AskedSql({
  text,
  engine,
  dialect,
  label,
}: {
  text: string;
  /** engine is unspecified for a text that is no SQL. */
  engine: Engine | undefined;
  dialect: string;
  label: string;
}) {
  const sql = engine !== undefined && speaksSql(engine);
  const shown = useMemo(
    () => (sql ? colored(text, sqlDialect(dialect), seen) : seen(text)),
    [text, dialect, sql],
  );
  return (
    <pre className="ddl asked-sql" aria-label={label} tabIndex={0}>
      {shown}
    </pre>
  );
}
