import { create } from "@bufbuild/protobuf";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { RowSchema, TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { toGridRows } from "./cells";
import { resultCSV, resultDocuments, resultInserts, resultJSON } from "./export";

/**
 * The binary writes a whole result to a file in these formats too. This file holds each case's rows and the bytes
 * of every format, which this test holds the page's functions to and a Go test the binary's writers.
 * UPDATE_PARITY=1 rewrites the bytes from the page's functions.
 */
const file = join(import.meta.dirname, "../../../internal/resultfile/testdata/parity.json");

type Cell = string | null | { absent: true };

interface Case {
  name: string;
  table: string;
  columns: { name: string; dataType: string; category: keyof typeof TypeCategory }[];
  rows: Cell[][];
  csv: string;
  json: string;
  documents: string;
  sql: Record<string, string>;
}

const sqlEngines = [
  "POSTGRESQL",
  "MYSQL",
  "MARIADB",
  "SQLITE",
  "SQLSERVER",
  "ORACLE",
  "CLICKHOUSE",
  "TRINO",
  "FIREBIRD",
  "COCKROACHDB",
  "FILES",
  "ACCESS",
  "ACROSS",
  "DYNAMODB",
] as const;

function written(c: Case): Pick<Case, "csv" | "json" | "documents" | "sql"> {
  const columns = c.columns.map((column) => ({
    ...column,
    category: TypeCategory[column.category],
  }));
  const rows = toGridRows(
    c.rows.map((cells) =>
      create(RowSchema, {
        cells: cells.map((cell) =>
          cell === null ? { isNull: true } : typeof cell === "string" ? { text: cell } : cell,
        ),
      }),
    ),
  );
  return {
    csv: resultCSV(columns, rows),
    json: resultJSON(columns, rows),
    documents: resultDocuments(columns, rows),
    sql: Object.fromEntries(
      sqlEngines.map((engine) => [engine, resultInserts(Engine[engine], c.table, columns, rows)]),
    ),
  };
}

function read(): Case[] {
  return (JSON.parse(readFileSync(file, "utf8")) as { cases: Case[] }).cases;
}

describe("the files the binary writes too", () => {
  if (process.env.UPDATE_PARITY) {
    const cases = read().map((c) => ({ ...c, ...written(c) }));
    writeFileSync(file, JSON.stringify({ cases }, null, 2) + "\n");
  }
  it.each(read())("$name", (c) => {
    const { csv, json, documents, sql } = c;
    expect(written(c)).toEqual({ csv, json, documents, sql });
  });
});
