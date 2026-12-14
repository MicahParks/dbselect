import type { DataGridColumn } from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import { html } from "lit";

import { TypeCategory, type ResultColumn, type Row } from "~/gen/dbselect/v1/result_pb";

/**
 * GridRow is a result row shaped for wa-data-grid: one field per column plus its index in the result. A stored
 * row's column without a field is a field its document lacks (Cell.absent).
 */
export type GridRow = { __i: number } & Record<string, string | number | null>;

/** Rows are rows by their index in a result: an array of them, or a store that makes each as it is asked for. */
export interface Rows {
  readonly length: number;
  at(index: number): GridRow | undefined;
}

export function field(col: number): string {
  return `c${col}`;
}

export function toGridRows(rows: Row[], offset = 0): GridRow[] {
  return rows.map((row, i) => {
    const out: GridRow = { __i: offset + i };
    row.cells.forEach((cell, j) => {
      if (!cell.absent) {
        out[field(j)] = cell.isNull ? null : cell.text;
      }
    });
    return out;
  });
}

export function cellText(row: GridRow, col: number): string | null {
  const v = row[field(col)];
  return v === null || v === undefined ? null : String(v);
}

/** cellValue is a cell's text, null for NULL, and undefined for a field its document lacks. */
export function cellValue(row: GridRow, col: number): string | null | undefined {
  return cellAbsent(row, col) ? undefined : cellText(row, col);
}

/** cellAbsent reports a stored row's field its document lacks. */
export function cellAbsent(row: GridRow, col: number): boolean {
  return rowState(row) !== "inserted" && row[field(col)] === undefined;
}

/** RowState is what a pending change does to a row: nothing, an edit of its cells, its deletion, or a new row. */
export type RowState = "" | "edited" | "deleted" | "inserted";

export function rowState(row: GridRow): RowState {
  return (row.__state ?? "") as RowState;
}

/** markRow sets a row's state with its marked cells: the ones an edit set, or the ones a new row leaves unset. */
export function markRow(row: GridRow, state: RowState, cols: number[] = []): void {
  row.__state = state;
  row.__marked = cols.length === 0 ? "" : ` ${cols.map(field).join(" ")} `;
}

function marked(row: GridRow, col: number): boolean {
  return String(row.__marked ?? "").includes(` ${field(col)} `);
}

/** cellEdited reports whether a pending change set the cell. */
export function cellEdited(row: GridRow, col: number): boolean {
  return rowState(row) === "edited" && marked(row, col);
}

/** cellUnset reports whether a new row leaves the column to its default. */
export function cellUnset(row: GridRow, col: number): boolean {
  return rowState(row) === "inserted" && marked(row, col);
}

/** cellAbsence is what a cell without text holds: a new row's default, a field its document lacks, or NULL. */
export function cellAbsence(row: GridRow, col: number): string {
  return cellUnset(row, col) ? "default" : cellAbsent(row, col) ? "absent" : "NULL";
}

/** boolText is a boolean as the grid writes it: PostgreSQL's t and f as true and false. */
export function boolText(text: string): string {
  return text === "t" ? "true" : text === "f" ? "false" : text;
}

const widths: Record<TypeCategory, number> = {
  [TypeCategory.UNSPECIFIED]: 160,
  [TypeCategory.TEXT]: 220,
  [TypeCategory.NUMBER]: 110,
  [TypeCategory.BOOL]: 110,
  [TypeCategory.DATETIME]: 200,
  [TypeCategory.JSON]: 280,
  [TypeCategory.BINARY]: 200,
  [TypeCategory.ARRAY]: 220,
  [TypeCategory.UUID]: 300,
  [TypeCategory.ENUM]: 140,
  [TypeCategory.OTHER]: 160,
};

function filterTypeFor(category: TypeCategory): DataGridColumn["filterType"] {
  switch (category) {
    case TypeCategory.NUMBER:
      return "number-range";
    case TypeCategory.DATETIME:
      return "date-range";
    case TypeCategory.BOOL:
    case TypeCategory.ENUM:
      return "set";
    default:
      return "text";
  }
}

export interface ColumnOptions {
  sortable: boolean;
  filterable: boolean;
  /** pending draws the rows' pending changes: an edited cell, a deleted row, a new row and its defaults. */
  pending?: boolean;
  /** enumLabels supplies set-filter options per column name for enum columns in server mode. */
  enumLabels?: Map<string, string[]>;
}

