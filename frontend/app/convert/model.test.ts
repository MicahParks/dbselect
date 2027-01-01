import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  ConversionCheckSchema,
  ConversionChoice,
  ConversionFindingSchema,
  ConversionIssue,
  ConversionProofSchema,
  ConversionRemainderSchema,
  ConversionTableSchema,
  ConvertedTableSchema,
  type ConversionFinding,
} from "~/gen/dbselect/v1/convert_pb";
import {
  answerOf,
  changedText,
  editedColumn,
  findingText,
  kindsOf,
  made,
  merged,
  optionsOf,
  plural,
  specsOf,
  toDecide,
  verdictOf,
  type Edits,
} from "./model";

const table = (init: MessageInitShape<typeof ConversionTableSchema>) =>
  create(ConversionTableSchema, init);
const finding = (init: MessageInitShape<typeof ConversionFindingSchema>): ConversionFinding =>
  create(ConversionFindingSchema, init);

const long = finding({
  column: "name",
  issue: ConversionIssue.TOO_LONG,
  rows: 1n,
  longest: 17,
  type: "text",
  choices: [ConversionChoice.FIT, ConversionChoice.SKIP],
  blocking: true,
});

describe("findingText", () => {
  it("says what becomes of a name that JSON holds twice", () => {
    const twice = finding({
      column: "doc",
      issue: ConversionIssue.REPEATED_NAME,
      rows: 1n,
      example: '{"a": 1, "a": 2}',
    });
    expect(findingText(twice, "jsonb", "PostgreSQL")).toBe(
      '1 row holds a name twice in one object, and jsonb keeps one of them, like {"a": 1, "a": 2}.',
    );
  });
});

describe("specsOf", () => {
  const listed = [table({ source: "authors" }), table({ source: "books" })];

  it("names the checked tables alone, each with what was chosen of it", () => {
    const edits = editedColumn({ authors: { target: "writers" } }, "authors", "name", {
      type: "text",
      answers: { [ConversionIssue.TOO_LONG]: ConversionChoice.FIT },
    });
    expect(specsOf(listed, ["books"], edits)).toEqual([
      {
        source: "authors",
        target: "writers",
        where: "",
        columns: [
          {
            source: "name",
            target: "",
            type: "text",
            leftOut: false,
            nullable: false,
            answers: [{ issue: ConversionIssue.TOO_LONG, choice: ConversionChoice.FIT }],
          },
        ],
      },
    ]);
  });

  it("names no table where none is checked", () => {
    expect(specsOf(listed, ["authors", "books"], {})).toEqual([]);
  });
});

describe("merged", () => {
  it("keeps a table that was not planned again as it was listed", () => {
    const listed = [table({ source: "a", target: "a" }), table({ source: "b", target: "b" })];
    const planned = [table({ source: "b", target: "bee" })];
    expect(merged(listed, planned).map((t) => t.target)).toEqual(["a", "bee"]);
  });
});

describe("a finding", () => {
  it("offers the type that holds its values, then its choices in their own words", () => {
    expect(optionsOf(long).map((o) => o.label)).toEqual([
      "Use text",
      "Cut them to fit",
      "Leave these rows out",
    ]);
    const rounded = finding({
      column: "price",
      issue: ConversionIssue.ROUNDED,
      choices: [ConversionChoice.FIT],
    });
    expect(optionsOf(rounded).map((o) => o.label)).toEqual(["Round them"]);
  });

  it("offers a nullable column for a NULL, and nothing for a key with no choice", () => {
    const isNull = finding({
      column: "email",
      issue: ConversionIssue.NULL,
      choices: [ConversionChoice.SKIP],
    });
    expect(optionsOf(isNull).map((o) => o.answer)).toEqual(["nullable", "skip"]);
    expect(optionsOf(finding({ name: "books_fk", issue: ConversionIssue.ORPHAN }))).toEqual([]);
  });

  it("is decided by the edits first, else as the check read the request", () => {
    expect(answerOf(undefined, long)).toBeUndefined();
    expect(answerOf(undefined, finding({ ...long, chosen: ConversionChoice.SKIP }))).toBe("skip");
    const edits: Edits = editedColumn({}, "authors", "name", {
      answers: { [ConversionIssue.TOO_LONG]: ConversionChoice.FIT },
    });
    expect(answerOf(edits.authors, long)).toBe("fit");
    const isNull = finding({ column: "name", issue: ConversionIssue.NULL });
    const nullable = editedColumn({}, "authors", "name", { nullable: true });
    expect(answerOf(nullable.authors, isNull)).toBe("nullable");
  });
});

