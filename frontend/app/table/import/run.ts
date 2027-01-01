import { client } from "~/lib/api";
import { desktop } from "~/lib/desktop";
import type { CutValues } from "~/gen/dbselect/v1/dbselect_service_pb";
import type { Row } from "~/gen/dbselect/v1/result_pb";
import type { Field } from "./csv";
import {
  mappedColumns,
  records,
  scan,
  toCells,
  type CellValue,
  type Layout,
  type Mapping,
  type ParquetSource,
  type Scan,
} from "./model";

/** A request holds this many rows, or fewer when their text reaches the size below. */
const ROWS_PER_REQUEST = 1000;
const CHARACTERS_PER_REQUEST = 1 << 20;

/** decode reads a file as text, a piece at a time and never whole, and tells how many bytes it has read. */
async function* decode(file: Blob, onRead?: (bytes: number) => void): AsyncGenerator<string> {
  const decoder = new TextDecoder();
  const reader = file.stream().getReader();
  let read = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      read += value.byteLength;
      onRead?.(read);
      const text = decoder.decode(value, { stream: true });
      if (text !== "") {
        yield text;
      }
    }
    const rest = decoder.decode();
    if (rest !== "") {
      yield rest;
    }
  } finally {
    await reader.cancel();
  }
}

/** head reads the first bytes of a file as text. */
export async function head(file: Blob, bytes: number): Promise<string> {
  let text = "";
  for await (const piece of decode(file.slice(0, bytes))) {
    text += piece;
  }
  return text;
}

/** scanFile reads a whole file for what its columns hold, telling how many bytes it has read. */
export function scanFile(
  file: Blob,
  layout: Layout,
  keep: number,
  signal: AbortSignal,
  onRead: (bytes: number) => void,
): Promise<Scan> {
  const read = (bytes: number) => {
    signal.throwIfAborted();
    onRead(bytes);
  };
  return scan(decode(file, read), layout, keep);
}

/** parquetPath is where a file is, for the server to read it, which a browser never tells. */
function parquetPath(file: File): string {
  const path = desktop()?.pathOf(file) ?? "";
  if (path === "") {
    throw new Error(
      "dbSelect reads a Parquet file from the disk, and could not tell where this one is. Choose it in dbSelect's own window, from a folder on this machine.",
    );
  }
  return path;
}

/**
 * scanParquet asks the server for a Parquet file's columns and first rows. measure has it read every row too, for what
 * each column holds, telling how much of the file is read, up to 1.
 */
export async function scanParquet(
  file: File,
  keep: number,
  measure: boolean,
  signal: AbortSignal,
  onRead: (done: number) => void,
): Promise<Scan> {
  const path = parquetPath(file);
  for await (const { event } of client.readParquetFile(
    { path, maxRows: keep, measure },
    { signal },
  )) {
    if (event.case === "progress") {
      onRead(Number(event.value.rows) / Math.max(1, Number(event.value.totalRows)));
    } else if (event.case === "file") {
      const { columns, version, totalRows } = event.value;
      return {
        parquet: { path, version, columns },
        sources: columns.map((c) => c.name),
        rows: event.value.rows.map(fieldsOf),
        values: [],
        count: Number(totalRows),
      };
    }
  }
  throw new Error("The file was not read to its end.");
}

function fieldsOf(row: Row): Field[] {
  return row.cells.map((cell) => (cell.isNull ? null : cell.text));
}

export interface ImportJob {
  connectionId: string;
  schema: string;
  name: string;
  file: Blob;
  layout: Layout;
  /** parquet is set where the file is one. */
  parquet?: ParquetSource;
  sources: string[];
  mapping: Mapping;
  emptyIsNull: boolean;
}

