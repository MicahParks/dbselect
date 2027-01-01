import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

import { coloredPieces, piecesOf } from "./reading";

interface Case {
  name: string;
  dialect: string;
  sql: string;
  code: string;
}

// The server's own cases (internal/engine/sqlsplit/opaque_test.go).
const cases = JSON.parse(
  readFileSync(new URL("../../../internal/engine/testdata/opaque.json", import.meta.url), "utf8"),
) as Case[];

describe("piecesOf", () => {
  it.each(cases)("$name ($dialect)", ({ dialect, sql, code }) => {
    const pieces = piecesOf(sql, dialect);
    expect(pieces.map((p) => (p.kind === "code" ? sql.slice(p.from, p.to) : "·")).join("")).toEqual(
      code,
    );
    expect(pieces.map((p) => sql.slice(p.from, p.to)).join("")).toEqual(sql);
  });
});

/** classOf is the color of the run that holds a word. */
function classOf(sql: string, dialect: string, word: string): string | undefined {
  const runs = coloredPieces(sql, dialect);
  expect(runs.map((r) => r.text).join("")).toBe(sql);
  return runs.find((r) => r.text.includes(word))?.className;
}

describe("coloredPieces", () => {
  it.each([
    ["a comment within a comment", "MySQL", "/* /* why */ DELETE FROM zz; -- */"],
    ["a comment within a comment", "SQLite", "/* /* why */ DELETE FROM zz; -- */"],
    ["a comment within a comment", "PLSQL", "/* /* why */ DELETE FROM zz; -- */"],
    ["a comment of MySQL's own", "MySQL", "/*! DELETE FROM zz */"],
    ["one with a version", "MariaSQL", "SELECT 1; /*!50000 DELETE FROM zz */"],
    ["one of MariaDB's own", "MariaSQL", "/*M!100000 DELETE FROM zz */"],
    ["a string that a version hides", "MySQL", "/*!99999 ' */ DELETE FROM zz -- '"],
    ["dashes with no space", "MySQL", "SELECT 1--1 AS a; DELETE FROM zz"],
    ["a carriage return alone", "PostgreSQL", "-- why\rDELETE FROM zz"],
    ["a backslash before a quote", "PostgreSQL", "SELECT '\\'; DELETE FROM zz; -- '"],
    ["an E that is a name", "MSSQL", "SELECT E'\\'; DELETE FROM zz; -- '"],
    ["a hash that opens nothing", "PostgreSQL", "SELECT 1 # 2; DELETE FROM zz"],
  ])("never draws what runs as a comment or a string: %s (%s)", (_, dialect, sql) => {
    expect(["tok-keyword", ""]).toContain(classOf(sql, dialect, "DELETE"));
  });

  it("colors code, strings, names, and comments", () => {
    const sql = "SELECT 'a', \"b\", 1 FROM c -- d\nWHERE e = 2 /* f */";
    expect(classOf(sql, "PostgreSQL", "SELECT")).toBe("tok-keyword");
    expect(classOf(sql, "PostgreSQL", "'a'")).toBe("tok-string");
    expect(classOf(sql, "PostgreSQL", '"b"')).toBe("tok-string");
    expect(classOf(sql, "PostgreSQL", "1")).toBe("tok-number");
    expect(classOf(sql, "PostgreSQL", "-- d")).toBe("tok-comment");
    expect(classOf(sql, "PostgreSQL", "WHERE")).toBe("tok-keyword");
    expect(classOf(sql, "PostgreSQL", "/* f */")).toBe("tok-comment");
  });

  it("colors what stands before a comment the version decides", () => {
    expect(classOf("CREATE TABLE a (b int) /*!50100 PARTITION */", "MySQL", "CREATE")).toBe(
      "tok-keyword",
    );
  });
});
