import { strFromU8, unzipSync } from "fflate";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import type { GridRow } from "./cells";
import { resultXlsx, sheetName } from "./xlsx";

function parts(file: Uint8Array): Record<string, string> {
  return Object.fromEntries(
    Object.entries(unzipSync(file)).map(([name, bytes]) => [name, strFromU8(bytes)]),
  );
}

function sheetOf(category: TypeCategory, values: (string | null)[]): string {
  const rows: GridRow[] = values.map((v, i) => ({ __i: i, c0: v }));
  return parts(resultXlsx("s", [{ name: "v", category }], rows).file)["xl/worksheets/sheet1.xml"]!;
}

function cellOf(category: TypeCategory, value: string): string {
  return sheetOf(category, [value]).match(/<c r="A2"[^>]*>.*?<\/c>/s)![0];
}

const number = (v: number, s?: number) =>
  `<c r="A2"${s === undefined ? "" : ` s="${s}"`}><v>${v}</v></c>`;
const text = (v: string) => `<c r="A2" t="inlineStr"><is><t xml:space="preserve">${v}</t></is></c>`;

describe("xlsx", () => {
  it("writes a workbook of one sheet, its header bold and frozen", () => {
    const columns = [
      { name: "id", category: TypeCategory.NUMBER },
      { name: "a<b", category: TypeCategory.TEXT },
    ];
    const { file, cut } = resultXlsx("statement-1", columns, [{ __i: 0, c0: "1", c1: "x" }]);
    const got = parts(file);
    expect(Object.keys(got).sort()).toEqual([
      "[Content_Types].xml",
      "_rels/.rels",
      "xl/_rels/workbook.xml.rels",
      "xl/styles.xml",
      "xl/workbook.xml",
      "xl/worksheets/sheet1.xml",
    ]);
    expect(got["xl/workbook.xml"]).toContain('<sheet name="statement-1" sheetId="1" r:id="rId1"/>');
    const sheet = got["xl/worksheets/sheet1.xml"]!;
    expect(sheet).toContain('state="frozen"');
    expect(sheet).toContain(
      '<cols><col min="1" max="1" width="4" customWidth="1"/>' +
        '<col min="2" max="2" width="5" customWidth="1"/></cols><sheetData>',
    );
    expect(sheet).toContain(
      '<row r="1"><c r="A1" s="1" t="inlineStr"><is><t xml:space="preserve">id</t></is></c>' +
        '<c r="B1" s="1" t="inlineStr"><is><t xml:space="preserve">a&lt;b</t></is></c></row>',
    );
    expect(sheet).toContain(
      '<row r="2"><c r="A2"><v>1</v></c><c r="B2" t="inlineStr"><is><t xml:space="preserve">x</t></is></c></row>',
    );
    expect(cut).toBe(0);
  });

  it("writes a row that is all NULL as an empty one, and says who wrote the file", () => {
    const got = parts(
      resultXlsx("s", [{ name: "v", category: TypeCategory.TEXT }], [{ __i: 0, c0: null }]).file,
    );
    expect(got["xl/workbook.xml"]).toContain('<fileVersion appName="dbSelect"/><sheets>');
    expect(got["xl/worksheets/sheet1.xml"]).toContain('</row><row r="2"></row></sheetData>');
  });

  it("types a number Excel holds exactly, and keeps the rest text", () => {
    const cases: Record<string, string> = {
      "42": number(42),
      "-0.50": number(-0.5),
      "1.5e3": number(1500),
      "123456789012345": number(123456789012345),
      "1234567890123456": text("1234567890123456"),
      "9007199254740993": text("9007199254740993"),
      "0.1000000000000001": text("0.1000000000000001"),
      "1e-400": text("1e-400"),
      NaN: text("NaN"),
      "$1.00": text("$1.00"),
    };
    for (const [value, want] of Object.entries(cases)) {
      expect(cellOf(TypeCategory.NUMBER, value), value).toBe(want);
    }
    expect(cellOf(TypeCategory.TEXT, "42")).toBe(text("42"));
  });

  it("types a date, a time, or a timestamp without an offset", () => {
    const cases: Record<string, string> = {
      "1900-01-01": text("1900-01-01"),
      "1900-02-28": text("1900-02-28"),
      "1900-02-28 23:59:59": text("1900-02-28 23:59:59"),
      "1900-03-01": number(61, 2),
      "1900-03-01 00:00:00": number(61, 3),
      "2000-01-01": number(36526, 2),
      "2000-01-01 12:00:00": number(36526.5, 3),
      "2000-01-01T06:00:00": number(36526.25, 3),
      "2000-01-01 12:00:00.000": number(36526.5, 4),
      "18:00:00": number(0.75, 5),
      "00:00:00.5": number(0.5 / 86400, 6),
      "2000-01-01 12:00:00+00": text("2000-01-01 12:00:00+00"),
      "2000-01-01 12:00:00.000 -07:00": text("2000-01-01 12:00:00.000 -07:00"),
      "1899-12-31": text("1899-12-31"),
      "2026-02-30": text("2026-02-30"),
      "24:00:00": text("24:00:00"),
      infinity: text("infinity"),
    };
    for (const [value, want] of Object.entries(cases)) {
      expect(cellOf(TypeCategory.DATETIME, value), value).toBe(want);
    }
  });

  it("leaves NULL an empty cell", () => {
    expect(sheetOf(TypeCategory.TEXT, [null, ""])).toContain(
      '<row r="2"></row><row r="3"><c r="A3" t="inlineStr"><is><t xml:space="preserve"></t></is></c></row>',
    );
  });

  it("escapes what XML forbids and what Excel would read as an escape", () => {
    expect(cellOf(TypeCategory.TEXT, "a&b\u0001\u000b_x0041_\n")).toBe(
      text("a&amp;b_x0001__x000B__x005F_x0041_\n"),
    );
  });

  it("widens a column to its longest value, up to 50 characters", () => {
    const columns = [
      { name: "n", category: TypeCategory.NUMBER },
      { name: "d", category: TypeCategory.DATETIME },
      { name: "t", category: TypeCategory.TEXT },
      { name: "long", category: TypeCategory.TEXT },
    ];
    const { file } = resultXlsx("s", columns, [
      { __i: 0, c0: "-0.5", c1: "2000-01-01 12:00:00.000", c2: "ab\nabcdef", c3: "x".repeat(60) },
      { __i: 1, c0: "1500", c1: "18:00:00", c2: null, c3: "x" },
    ]);
    expect(parts(file)["xl/worksheets/sheet1.xml"]).toContain(
      "<cols>" +
        '<col min="1" max="1" width="6" customWidth="1"/>' +
        '<col min="2" max="2" width="25" customWidth="1"/>' +
        '<col min="3" max="3" width="8" customWidth="1"/>' +
        '<col min="4" max="4" width="52" customWidth="1"/>' +
        "</cols>",
    );
  });

  it("cuts a cell to Excel's 32,767 characters, never inside a pair", () => {
    const long = "a".repeat(40_000);
    const split = "a".repeat(32_766) + "😀";
    const { file, cut } = resultXlsx(
      "s",
      [{ name: "v", category: TypeCategory.TEXT }],
      [
        { __i: 0, c0: long },
        { __i: 1, c0: split },
        { __i: 2, c0: "short" },
      ],
    );
    const sheet = parts(file)["xl/worksheets/sheet1.xml"]!;
    expect(cut).toBe(2);
    expect(sheet).toContain(text("a".repeat(32_767)));
    expect(sheet).toContain(`<t xml:space="preserve">${"a".repeat(32_766)}</t>`);
  });

  it("refuses a result past Excel's rows", () => {
    const rows = new Array<GridRow>(1_048_576);
    expect(() => resultXlsx("s", [{ name: "v", category: TypeCategory.TEXT }], rows)).toThrow(
      RangeError,
    );
  });

  it("names the sheet as Excel takes it", () => {
    const cases: Record<string, string> = {
      "shop.orders": "shop.orders",
      "a/b\\c?d*e[f]g:h": "a-b-c-d-e-f-g-h",
      "'quoted'": "quoted",
      [`${"x".repeat(40)}`]: "x".repeat(31),
      "": "Sheet1",
      History: "Sheet1",
    };
    for (const [name, want] of Object.entries(cases)) {
      expect(sheetName(name), name).toBe(want);
    }
  });
});

