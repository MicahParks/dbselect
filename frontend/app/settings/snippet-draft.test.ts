import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { SnippetSchema } from "~/gen/dbselect/v1/snippet_pb";
import {
  enginesText,
  firstLine,
  lettersNote,
  sameDraft,
  snippetProblems,
  sqlEngines,
  type SnippetDraft,
} from "./snippet-draft";

const own = [
  create(SnippetSchema, { id: "a", letters: "top", sql: "SELECT 1" }),
  create(SnippetSchema, { id: "b", letters: "Slow", sql: "SELECT 2" }),
];
const draft = (over: Partial<SnippetDraft>): SnippetDraft => ({
  letters: "mine",
  name: "",
  sql: "SELECT 3",
  engines: [],
  ...over,
});

describe("snippetProblems", () => {
  it.each([
    ["nothing, of one that can be saved", draft({}), {}],
    ["nothing, of letters with space around them", draft({ letters: " mine " }), {}],
    ["no letters", draft({ letters: " " }), { letters: "Give it letters." }],
    [
      "a space among the letters",
      draft({ letters: "my one" }),
      { letters: "Letters, digits, and _ only, with no space." },
    ],
    [
      "a letter past ASCII",
      draft({ letters: "é" }),
      { letters: "Letters, digits, and _ only, with no space." },
    ],
    [
      "letters another of yours has, in any case",
      draft({ letters: "SLOW" }),
      { letters: "Slow is already one of yours." },
    ],
    ["no query", draft({ sql: " \n" }), { sql: "Write the query." }],
    [
      "both fields",
      draft({ letters: "", sql: "" }),
      { letters: "Give it letters.", sql: "Write the query." },
    ],
  ])("names %s", (_, given, problems) => {
    expect(snippetProblems(given, own, "")).toEqual(problems);
  });

  it("lets a snippet keep its own letters", () => {
    expect(snippetProblems(draft({ letters: "TOP" }), own, "a")).toEqual({});
  });
});

describe("lettersNote", () => {
  it.each([
    ["sel", "This replaces the built-in sel."],
    ["SEL ", "This replaces the built-in sel."],
    ["select", "select is a keyword: the snippet is offered each time you type it."],
    ["mine", ""],
    ["", ""],
    ["a b", ""],
  ])("of %j is %j", (letters, note) => {
    expect(lettersNote(letters)).toBe(note);
  });
});

describe("sameDraft", () => {
  const one = draft({ engines: [Engine.POSTGRESQL, Engine.MYSQL] });
  it("ignores the space around a name and the order of the databases", () => {
    expect(
      sameDraft(one, { ...one, letters: "mine ", engines: [Engine.MYSQL, Engine.POSTGRESQL] }),
    ).toBe(true);
  });
  it.each([{ letters: "other" }, { name: "Mine" }, { sql: "SELECT 4" }, { engines: [] }])(
    "sees %j",
    (over) => {
      expect(sameDraft(one, { ...one, ...over })).toBe(false);
    },
  );
});

describe("the words of a row", () => {
  it("offers every database that speaks SQL, by name", () => {
    expect(sqlEngines).toContain(Engine.POSTGRESQL);
    expect(sqlEngines).not.toContain(Engine.MONGODB);
    expect(sqlEngines).not.toContain(Engine.REDIS);
    expect(sqlEngines).not.toContain(Engine.UNSPECIFIED);
  });
  it("names two databases and counts more", () => {
    expect(enginesText([Engine.POSTGRESQL])).toBe("PostgreSQL");
    expect(enginesText([Engine.POSTGRESQL, Engine.MYSQL])).toBe("PostgreSQL and MySQL");
    expect(enginesText([Engine.POSTGRESQL, Engine.MYSQL, Engine.SQLITE])).toBe("3 databases");
  });
  it("shows a query's first line, and that more follow", () => {
    expect(firstLine("\nSELECT 1;\n")).toBe("SELECT 1;");
    expect(firstLine("WITH a AS (\n  SELECT 1\n)")).toBe("WITH a AS ( …");
  });
});
