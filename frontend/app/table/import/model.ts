import { detectDelimiter, parseCsv, type Field } from "./csv";
import { jsonText, parseJson, type JsonRecord } from "./json";
import type { CutValues, ParquetColumn } from "~/gen/dbselect/v1/dbselect_service_pb";
import { formatCount } from "~/lib/text";
import { addValue, noValues, type Values } from "./types";

type Format = "csv" | "json" | "parquet";

/** ParquetSource is a Parquet file, which the server reads where it is and the page never holds. */
export interface ParquetSource {
  path: string;
  /** version is the file as its columns were read: the import refuses one changed since. */
  version: string;
  columns: ParquetColumn[];
}

/** Layout is how a file's text is read into rows of a field per source column. */
export interface Layout {
  format: Format;
  /** encoding is the name a browser's TextDecoder knows it by. */
  encoding: string;
  delimiter: string;
  /** header says a CSV file's first row names its columns. */
  header: boolean;
}

/** Mapping gives each source column the table column its values go to, or null to leave them out. */
export type Mapping = { source: string; column: string | null }[];

/**
 * sniff tells a file's layout from its name and its start: Parquet's begins with its own mark, JSON with a bracket or
 * a brace, and anything else is CSV.
 */
export function sniff(
  name: string,
  { text: head, encoding }: { text: string; encoding: string },
): Layout {
  if (/\.parquet$/i.test(name) || /^PAR[1E]/.test(head)) {
    return { format: "parquet", encoding, delimiter: ",", header: true };
  }
  const first = head.replace(/^﻿/, "").trimStart()[0];
  if (first === "[" || first === "{") {
    return { format: "json", encoding, delimiter: ",", header: true };
  }
  return { format: "csv", encoding, delimiter: detectDelimiter(head), header: true };
}

function unique(names: string[]): string[] {
  const seen = new Map<string, number>();
  return names.map((name) => {
    const n = (seen.get(name) ?? 0) + 1;
    seen.set(name, n);
    return n === 1 ? name : `${name} (${n})`;
  });
}

function numbered(count: number): string[] {
  return Array.from({ length: count }, (_, i) => `Column ${i + 1}`);
}

/** tableName is a table's name taken from a file's: its words joined by underscores, without its extension. */
export function tableName(file: string): string {
  return file
    .replace(/\.(?:csv|tsv|txt|json|jsonl|ndjson|parquet)$/i, "")
    .replace(/[^\p{L}\p{N}_]+/gu, "_")
    .replace(/^_+|_+$/g, "");
}

/** headed names a CSV file's columns by its first row, or by their numbers where that names none. */
function headed(first: Field[], width: number): string[] {
  return unique(numbered(width).map((fallback, i) => first[i]?.trim() || fallback));
}

function fieldsOf(record: JsonRecord, sources: string[]): Field[] {
  // A field named as one every object inherits, such as constructor, is the record's only where it is its own.
  return sources.map((source) => jsonText(Object.hasOwn(record, source) ? record[source] : null));
}

/** Scan is all of a file, read to its end: its columns, what each holds, its first rows, and how many it has. */
export interface Scan {
  /** parquet is a Parquet file as the server read it, whose values it holds. */
  parquet?: ParquetSource;
  sources: string[];
  rows: Field[][];
  values: Values[];
  count: number;
}

/**
 * scan reads a whole file and keeps its first rows, as many as keep says. It finds what the file's start can miss:
 * a column that only a later row has, and a value that a type taken from the first rows would refuse or round.
 */
