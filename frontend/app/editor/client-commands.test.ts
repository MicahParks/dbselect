import { CompletionContext, type CompletionResult } from "@codemirror/autocomplete";
import { PostgreSQL, sql } from "@codemirror/lang-sql";
import { ensureSyntaxTree } from "@codemirror/language";
import { EditorState } from "@codemirror/state";
import { describe, expect, it } from "vitest";

import { clientCommands } from "./client-commands";

const source = clientCommands([
  { name: "\\dt", arguments: "[pattern]", description: "list tables" },
  { name: "\\x", arguments: "", description: "passed over" },
])!;

function complete(text: string): CompletionResult | null {
  const opened = EditorState.create({ doc: text, extensions: [sql({ dialect: PostgreSQL })] });
  ensureSyntaxTree(opened, opened.doc.length, Infinity);
  const { state } = opened.update({});
  return source(new CompletionContext(state, text.length, false)) as CompletionResult | null;
}

describe("clientCommands", () => {
  it("offers a command where one may stand", () => {
    for (const [text, from] of [
      ["\\", 0],
      ["  \\d", 2],
      ["SELECT 1;\n\\dt", 10],
      ["SELECT 1; \\", 10],
    ] as const) {
      expect(complete(text)?.from, text).toBe(from);
    }
    expect(complete("\\")?.options.map((o) => [o.label, o.displayLabel, o.detail])).toEqual([
      ["\\dt", "\\dt [pattern]", "list tables"],
      ["\\x", "\\x", "passed over"],
    ]);
  });

  it("offers none where a backslash is text", () => {
    for (const text of ["SELECT '\n\\", "-- \\", "/*\n\\", "SELECT a \\", "\\dt pe", "dt"]) {
      expect(complete(text), text).toBeNull();
    }
  });

  it("is nothing for a database whose client has no commands", () => {
    expect(clientCommands([])).toBeUndefined();
  });
});
