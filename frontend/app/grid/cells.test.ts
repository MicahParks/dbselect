import { create } from "@bufbuild/protobuf";
import type { TemplateResult } from "lit";
import { describe, expect, it } from "vitest";

import { RowProblem, RowSchema, TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { cellAbsence, cellAbsent, cellText, cellValue, gridColumns, toGridRows } from "./cells";

describe("toGridRows", () => {
  it("keys cells by column, NULL as null, and numbers rows from the offset", () => {
    const rows = [
      create(RowSchema, { cells: [{ text: "1" }, { isNull: true }] }),
      create(RowSchema, { cells: [{ text: "2" }, { text: "" }] }),
    ];
    expect(toGridRows(rows, 50)).toEqual([
      { __i: 50, c0: "1", c1: null },
      { __i: 51, c0: "2", c1: "" },
    ]);
  });

  it("leaves out a field its document lacks, which is not NULL", () => {
    const [row] = toGridRows([create(RowSchema, { cells: [{ text: "1" }, { absent: true }] })]);
    expect(row).toEqual({ __i: 0, c0: "1" });
    expect([cellAbsent(row!, 1), cellText(row!, 1), cellValue(row!, 1)]).toEqual([
      true,
      null,
      undefined,
    ]);
  });
});

describe("a file's rows", () => {
  it("carry their number in the file and what is wrong with them", () => {
    const row = create(RowSchema, {
      cells: [{ text: "1" }],
      number: 7n,
      problem: RowProblem.SHORT,
    });
    expect(toGridRows([row], 50)).toEqual([{ __i: 50, __n: 7, __problem: 2, c0: "1" }]);
  });

  it("says why a data file's cell has no value", () => {
    const cells = [{ text: "1" }, { isNull: true, note: "#N/A" }, { isNull: true }];
    const [row] = toGridRows([create(RowSchema, { number: 7n, cells })]);
    expect([1, 2].map((col) => cellAbsence(row!, col))).toEqual(["#N/A", "NULL"]);
    const bad = create(RowSchema, {
      number: 8n,
      problem: RowProblem.NOT_JSON,
      cells: [{ absent: true }],
    });
    expect(cellAbsence(toGridRows([bad])[0]!, 0)).toBe("not JSON");
  });

  it("are led by a column wide enough for the last one's number", () => {
    const columns = [{ name: "id", category: TypeCategory.NUMBER }];
    const width = (digits: number) => {
      const file = { search: () => "", digits };
      return gridColumns(columns, { sortable: true, filterable: true, pending: false, file })[0]
        ?.width;
    };
    expect([width(1), width(4), width(8)]).toEqual([88, 88, 122]);
  });
});

describe("cellText", () => {
  it("reads a cell as text, or null for NULL and a missing column", () => {
    const row = { __i: 0, c0: "a", c1: null, c2: 7 };
    expect([0, 1, 2, 3].map((col) => cellText(row, col))).toEqual(["a", null, "7", null]);
  });
});

describe("gridColumns", () => {
  const columns = [
    { name: "id", category: TypeCategory.NUMBER },
    { name: "a_rather_long_column_name", category: TypeCategory.TEXT },
    { name: "at", category: TypeCategory.DATETIME },
    { name: "paid", category: TypeCategory.BOOL },
    { name: "status", category: TypeCategory.ENUM },
    { name: "doc", category: TypeCategory.JSON },
  ];

  it("sizes and aligns by type, widening for a long header", () => {
    const defs = gridColumns(columns, { sortable: true, filterable: false });
    expect(defs.map((d) => [d.field, d.width, d.align, d.sortFn, d.sortable])).toEqual([
      ["c0", 110, "end", "basic", true],
      ["c1", 290, "start", "text", true],
      ["c2", 200, "start", "text", true],
      ["c3", 122, "start", "text", true],
      ["c4", 140, "start", "text", true],
      ["c5", 280, "start", "text", true],
    ]);
    expect(defs.some((d) => d.filterable)).toBe(false);
  });

  it("picks each type's filter and the options of a set filter", () => {
    const defs = gridColumns(columns, {
      sortable: false,
      filterable: true,
      enumLabels: new Map([["status", ["paid", "shipped"]]]),
    });
    expect(defs.map((d) => d.filterType)).toEqual([
      "number-range",
      "text",
      "date-range",
      "set",
      "set",
      "text",
    ]);
    expect(defs[3]!.filterOptions).toEqual([{ value: "true" }, { value: "false" }]);
    expect(defs[4]!.filterOptions).toEqual([{ value: "paid" }, { value: "shipped" }]);
    expect(
      gridColumns([columns[4]!], { sortable: false, filterable: true })[0]!.filterOptions,
    ).toEqual([]);
  });

  it("formats NULL, booleans, and numbers", () => {
    const [number, text, , bool] = gridColumns(columns, { sortable: false, filterable: false });
    const format = (def: typeof number, value: unknown) => def!.formatter!(value, {} as never);
    const shown = (def: typeof number, value: unknown) =>
      (format(def, value) as TemplateResult).values;

    expect(format(number, null)).toBe(format(text, null));
    expect(format(text, "plain")).toBe("plain");
    expect(shown(bool, "t")).toEqual(["pg-true", "true"]);
    expect(shown(bool, "f")).toEqual(["pg-false", "false"]);
    expect(shown(bool, "true")).toEqual(["pg-true", "true"]);

    const grouping = new Intl.NumberFormat();
    expect(shown(number, "1234567")).toEqual([grouping.format(1234567)]);
    expect(shown(number, "-12345.678")).toEqual([grouping.format(-12345) + ".678"]);
    for (const untouched of ["123", "1e10", "NaN", "12345678901234567890", "1234.5e3"]) {
      expect(shown(number, untouched), untouched).toEqual([untouched]);
    }
  });
});