export function gridColumns(
  columns: Pick<ResultColumn, "name" | "category">[],
  opts: ColumnOptions,
): DataGridColumn[] {
  return columns.map((col, i) => {
    // The header must keep its label beside the sort, filter, and menu controls, whatever the cells need.
    const header = col.name.length * 8 + (opts.filterable ? 140 : 90);
    const def: DataGridColumn = {
      id: field(i),
      field: field(i),
      label: col.name,
      width: Math.max(widths[col.category] ?? 160, header),
      minWidth: Math.max(72, Math.min(header, 320)),
      maxWidth: 640,
      sortable: opts.sortable,
      resizable: true,
      align: col.category === TypeCategory.NUMBER ? "end" : "start",
      formatter: absentFormatter(formatterFor(col.category)),
      sortFn: col.category === TypeCategory.NUMBER ? "basic" : "text",
      sortUndefined: "last",
    };
    if (opts.pending) {
      def.formatter = pendingFormatter(absentFormatter(formatterFor(col.category)), i);
      def.cellClass = (_value, row) => (cellEdited(row as GridRow, i) ? "pg-edited" : "");
    }
    if (opts.filterable) {
      def.filterable = true;
      def.filterType = filterTypeFor(col.category);
      if (col.category === TypeCategory.BOOL) {
        def.filterOptions = [{ value: "true" }, { value: "false" }];
      } else if (col.category === TypeCategory.ENUM) {
        const labels = opts.enumLabels?.get(col.name) ?? [];
        def.filterOptions = labels.map((value) => ({ value }));
      }
    }
    return def;
  });
}

type Formatter = NonNullable<DataGridColumn["formatter"]>;

/** pendingFormatter wraps a cell a pending change touches in the element that says so: ins or del. */
function pendingFormatter(base: Formatter, col: number): Formatter {
  return (value, row) => {
    const r = row as GridRow;
    switch (rowState(r)) {
      case "inserted":
        return html`<ins>${cellUnset(r, col) ? defaultCell : base(value, row)}</ins>`;
      case "deleted":
        return html`<del>${base(value, row)}</del>`;
      default:
        return cellEdited(r, col) ? html`<ins>${base(value, row)}</ins>` : base(value, row);
    }
  };
}

/** absentFormatter draws a field its document lacks apart from NULL. */
function absentFormatter(base: Formatter): Formatter {
  return (value, row) => (value === undefined ? absentCell : base(value, row));
}

/** rowClass names a row's pending state for cellSheet. */
export function rowClass(row: GridRow): string {
  const state = rowState(row);
  return state === "deleted" || state === "inserted" ? `pg-row-${state}` : "";
}

function formatterFor(category: TypeCategory): Formatter {
  switch (category) {
    case TypeCategory.BOOL:
      return (value) =>
        value === null
          ? nullCell
          : html`<span class=${value === "t" || value === "true" ? "pg-true" : "pg-false"}
              >${boolText(String(value))}</span
            >`;
    case TypeCategory.JSON:
      return (value) =>
        value === null ? nullCell : html`<span class="pg-json">${String(value)}</span>`;
    case TypeCategory.NUMBER:
      return (value) =>
        value === null
          ? nullCell
          : html`<span class="pg-number">${numberFormat(String(value))}</span>`;
    default:
      return (value) => (value === null ? nullCell : String(value));
  }
}

const nullCell = html`<span class="pg-null">NULL</span>`;
const defaultCell = html`<span class="pg-null">default</span>`;
const absentCell = html`<span class="pg-null">absent</span>`;

const grouping = new Intl.NumberFormat();

/** numberFormat adds digit grouping to plain integers and decimals while leaving anything exotic alone. */
function numberFormat(text: string): string {
  if (!/^-?\d{4,}(\.\d+)?$/.test(text)) {
    return text;
  }
  const [whole, fraction] = text.split(".");
  const n = Number(whole);
  if (!Number.isSafeInteger(n)) {
    return text;
  }
  return grouping.format(n) + (fraction !== undefined ? "." + fraction : "");
}

/**
 * cellSheet styles formatter output, which lives inside the grid's shadow root. A pending change is a tint with a
 * bar at its leading edge: highlighter yellow on an edited cell, green on a new row, red and struck through on a
 * deleted one, and an edit and a new row are stamped in as they are staged. The tints are the stylesheet's
 * (--db-pending-*), so each scheme has its own.
 */
export const cellSheet = `
.pg-null { color: var(--wa-color-text-quiet); font-style: italic; }
.pg-true { color: var(--wa-color-success-on-quiet); }
.pg-false { color: var(--wa-color-text-quiet); }
.pg-json { color: var(--wa-color-text-normal); }
.pg-number { font-variant-numeric: tabular-nums; }
ins { text-decoration: none; }
@keyframes pg-staged { from { background-color: var(--db-pending-stamp); color: var(--db-pending-on-stamp); } }
.pg-edited { background-color: var(--db-pending-edited); box-shadow: inset var(--wa-border-width-m) 0 0 var(--db-pending-edited-mark); animation: pg-staged calc(var(--wa-transition-slow) * 3) var(--wa-transition-easing); }
.pg-row-deleted { background-color: var(--db-pending-deleted); box-shadow: inset var(--wa-border-width-m) 0 0 var(--wa-color-danger-border-loud); }
.pg-row-inserted { background-color: var(--db-pending-inserted); box-shadow: inset var(--wa-border-width-m) 0 0 var(--wa-color-success-border-loud); animation: pg-staged calc(var(--wa-transition-slow) * 3) var(--wa-transition-easing); }
:is(.pg-edited, .pg-row-deleted, .pg-row-inserted) :is(.pg-null, .pg-true, .pg-false) { color: inherit; }
@media (prefers-reduced-motion: reduce) { .pg-edited, .pg-row-inserted { animation: none; } }
`;