type CalcCell =
  | { type: "EMPTY" }
  | { type: "TEXT"; string: string }
  | {
      type: "VALUE";
      format: "NUMBER" | "DATE" | "DATETIME" | "TIME";
      value: number;
      string: string;
    };

const empty: CalcCell = { type: "EMPTY" };
const calcText = (string: string): CalcCell => ({ type: "TEXT", string });
const calcValue =
  (format: "NUMBER" | "DATE" | "DATETIME" | "TIME") =>
  (value: number, string: string): CalcCell => ({ type: "VALUE", format, value, string });
const calcNumber = calcValue("NUMBER");
const calcDate = calcValue("DATE");
const calcDateTime = calcValue("DATETIME");
const calcTime = calcValue("TIME");

const calcColumns: { name: string; category: TypeCategory; cells: [string | null, CalcCell][] }[] =
  [
    {
      name: "number",
      category: TypeCategory.NUMBER,
      cells: [
        ["42", calcNumber(42, "42")],
        ["-0.5", calcNumber(-0.5, "-0.5")],
        ["1.5e3", calcNumber(1500, "1500")],
        [null, empty],
      ],
    },
    {
      name: "text <&>",
      category: TypeCategory.TEXT,
      cells: [
        ["plain", calcText("plain")],
        ["tab\tand\nnewline", calcText("tab\tand\nnewline")],
        ["", empty],
        [null, empty],
      ],
    },
    {
      name: "id",
      category: TypeCategory.NUMBER,
      cells: [
        ["9007199254740993", calcText("9007199254740993")],
        ["123456789012345", calcNumber(123456789012345, "123456789012345")],
        ["-9223372036854775808", calcText("-9223372036854775808")],
        [null, empty],
      ],
    },
    {
      name: "date",
      category: TypeCategory.DATETIME,
      cells: [
        ["2026-11-26", calcDate(46352, "2026-11-26")],
        ["1999-12-31", calcDate(36525, "1999-12-31")],
        ["2000-01-01", calcDate(36526, "2000-01-01")],
        [null, empty],
      ],
    },
    {
      name: "timestamp",
      category: TypeCategory.DATETIME,
      cells: [
        ["2000-01-01 12:00:00", calcDateTime(36526.5, "2000-01-01 12:00:00")],
        ["2000-01-01T06:00:00", calcDateTime(36526.25, "2000-01-01 06:00:00")],
        ["1999-12-31 23:59:59.5", calcDateTime(36525 + 86399.5 / 86400, "1999-12-31 23:59:59.500")],
        [null, empty],
      ],
    },
    {
      name: "timestamptz",
      category: TypeCategory.DATETIME,
      cells: [
        ["2000-01-01 12:00:00+00", calcText("2000-01-01 12:00:00+00")],
        ["2026-11-26 08:30:00.123-07", calcText("2026-11-26 08:30:00.123-07")],
        ["1999-12-31 23:00:00+05:30", calcText("1999-12-31 23:00:00+05:30")],
        [null, empty],
      ],
    },
    {
      name: "time",
      category: TypeCategory.DATETIME,
      cells: [
        ["18:00:00", calcTime(0.75, "18:00:00")],
        ["00:00:00.5", calcTime(0.5 / 86400, "00:00:00.500")],
        ["23:59:59", calcTime(86399 / 86400, "23:59:59")],
        [null, empty],
      ],
    },
    {
      name: "control",
      category: TypeCategory.TEXT,
      cells: [
        ["a\u0001b", calcText("a\u0001b")],
        ["\u000b", calcText("\u000b")],
        ["\u001f\ufffe\uffff", calcText("\u001f\ufffe\uffff")],
        [null, empty],
      ],
    },
    {
      name: "escape",
      category: TypeCategory.TEXT,
      cells: [
        ["_x0041_", calcText("_x0041_")],
        ["_x005F_", calcText("_x005F_")],
        ["a_x0041_b_x41_", calcText("a_x0041_b_x41_")],
        [null, empty],
      ],
    },
    {
      name: "before 1900-03-01",
      category: TypeCategory.DATETIME,
      cells: [
        ["1900-01-01", calcText("1900-01-01")],
        ["1900-02-28 23:59:59", calcText("1900-02-28 23:59:59")],
        ["1900-03-01", calcDate(61, "1900-03-01")],
        [null, empty],
      ],
    },
  ];

