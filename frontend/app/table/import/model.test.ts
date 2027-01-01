import { describe, expect, it } from "vitest";

import type { Field } from "./csv";
import {
  autoMap,
  mappedColumns,
  mappingProblem,
  records,
  scan,
  sniff,
  toCells,
  type Layout,
  tableName,
} from "./model";
import { pieces } from "./pieces";

const csv: Layout = { format: "csv", encoding: "utf-8", delimiter: ",", header: true };
const bare: Layout = { ...csv, header: false };
const json: Layout = { format: "json", encoding: "utf-8", delimiter: ",", header: true };

async function all(text: string, layout: Layout, sources: string[]): Promise<Field[][]> {
  const got: Field[][] = [];
  for await (const rows of records(pieces(text, 5), layout, sources)) {
    got.push(...rows);
  }
  return got;
}

describe("sniff", () => {
  const cases: Record<string, { head: string; want: Layout }> = {
    "comma-separated": { head: "a,b\n1,2\n", want: csv },
    "semicolon-separated": { head: "a;b\n1;2\n", want: { ...csv, delimiter: ";" } },
    "an array": { head: '﻿  [{"a": 1}]', want: json },
    "an object per line": { head: '{"a": 1}\n', want: json },
    nothing: { head: "", want: csv },
  };
  for (const [name, { head, want }] of Object.entries(cases)) {
    it(name, () => {
      expect(sniff("rows.csv", { text: head, encoding: "utf-8" })).toEqual(want);
    });
  }

  it("knows a Parquet file by its name, or by the bytes it begins with", () => {
    expect(sniff("rows.PARQUET", { text: "", encoding: "utf-8" }).format).toBe("parquet");
    expect(sniff("rows.csv", { text: "PAR1\u0015\u0004", encoding: "utf-8" }).format).toBe(
      "parquet",
    );
  });
});

describe("scan", () => {
  const read = (text: string, layout: Layout) => scan(pieces(text, 5), layout, 2);

  it("names a CSV file's columns from its header, and the ones it leaves out by number", async () => {
    expect(await read("id, name ,,name\n1,Ada,x,y\n2,Grace", csv)).toMatchObject({
      sources: ["id", "name", "Column 3", "name (2)"],
      rows: [
        ["1", "Ada", "x", "y"],
        ["2", "Grace"],
      ],
    });
  });

  it("finds a column that only a row past the ones it keeps has", async () => {
    expect(await read("1,Ada\n2,Grace\n3,Mary,x\n", bare)).toMatchObject({
      sources: ["Column 1", "Column 2", "Column 3"],
      rows: [
        ["1", "Ada"],
        ["2", "Grace"],
      ],
      count: 3,
    });
    expect(
      await read('[{"id": 1}, {"id": 2, "born": null}, {"name": "Mary"}]', json),
    ).toMatchObject({
      sources: ["id", "born", "name"],
      rows: [
        ["1", null, null],
        ["2", null, null],
      ],
      count: 3,
    });
  });

  it("refuses a JSON file cut short", async () => {
    await expect(read('[{"id": 1}', json)).rejects.toThrow("array is not closed");
  });
});

describe("records", () => {
  it("skips a CSV file's header once, however the text arrives", async () => {
    expect(await all("id,name\n1,Ada\n2,Grace\n", csv, ["id", "name"])).toEqual([
      ["1", "Ada"],
      ["2", "Grace"],
    ]);
    expect(await all("1,Ada\n2,Grace\n", bare, ["Column 1", "Column 2"])).toEqual([
      ["1", "Ada"],
      ["2", "Grace"],
    ]);
  });

  it("reads each JSON object by the columns given, whatever else it holds", async () => {
    expect(await all('[{"name": "Ada", "extra": 1}, {"id": 2}]', json, ["id", "name"])).toEqual([
      [null, "Ada"],
      ["2", null],
    ]);
  });
});

describe("a field named as one every object inherits", () => {
  const text = '[{"id":1,"constructor":"Ferrari","toString":"x","__proto__":"y"},{"id":2}]';
  const sources = ["id", "constructor", "toString", "__proto__"];
  const rows = [
    ["1", "Ferrari", "x", "y"],
    ["2", null, null, null],
  ];

  it("is NULL in an object that lacks it", async () => {
    expect(await all(text, json, sources)).toEqual(rows);
    expect(await scan(pieces(text, 5), json, 10)).toMatchObject({ sources, rows });
  });
});

describe("autoMap", () => {
  const columns = ["id", "Name", "name", "born"];
  const cases: Record<string, { sources: string[]; layout: Layout; want: (string | null)[] }> = {
    "by name, the exact one first": {
      sources: ["NAME", "name", "ID", "other"],
      layout: csv,
      want: ["Name", "name", "id", null],
    },
    "a table column goes to one source": {
      sources: ["born", "BORN", "Born"],
      layout: json,
      want: ["born", null, null],
    },
    "in the table's order, without a header": {
      sources: ["Column 1", "Column 2", "Column 3", "Column 4", "Column 5"],
      layout: bare,
      want: ["id", "Name", "name", "born", null],
    },
  };
  for (const [name, { sources, layout, want }] of Object.entries(cases)) {
    it(name, () => {
      expect(autoMap(sources, columns, layout).map((m) => m.column)).toEqual(want);
    });
  }
});

describe("a mapping", () => {
  const mapping = [
    { source: "a", column: "name" },
    { source: "b", column: null },
    { source: "c", column: "id" },
  ];

  it("lists its columns in its own order, and says what is wrong with it", () => {
    expect(mappedColumns(mapping)).toEqual(["name", "id"]);
    expect(mappingProblem(mapping)).toBe("");
    expect(mappingProblem([{ source: "a", column: null }])).toContain("at least one");
    expect(mappingProblem([...mapping, { source: "d", column: "name" }])).toContain("go to name");
  });

  const cells: Record<
    string,
    { row: Field[]; layout: Layout; emptyIsNull: boolean; want: string[] }
  > = {
    "an empty field as NULL": { row: ["", "x", null], layout: csv, emptyIsNull: true, want: ["''", "NULL"] }, // prettier-ignore
    "an empty field as an empty string": { row: [null, "x", "7"], layout: csv, emptyIsNull: false, want: ["''", "'7'"] }, // prettier-ignore
    "a short row": { row: ["Ada"], layout: csv, emptyIsNull: true, want: ["'Ada'", "NULL"] },
    "JSON's null whatever the switch": { row: [null, "x", "7"], layout: json, emptyIsNull: false, want: ["NULL", "'7'"] }, // prettier-ignore
  };
  for (const [name, { row, layout, emptyIsNull, want }] of Object.entries(cells)) {
    it(`takes ${name}`, () => {
      const got = toCells(row, mapping, layout, emptyIsNull);
      expect(got.map((c) => (c.isNull ? "NULL" : `'${c.text}'`))).toEqual(want);
    });
  }
});

describe("tableName", () => {
  const cases: Record<string, string> = {
    "customers.csv": "customers",
    "Order Items (2026-12).CSV": "Order_Items_2026_12",
    "events.2026.ndjson": "events_2026",
    "Größe.json": "Größe",
    "(1).csv": "1",
    ".csv": "",
  };
  for (const [file, want] of Object.entries(cases)) {
    it(file, () => {
      expect(tableName(file)).toBe(want);
    });
  }
});
