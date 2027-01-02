import { highlightTree } from "@lezer/highlight";

import { sqlDialect } from "./dialects";
import { sqlHighlightStyle } from "./theme";

/** Reading is what a database's own reader takes for a comment, a string, or a quoted name, beyond what all do. */
interface Reading {
  /** nested comments end with the last of them. */
  nested?: boolean;
  /** spaced dashes begin a comment only before a space or a line's end. */
  spaced?: boolean;
  hash?: boolean;
  slashes?: boolean;
  backticks?: boolean;
  brackets?: boolean;
  /** backslash escapes in a string, and in a quoted name too with escapedNames. */
  backslash?: boolean;
  escapedNames?: boolean;
  /** escapeStrings are E'…', dollars $tag$…$tag$, and qQuotes q'[…]'. */
  escapeStrings?: boolean;
  dollars?: boolean;
  qQuotes?: boolean;
  /** versioned comments hold what some of the servers run: /*! and /*M!. */
  versioned?: boolean;
}

const mysql: Reading = {
  spaced: true,
  hash: true,
  backticks: true,
  backslash: true,
  versioned: true,
};

// The server divides a text by the same rules (internal/engine/sqlsplit), and testdata/opaque.json holds both to them.
const readings: Record<string, Reading> = {
  PostgreSQL: { nested: true, escapeStrings: true, dollars: true },
  MySQL: mysql,
  MariaSQL: mysql,
  SQLite: { backticks: true, brackets: true },
  MSSQL: { nested: true, brackets: true },
  PLSQL: { qQuotes: true },
  ClickHouse: {
    nested: true,
    hash: true,
    slashes: true,
    backticks: true,
    backslash: true,
    escapedNames: true,
    dollars: true,
  },
  Firebird: { qQuotes: true },
  Elasticsearch: { nested: true, backticks: true },
  OpenSearch: { backticks: true, backslash: true },
};

/** Piece is a run of a text. One that is unsure is read by some of a database's servers as code and by others not. */
export interface Piece {
  kind: "code" | "comment" | "quoted" | "unsure";
  from: number;
  to: number;
}

const WORD = /[\p{L}\p{Nd}_]/u;
const PAIRS: Record<string, string> = { "[": "]", "{": "}", "<": ">", "(": ")" };

/** piecesOf divides a text as the database of a dialect will. */
export function piecesOf(text: string, dialect: string): Piece[] {
  const reading = readings[dialect] ?? {};
  const out: Piece[] = [];
  let code = 0;
  let i = 0;
  const push = (kind: Piece["kind"], to: number) => {
    if (i > code) {
      out.push({ kind: "code", from: code, to: i });
    }
    if (to > i) {
      out.push({ kind, from: i, to });
    }
    i = to;
    code = to;
  };
  while (i < text.length) {
    if (opensLine(text, i, reading)) {
      const feed = text.indexOf("\n", i);
      const end = feed < 0 ? text.length : feed;
      // A carriage return alone ends the comment on some servers.
      const back = text.indexOf("\r", i);
      if (back >= 0 && back + 1 < end) {
        push("unsure", text.length);
      } else {
        push("comment", end);
      }
    } else if (text.startsWith("/*", i)) {
      if (reading.versioned && /^\/\*M?!/.test(text.slice(i, i + 4))) {
        push("unsure", text.length);
      } else {
        push("comment", afterComment(text, i, reading.nested ?? false));
      }
    } else {
      const end = afterQuoted(text, i, reading);
      if (end > i) {
        push("quoted", end);
      } else if (WORD.test(text[i]!)) {
        while (
          i < text.length &&
          (WORD.test(text[i]!) || (reading.dollars === true && text[i] === "$"))
        ) {
          i++;
        }
      } else {
        i++;
      }
    }
  }
  push("code", text.length);
  return out;
}

function opensLine(text: string, i: number, reading: Reading): boolean {
  switch (text[i]) {
    case "-":
      return (
        text[i + 1] === "-" && (!reading.spaced || i + 2 >= text.length || text[i + 2]! <= " ")
      );
    case "#":
      return reading.hash === true;
    case "/":
      return reading.slashes === true && text[i + 1] === "/";
    default:
      return false;
  }
}