const calcSample = process.env.DBSELECT_CALC_SAMPLE;

describe.skipIf(!calcSample)("the sample dev/calc/check.sh opens in LibreOffice Calc", () => {
  it("writes sample.xlsx and the cells Calc reads from it", () => {
    const columns = calcColumns.map(({ name, category }) => ({ name, category }));
    const rows: GridRow[] = calcColumns[0]!.cells.map((_, r) => ({
      __i: r,
      ...Object.fromEntries(calcColumns.map((c, i) => [`c${i}`, c.cells[r]![0]])),
    }));
    const cells: Record<string, CalcCell> = {};
    calcColumns.forEach((c, i) => {
      const letter = String.fromCharCode(65 + i);
      cells[`${letter}1`] = calcText(c.name);
      c.cells.forEach(([, calc], r) => (cells[`${letter}${r + 2}`] = calc));
    });
    const sorts = calcColumns.flatMap((c, column) => {
      const calcs = c.cells.map(([, calc]) => calc);
      if (c.category !== TypeCategory.DATETIME || calcs.some((calc) => calc.type === "TEXT")) {
        return [];
      }
      const strings = calcs
        .flatMap((calc) => (calc.type === "VALUE" ? [calc] : []))
        .sort((a, b) => a.value - b.value)
        .map((calc) => calc.string);
      const empties = Array<string>(calcs.length - strings.length).fill("");
      return [{ column, strings: [...strings, ...empties] }];
    });
    const want = { sheet: "shop.orders", cells, sorts };
    writeFileSync(join(calcSample!, "sample.xlsx"), resultXlsx("shop.orders", columns, rows).file);
    writeFileSync(join(calcSample!, "want.json"), JSON.stringify(want, null, 2));
  });
});
