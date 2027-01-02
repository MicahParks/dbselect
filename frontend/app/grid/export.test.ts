import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { documentEqual, qualify, quoteIdent, sqlLiteral } from "~/lib/syntax";
import {
  csvField,
  resultCSV,
  resultDocuments,
  resultInserts,
  resultMarkdown,
  resultTSV,
  rowInsert,
  rowJSON,
} from "./export";
import type { GridRow } from "./cells";

const columns = [{ name: "id" }, { name: "Note Text" }];
const row = { __i: 0, c0: "1", c1: null };
const row2 = { __i: 1, c0: "2", c1: 'say "hi", it\'s fine' };

describe("export", () => {
  it("quotes names and values as each engine's SQL does", () => {
    const cases = {
      PostgreSQL: { engine: Engine.POSTGRESQL, name: '"a""b"', value: "E'it''s \\\\n'" },
      SQLite: { engine: Engine.SQLITE, name: '"a""b"', value: "'it''s \\n'" },
      MySQL: { engine: Engine.MYSQL, name: '`a"b`', value: "'it''s \\\\n'" },
      MariaDB: { engine: Engine.MARIADB, name: '`a"b`', value: "'it''s \\\\n'" },
      "SQL Server": { engine: Engine.SQLSERVER, name: '[a"b]', value: "N'it''s \\n'" },
      ClickHouse: { engine: Engine.CLICKHOUSE, name: '`a"b`', value: "'it''s \\\\n'" },
      Trino: { engine: Engine.TRINO, name: '"a""b"', value: "'it''s \\n'" },
    };
    for (const [engine, want] of Object.entries(cases)) {
      expect(quoteIdent(want.engine, 'a"b'), engine).toBe(want.name);
      expect(sqlLiteral(want.engine, "it's \\n"), engine).toBe(want.value);
      expect(sqlLiteral(want.engine, null), engine).toBe("NULL");
    }
    expect(quoteIdent(Engine.MYSQL, "a`b")).toBe("`a``b`");
    expect(quoteIdent(Engine.SQLSERVER, "a]b")).toBe("[a]]b]");
    expect(quoteIdent(Engine.CLICKHOUSE, "a`b\\c")).toBe("`a\\`b\\\\c`");
    expect(quoteIdent(Engine.OPENSEARCH, "a`b")).toBe("`a``b`");
  });
  it("names a table without a schema that the engine's SQL takes none of", () => {
    expect(qualify(Engine.POSTGRESQL, "shop", "t")).toBe('"shop"."t"');
    expect(qualify(Engine.ELASTICSEARCH, "docker-cluster", "t")).toBe('"t"');
    expect(qualify(Engine.OPENSEARCH, "docker-cluster", "t")).toBe("`t`");
  });
  it("renders an INSERT a row, with NULLs", () => {
    expect(rowInsert(Engine.POSTGRESQL, '"shop"."t"', columns, row).sql).toBe(
      'INSERT INTO "shop"."t" ("id", "Note Text") VALUES (\'1\', NULL);',
    );
    expect(resultInserts(Engine.MYSQL, "t", columns, [row, row2])).toBe(
      "INSERT INTO t (`id`, `Note Text`) VALUES ('1', NULL);\n" +
        "INSERT INTO t (`id`, `Note Text`) VALUES ('2', 'say \"hi\", it''s fine');\n",
    );
  });
  it("renders JSON with null for NULL", () => {
    expect(JSON.parse(rowJSON(columns, row))).toEqual({ id: "1", "Note Text": null });
  });
  it("renders RFC 4180 CSV", () => {
    expect(csvField("plain")).toBe("plain");
    expect(resultCSV(columns, [row, row2])).toBe(
      'id,Note Text\r\n1,\r\n2,"say ""hi"", it\'s fine"\r\n',
    );
  });
  it("renders TSV as a spreadsheet takes a paste, a cell kept to one line and NULL empty", () => {
    const odd = { __i: 2, c0: "a\tb", c1: "two\r\nlines" };
    expect(resultTSV(columns, [row, odd])).toBe("id\tNote Text\n1\t\na b\ttwo lines");
  });
  it("renders a Markdown table, a cell kept to one line", () => {
    const odd = { __i: 2, c0: "a|b\\c", c1: "two\r\nlines" };
    expect(resultMarkdown(columns, [row, odd])).toBe(
      "| id | Note Text |\n| --- | --- |\n| 1 | NULL |\n| a\\|b\\\\c | two<br>lines |\n",
    );
  });
});

describe("resultDocuments", () => {
  const columns = [
    { name: "_id", category: TypeCategory.OTHER, dataType: "objectId" },
    { name: "n", category: TypeCategory.NUMBER, dataType: "int | double" },
    { name: "at", category: TypeCategory.DATETIME, dataType: "date" },
    { name: "tags", category: TypeCategory.JSON, dataType: "array" },
    { name: "note", category: TypeCategory.TEXT, dataType: "string" },
  ];

  it("writes each document's fields by type, without the ones it lacks", () => {
    const rows: GridRow[] = [
      {
        __i: 0,
        c0: "65a1b2c3d4e5f60718293a01",
        c1: "2.5",
        c2: "2026-11-26T00:00:00.000Z",
        c3: '["x"]',
        c4: 'a "b"',
      },
      { __i: 1, c0: "65a1b2c3d4e5f60718293a02", c1: null },
    ];
    expect(resultDocuments(columns, rows)).toBe(
      "[\n" +
        '  {"_id": {"$oid": "65a1b2c3d4e5f60718293a01"}, "n": 2.5, "at": {"$date": "2026-11-26T00:00:00.000Z"}, "tags": ["x"], "note": "a \\"b\\""},\n' +
        '  {"_id": {"$oid": "65a1b2c3d4e5f60718293a02"}, "n": null}\n' +
        "]\n",
    );
    expect(JSON.parse(resultDocuments(columns, rows))).toHaveLength(2);
  });
});

describe("documentEqual", () => {
  it("writes a value as the MongoDB console reads it, by its field's kinds", () => {
    expect(documentEqual("int | string", "42")).toBe('{$in: [42, "42"]}');
    expect(documentEqual("int | double", "42")).toBe("42");
    expect(documentEqual("int", "4x")).toBe('"4x"');
    expect(documentEqual("objectId", "65a1b2c3d4e5f60718293a01")).toBe(
      'ObjectId("65a1b2c3d4e5f60718293a01")',
    );
    expect(documentEqual("date", "2026-11-26T00:00:00.000Z")).toBe(
      'ISODate("2026-11-26T00:00:00.000Z")',
    );
    expect(documentEqual("object", '{"a": 1}')).toBe('{"a": 1}');
    expect(documentEqual("string", 'a "b"')).toBe('"a \\"b\\""');
    expect(documentEqual("string", null)).toBe("null");
  });
});
