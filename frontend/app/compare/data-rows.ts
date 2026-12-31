import type { DataDifference, DataTable, DataValue } from "~/gen/dbselect/v1/data_compare_pb";
import { comparedColumns } from "./data-plan";
import type { Kind } from "./data-selection";

/** PAGE is how many rows of a kind are asked for at once. */
export const PAGE = 100;

/** valuesOf are a row's values as it is read: the source's, or the target's for a row only the target has. */
export function valuesOf(d: DataDifference, kind: Kind): readonly DataValue[] {
  return kind === "delete" ? d.target : d.source;
}

/** keyPlaces are the places of a table's key among the columns compared, which a difference's values follow. */
export function keyPlaces(table: DataTable): number[] {
  const columns = comparedColumns(table);
  return table.key.map((name) => columns.findIndex((c) => c.target === name)).filter((i) => i >= 0);
}

/** valueText is a value as one line of text names it. */
export function valueText(value: DataValue | undefined): string {
  return !value || value.null ? "NULL" : value.text;
}

/** LONG is past how many characters a value is read in a box of its own that scrolls. */
const LONG = 400;

/** isLong reports a column of a row whose value, on either side shown, is long to read among the others. */
export function isLong(d: DataDifference, kind: Kind, place: number): boolean {
  const sides = kind === "update" ? [d.source, d.target] : [valuesOf(d, kind)];
  return sides.some((values) => (values[place]?.text.length ?? 0) > LONG);
}

/** keyText names a row as a refusal does: "id = 7", and "id = 7, region = eu" where the key has two columns. */
export function keyText(table: DataTable, d: DataDifference, kind: Kind): string {
  const columns = comparedColumns(table);
  const values = valuesOf(d, kind);
  return keyPlaces(table)
    .map((place) => `${columns[place]!.target} = ${valueText(values[place])}`)
    .join(", ");
}

/**
 * shownPlaces are the columns a kind's rows are listed under, beside the key: every one, or for rows that
 * differ only those that differ in a row listed, so a wide table shows what changed and not what did not.
 */
export function shownPlaces(
  table: DataTable,
  kind: Kind,
  differences: readonly DataDifference[],
  every: boolean,
): number[] {
  const key = new Set(keyPlaces(table));
  const places = comparedColumns(table)
    .map((_, place) => place)
    .filter((place) => !key.has(place));
  if (kind !== "update" || every) {
    return places;
  }
  const changed = new Set(differences.flatMap((d) => d.changed));
  return places.filter((place) => changed.has(place));
}
