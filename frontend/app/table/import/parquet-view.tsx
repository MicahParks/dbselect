import { ErrorCallout } from "~/components/error-callout";
import {
  ParquetRefusalReason,
  type ParquetColumn,
  type ParquetRefusal,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import { formatBytes, formatCount } from "~/lib/text";

/** ParquetRefused is why a Parquet file is not read. */
export function ParquetRefused({ refusal }: { refusal: ParquetRefusal }) {
  switch (refusal.reason) {
    case ParquetRefusalReason.TOO_LARGE:
      return (
        <ErrorCallout
          title="This file is too large when unpacked"
          error={
            new Error(
              `It is ${formatBytes(refusal.sizeBytes)} on disk and unpacks to more than ${formatBytes(refusal.limitBytes)}, the most dbSelect reads from one file. Nothing was read. Split it where it was made, or write it with fewer columns.`,
            )
          }
        />
      );
    case ParquetRefusalReason.NOT_PARQUET:
      return (
        <ErrorCallout
          title="This is not a Parquet file"
          error={
            new Error(
              "It does not begin and end as one. If it is CSV or JSON, rename it and choose it again.",
            )
          }
        />
      );
    case ParquetRefusalReason.ENCRYPTED:
      return (
        <ErrorCallout
          title="This Parquet file is encrypted"
          error={new Error("dbSelect does not open encrypted Parquet files.")}
        />
      );
  }
  return (
    <ErrorCallout title="This Parquet file is damaged" error={foundIn(refusal)}>
      <span>Nothing was read from it, and nothing was imported.</span>
    </ErrorCallout>
  );
}

/** foundIn is what the reader found wrong with a file, as a sentence. */
export function foundIn({ detail }: ParquetRefusal): Error {
  return new Error(`${detail.charAt(0).toUpperCase()}${detail.slice(1)}.`);
}

/** refusedAfter says how far an import read a file that turned out not to be whole, or nothing. */
export function refusedAfter(refusal: ParquetRefusal): string {
  return refusal.reason === ParquetRefusalReason.DAMAGED
    ? `The file is damaged after row ${formatCount(refusal.rows)}.`
    : "";
}

/** ParquetChips mark a file's column whose values arrive as text. */
export function ParquetChips({ column }: { column: ParquetColumn }) {
  return (
    <>
      {column.nested && (
        <span className="chip chip-quiet" title="A list or a struct: it arrives as JSON text.">
          nested
        </span>
      )}
      {column.unknown && (
        <span
          className="chip chip-warning"
          title={`dbSelect does not know the type ${column.type}: its values are written as text.`}
        >
          type not known
        </span>
      )}
    </>
  );
}

/** columnNote is what a column's chip means, for the hint beside its first value. */
export function columnNote(column: ParquetColumn): string {
  if (column.unknown) {
    return `dbSelect does not know the type ${column.type}: its values are written as text. `;
  }
  return column.nested ? "A list or a struct: it arrives as JSON text. " : "";
}

/** textNote counts the columns that arrive as text, or says nothing where none does. */
export function textNote(columns: readonly ParquetColumn[]): string {
  const unknown = columns.filter((c) => c.unknown).length;
  const nested = columns.filter((c) => c.nested && !c.unknown).length;
  const notes = [];
  if (nested > 0) {
    notes.push(nested === 1 ? "1 nested column arrives as JSON text." : `${nested} nested columns arrive as JSON text.`); // prettier-ignore
  }
  if (unknown > 0) {
    notes.push(unknown === 1 ? "1 column's type is not known and is written as text." : `${unknown} columns' types are not known and are written as text.`); // prettier-ignore
  }
  return notes.join(" ");
}
