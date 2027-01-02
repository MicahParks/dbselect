import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { CellClass, RowSchema, TypeCategory } from "~/gen/dbselect/v1/result_pb";
import type { GridRow } from "~/grid/cells";
import { heldInserts, resultInserts, rowInsert } from "~/grid/export";
import { ResultRows } from "~/grid/result-rows";
import { storedLiteral, type StoredColumn } from "./sql-literal";

const id = { name: "id", dataType: "int", category: TypeCategory.NUMBER };
const n = { name: "n", dataType: "int", category: TypeCategory.NUMBER };

// Each engine's testdata/inserts.json holds the literals that its server stores as the row's. These are what it does not.
describe("a row's INSERT", () => {
  it("leaves out what the server fills, and says so once", () => {
    const filled = "-- Left out, since the server fills it: ";
    const cases: Record<string, [Engine, Partial<StoredColumn>, string]> = {
      "PostgreSQL's own identity": [Engine.POSTGRESQL, { identity: "always" }, `${filled}"id"\n`],
      "an identity that takes a value": [Engine.POSTGRESQL, { identity: "by default" }, ""],
      "MySQL's counter": [Engine.MYSQL, { identity: "auto_increment" }, ""],
      "SQLite's row id": [Engine.SQLITE, { identity: "rowid" }, ""],
      "SQL Server's identity": [Engine.SQLSERVER, { identity: "identity" }, `${filled}[id]\n`],
      "SQL Server's rowversion": [Engine.SQLSERVER, { dataType: "timestamp" }, `${filled}[id]\n`],
      "SQL Server's row start": [
        Engine.SQLSERVER,
        { beyond: "GENERATED ALWAYS AS ROW START" },
        `${filled}[id]\n`,
      ],
      "Oracle's own identity": [Engine.ORACLE, { identity: "always" }, `${filled}"id"\n`],
      "Oracle's identity by default": [Engine.ORACLE, { identity: "identity" }, ""],
      "a computed column": [Engine.CLICKHOUSE, { generated: "n * 2" }, `${filled}\`id\`\n`],
      "a name of two lines": [
        Engine.ORACLE,
        { name: "a\r\nDROP TABLE t", generated: "1" },
        `${filled}"a DROP TABLE t"\n`,
      ],
    };
    for (const [name, [engine, of, note]] of Object.entries(cases)) {
      const columns = [{ ...id, ...of }, n];
      const rows = [
        { __i: 0, c0: "7", c1: "1" },
        { __i: 1, c0: "8", c1: "2" },
      ];
      const sql = resultInserts(engine, "t", columns, rows);
      expect(sql.startsWith(`${note}INSERT INTO t (`), name).toBe(true);
      expect(sql.split(filled).length, name).toBe(note === "" ? 1 : 2);
      expect(/[('\s][78][,')]/.test(sql), name).toBe(note === "");
      expect(rowInsert(engine, "t", columns, rows[0]!).sql + "\n", name).toBe(
        resultInserts(engine, "t", columns, rows.slice(0, 1)),
      );
    }
  });
  it("keeps what the server fills where there is nothing else", () => {
    const columns = [{ ...id, dataType: "timestamp", category: TypeCategory.BINARY }];
    expect(rowInsert(Engine.SQLSERVER, "t", columns, { __i: 0, c0: "\\x01" }).sql).toBe(
      "INSERT INTO t ([id]) VALUES (0x01);",
    );
  });
  it("is without what its row does not hold", () => {
    const rows: GridRow[] = [
      { __i: 0, c1: "1" },
      { __i: 1, c0: "8", c1: "2" },
    ];
    expect(heldInserts(Engine.POSTGRESQL, "t", [id, n], rows)).toBe(
      `INSERT INTO t ("n") VALUES ('1');\nINSERT INTO t ("id", "n") VALUES ('8', '2');\n`,
    );
    expect(resultInserts(Engine.POSTGRESQL, "t", [id, n], [])).toBe("");
  });
  it("says which value is not exact", () => {
    const columns = [id, { name: "f", dataType: "float", category: TypeCategory.NUMBER }];
    const row = { __i: 0, c0: "1", c1: "0.333333" };
    expect(rowInsert(Engine.MYSQL, "t", columns, row)).toEqual({
      sql: "INSERT INTO t (`id`, `f`) VALUES ('1', '0.333333' /* Not exact: a result shows six digits of a FLOAT */);",
      inexact: true,
    });
    const page = columns.map((c) => ({ ...c, page: true }));
    expect(rowInsert(Engine.MYSQL, "t", page, row).inexact).toBe(false);
    // 2500001, and a zero, which has no more digits.
    expect(rowInsert(Engine.MYSQL, "t", columns, { ...row, c1: "2.5e+06" }).inexact).toBe(true);
    expect(rowInsert(Engine.MYSQL, "t", columns, { ...row, c1: "0" }).inexact).toBe(false);
  });
  it("keeps the line breaks of a text with a carriage return as no editor changes them", () => {
    const text = [{ name: "s", dataType: "text", category: TypeCategory.TEXT }];
    const made = (engine: Engine) => rowInsert(engine, "t", text, { __i: 0, c0: "a\r\n\\b" }).sql;
    expect(made(Engine.POSTGRESQL)).toBe(`INSERT INTO t ("s") VALUES (E'a\\r\\n\\\\b');`);
    expect(made(Engine.MARIADB)).toBe("INSERT INTO t (`s`) VALUES ('a\\r\\n\\\\b');");
    expect(made(Engine.SQLITE)).toBe(`INSERT INTO t ("s") VALUES (CAST(x'610d0a5c62' AS TEXT));`);
  });
  it("says which time of a dump's or a backup's a server may read as another", () => {
    const time = "2024-03-04 05:06:07";
    const note = (engine: Engine, dataType: string, page: boolean) =>
      /Not exact: (.*) \*\//.exec(
        rowInsert(engine, "t", [{ name: "at", dataType, page, dumped: true }], { __i: 0, c0: time })
          .sql,
      )?.[1];
    const zone = "a TIMESTAMP is in the dump's time zone, mostly UTC";
    expect(note(Engine.MYSQL, "timestamp", true)).toBe(zone);
    expect(note(Engine.MYSQL, "datetime", true)).toBeUndefined();
    expect(note(Engine.MARIADB, "text", false)).toBe(zone);
    expect(note(Engine.SQLSERVER, "datetime", true)).toBeUndefined();
    expect(note(Engine.SQLSERVER, "text", false)).toBe(
      "the type is not known, and a datetime is read in the login's language",
    );
    expect(note(Engine.POSTGRESQL, "text", false)).toBeUndefined();
  });
});