describe("toDecide", () => {
  const check = create(ConversionCheckSchema, {
    findings: [long, finding({ column: "name", issue: ConversionIssue.CHARACTER })],
  });

  it("counts a table's problems and its blocking findings that have no answer", () => {
    const taken = table({ source: "authors", problems: ["authors exists in the target"] });
    expect(toDecide(taken, check, undefined)).toBe(2);
    const edits = editedColumn({}, "authors", "name", {
      answers: { [ConversionIssue.TOO_LONG]: ConversionChoice.SKIP },
    });
    expect(toDecide(taken, check, edits.authors)).toBe(1);
    expect(toDecide(table({ source: "authors" }), undefined, undefined)).toBe(0);
  });
});

describe("what is left behind", () => {
  it("is grouped by kind, each counted in its own plural", () => {
    const kinds = kindsOf(
      [
        { kind: "trigger", name: "a" },
        { kind: "index", name: "b" },
        { kind: "trigger", name: "c" },
      ].map((r) => create(ConversionRemainderSchema, r)),
    );
    expect(kinds.map((k) => plural(k.kind, k.items.length))).toEqual(["2 triggers", "1 index"]);
    expect(plural("index", 3)).toBe("3 indexes");
    expect(plural("unique key", 2)).toBe("2 unique keys");
    expect(plural("procedure", 1)).toBe("1 procedure");
    expect(plural("grants", 1)).toBe("Grants");
    expect(plural("address", 2)).toBe("2 addresses");
  });
});

describe("verdictOf", () => {
  const whole = (skipped = 0n) => create(ConvertedTableSchema, { created: true, skipped });
  const same = create(ConversionProofSchema, { same: true });

  it("says every row arrived only where every planned table was converted and is the same", () => {
    expect(verdictOf(2, [whole(), whole()], [same, same])).toEqual({
      title: "Every row arrived",
      good: true,
    });
  });

  it("counts a table a cancel never reached, which the run says nothing of", () => {
    expect(verdictOf(3, [whole(), undefined, undefined], [same])).toEqual({
      title: "2 of 3 tables were not converted",
      good: false,
    });
    const failed = create(ConvertedTableSchema, { error: "refused" });
    expect(verdictOf(2, [whole(), failed], [same]).good).toBe(false);
  });

  it("says the rows left out as chosen beside the good news", () => {
    expect(verdictOf(2, [whole(2n), whole(3n)], [same, same])).toEqual({
      title: "Every row arrived but the 5 left out as chosen",
      good: true,
    });
  });

  it("puts a table that differs, then one not compared, before all else", () => {
    const differs = create(ConversionProofSchema, { same: false });
    const unread = create(ConversionProofSchema, { error: "lost" });
    expect(verdictOf(2, [whole(), whole()], [same, differs]).title).toBe("1 table differs");
    expect(verdictOf(2, [whole(), whole()], [same, unread]).title).toBe("1 table was not compared");
    expect(verdictOf(2, [whole(), whole()], [same]).title).toBe("1 table was not compared");
  });
});

describe("what a run made", () => {
  it("counts a table as made only where it is in the target and did not fail", () => {
    expect(made(undefined)).toBe(false);
    expect(made(create(ConvertedTableSchema, { created: true }))).toBe(true);
    expect(made(create(ConvertedTableSchema, { created: true, error: "refused" }))).toBe(false);
    expect(made(create(ConvertedTableSchema, { error: "refused" }))).toBe(false);
  });

  it("says what the plan's choices changed", () => {
    const tables = [
      create(ConvertedTableSchema, {
        skipped: 2n,
        changed: [
          { column: "born", choice: ConversionChoice.NULL, values: 14n },
          { column: "name", choice: ConversionChoice.FIT, values: 1n },
        ],
      }),
      create(ConvertedTableSchema, {
        changed: [{ column: "died", choice: ConversionChoice.NULL, values: 1n }],
      }),
    ];
    expect(changedText(tables)).toBe("15 made NULL, 1 made to fit, 2 rows left out");
    expect(changedText([])).toBe("");
  });
});
