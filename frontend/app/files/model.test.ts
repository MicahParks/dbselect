import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ColumnSummarySchema, CsvLayoutSchema } from "~/gen/dbselect/v1/files_pb";
import { fieldsText, fileName, layoutWords, summaryRow } from "./model";

describe("fileName", () => {
  it.each([
    ["/home/ann/my orders.csv", "my orders.csv"],
    ["C:\\data\\orders.csv", "orders.csv"],
    ["orders.csv", "orders.csv"],
  ])("of %s", (path, name) => {
    expect(fileName(path)).toBe(name);
  });
});

describe("layoutWords", () => {
  it("says each part of how a file is read", () => {
    const layout = { delimiter: "\t", encoding: "shift_jis", header: true, quote: '"' };
    expect(layoutWords(create(CsvLayoutSchema, layout))).toEqual([
      "tab",
      "Shift JIS",
      "header row",
      'quoted with "',
    ]);
  });

  it("says a delimiter of no name as it is", () => {
    const layout = { delimiter: "~", encoding: "utf-8", header: false, quote: "" };
    expect(layoutWords(create(CsvLayoutSchema, layout))).toEqual([
      "~",
      "UTF-8",
      "no header row",
      "not quoted",
    ]);
  });
});

describe("summaryRow", () => {
  it("tells a quoted empty field from an empty one, and a rounded sum from an exact one", () => {
    const exact = { nullRows: 1200n, distinct: 3n, least: "-1.50", greatest: "7", sum: "8.75" };
    expect(summaryRow("price", create(ColumnSummarySchema, exact))).toEqual({
      name: "price",
      empty: "1,200",
      distinct: "3",
      least: "-1.50",
      greatest: "7",
      sum: "8.75",
    });
    const rounded = { emptyRows: 2n, sum: "1.5e+300", sumRounded: true };
    expect(summaryRow("far", create(ColumnSummarySchema, rounded))).toMatchObject({
      empty: "0 and 2 quoted",
      sum: "≈ 1.5e+300",
    });
  });
});

describe("fieldsText", () => {
  it("sets a row's fields beside the header's, or the first row's", () => {
    expect(fieldsText(1, 5, true)).toBe("1 field, the header has 5");
    expect(fieldsText(6, 5, false)).toBe("6 fields, the first row has 5");
  });
});
