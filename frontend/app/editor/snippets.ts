import type { OfferedSnippet } from "./built-in-snippets";
import type { Statement, Token } from "./tokens";

const PLACE = /\$\{([^{}]*)\}/g;

/**
 * templateOf is a snippet's text as CodeMirror's own snippets take it: each place numbered in the order the names
 * first come, so that one holding digits alone is not taken for a number, and last ${}, where the cursor ends, which
 * is the end of a text without one.
 */
export function templateOf(sql: string): string {
  const names = [
    ...new Set([...sql.matchAll(PLACE)].map((m) => m[1]!).filter((name) => name !== "")),
  ];
  const last = names.length + 1;
  const escaped = (text: string) => text.replace(/[{}]/g, "\\$&");
  let out = "";
  let at = 0;
  let ends = false;
  for (const match of sql.matchAll(PLACE)) {
    const name = match[1]!;
    out += escaped(sql.slice(at, match.index));
    out += name === "" ? `\${${last}}` : `\${${names.indexOf(name) + 1}:${name}}`;
    ends ||= name === "";
    at = match.index + match[0].length;
  }
  return out + escaped(sql.slice(at)) + (ends ? "" : `\${${last}}`);
}

/** VERBS lead a statement, so a snippet that begins with one is a statement of its own. */
const VERBS =
  /^\s*(SELECT|INSERT|UPDATE|DELETE|MERGE|REPLACE|WITH|CREATE|ALTER|DROP|TRUNCATE|GRANT|REVOKE|EXPLAIN|BEGIN|CALL|EXEC)\b/i;

const SET_OPERATORS = new Set(["UNION", "INTERSECT", "EXCEPT", "MINUS"]);

const BEFORE_A_STATEMENT = new Set(
  "UNION INTERSECT EXCEPT MINUS ALL EXPLAIN ANALYZE BEGIN THEN ELSE DO LOOP AS".split(" "),
);

/**
 * placeOf says what a snippet typed at a position could be: a whole statement where one may begin, only a part of
 * one elsewhere, and nothing where a name is being given or a qualified one finished. from is where the letters begin.
 */
export function placeOf(
  statement: Statement | undefined,
  from: number,
  before: string,
): "statement" | "part" | "none" {
  if (/[.:@$#"'`[\\]$/.test(before)) {
    return "none";
  }
  const tokens = statement?.tokens ?? [];
  const at = tokens.findIndex((t) => t.from >= from);
  const last: Token | undefined = tokens[(at < 0 ? tokens.length : at) - 1];
  if (!last) {
    return "statement";
  }
  const lead = tokens[0]!.upper;
  const text = last.kind === "mark" ? last.text : last.upper;
  if (text === "ALL") {
    return SET_OPERATORS.has(tokens[tokens.indexOf(last) - 1]?.upper ?? "") ? "statement" : "part";
  }
  if (text === "AS" && lead !== "CREATE" && lead !== "ALTER") {
    return "none";
  }
  if (
    text === "(" ||
    BEFORE_A_STATEMENT.has(text) ||
    (text === ")" && last.depth === 0 && (lead === "WITH" || lead === "INSERT")) ||
    /\n[ \t]*\r?\n[ \t]*$/.test(before)
  ) {
    return "statement";
  }
  return "part";
}

/** offeredAt are the snippets of a list that a place takes. */
export function offeredAt(
  snippets: readonly OfferedSnippet[],
  place: "statement" | "part" | "none",
): OfferedSnippet[] {
  return place === "none"
    ? []
    : snippets.filter((s) => place === "statement" || !VERBS.test(s.sql));
}
