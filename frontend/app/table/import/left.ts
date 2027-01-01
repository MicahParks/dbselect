import { client } from "~/lib/api";
import { formatCount } from "~/lib/text";

/** Left is what an import that failed has in the table: rows it had committed, or rows that may be there. */
export interface Left {
  committed: bigint;
  /** first and last are the file's rows, from 1, or 0 where which ones they are is not known. */
  first: bigint;
  last: bigint;
}

/** RowsLeft is an import that failed, for cause, and could not be taken back whole. */
export class RowsLeft extends Error {
  constructor(
    override readonly cause: unknown,
    readonly left: Left,
    readonly cancelled: boolean,
  ) {
    super("the import failed with rows in the table", { cause });
  }
}

/** causeOf is what stopped an import, whatever it left. */
export function causeOf(error: unknown): unknown {
  return error instanceof RowsLeft ? error.cause : error;
}

/**
 * endImport cancels an import that cause stopped, and returns what it failed with: cause, or a RowsLeft where the
 * table has rows of it, or may have. It waits for a commit already begun, which no cancel stops.
 */
export async function endImport(
  importId: { connectionId: string; importId: string },
  cause: unknown,
  cancelled: boolean,
): Promise<unknown> {
  // Without the signal: it is what ended the import when the customer cancelled.
  const end = await client.cancelImport(importId).catch(() => undefined);
  if (!end) {
    return new RowsLeft(cause, { committed: 0n, first: 0n, last: 0n }, cancelled);
  }
  const left = { committed: end.rowsCommitted, first: end.firstRowLeft, last: end.lastRowLeft };
  return left.committed > 0n || left.last > 0n ? new RowsLeft(cause, left, cancelled) : cause;
}

export function leftTitle({ committed }: Left): string {
  return committed > 0n ? "The rows are in the table" : "Rows may be in the table";
}

/** leftText says which rows are in the table, or may be. */
export function leftText({ committed, first, last }: Left): string {
  if (committed > 0n) {
    const rows = committed === 1n ? "row of the file was" : "rows of the file were";
    return `${formatCount(committed)} ${rows} imported before the import could be stopped.`;
  }
  const look = "Look for them before you import the file again.";
  if (last === 0n) {
    return `dbSelect could not learn how the import ended, so rows of the file may be in the table. ${look}`;
  }
  if (first === last) {
    return `Row ${formatCount(first)} of the file may be in the table. ${look}`;
  }
  return `Rows ${formatCount(first)} to ${formatCount(last)} of the file may be in the table. ${look}`;
}

/** importedText says how many of the rows sent an import inserted. */
export function importedText(inserted: bigint, sent: number): string {
  const text = `Imported ${formatCount(inserted)} ${inserted === 1n ? "row" : "rows"}`;
  if (inserted >= BigInt(sent)) {
    return text;
  }
  return `${text} of the file's ${formatCount(sent)}. A trigger or a rule of the table left the others out, or put them in another table.`;
}
