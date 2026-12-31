import type { MessageInitShape } from "@bufbuild/protobuf";

import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import type {
  EncodeParquetRequestSchema,
  ParquetLosses,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import type { ResultColumn } from "~/gen/dbselect/v1/result_pb";
import { client } from "~/lib/api";
import { cellText, type GridRow } from "./cells";

/** ParquetGridColumn is a grid's column with the type its values are written as. */
export type ParquetGridColumn = Pick<ResultColumn, "name" | "category" | "dataType"> &
  Partial<Pick<ResultColumn, "precision" | "scale">>;

/** encodeRequest is the rows a grid shows as the server writes them to a Parquet file. */
export function encodeRequest(
  engine: Engine,
  columns: ParquetGridColumn[],
  rows: GridRow[],
): MessageInitShape<typeof EncodeParquetRequestSchema> {
  return {
    engine,
    columns: columns.map(({ name, category, dataType, precision, scale }) => ({
      name,
      category,
      dataType,
      precision,
      scale,
    })),
    rows: rows.map((row) => ({
      cells: columns.map((_, i) => {
        const text = cellText(row, i);
        return { text: text ?? "", isNull: text === null };
      }),
    })),
  };
}

/** resultParquet is the rows a grid shows as a Parquet file, which the server makes, and what the file did not keep. */
export async function resultParquet(
  engine: Engine,
  columns: ParquetGridColumn[],
  rows: GridRow[],
): Promise<{ file: Blob; lost: string }> {
  const made = await client.encodeParquet(encodeRequest(engine, columns, rows));
  return { file: new Blob([made.file.slice()]), lost: lostTypes(made.losses) };
}

/** lostTypes says how many columns lost their type, or nothing where none did. */
export function lostTypes(losses: ParquetLosses | undefined): string {
  const said = [];
  const text = losses?.asText.length ?? 0;
  const nested = losses?.nested.length ?? 0;
  if (text > 0) {
    said.push(text === 1 ? "1 column written as text, without its own type" : `${text} columns written as text, without their own types`); // prettier-ignore
  }
  if (nested > 0) {
    said.push(`${nested} nested ${nested === 1 ? "column" : "columns"} written as JSON text`);
  }
  return said.join(". ");
}