/** The binary's TestOracleHeld holds a file's INSERTs to the same. */
describe("a value longer than any literal of Oracle's", () => {
  const TEXT = TypeCategory.TEXT;
  const BINARY = TypeCategory.BINARY;
  const cases: Record<string, [string, TypeCategory, string, string, string]> = {
    "a CLOB": ["CLOB", TEXT, "a".repeat(4001), "text1 CLOB", "text1"],
    "an NCLOB": ["NCLOB", TEXT, "日".repeat(1334), "text1 NCLOB", "text1"],
    "a LONG": ["LONG", TEXT, "a".repeat(32_767), "text1 VARCHAR2(32767)", "text1"],
    "a LONG past a variable": [
      "LONG",
      TEXT,
      "a".repeat(32_768),
      "",
      "NULL /* Not exact: no statement holds a LONG of more than 32,767 bytes */",
    ],
    JSON: [
      "JSON",
      TypeCategory.JSON,
      `"${"a".repeat(4000)}"`,
      "text1 CLOB",
      "JSON(text1 EXTENDED)",
    ],
    "a VECTOR": ["VECTOR(*, FLOAT64)", TEXT, `[${"1,".repeat(2000)}1]`, "text1 CLOB", "text1"],
    "a LONG RAW": ["LONG RAW", BINARY, `\\x${"ab".repeat(2001)}`, "bytes1 RAW(32767)", "bytes1"],
    "a LONG RAW past a variable": [
      "LONG RAW",
      BINARY,
      `\\x${"ab".repeat(32_768)}`,
      "",
      "NULL /* Not exact: no statement holds a LONG RAW of more than 32,767 bytes */",
    ],
  };
  it.each(Object.entries(cases))("%s", (_, [dataType, category, value, declared, into]) => {
    const columns = [{ name: "a", dataType, category }];
    const { sql } = rowInsert(Engine.ORACLE, "t", columns, { __i: 0, c0: value });
    expect(sql).toContain(`INSERT INTO t ("a") VALUES (${into});`);
    expect(sql.startsWith(`DECLARE\n  ${declared};\nBEGIN\n`)).toBe(declared !== "");
    expect(Math.max(...sql.split("\n").map((line) => line.length))).toBeLessThan(2500);
  });
});

it("says that no literal of Oracle's holds a long BLOB", () => {
  const column = { dataType: "BLOB", category: TypeCategory.BINARY };
  const of = (bytes: number) =>
    storedLiteral(Engine.ORACLE, column, { text: `\\x${"ab".repeat(bytes)}` }).inexact;
  expect([of(2000), of(2001)]).toEqual([
    undefined,
    "Oracle's SQL holds no literal of more than 2,000 bytes",
  ]);
});

describe("a value's class", () => {
  it("is kept with its row, and decides its literal", () => {
    const rows = new ResultRows(2);
    rows.append([
      create(RowSchema, { cells: [{ text: "1" }, { text: "42" }] }),
      create(RowSchema, { cells: [{ text: "2" }, { text: "42", class: CellClass.TEXT }] }),
    ]);
    const columns = [id, { name: "any" }];
    expect(resultInserts(Engine.SQLITE, "t", columns, [rows.at(0)!, rows.at(1)!])).toBe(
      `INSERT INTO t ("id", "any") VALUES (1, 42);\nINSERT INTO t ("id", "any") VALUES (2, '42');\n`,
    );
    expect(rows.at(0)).not.toHaveProperty("class1");
  });
  it("tells text that is not UTF-8 from the text of its bytes", () => {
    const column = { dataType: "varchar(10)", category: TypeCategory.TEXT, page: true };
    const text = "\\xff41";
    expect(storedLiteral(Engine.FIREBIRD, column, { text, class: CellClass.ENCODED }).sql).toBe(
      "x'ff41'",
    );
    expect(storedLiteral(Engine.FIREBIRD, column, { text })).toEqual({ sql: "'\\xff41'" });
  });
});