/** rowAt reads a file as far as one row, counted from 1, or gives nothing where it holds fewer. */
export async function rowAt(
  { file, layout, parquet, sources }: ImportJob,
  at: number,
): Promise<Field[] | undefined> {
  if (parquet) {
    const { path } = parquet;
    for await (const { event } of client.readParquetFile({
      path,
      skipRows: BigInt(at - 1),
      maxRows: 1,
    })) {
      if (event.case === "file") {
        return event.value.rows.map(fieldsOf)[0];
      }
    }
    return undefined;
  }
  let before = 0;
  for await (const found of records(decode(file), layout, sources)) {
    if (at <= before + found.length) {
      return found[at - before - 1];
    }
    before += found.length;
  }
  return undefined;
}

/** Imported is what an import kept: its rows, and the columns that keep less of some values than the file has. */
export interface Imported {
  rows: bigint;
  cut: CutValues[];
}

/**
 * runImport sends a file's rows to one import, a request at a time, and commits it, telling how many rows the
 * database has taken. However it fails, by the database's refusal, a file that cannot be read, or signal, the import
 * is cancelled: nothing is kept.
 */
export async function runImport(
  job: ImportJob,
  signal: AbortSignal,
  onSent: (rows: number) => void,
): Promise<Imported> {
  const { connectionId, schema, name } = job;
  const columns = mappedColumns(job.mapping);
  const { importId } = await client.beginImport(
    { connectionId, schema, name, columns },
    { signal },
  );
  let rows: { cells: CellValue[] }[] = [];
  let characters = 0;
  const send = async () => {
    if (rows.length === 0) {
      return;
    }
    const sent = await client.importRows({ connectionId, importId, rows }, { signal });
    rows = [];
    characters = 0;
    onSent(Number(sent.rowsInserted));
  };
  try {
    if (job.parquet) {
      const { path, version } = job.parquet;
      const sources = job.mapping.flatMap(({ column }, source) =>
        column === null ? [] : [{ source, column }],
      );
      for await (const { rowsInserted } of client.importParquetFile(
        { connectionId, importId, schema, name, path, version, columns: sources },
        { signal },
      )) {
        onSent(Number(rowsInserted));
      }
      const done = await client.commitImport({ connectionId, importId }, { signal });
      return { rows: done.rowsInserted, cut: done.cut };
    }
    for await (const found of records(decode(job.file), job.layout, job.sources)) {
      for (const row of found) {
        const cells = toCells(row, job.mapping, job.layout, job.emptyIsNull);
        rows.push({ cells });
        characters += cells.reduce((n, cell) => n + cell.text.length, 0);
        if (rows.length >= ROWS_PER_REQUEST || characters >= CHARACTERS_PER_REQUEST) {
          await send();
        }
      }
      signal.throwIfAborted();
    }
    await send();
    const done = await client.commitImport({ connectionId, importId }, { signal });
    return { rows: done.rowsInserted, cut: done.cut };
  } catch (err) {
    // Without the signal: it is what ended the import when the customer cancelled.
    await client.cancelImport({ connectionId, importId }).catch(() => undefined);
    throw err;
  }
}

/**
 * ImportFailed is an import into a table made for it that did not finish. cause is what stopped it, and kept why
 * the table could not be dropped again, where it could not.
 */
export class ImportFailed extends Error {
  constructor(
    override readonly cause: unknown,
    readonly kept?: unknown,
  ) {
    super("the import into the new table failed", { cause });
  }
}

/**
 * importIntoNew makes a table with create and imports a file into it. However the import fails, the table is
 * dropped: create makes a table and never finds one, so the table dropped is the one it made. A create that fails
 * throws its own error, and drops nothing.
 */
export async function importIntoNew(
  job: ImportJob,
  create: () => Promise<unknown>,
  signal: AbortSignal,
  onSent: (rows: number) => void,
): Promise<Imported> {
  await create();
  try {
    signal.throwIfAborted();
    return await runImport(job, signal, onSent);
  } catch (cause) {
    const { connectionId, schema, name } = job;
    const kept = await client.dropTable({ connectionId, schema, name }).then(
      () => undefined,
      (err: unknown) => err,
    );
    throw new ImportFailed(cause, kept);
  }
}
