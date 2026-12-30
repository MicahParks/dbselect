import { CsvParser, detectDelimiter, parseCsv, type Field } from "./csv";
import { JsonParser, jsonText, parseJson, type JsonRecord } from "./json";
import { addValue, noValues, type Values } from "./types";

type Format = "csv" | "json";

/** Layout is how a file's text is read into rows of a field per source column. */
export interface Layout {
  format: Format;
  delimiter: string;
  /** header says a CSV file's first row names its columns. */
  header: boolean;
}

/** Sample is the start of a file: its columns as the file names them, and its first rows. */
export interface Sample {
  sources: string[];
  rows: Field[][];
}

/** Mapping gives each source column the table column its values go to, or null to leave them out. */
export type Mapping = { source: string; column: string | null }[];

/** sniff tells a file's layout from its start: JSON begins with a bracket or a brace, anything else is CSV. */
export function sniff(head: string): Layout {
  const first = head.replace(/^﻿/, "").trimStart()[0];
  if (first === "[" || first === "{") {
    return { format: "json", delimiter: ",", header: true };
  }
  return { format: "csv", delimiter: detectDelimiter(head), header: true };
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
    .replace(/\.(?:csv|tsv|txt|json|jsonl|ndjson)$/i, "")
    .replace(/[^\p{L}\p{N}_]+/gu, "_")
    .replace(/^_+|_+$/g, "");
}

/** headed names a CSV file's columns by its first row, or by their numbers where that names none. */
function headed(first: Field[], width: number): string[] {
  return unique(numbered(width).map((fallback, i) => first[i]?.trim() || fallback));
}

function fieldsOf(record: JsonRecord, sources: string[]): Field[] {
  return sources.map((source) => jsonText(record[source]));
}

/**
 * sample reads the start of a file. whole says the text is all of the file, so a last row that no line ending
 * closes counts; otherwise only what is complete does.
 */
export function sample(head: string, layout: Layout, whole: boolean): Sample {
  if (layout.format === "json") {
    const parser = new JsonParser();
    const records = parser.push(head);
    if (whole) {
      parser.end();
    }
    const sources = [...new Set(records.flatMap((record) => Object.keys(record)))];
    return { sources, rows: records.map((record) => fieldsOf(record, sources)) };
  }
  const parser = new CsvParser(layout.delimiter);
  const rows = [...parser.push(head), ...(whole ? parser.end() : [])];
  const width = rows.reduce((most, row) => Math.max(most, row.length), 0);
  if (!layout.header) {
    return { sources: numbered(width), rows };
  }
  const [first = [], ...rest] = rows;
  return { sources: headed(first, width), rows: rest };
}

/** Scan is all of a file, read to its end: its columns, what each holds, its first rows, and how many it has. */
export interface Scan extends Sample {
  values: Values[];
  count: number;
}

/**
 * scan reads a whole file and keeps its first rows, as many as keep says. It finds what a sample can miss: a
 * column that only a later row has, and a value that a type taken from the first rows would refuse or round.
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
  for await (const rows of parseCsv(text, layout.delimiter)) {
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

/** records reads a whole file as rows of a field per source column of its sample. */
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
  for await (const rows of parseCsv(text, layout.delimiter)) {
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
 * NULL when emptyIsNull is set and an empty string when it is not; JSON's null is always NULL.
 */
export function toCells(
  row: Field[],
  mapping: Mapping,
  layout: Layout,
  emptyIsNull: boolean,
): CellValue[] {
  const keepNull = emptyIsNull || layout.format === "json";
  const cells: CellValue[] = [];
  mapping.forEach((m, i) => {
    if (m.column !== null) {
      const value = row[i] ?? null;
      cells.push({ text: value ?? "", isNull: value === null && keepNull });
    }
  });
  return cells;
}
