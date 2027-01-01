import { ensureSyntaxTree, syntaxTree } from "@codemirror/language";
import { EditorState } from "@codemirror/state";
import { describe, expect, it } from "vitest";

import { sqlDialect } from "./dialects";
import { statementsOf, tokensOf } from "./tokens";

function opened(doc: string) {
  const state = EditorState.create({ doc, extensions: [sqlDialect("PostgreSQL").language] });
  ensureSyntaxTree(state, doc.length, Infinity);
  return state.update({}).state;
}

const body = "CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS $fn$ BEGIN RETURN 'it'; END $fn$";

describe("a PostgreSQL program's body", () => {
  it("is read as SQL", () => {
    for (const [doc, word, name] of [
      [body, "RETURN '", "Keyword"],
      [body, "it'", "String"],
      ["DO $$ BEGIN PERFORM 1; END $$", "PERFORM", "Keyword"],
      ["SELECT $$ BEGIN $$", "BEGIN", "String"],
      ["CREATE FUNCTION f() AS $$ BEGIN", "BEGIN", "Keyword"],
      ["CREATE FUNCTION f() AS $$$$", "$$$", "String"],
    ] as const) {
      const at = doc.indexOf(word) + 1;
      expect(syntaxTree(opened(doc)).resolveInner(at, 1).name, doc).toBe(name);
    }
  });

  it("stays one word of its statement", () => {
    const state = opened(`${body}; SELECT 1`);
    const slice = (from: number, to: number) => state.sliceDoc(from, to);
    const length = state.doc.length;
    const statements = statementsOf(tokensOf(syntaxTree(state), slice, 0, length), slice, length);
    expect(statements.map((s) => s.tokens.at(-1)?.text)).toEqual([body.slice(52), "1"]);
  });
});
