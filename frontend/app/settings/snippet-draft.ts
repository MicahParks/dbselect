import { StandardSQL } from "@codemirror/lang-sql";

import { plainSnippets } from "~/editor/built-in-snippets";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type { Snippet } from "~/gen/dbselect/v1/snippet_pb";
import { engineName, speaksSql } from "~/lib/engine";
import { countOf, listOf } from "~/lib/text";

/** SnippetDraft is a snippet as its form holds it. */
export interface SnippetDraft {
  letters: string;
  name: string;
  sql: string;
  engines: Engine[];
}

/** SnippetProblems are what keeps a draft from being saved, each by the field it is about. */
export type SnippetProblems = Partial<Record<"letters" | "sql", string>>;

const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

/** snippetProblems is what is wrong with a draft beside the customer's own snippets, of which id is the one edited. */
export function snippetProblems(
  draft: SnippetDraft,
  own: readonly Snippet[],
  id: string,
): SnippetProblems {
  const letters = draft.letters.trim();
  const problems: SnippetProblems = {};
  const twin = own.find((s) => s.id !== id && same(s.letters, letters));
  if (letters === "") {
    problems.letters = "Give it letters.";
  } else if (!/^[A-Za-z0-9_]+$/.test(letters)) {
    problems.letters = "Letters, digits, and _ only, with no space.";
  } else if (twin) {
    problems.letters = `${twin.letters} is already one of yours.`;
  }
  if (draft.sql.trim() === "") {
    problems.sql = "Write the query.";
  }
  return problems;
}

/** lettersNote is what to know of letters that can be saved: that they take a built-in's place, or are a word of SQL. */
export function lettersNote(typed: string): string {
  const letters = typed.trim();
  const builtIn = plainSnippets.find((s) => same(s.letters, letters));
  if (builtIn) {
    return `This replaces the built-in ${builtIn.letters}.`;
  }
  return isKeyword(letters)
    ? `${letters} is a keyword: the snippet is offered each time you type it.`
    : "";
}

function isKeyword(word: string): boolean {
  return (
    /^\w+$/.test(word) &&
    StandardSQL.language.parser.parse(word).resolveInner(0, 1).name === "Keyword"
  );
}

/** sameDraft reports two drafts that would be saved alike. */
export function sameDraft(a: SnippetDraft, b: SnippetDraft): boolean {
  return (
    a.letters.trim() === b.letters.trim() &&
    a.name.trim() === b.name.trim() &&
    a.sql === b.sql &&
    a.engines.length === b.engines.length &&
    a.engines.every((engine) => b.engines.includes(engine))
  );
}

/** sqlEngines are the databases a snippet can be kept to, by name. */
export const sqlEngines: readonly Engine[] = Object.values(Engine)
  .filter((e): e is Engine => typeof e === "number" && e !== Engine.UNSPECIFIED && speaksSql(e))
  .sort((a, b) => engineName(a).localeCompare(engineName(b)));

/** enginesText names the databases a snippet is kept to, or counts them where the names would run on. */
export function enginesText(engines: readonly Engine[]): string {
  return engines.length > 2
    ? countOf(engines.length, "database")
    : listOf(engines.map((engine) => engineName(engine)));
}

/** firstLine is a query's first line, marked where more follow. */
export function firstLine(sql: string): string {
  const [first = "", ...rest] = sql.trim().split("\n");
  return rest.length > 0 ? `${first} …` : first;
}
