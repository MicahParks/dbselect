import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { scan, type Layout } from "./model";
import { pieces } from "./pieces";
import { columnTypes, typesColumns } from "./types";

const csv: Layout = { format: "csv", encoding: "utf-8", delimiter: ",", header: true };
const json: Layout = { format: "json", encoding: "utf-8", delimiter: ",", header: true };

async function typed(engine: Engine, text: string, layout = csv, emptyIsNull = true) {
  const found = await scan(pieces(text, 7), layout, 5);
  const types = columnTypes(engine, found.values, found.count, emptyIsNull);
  return Object.fromEntries(found.sources.map((source, i) => [source, types[i]]));
}

/** column is a CSV file of one column beside a number, so an empty value is not a blank line. */
const column = (...values: string[]) => "v,n\n" + values.map((v) => `${v},1\n`).join("");

describe("a CSV column's type", () => {
  const cases: Record<string, { values: string[]; want: string }> = {
    integers: { values: ["1", "-20", "0"], want: "bigint" },
    "an integer past 64 bits": { values: ["1", "9223372036854775808"], want: "numeric" },
    "the widest integers of 64 bits": {
      values: ["9223372036854775807", "-9223372036854775808"],
      want: "bigint",
    },
    "integers and decimals": { values: ["1", "2.50"], want: "numeric" },
    "a number with an exponent": { values: ["1", "2.5", "1e-7"], want: "double precision" },
    "an exponent with more digits than a double": {
      values: ["1.234567890123456789e3"],
      want: "text",
    },
    "a code with a leading zero": { values: ["10115", "02134"], want: "text" },
    "a number with a plus": { values: ["+1"], want: "text" },
    booleans: { values: ["true", "FALSE"], want: "boolean" },
    "a boolean and a number": { values: ["true", "1"], want: "text" },
    dates: { values: ["2026-01-31", "2024-02-29"], want: "date" },
    "a day no month has": { values: ["2026-01-31", "2026-02-29"], want: "text" },
    "a zero date": { values: ["0000-00-00"], want: "text" },
    "dates and times": {
      values: ["2026-01-31 10:20:30", "2026-01-31T10:20:30.5"],
      want: "timestamp",
    },
    "times with an offset": {
      values: ["2026-01-31T10:20:30Z", "2026-01-31 10:20:30+02:00"],
      want: "timestamptz",
    },
    "more digits than a microsecond": { values: ["2026-01-31 10:20:30.1234567"], want: "text" },
    "a date and a date with a time": {
      values: ["2026-01-31", "2026-01-31 10:20:30"],
      want: "text",
    },
    UUIDs: { values: ["0b0a6c1e-8f5d-4f1c-9b60-0a3d3b1f2c4d"], want: "uuid" },
    words: { values: ["1", "one"], want: "text" },
    "empty fields beside numbers": { values: ["1", "", "3"], want: "bigint" },
    "a quoted empty string beside numbers": { values: ["1", '""'], want: "text" },
    nothing: { values: ["", ""], want: "text" },
  };
  for (const [name, { values, want }] of Object.entries(cases)) {
    it(name, async () => {
      expect((await typed(Engine.POSTGRESQL, column(...values))).v).toBe(want);
    });
  }

  it("is text where an empty field is an empty string", async () => {
    const file = column("1", "", "3");
    expect((await typed(Engine.POSTGRESQL, file, csv, false)).v).toBe("text");
    expect((await typed(Engine.POSTGRESQL, file, csv, false)).n).toBe("bigint");
  });

  it("is read from the last row as from the first", async () => {
    const file = column(...Array.from({ length: 5000 }, (_, i) => String(i)), "12.345");
    expect((await typed(Engine.MYSQL, file)).v).toBe("decimal(10,3)");
  });
});

describe("an engine's type", () => {
  const cases: Record<string, { engine: Engine; values: string[]; want: string }> = {
    "a decimal keeps the most digits of either side": {
      engine: Engine.MYSQL,
      values: ["1234567890.1", "0.12345"],
      want: "decimal(15,5)",
    },
    "a decimal past what the engine holds": {
      engine: Engine.SQLSERVER,
      values: ["1" + "0".repeat(30) + ".123456789"],
      want: "nvarchar(255)",
    },
    "SQLite's decimal past 15 digits": {
      engine: Engine.SQLITE,
      values: ["1234567890123.456"],
      want: "TEXT",
    },
    "MySQL reads no boolean": { engine: Engine.MYSQL, values: ["true"], want: "varchar(255)" },
    "text past a short column": {
      engine: Engine.SQLSERVER,
      values: ["x".repeat(256)],
      want: "nvarchar(max)",
    },
    "a year ClickHouse would change": {
      engine: Engine.CLICKHOUSE,
      values: ["2026-01-31", "1850-01-01"],
      want: "String",
    },
    "a T that Oracle does not read": {
      engine: Engine.ORACLE,
      values: ["2026-01-31T10:20:30"],
      want: "VARCHAR2(255 CHAR)",
    },
  };
  for (const [name, { engine, values, want }] of Object.entries(cases)) {
    it(name, async () => {
      expect((await typed(engine, column(...values))).v).toBe(want);
    });
  }

  it("is long text in a table of more short columns than a row declares", async () => {
    const names = Array.from({ length: 80 }, (_, i) => `c${i}`);
    const file = `${names.join()}\n${names.map(() => "x").join()}\n`;
    expect((await typed(Engine.MYSQL, file)).c0).toBe("text");
    expect((await typed(Engine.FIREBIRD, file)).c0).toBe("BLOB SUB_TYPE TEXT");
    expect((await typed(Engine.SQLSERVER, file)).c0).toBe("nvarchar(255)");
  });

  it("is known only where a table can be made and filled", () => {
    expect(typesColumns(Engine.TRINO)).toBe(false);
    expect(typesColumns(Engine.MONGODB)).toBe(false);
    expect(typesColumns(Engine.ORACLE)).toBe(true);
  });
});

describe("a JSON field's type", () => {
  it("takes a string for text, whatever it holds, but a date or a UUID", async () => {
    const file = `{"n": 1, "s": "1", "b": true, "t": "true", "d": "2026-01-31", "o": {"a": 1}, "l": [1]}`;
    expect(await typed(Engine.POSTGRESQL, file, json)).toEqual({
      n: "bigint",
      s: "text",
      b: "boolean",
      t: "text",
      d: "date",
      o: "jsonb",
      l: "jsonb",
    });
  });

  it("finds a field that only a later object has", async () => {
    const file = Array.from({ length: 50 }, (_, i) => `{"id": ${i}}\n`).join("") + `{"late": 1.5}`;
    expect(await typed(Engine.POSTGRESQL, file, json)).toEqual({ id: "bigint", late: "numeric" });
  });
});

describe("scan", () => {
  it("counts the rows, keeps the first, and widens to the longest", async () => {
    const found = await scan(pieces("a,b\n1,2\n3,4,5\n6\n", 3), csv, 2);
    expect(found.sources).toEqual(["a", "b", "Column 3"]);
    expect(found.count).toBe(3);
    expect(found.rows).toEqual([
      ["1", "2"],
      ["3", "4", "5"],
    ]);
    expect(found.values.map((v) => v.filled)).toEqual([3, 2, 1]);
  });

  it("numbers the columns of a file without a header", async () => {
    const found = await scan(pieces("1,x\n2,y\n", 3), { ...csv, header: false }, 5);
    expect(found.sources).toEqual(["Column 1", "Column 2"]);
    expect(found.count).toBe(2);
  });
});
