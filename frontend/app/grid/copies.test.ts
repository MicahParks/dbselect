import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { CellClass, TypeCategory } from "~/gen/dbselect/v1/result_pb";
import type { StoredColumn } from "~/lib/sql-literal";
import { setCell, type GridRow } from "./cells";
import { rowInsert } from "./export";

/**
 * Each engine's file holds rows as its servers show them, and the INSERT that the page copies each as, which the
 * engine's integration test runs on the server: it stores the same values. UPDATE_PARITY=1 rewrites the INSERTs from the
 * page's.
 */
const files = import.meta.glob("../../../internal/engine/*/testdata/inserts.json", {});

interface Copy {
  engine: keyof typeof Engine;
  page?: boolean;
  columns: (Omit<StoredColumn, "category"> & { category: keyof typeof TypeCategory })[];
  cells: ({ text: string; class?: keyof typeof CellClass; inexact?: string } | null)[];
  insert: string;
}

function insertOf({ engine, page, columns, cells }: Copy): string {
  const row: GridRow = { __i: 0 };
  cells.forEach((cell, i) =>
    setCell(row, i, cell && cell.text, CellClass[cell?.class ?? "UNSPECIFIED"], cell?.inexact),
  );
  const of = columns.map((c) => ({ ...c, category: TypeCategory[c.category], page }));
  return rowInsert(Engine[engine], "copied_to", of, row).sql + "\n";
}

describe.each(Object.keys(files))("%s", (name) => {
  const file = join(import.meta.dirname, name);
  const read = () => JSON.parse(readFileSync(file, "utf8")) as Copy[];
  if (process.env.UPDATE_PARITY) {
    const copies = read().map((c) => ({ ...c, insert: insertOf(c) }));
    writeFileSync(file, JSON.stringify(copies, null, 2) + "\n");
  }
  it.each(read())("$engine $columns.1.dataType $cells.1.text", (c) => {
    expect(insertOf(c)).toBe(c.insert);
  });
});
