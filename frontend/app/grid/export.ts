import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type { ResultColumn } from "~/gen/dbselect/v1/result_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { oracleInsert, type TypedColumn } from "~/lib/sql-bytes";
import { quoteIdent, sqlLiteral } from "~/lib/syntax";
import { cellAbsent, cellText, cellValue, field, type GridRow } from "./cells";

type Column = Pick<ResultColumn, "name"> & TypedColumn;

export function csvField(value: string | null): string {
  if (value === null) {
    return "";
  }
  return /[",\r\n]/.test(value) ? `"${value.replaceAll('"', '""')}"` : value;
}

/** heldBy are the columns a row holds, each by its place: a database of a run on many may lack one. */
function heldBy(columns: Column[], row: GridRow): { column: Column; at: number }[] {
  return columns.flatMap((column, at) => (cellAbsent(row, at) ? [] : [{ column, at }]));
}

/** heldJSON is rows as JSON, each without the columns it lacks. */
export function heldJSON(columns: Column[], rows: GridRow[]): string {
  const objects = rows.map((row) =>
    Object.fromEntries(
      heldBy(columns, row).map(({ column, at }) => [column.name, cellText(row, at)]),
    ),
  );
  return JSON.stringify(objects, null, 2);
}

/** heldInserts is an INSERT a row, each without the columns it lacks. */
export function heldInserts(
  engine: Engine,
  table: string,
  columns: Column[],
  rows: GridRow[],
): string {
  return rows
    .map((row) => {
      const held = heldBy(columns, row);
      const own: GridRow = { __i: row.__i };
      held.forEach(({ at }, i) => (own[field(i)] = cellText(row, at)));
      return (
        rowInsert(
          engine,
          table,
          held.map((h) => h.column),
          own,
        ) + "\n"
      );
    })
    .join("");
}

function rowObject(columns: Column[], row: GridRow): Record<string, string | null> {
  return Object.fromEntries(columns.map((c, i) => [c.name, cellText(row, i)]));
}

export function rowJSON(columns: Column[], row: GridRow): string {
  return JSON.stringify(rowObject(columns, row), null, 2);
}

type DocumentColumn = Pick<ResultColumn, "name" | "category" | "dataType">;

/**
 * documentValue is a cell as relaxed Extended JSON, by its field's type, so a document reads back as it was: a
 * number as itself, an ObjectId, a date, a decimal, and a UUID wrapped, an object or an array as its own JSON.
 */
function documentValue(column: DocumentColumn, text: string | null): string {
  if (text === null) {
    return "null";
  }
  switch (column.dataType.split(" | ")[0]) {
    case "int":
    case "long":
    case "double":
      return /^-?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$/.test(text) ? text : JSON.stringify(text);
    case "bool":
      return text === "true" || text === "false" ? text : JSON.stringify(text);
    case "decimal":
      return `{"$numberDecimal": ${JSON.stringify(text)}}`;
    case "objectId":
      return `{"$oid": ${JSON.stringify(text)}}`;
    case "date":
      return `{"$date": ${JSON.stringify(text)}}`;
    case "uuid":
      return `{"$uuid": ${JSON.stringify(text)}}`;
  }
  return column.category === TypeCategory.JSON || column.category === TypeCategory.OTHER
    ? text
    : JSON.stringify(text);
}

/** rowDocument is a document's row as relaxed Extended JSON, without the fields it lacks. */
export function rowDocument(columns: DocumentColumn[], row: GridRow): string {
  const fields = columns.flatMap((c, i) => {
    const value = cellValue(row, i);
    return value === undefined ? [] : [`${JSON.stringify(c.name)}: ${documentValue(c, value)}`];
  });
  return `{${fields.join(", ")}}`;
}

/** resultDocuments are documents' rows as a relaxed Extended JSON array, which mongoimport --jsonArray reads. */
export function resultDocuments(columns: DocumentColumn[], rows: GridRow[]): string {
  return `[\n${rows.map((r) => "  " + rowDocument(columns, r)).join(",\n")}\n]\n`;
}

export function rowCSV(columns: Column[], row: GridRow): string {
  return columns.map((_, i) => csvField(cellText(row, i))).join(",");
}

/** rowInsert is a row as an INSERT into table, a name the engine's SQL takes as it is. */
export function rowInsert(engine: Engine, table: string, columns: Column[], row: GridRow): string {
  const names = columns.map((c) => quoteIdent(engine, c.name)).join(", ");
  const insert = (literals: (string | undefined)[]) => {
    const values = columns.map((c, i) => literals[i] ?? sqlLiteral(engine, cellText(row, i), c));
    return `INSERT INTO ${table} (${names}) VALUES (${values.join(", ")});`;
  };
  if (engine !== Engine.ORACLE) {
    return insert([]);
  }
  return oracleInsert(
    columns,
    columns.map((_, i) => cellText(row, i)),
    insert,
  );
}

export function resultInserts(
  engine: Engine,
  table: string,
  columns: Column[],
  rows: GridRow[],
): string {
  return rows.map((r) => rowInsert(engine, table, columns, r) + "\n").join("");
}

export function resultJSON(columns: Column[], rows: GridRow[]): string {
  return JSON.stringify(
    rows.map((r) => rowObject(columns, r)),
    null,
    2,
  );
}

export function resultCSV(columns: Column[], rows: GridRow[]): string {
  const lines = [columns.map((c) => csvField(c.name)).join(",")];
  for (const row of rows) {
    lines.push(rowCSV(columns, row));
  }
  return lines.join("\r\n") + "\r\n";
}

/** resultTSV is the rows as a spreadsheet takes a paste: a tab between cells, a tab or a line break in one a space. */
export function resultTSV(columns: Column[], rows: GridRow[]): string {
  const cell = (value: string | null) => (value ?? "").replace(/[\t\n\r]+/g, " ");
  const lines = [columns.map((c) => cell(c.name)).join("\t")];
  for (const row of rows) {
    lines.push(columns.map((_, i) => cell(cellText(row, i))).join("\t"));
  }
  return lines.join("\n");
}

/** markdownCell keeps a value one cell of a GitHub table: a pipe escaped, a line break as <br>. */
function markdownCell(value: string | null): string {
  if (value === null) {
    return "NULL";
  }
  return value
    .replaceAll("\\", "\\\\")
    .replaceAll("|", "\\|")
    .replace(/\r\n|\r|\n/g, "<br>");
}

export function resultMarkdown(columns: Column[], rows: GridRow[]): string {
  const line = (cells: string[]) => `| ${cells.join(" | ")} |\n`;
  return (
    line(columns.map((c) => markdownCell(c.name))) +
    line(columns.map(() => "---")) +
    rows
      .map((r) =>
        line(columns.map((_, i) => (cellAbsent(r, i) ? "" : markdownCell(cellText(r, i))))),
      )
      .join("")
  );
}