function afterComment(text: string, i: number, nested: boolean): number {
  let depth = 1;
  for (i += 2; i < text.length; i++) {
    if (nested && text.startsWith("/*", i)) {
      depth++;
      i++;
    } else if (text.startsWith("*/", i)) {
      depth--;
      i++;
      if (depth === 0) {
        return i + 1;
      }
    }
  }
  return text.length;
}

/** afterQuoted is where the string or the quoted name that opens at i ends, and i where none does. */
function afterQuoted(text: string, i: number, reading: Reading): number {
  const c = text[i]!;
  if (reading.qQuotes) {
    const open = /^n?q'([^])/i.exec(text.slice(i, i + 4));
    if (open) {
      const end = text.indexOf(`${PAIRS[open[1]!] ?? open[1]!}'`, i + open[0].length);
      return end < 0 ? text.length : end + 2;
    }
  }
  if (reading.escapeStrings && (c === "e" || c === "E") && text[i + 1] === "'") {
    let end = afterQuote(text, i + 1, "'", true);
    // A string that only a line break stands before is its next part, in which a backslash escapes too.
    for (;;) {
      const gap = /^(?:\s|--[^\n]*(?=\n|$))*/.exec(text.slice(end))![0];
      if (!/[\n\r]/.test(gap) || text[end + gap.length] !== "'") {
        return end;
      }
      end = afterQuote(text, end + gap.length, "'", true);
    }
  }
  if (c === "'" || c === '"') {
    return afterQuote(text, i, c, reading.backslash ?? false);
  }
  if (c === "`" && reading.backticks) {
    return afterQuote(text, i, c, reading.escapedNames ?? false);
  }
  if (c === "[" && reading.brackets) {
    return afterQuote(text, i, "]", false);
  }
  if (c === "$" && reading.dollars) {
    const tag = /^\$(?:[\p{L}_][\p{L}\p{Nd}_]*)?\$/u.exec(text.slice(i, i + 256))?.[0];
    if (tag) {
      const end = text.indexOf(tag, i + tag.length);
      return end < 0 ? text.length : end + tag.length;
    }
  }
  return i;
}

/** afterQuote is the index after the run that opens at i and closes at the quote, which stands within it doubled. */
function afterQuote(text: string, i: number, quote: string, backslash: boolean): number {
  for (i++; i < text.length; i++) {
    if (backslash && text[i] === "\\") {
      i++;
    } else if (text[i] === quote) {
      if (text[i + 1] !== quote) {
        return i + 1;
      }
      i++;
    }
  }
  return text.length;
}

/** Colored is a run of a text and its token class, empty for none. */
export interface Colored {
  text: string;
  className: string;
}

/**
 * coloredPieces is SQL colored for a reader who decides by it. CodeMirror's own reader, which is for typing, takes
 * for a comment some of what a database runs, so it colors only the code between the pieces. What servers read each
 * in their own way is not colored at all.
 */
export function coloredPieces(text: string, dialect: string): Colored[] {
  const pieces = piecesOf(text, dialect);
  const code = pieces
    .map(({ kind, from, to }) => {
      const piece = text.slice(from, to);
      return kind === "code" ? piece : piece.replace(/[^\n]/g, " ");
    })
    .join("");
  const words: { from: number; to: number; className: string }[] = [];
  highlightTree(
    sqlDialect(dialect).language.parser.parse(code),
    sqlHighlightStyle,
    (from, to, className) => words.push({ from, to, className }),
  );
  const out: Colored[] = [];
  const push = (from: number, to: number, className: string) => {
    if (to > from) {
      out.push({ text: text.slice(from, to), className });
    }
  };
  let word = 0;
  for (const { kind, from, to } of pieces) {
    if (kind !== "code") {
      const className = { comment: "tok-comment", quoted: "tok-string", unsure: "" }[kind];
      push(from, to, className);
      continue;
    }
    let at = from;
    while (word < words.length && words[word]!.to <= from) {
      word++;
    }
    for (; word < words.length && words[word]!.from < to; word++) {
      const found = words[word]!;
      const start = Math.max(found.from, at);
      const end = Math.min(found.to, to);
      push(at, start, "");
      push(start, end, /tok-(comment|string)/.test(found.className) ? "" : found.className);
      at = Math.max(end, at);
      if (found.to > to) {
        break;
      }
    }
    push(at, to, "");
  }
  return out;
}