export async function scan(
  text: AsyncIterable<string>,
  layout: Layout,
  keep: number,
): Promise<Scan> {
  const values: Values[] = [];
  let count = 0;
  if (layout.format === "json") {
    const places = new Map<string, number>();
    const first: JsonRecord[] = [];
    for await (const found of parseJson(text)) {
      for (const record of found) {
        for (const [key, value] of Object.entries(record)) {
          let at = places.get(key);
          if (at === undefined) {
            at = places.size;
            places.set(key, at);
            values.push(noValues());
          }
          addValue(values[at]!, jsonText(value), { value });
        }
      }
      count += found.length;
      first.push(...found.slice(0, Math.max(0, keep - first.length)));
    }
    const sources = [...places.keys()];
    return { sources, values, count, rows: first.map((record) => fieldsOf(record, sources)) };
  }
  let header: Field[] | undefined;
  const first: Field[][] = [];
  for await (const rows of parseCsv(text, layout.delimiter, layout.header)) {
    for (const row of rows) {
      while (values.length < row.length) {
        values.push(noValues());
      }
      if (layout.header && header === undefined) {
        header = row;
        continue;
      }
      row.forEach((field, i) => addValue(values[i]!, field));
      count++;
      if (first.length < keep) {
        first.push(row);
      }
    }
  }
  const width = values.length;
  return {
    sources: layout.header ? headed(header ?? [], width) : numbered(width),
    values,
    count,
    rows: first,
  };
}

/** records reads a whole file as rows of a field per source column. */
export async function* records(
  text: AsyncIterable<string>,
  layout: Layout,
  sources: string[],
): AsyncGenerator<Field[][]> {
  if (layout.format === "json") {
    for await (const found of parseJson(text)) {
      yield found.map((record) => fieldsOf(record, sources));
    }
    return;
  }
  let header = layout.header;
  for await (const rows of parseCsv(text, layout.delimiter, layout.header)) {
    const data = header ? rows.slice(1) : rows;
    header = false;
    if (data.length > 0) {
      yield data;
    }
  }
}

/**
 * autoMap gives each source column the table column of its name, whatever its case. A CSV file without a header
 * names nothing, so its columns are taken in the table's order. A table column is given to one source.
 */
export function autoMap(sources: string[], columns: string[], layout: Layout): Mapping {
  const free = new Set(columns);
  const take = (column: string | undefined) => {
    if (column === undefined || !free.delete(column)) {
      return null;
    }
    return column;
  };
  if (layout.format === "csv" && !layout.header) {
    return sources.map((source, i) => ({ source, column: take(columns[i]) }));
  }
  const exact = sources.map((source) => take(columns.find((column) => column === source)));
  return sources.map((source, i) => ({
    source,
    column:
      exact[i] ??
      take(columns.find((c) => free.has(c) && c.toLowerCase() === source.toLowerCase())),
  }));
}

/** mappedColumns is the table columns an import fills, in the mapping's order. */
export function mappedColumns(mapping: Mapping): string[] {
  return mapping.flatMap((m) => (m.column === null ? [] : [m.column]));
}

/** mappingProblem says why a mapping cannot be imported, or nothing. */
export function mappingProblem(mapping: Mapping): string {
  const columns = mappedColumns(mapping);
  if (columns.length === 0) {
    return "Give at least one of the file's columns a column of the table.";
  }
  const twice = columns.find((column, i) => columns.indexOf(column) !== i);
  return twice === undefined ? "" : `Two of the file's columns go to ${twice}.`;
}

export interface CellValue {
  text: string;
  isNull: boolean;
}

/**
 * toCells is a row's values for the mapped columns, in the mapping's order. A field the file gave no value is
 * NULL when emptyIsNull is set and an empty string when it is not; JSON's null and Parquet's are always NULL.
 */
export function toCells(
  row: Field[],
  mapping: Mapping,
  layout: Layout,
  emptyIsNull: boolean,
): CellValue[] {
  const keepNull = emptyIsNull || layout.format !== "csv";
  const cells: CellValue[] = [];
  mapping.forEach((m, i) => {
    if (m.column !== null) {
      const value = row[i] ?? null;
      cells.push({ text: value ?? "", isNull: value === null && keepNull });
    }
  });
  return cells;
}

/** cutText tells one column whose values lost digits, a time of day, or a time zone as they were stored. */
export function cutText({ column, dataType, count, firstRow }: CutValues): string {
  const values = count === 1n ? "1 value" : `${formatCount(count)} values`;
  return `${column}, ${dataType}: ${values}, ${count === 1n ? "in" : "the first in"} row ${formatCount(firstRow)}`;
}
