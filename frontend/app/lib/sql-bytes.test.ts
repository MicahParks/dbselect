import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { rowInsert } from "~/grid/export";
import { sqlLiteral } from "./syntax";

const BYTES = { dataType: "blob", category: TypeCategory.BINARY };
const TEXT = { dataType: "text", category: TypeCategory.TEXT };

describe("a literal of bytes", () => {
  it("is each engine's own, by the column's type", () => {
    const cases: Partial<Record<Engine, { bytes: string; empty: string; text: string }>> = {
      [Engine.POSTGRESQL]: { bytes: "E'\\\\x00ff'", empty: "E'\\\\x'", text: "E'\\\\x00ff'" },
      [Engine.COCKROACHDB]: { bytes: "E'\\\\x00ff'", empty: "E'\\\\x'", text: "E'\\\\x00ff'" },
      [Engine.MYSQL]: { bytes: "x'00ff'", empty: "x''", text: "'\\\\x00ff'" },
      [Engine.MARIADB]: { bytes: "x'00ff'", empty: "x''", text: "'\\\\x00ff'" },
      [Engine.SQLSERVER]: { bytes: "0x00ff", empty: "0x", text: "N'\\x00ff'" },
      [Engine.ORACLE]: {
        bytes: "HEXTORAW('00ff')",
        empty: "EMPTY_BLOB()",
        text: "'\\x00ff'",
      },
      [Engine.CLICKHOUSE]: { bytes: "unhex('00ff')", empty: "unhex('')", text: "'\\\\x00ff'" },
      [Engine.FIREBIRD]: { bytes: "x'00ff'", empty: "x''", text: "'\\x00ff'" },
      // A column of any type holds bytes beside text.
      [Engine.SQLITE]: { bytes: "x'00ff'", empty: "x''", text: "x'00ff'" },
      [Engine.FILES]: { bytes: "x'00ff'", empty: "x''", text: "'\\x00ff'" },
      [Engine.ACCESS]: { bytes: "x'00ff'", empty: "x''", text: "'\\x00ff'" },
      [Engine.ACROSS]: { bytes: "x'00ff'", empty: "x''", text: "'\\x00ff'" },
      // It has no literal of bytes.
      [Engine.DYNAMODB]: { bytes: "'\\x00ff'", empty: "'\\x'", text: "'\\x00ff'" },
    };
    for (const [key, want] of Object.entries(cases)) {
      const engine: Engine = Number(key);
      expect(
        {
          bytes: sqlLiteral(engine, "\\x00ff", BYTES),
          empty: sqlLiteral(engine, "\\x", BYTES),
          text: sqlLiteral(engine, "\\x00ff", TEXT),
        },
        Engine[engine],
      ).toEqual(want);
      expect(sqlLiteral(engine, null, BYTES)).toBe("NULL");
      expect(sqlLiteral(engine, "not hex", BYTES), Engine[engine]).toMatch(/^N?'not hex'$/);
    }
  });
  it("casts to the type of Trino's sketches", () => {
    const of = (dataType: string) => ({ dataType, category: TypeCategory.BINARY });
    expect(sqlLiteral(Engine.TRINO, "\\x00ff", of("varbinary"))).toBe("X'00ff'");
    expect(sqlLiteral(Engine.TRINO, "\\x00ff", of("qdigest(bigint)"))).toBe(
      "CAST(X'00ff' AS qdigest(bigint))",
    );
  });
  it("goes by the value where SQLite's column says nothing", () => {
    for (const [value, want] of Object.entries({
      "\\x00ff": "x'00ff'",
      "\\x": "x''",
      "\\x0": "'\\x0'",
      "\\x00FF": "'\\x00FF'",
      "\\x00fg": "'\\x00fg'",
      "\\x00\n": "'\\x00\n'",
      "00ff": "'00ff'",
    })) {
      expect(sqlLiteral(Engine.SQLITE, value)).toBe(want);
    }
  });
  it("is ClickHouse's where its String shows what is no UTF-8", () => {
    for (const [dataType, value, want] of [
      ["String", "\\xff", "unhex('ff')"],
      ["String", "\\xeda080", "unhex('eda080')"],
      ["LowCardinality(Nullable(FixedString(16)))", "\\x20010db8ff", "unhex('20010db8ff')"],
      ["String", "\\xc3a9", "'\\\\xc3a9'"],
      ["String", "\\x", "'\\\\x'"],
      ["Enum8('\\\\xff' = 1)", "\\xff", "'\\\\xff'"],
    ] as const) {
      const column = { dataType, category: TypeCategory.TEXT };
      expect(sqlLiteral(Engine.CLICKHOUSE, value, column), `${dataType} ${value}`).toBe(want);
    }
  });
  it("is cut where Firebird's literal holds no more", () => {
    const piece = "ab".repeat(30_000);
    expect(sqlLiteral(Engine.FIREBIRD, `\\x${piece}`, BYTES)).toBe(`x'${piece}'`);
    expect(sqlLiteral(Engine.FIREBIRD, `\\x${piece}${piece}cd`, BYTES)).toBe(
      `CAST(x'${piece}' AS BLOB SUB_TYPE BINARY) || x'${piece}' || x'cd'`,
    );
  });
  it("is a variable of a block where Oracle's SQL holds none so long", () => {
    const line = "ab".repeat(1000);
    const columns = [
      { name: "id", dataType: "number", category: TypeCategory.NUMBER },
      { name: "photo", ...BYTES },
    ];
    const insert = (hex: string) =>
      rowInsert(Engine.ORACLE, "t", columns, { __i: 0, c0: "1", c1: `\\x${hex}` }).sql;
    expect(insert(line + line)).toBe(
      `INSERT INTO t ("id", "photo") VALUES (1, HEXTORAW('${line}' ||\n    '${line}'));`,
    );
    expect(insert(`${line}${line}cd`)).toBe(`DECLARE
  bytes1 BLOB;
BEGIN
  DBMS_LOB.CREATETEMPORARY(bytes1, TRUE);
  DBMS_LOB.WRITEAPPEND(bytes1, 1000, HEXTORAW('${line}'));
  DBMS_LOB.WRITEAPPEND(bytes1, 1000, HEXTORAW('${line}'));
  DBMS_LOB.WRITEAPPEND(bytes1, 1, HEXTORAW('cd'));
  INSERT INTO t ("id", "photo") VALUES (1, bytes1);
END;
/`);
  });
});
