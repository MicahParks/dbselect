import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { engineText } from "~/lib/engine";
import type { StoredColumn } from "~/lib/sql-literal";

/**
 * fixedColumn is why the database takes no other value in a column of a row it holds, or "" where it takes one: a column
 * it computes, a number it alone gives, or the key that a document is found by.
 */
export function fixedColumn(engine: Engine, column: StoredColumn, rowKey: string[]): string {
  if (column.generated) {
    return "The database computes this column's values.";
  }
  const postgres = engine === Engine.POSTGRESQL || engine === Engine.COCKROACHDB;
  const numbered =
    (postgres && column.identity === "always") ||
    (engine === Engine.SQLSERVER && column.identity === "identity");
  if (numbered) {
    return "The database numbers this column, and takes no other value in it.";
  }
  if (
    engine === Engine.SQLSERVER &&
    (/^(timestamp|rowversion)$/i.test(column.dataType ?? "") ||
      /generated always as /i.test(column.beyond ?? ""))
  ) {
    return "SQL Server alone writes this column.";
  }
  return engineText(engine).documents && rowKey.includes(column.name)
    ? "A key's value never changes. Delete the row and insert it again under another."
    : "";
}
