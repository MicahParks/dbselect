import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ConnectionSchema } from "~/gen/dbselect/v1/connection_pb";
import {
  CellClass,
  ResultColumnSchema,
  RowSchema,
  TypeCategory,
} from "~/gen/dbselect/v1/result_pb";
import { cellClass } from "~/grid/cells";
import { ResultRows } from "~/grid/result-rows";
import {
  answeredOf,
  fileColumns,
  headOf,
  ManyRows,
  mergeColumns,
  missingFrom,
  namesOf,
  onMany,
  OWN,
  type Answer,
  type AnswerState,
} from "./many";

const { TEXT, NUMBER } = TypeCategory;

function answer(
  name: string,
  columns: [string, TypeCategory?, string?][],
  rows: (string | null)[][],
  state: AnswerState = "done",
): Answer {
  const held = new ResultRows(columns.length);
  held.append(
    rows.map((cells) =>
      create(RowSchema, {
        cells: cells.map((v) => (v === null ? { isNull: true } : { text: v })),
      }),
    ),
  );
  return {
    ref: { connection: name, database: "" },
    name,
    color: "",
    state,
    columns: columns.map(([column, category = TEXT, dataType = "text"]) =>
      create(ResultColumnSchema, { name: column, category, dataType }),
    ),
    rows: held,
    cut: false,
    durationMs: 1n,
  };
}

function drawn(answers: Answer[]) {
  const merged = mergeColumns(answers);
  const rows = new ManyRows(answers, merged);
  return { heads: merged.columns.map(headOf), rows, cells: rows.page(0, rows.length) };
}

describe("a run's one grid", () => {
  it("names the database first, and keeps each one's rows together in the order picked", () => {
    const { heads, cells } = drawn([
      answer("b", [["id", NUMBER]], [["1"], ["2"]]),
      answer("a", [["id", NUMBER]], [["1"]]),
    ]);
    expect(heads).toEqual(["id"]);
    expect(cells.map((r) => [r.__i, r.c0, r.c1])).toEqual([
      [0, "b", "1"],
      [1, "b", "2"],
      [2, "a", "1"],
    ]);
  });
  it("marks a column a database lacks, apart from NULL, by name and not by place", () => {
    const { heads, rows } = drawn([
      answer("a", [["id"], ["plan"]], [["1", null]]),
      answer("b", [["region"], ["id"]], [["eu", "2"]]),
      answer("c", [], [], "failed"),
    ]);
    expect(heads).toEqual(["id", "plan · not in 1", "region · not in 1"]);
    expect([rows.value(0, 2), rows.value(0, 3)]).toEqual([null, undefined]);
    expect([rows.value(1, 1), rows.value(1, 2), rows.value(1, 3)]).toEqual(["2", undefined, "eu"]);
    expect(rows.at(1)).toEqual({ __i: 1, __lacking: "no column", c0: "b", c1: "2", c3: "eu" });
  });
  it("keeps what a value is beside its text, wherever its column lands", () => {
    const classed = answer("b", [["v"], ["id"]], []);
    const of = { text: "42", class: CellClass.TEXT };
    classed.rows!.append([create(RowSchema, { cells: [{ text: "x" }, of] })]);
    const { rows } = drawn([answer("a", [["id"]], [["1"]]), classed]);
    expect([rows.at(0), rows.at(1)].map((row) => cellClass(row!, 1))).toEqual([
      undefined,
      CellClass.TEXT,
    ]);
  });
  it("keeps two columns of one name two", () => {
    const { heads, rows } = drawn([
      answer("a", [["id"], ["id"]], [["1", "2"]]),
      answer("b", [["id"]], [["3"]]),
    ]);
    expect(heads).toEqual(["id", "id · not in 1"]);
    expect([rows.value(0, 1), rows.value(0, 2), rows.value(1, 1), rows.value(1, 2)]).toEqual([
      "1",
      "2",
      "3",
      undefined,
    ]);
  });
  it("sorts a column as text where it is a number on one database and text on another", () => {
    const answers = [
      answer("a", [["v", NUMBER, "integer"]], [["9"], ["10"]]),
      answer("b", [["v", TEXT, "text"]], [["x"]]),
    ];
    const { columns } = mergeColumns(answers);
    expect(headOf(columns[0]!)).toBe("v · mixed types");
    expect(columns[0]!.column).toMatchObject({ category: TEXT, dataType: "integer | text" });
    const numbers = mergeColumns([
      answer("a", [["v", NUMBER, "integer"]], []),
      answer("b", [["v", NUMBER, "bigint"]], []),
    ]).columns[0]!;
    expect([headOf(numbers), numbers.column.category]).toEqual(["v", NUMBER]);
  });
  it("takes the rows that came since it last did, and sorts them over every database", () => {
    const answers = [answer("a", [["v"]], [["m"]]), answer("b", [["v"]], [["z"]])];
    const { rows } = drawn(answers);
    const sort = [{ col: 1, desc: false, numeric: false }];
    expect([...rows.order(sort)!]).toEqual([0, 1]);
    answers[0]!.rows!.append([create(RowSchema, { cells: [{ text: "zz" }] })]);
    expect(rows.length).toBe(2);
    expect(rows.take()).toBe(3);
    expect(rows.page(0, 3, rows.order(sort)).map((r) => r.c1)).toEqual(["m", "z", "zz"]);
    expect(rows.value(3, 0)).toBeUndefined();
  });
  it("names no two of a file's columns alike", () => {
    const { columns } = mergeColumns([answer("a", [["Database"], ["id"], ["id"]], [])]);
    expect(fileColumns(columns).map((c) => c.name)).toEqual([
      "Database",
      "Database (2)",
      "id",
      "id (2)",
    ]);
  });
});

describe("the databases of a run", () => {
  const connection = create(ConnectionSchema, {
    savedName: "main",
    host: "db.example.com",
    database: "app",
  });
  it("are the tab's own alone, or many", () => {
    expect(onMany(undefined)).toBeUndefined();
    expect(onMany([OWN])).toBeUndefined();
    expect(onMany([OWN, { connection: "x", database: "" }])).toHaveLength(2);
  });
  it("have names no two alike", () => {
    expect(
      namesOf(
        [
          OWN,
          { connection: "tenants", database: "" },
          { connection: "", database: "tenants" },
          { connection: "", database: "other" },
          { connection: "tenants", database: "other" },
        ],
        connection,
      ),
    ).toEqual(["main", "tenants", "tenants @ db.example.com", "other", "other @ tenants"]);
  });
  it("that a file is without are named, and the many counted", () => {
    const done = answer("a", [], []);
    expect(missingFrom([done])).toBe("");
    const failed = Array.from({ length: 7 }, (_, i) => answer(`t${i}`, [], [], "failed"));
    expect(answeredOf([done, failed[0]!])).toBe("1 of 2 databases");
    expect(missingFrom([done, failed[0]!])).toBe(
      "Exported the rows of 1 of 2 databases. t0 is not in the file.",
    );
    expect(missingFrom([done, ...failed])).toBe(
      "Exported the rows of 1 of 8 databases. t0, t1, t2, t3, t4, and 2 more are not in the file.",
    );
    expect(missingFrom([{ ...done, cut: true }])).toBe(
      "1 database had more rows than the file holds.",
    );
  });
});
