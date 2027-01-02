import { create } from "@bufbuild/protobuf";

import {
  type ColumnDetails,
  ColumnDetailsSchema,
  type RelationDetails,
} from "~/gen/dbselect/v1/catalog_pb";
import type { ResultColumn, ResultSet } from "~/gen/dbselect/v1/result_pb";
import { toGridRows, type GridRow } from "~/grid/cells";
import { keyId } from "./pending";

/**
 * placesIn is where each column a page of rows holds is among a table's columns: by name, since the table may have
 * changed after its columns were read. Where a name is twice, as a file's may be, the nth is the nth. One the table
 * is not known to have is undefined.
 */
export function placesIn(
  sent: readonly string[],
  columns: readonly string[],
): (number | undefined)[] {
  const places = new Map<string, number[]>();
  columns.forEach((name, i) => places.set(name, [...(places.get(name) ?? []), i]));
  return sent.map((name) => places.get(name)?.shift());
}

/** sameNames reports whether two lists of columns are the same names in the same order. */
export function sameNames(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((name, i) => name === b[i]);
}

/** fieldsPast are the fields a page of documents holds that a collection is not known to have: a sample told its own. */
export function fieldsPast(
  sent: readonly ResultColumn[],
  columns: readonly string[],
): ColumnDetails[] {
  return sent
    .filter((c) => !columns.includes(c.name))
    .map(({ name, dataType, category }) =>
      create(ColumnDetailsSchema, { name, dataType, category, nullable: true }),
    );
}

/** withFields is a collection with the fields its pages held besides the sample's, which keep their places. */
export function withFields(relation: RelationDetails, fields: ColumnDetails[]): RelationDetails {
  const known = new Set(relation.columns.map((c) => c.name));
  const more = fields.filter((f) => !known.has(f.name));
  return more.length === 0 ? relation : { ...relation, columns: [...relation.columns, ...more] };
}

/**
 * keyIndexes is where each column of the row key is in a row as GetRows sends it: a column's own place, or for one
 * that is not a column (SQLite's row id), after the columns, in key order.
 */
export function keyIndexes(columns: readonly string[], rowKey: readonly string[]): number[] {
  let extra = columns.length;
  return rowKey.map((name) => {
    const i = columns.indexOf(name);
    return i >= 0 ? i : extra++;
  });
}

/**
 * tableRows are a page of a table's rows, each cell under the column of its name. A row holds its key from here on,
 * as `__key`, so that whatever holds the row finds it again wherever it is drawn; and `__id`, which names it to the
 * grid: its key, or for a row read without one its place in this read alone.
 */
export function tableRows(
  result: ResultSet | undefined,
  offset: number,
  columns: readonly string[],
  rowKey: readonly string[],
  read: number,
): GridRow[] {
  const sent = (result?.columns ?? []).map((c) => c.name);
  const places = sameNames(sent, columns) ? undefined : placesIn(sent, columns);
  const keyAt = keyIndexes(sent, rowKey);
  const rows = result?.rows ?? [];
  const used = new Set<string>();
  return toGridRows(rows, offset, sent.length, places).map((row, i) => {
    const cells = keyAt.map((at) => rows[i]!.cells[at]);
    if (rowKey.length > 0 && cells.every((c) => c !== undefined)) {
      row.__key = keyId({
        columns: rowKey,
        cells: cells.map((c) => ({ text: c.isNull ? "" : c.text, isNull: c.isNull })),
      });
    }
    const id = String(row.__key ?? "");
    row.__id = id === "" || used.has(id) ? `read ${read} ${row.__i}` : id;
    used.add(id);
    return row;
  });
}
