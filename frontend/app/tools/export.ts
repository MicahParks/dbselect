import type { MessageInitShape } from "@bufbuild/protobuf";

import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import {
  ExportFormat,
  type ExportQueryRequestSchema,
  type ExportQueryResponse,
  type GetRowsRequestSchema,
  type ParquetLosses,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import type { Extension } from "~/lib/desktop";
import { engineText, takesInserts } from "~/lib/engine";
import { utf16Index } from "~/lib/text";
import { requested, type Parameters } from "~/workspace/parameters";
import { reducer, type Lifecycle } from "./lifecycle";
import { fileName } from "./model";

/** Statement is what an export runs again for its file. */
export interface Statement {
  sql: string;
  /** cursor picks the statement at this code point offset of sql, where sql holds more than one. */
  cursor?: number;
  /** text is the statement alone, where the page knows it, for the dialog to show. */
  text?: string;
  /** rows are a data file's rows as its grid shows them, in place of sql. */
  rows?: MessageInitShape<typeof GetRowsRequestSchema> & { name: string };
  /** parameters are the values for its :name parameters; asWritten sends the text as it stands. */
  parameters?: Parameters;
  asWritten?: boolean;
  /** names are those of the parameters it is sent, where the page knows them, for the dialog to show. */
  names?: string[];
}

/** ranStatement is a statement of a run as an export runs it again: the run's SQL, picked by where it starts. */
export function ranStatement(
  sql: string,
  statement: { offset: number; length: number },
): Statement {
  const from = utf16Index(sql, statement.offset);
  const to = utf16Index(sql, statement.offset + statement.length);
  return { sql, cursor: statement.offset, text: sql.slice(from, to) };
}

/** narrowed reports rows that are not all of their file's. */
export function narrowed({ rows }: Statement): boolean {
  return (rows?.filters?.length ?? 0) > 0 || (rows?.where ?? "") !== "";
}

/** shownText is the statement to show: itself where it is known, or SQL that is all of what runs. */
export function shownText(statement: Statement): string | undefined {
  return statement.text ?? (statement.cursor === undefined ? statement.sql : undefined);
}

/** FileFormat is a format an export writes, shaped as a dump's format is for the same field. */
export interface FileFormat {
  id: string;
  label: string;
  extension: Extension;
  format: ExportFormat;
}

/**
 * formatsOf are the formats an engine's rows are written in: the files its result grid downloads, but for Excel,
 * whose workbook is made whole on the page. INSERT statements are for an engine whose SQL takes them.
 */
export function formatsOf(engine: Engine): FileFormat[] {
  const formats: FileFormat[] = [
    { id: "csv", label: "CSV", extension: ".csv", format: ExportFormat.CSV },
    {
      id: "json",
      label: engineText(engine).extendedJSON ? "Extended JSON" : "JSON",
      extension: ".json",
      format: ExportFormat.JSON,
    },
    { id: "parquet", label: "Parquet", extension: ".parquet", format: ExportFormat.PARQUET },
  ];
  if (takesInserts(engine)) {
    formats.push({ id: "sql", label: "SQL", extension: ".sql", format: ExportFormat.SQL });
  }
  return formats;
}

/** exportName is the name an export's file is offered: the database, the day, that it is rows, and the extension. */
export function exportName(database: string, extension: string, day = new Date()): string {
  return fileName(database, `-rows${extension}`, day);
}

/** Options are what the dialog's form holds. */
export interface Options {
  format: FileFormat;
  /** table is what a SQL file's INSERT statements name. */
  table: string;
  path: string;
  /** chosen is the path the OS save dialog gave, which asked before replacing a file there. */
  chosen: string;
}

/** waitsFor is what an export still waits for before it can start, or nothing. picks is a shell with a save dialog. */
export function waitsFor({ format, table, path }: Options, picks: boolean): string {
  if (path.trim() === "") {
    return picks ? "Choose the file to export to." : "Name the file to export to.";
  }
  if (format.format === ExportFormat.SQL && table.trim() === "") {
    return "Name the table the INSERT statements fill.";
  }
  return "";
}

/** requestOf is the export of a statement by the form's options: only the path the save dialog gave replaces a file. */
export function requestOf(
  connectionId: string,
  queryId: string,
  { sql, cursor, rows, parameters, asWritten = false }: Statement,
  { format, table, path, chosen }: Options,
  writesConfirmed = false,
): MessageInitShape<typeof ExportQueryRequestSchema> {
  const file = path.trim();
  return {
    connectionId,
    queryId,
    sql,
    cursor,
    rows,
    path: file,
    overwrite: chosen !== "" && file === chosen,
    format: format.format,
    table: format.format === ExportFormat.SQL ? table.trim() : "",
    writesConfirmed,
    parameters: parameters && !asWritten ? requested(parameters) : [],
    asWritten,
  };
}

/** Run is one export, as its events have told it so far. */
export interface Run extends Lifecycle {
  /** rows and bytes are how much is written so far, and once it is done all of it. */
  rows: bigint;
  bytes: bigint;
  /** path is the file, once it is whole and in its place. */
  path?: string;
  /** losses are the columns a Parquet file did not keep the type of, once it is whole. */
  losses?: ParquetLosses;
}

export const idle: Run = { phase: "idle", rows: 0n, bytes: 0n, startTime: 0, endTime: 0 };

function told(run: Run, events: readonly ExportQueryResponse[]): Run {
  let next = run;
  for (const { event } of events) {
    if (event.case === "progress") {
      next = { ...next, rows: event.value.rows, bytes: event.value.bytes };
    } else if (event.case === "done") {
      const { rows, bytes, path, parquet } = event.value;
      next = { ...next, rows, bytes, path, losses: parquet };
    }
  }
  return next;
}

/** reduce moves an export on by one step: once its file is in place it is done, whatever its stream ends with. */
export const reduce = reducer<Run, ExportQueryResponse>({
  idle,
  told,
  clean: (run) => run.path !== undefined,
});
