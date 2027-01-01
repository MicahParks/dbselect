import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  ColumnSummarySchema,
  CsvLayoutSchema,
  DbfDeleted,
  JsonRows,
  OpenFileSchema,
} from "~/gen/dbselect/v1/files_pb";
import {
  fieldsText,
  fileName,
  layoutWords,
  malformed,
  malformedText,
  rangeProblem,
  readWords,
  summaryRow,
  unsureOf,
} from "./model";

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

describe("readWords and unsureOf", () => {
  const array = { path: "data.items", elements: 3n, objects: 3n };
  it.each([
    {
      name: "a CSV file whose encoding was guessed",
      file: {
        file: { csv: { delimiter: ",", quote: "", header: true, encoding: "windows-1250" } },
        detected: { encoding: "windows-1250" },
      },
      words: ["comma", "Windows-1250", "header row", "not quoted"],
      unsure: ["encoding guessed"],
    },
    {
      name: "one whose encoding was chosen",
      file: {
        file: { csv: { delimiter: ",", quote: "", header: true, encoding: "windows-1250" } },
        detected: { encoding: "windows-1252" },
      },
      words: ["comma", "Windows-1250", "header row", "not quoted"],
      unsure: [],
    },
    {
      name: "one in UTF-8",
      file: {
        file: { csv: { delimiter: ",", quote: "", header: true, encoding: "utf-8" } },
        detected: { encoding: "utf-8" },
      },
      words: ["comma", "UTF-8", "header row", "not quoted"],
      unsure: [],
    },
    {
      name: "a JSON file of lines",
      file: { file: { json: { rows: JsonRows.LINES } } },
      words: ["JSON lines", "nested values stay JSON"],
      unsure: [],
    },
    {
      name: "one of several arrays",
      file: {
        file: { json: { rows: JsonRows.INSIDE, path: "data.items", levels: 1 } },
        arrays: [array, { ...array, path: "errors" }],
      },
      words: ["rows from data.items", "nested objects are columns"],
      unsure: ["1 of 2 arrays"],
    },
    {
      name: "a sheet",
      file: {
        sheet: { name: "Q1", headerRow: 3, headerRows: 2 },
        sheetFacts: { position: 2, sheets: 5, range: "A3:H1204", dates1904: true },
        namedOtherwise: ".csv, holds an Excel workbook",
      },
      words: ["Q1, sheet 2 of 5", "A3:H1204", "header rows 3–4", "1904 dates"],
      unsure: ["named .csv, holds an Excel workbook"],
    },
    {
      name: "a dBASE file that states its encoding",
      file: {
        file: { dbf: { encoding: "cp850", deleted: DbfDeleted.LEAVE_OUT } },
        detectedDbf: { encoding: "cp850" },
        dbfFacts: { version: "dBASE IV", encodingFrom: "the file" },
      },
      words: ["dBASE IV", "CP850, Western Europe, from the file"],
      unsure: [],
    },
    {
      name: "a dBASE file that does not",
      file: {
        file: { dbf: { encoding: "windows-1252" } },
        detectedDbf: { encoding: "windows-1252" },
        dbfFacts: { version: "dBASE III" },
      },
      words: ["dBASE III"],
      unsure: ["encoding not stated, read as Windows-1252"],
    },
  ])("of $name", ({ file, words, unsure }) => {
    const opened = create(OpenFileSchema, file);
    expect(readWords(opened)).toEqual(words);
    expect(unsureOf(opened).map(({ text, rest = "" }) => text + rest)).toEqual(unsure);
  });
});

describe("malformed", () => {
  it("counts what is worth a look in a sheet as cells", () => {
    const sheet = { sheet: { name: "S" }, issues: [{ count: 2n }, { count: 1n }] };
    const file = create(OpenFileSchema, sheet);
    expect([malformed(file), malformedText(file)]).toEqual([3n, "cells to check"]);
  });

  it("counts a file that is cut short as one problem", () => {
    const json = {
      detectedJson: { rows: JsonRows.INSIDE },
      issues: [{ id: "cut", count: 1n }],
    };
    const file = create(OpenFileSchema, json);
    expect([malformed(file), malformedText(file)]).toEqual([1n, "problem to check"]);
  });
});

describe("rangeProblem", () => {
  const names = [{ name: "Sales_2024" }];
  it.each(["B3:H1204", "$b$3:$h$40", "C7", "A:C", "3:20", "sales_2024", ""])("takes %s", (text) => {
    expect(rangeProblem(text, names)).toBe("");
  });
  it.each(["B3:H", "3", "B0:C2", "Sales", "ABCD1"])("refuses %s", (text) => {
    expect(rangeProblem(text, names)).toBe(`${text} is not a range.`);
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
