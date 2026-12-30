import { client } from "~/lib/api";
import type { Field } from "./csv";
import {
  mappedColumns,
  records,
  scan,
  toCells,
  type CellValue,
  type Layout,
  type Mapping,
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

export interface ImportJob {
  connectionId: string;
  schema: string;
  name: string;
  file: Blob;
  layout: Layout;
  sources: string[];
  mapping: Mapping;
  emptyIsNull: boolean;
}

/** rowAt reads a file as far as one row, counted from 1, or gives nothing where it holds fewer. */
export async function rowAt(
  file: Blob,
  layout: Layout,
  sources: string[],
  at: number,
): Promise<Field[] | undefined> {
  let before = 0;
  for await (const found of records(decode(file), layout, sources)) {
    if (at <= before + found.length) {
      return found[at - before - 1];
    }
    before += found.length;
  }
  return undefined;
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
): Promise<bigint> {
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
    return done.rowsInserted;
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
): Promise<bigint> {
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
