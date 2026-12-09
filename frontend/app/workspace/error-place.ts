import type { ErrorMark } from "~/editor/view";
import { utf16Index } from "~/lib/text";
import type { QueryRun } from "./runs";

/** ErrorPlace is where the editor holds what a failed statement's error is about. */
export interface ErrorPlace {
  line: number;
  column: number;
  show: () => void;
}

/** markFor locates the failed statement, or the position the database reported inside it, in the editor document. */
export function markFor(run: QueryRun | undefined): ErrorMark | null {
  const failed = run?.statements.find((s) => s.status === "failed");
  if (!run || !failed || run.status === "cancelled") {
    return null;
  }
  const start = run.offset + utf16Index(run.sql, failed.offset);
  const end = run.offset + utf16Index(run.sql, failed.offset + failed.length);
  const position = failed.error?.position ?? 0;
  if (position === 0) {
    return { from: start, to: end };
  }
  const from = run.offset + utf16Index(run.sql, failed.offset + position - 1);
  const rest = run.sql.slice(from - run.offset);
  const token = /^[^\s(),;]+/.exec(rest)?.[0].length ?? 1;
  return { from, to: Math.min(from + Math.max(token, 1), end) };
}

/**
 * placeOf is the mark's line and column in doc, the editor's text, each from 1, while doc still holds what the run
 * sent where it was; show reveals it there.
 */
export function placeOf(
  run: QueryRun | undefined,
  mark: ErrorMark | null,
  doc: string,
  reveal: (at: number) => void,
): ErrorPlace | undefined {
  if (!run || !mark) {
    return undefined;
  }
  if (doc.slice(run.offset, run.offset + run.sql.length) !== run.sql) {
    return undefined;
  }
  const before = doc.slice(0, mark.from);
  const lineStart = before.lastIndexOf("\n") + 1;
  return {
    line: before.split("\n").length,
    column: [...before.slice(lineStart)].length + 1,
    show: () => reveal(mark.from),
  };
}
