import { snippet } from "@codemirror/autocomplete";
import { EditorState, type TransactionSpec } from "@codemirror/state";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { builtInSnippets } from "./built-in-snippets";
import { sqlDialect } from "./dialects";
import { offeredAt, placeOf, templateOf } from "./snippets";
import { statementAt, statementsOf, tokensOf } from "./tokens";

/** written is a document after a snippet is written in it, with what is selected. */
function written(sql: string): { text: string; selected: string[] } {
  let state = EditorState.create({ extensions: EditorState.allowMultipleSelections.of(true) });
  snippet(templateOf(sql))(
    {
      state,
      dispatch: (tr: TransactionSpec) => {
        state = state.update(tr).state;
      },
    } as never,
    null,
    0,
    0,
  );
  const { ranges } = state.selection;
  return {
    text: state.doc.toString(),
    selected: ranges.map((r) => `${r.from}:${state.sliceDoc(r.from, r.to)}`),
  };
}

describe("templateOf", () => {
  it.each<[string, string, string, string[]]>([
    ["a place", "SELECT ${columns};", "SELECT columns;", ["7:columns"]],
    ["one of digits", "LIMIT ${100};", "LIMIT 100;", ["6:100"]],
    ["a name twice", "${a}, ${b}, ${a}", "a, b, a", ["0:a", "6:a"]],
    ["where the cursor ends", "f(${})", "f()", ["2:"]],
    ["none", "now()", "now()", ["5:"]],
    ["other braces", "{'k': ${v}} #{x} $1", "{'k': v} #{x} $1", ["6:v"]],
    ["a name with a colon and digits", "${1:x}", "1:x", ["0:1:x"]],
  ])("%s", (_, sql, text, selected) => {
    expect(written(sql)).toEqual({ text, selected });
  });
});

describe("placeOf", () => {
  it.each<[string, string, "statement" | "part" | "none"]>([
    ["the start", "^", "statement"],
    ["after a statement", "SELECT 1; ^", "statement"],
    ["in parentheses", "SELECT * FROM (^", "statement"],
    ["after UNION ALL", "SELECT 1 UNION ALL ^", "statement"],
    ["after a WITH", "WITH a AS (SELECT 1) ^", "statement"],
    ["a view's query", "CREATE VIEW v AS ^", "statement"],
    ["after a blank line", "SELECT 1\n\n^", "statement"],
    ["after EXPLAIN", "EXPLAIN ^", "statement"],
    ["in the list", "SELECT ^", "part"],
    ["in the ORDER BY", "SELECT count(*) AS cnt FROM a ORDER BY ^", "part"],
    ["after an ALL that is no UNION's", "SELECT ALL ^", "part"],
    ["an alias", "SELECT count(*) AS ^", "none"],
    ["a column", "SELECT a.^", "none"],
    ["a parameter", "SELECT :^", "none"],
    ["a variable", "SELECT @^", "none"],
  ])("%s", (_, marked, want) => {
    const pos = marked.indexOf("^");
    const sql = marked.replace("^", "");
    const slice = (from: number, to: number) => sql.slice(from, to);
    const tree = sqlDialect("PostgreSQL").language.parser.parse(sql);
    const statements = statementsOf(tokensOf(tree, slice, 0, sql.length), slice, sql.length);
    expect(placeOf(statementAt(statements, pos), pos, sql.slice(0, pos))).toBe(want);
  });

  it("takes a statement's snippet only where one may begin", () => {
    const all = [
      ...builtInSnippets(Engine.POSTGRESQL),
      { letters: "day", name: "Today", sql: "date_trunc('day', now())", own: true },
    ];
    expect(offeredAt(all, "statement")).toHaveLength(8);
    expect(offeredAt(all, "part").map((s) => s.letters)).toEqual(["day"]);
    expect(offeredAt(all, "none")).toEqual([]);
  });
});
