import type { DataGridRequest } from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  ColumnFilterSchema,
  SortKeySchema,
  TypeCategory,
  type ColumnFilter,
  type SortKey,
} from "~/gen/dbselect/v1/result_pb";

interface ColumnInfo {
  name: string;
  category: TypeCategory;
}

/** sortKeys maps the grid's sort state (column ids c0..cN) to server sort keys. */
export function sortKeys(sort: DataGridRequest["sort"], columns: ColumnInfo[]): SortKey[] {
  const keys: SortKey[] = [];
  for (const s of sort) {
    const col = columns[Number(s.id.slice(1))];
    if (col) {
      keys.push(create(SortKeySchema, { column: col.name, descending: s.desc }));
    }
  }
  return keys;
}

/** columnFilters maps the grid's filter values, whose shape follows each column's filterType, to server filters. */
export function columnFilters(
  filters: DataGridRequest["filters"],
  columns: ColumnInfo[],
): ColumnFilter[] {
  const out: ColumnFilter[] = [];
  for (const f of filters) {
    const col = columns[Number(f.id.slice(1))];
    const match = col && !isBlank(f.value) ? matchOf(col.category, f.value) : undefined;
    if (col && match) {
      out.push(create(ColumnFilterSchema, { column: col.name, match }));
    }
  }
  return out;
}

/** matchOf is how a column of the category matches a filter's value, or undefined where the value bounds nothing. */
function matchOf(
  category: TypeCategory,
  v: unknown,
): MessageInitShape<typeof ColumnFilterSchema>["match"] | undefined {
  switch (category) {
    case TypeCategory.NUMBER: {
      const ends = bounds(v);
      return ends && { case: "numberRange", value: { min: ends[0], max: ends[1] } };
    }
    case TypeCategory.DATETIME: {
      const ends = bounds(v);
      return ends && { case: "dateRange", value: { from: ends[0], to: ends[1] } };
    }
    case TypeCategory.BOOL:
    case TypeCategory.ENUM: {
      const values = (Array.isArray(v) ? v : [v]).map(String);
      return values.length === 0 ? undefined : { case: "in", value: { values } };
    }
    default:
      return { case: "contains", value: String(v) };
  }
}

/** bounds is a range's two ends as text, or undefined when both are blank. */
function bounds(v: unknown): [string, string] | undefined {
  const [from, to] = Array.isArray(v) ? v : [v, undefined];
  return isBlank(from) && isBlank(to) ? undefined : [text(from), text(to)];
}

function isBlank(v: unknown): boolean {
  return v === undefined || v === null || v === "";
}

function text(v: unknown): string {
  if (v instanceof Date) {
    return v.toISOString().slice(0, 10);
  }
  return isBlank(v) ? "" : String(v);
}
