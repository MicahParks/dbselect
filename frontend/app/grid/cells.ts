import type { DataGridColumn } from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import { html } from "lit";

import {
  CellClass,
  RowProblem,
  TypeCategory,
  type ResultColumn,
  type Row,
} from "~/gen/dbselect/v1/result_pb";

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

function noteField(col: number): string {
  return `note${col}`;
}

function shownField(col: number): string {
  return `shown${col}`;
}

function classField(col: number): string {
  return `class${col}`;
}

function inexactField(col: number): string {
  return `inexact${col}`;
}

/** cellInexact is why a cell's text, written back, would store another value, empty where it stores the same. */
export function cellInexact(row: GridRow, col: number): string {
  return String(row[inexactField(col)] ?? "");
}

/** cellClass is what a cell is, where neither its text nor its column tells. */
export function cellClass(row: GridRow, col: number): CellClass | undefined {
  return row[classField(col)] as CellClass | undefined;
}

/**
 * setCell gives a row's cell a value, undefined for none, what the value is where its text does not tell, and why the
 * text stores another where it does.
 */
export function setCell(
  row: GridRow,
  col: number,
  value: string | null | undefined,
  is: CellClass = CellClass.UNSPECIFIED,
  inexact = "",
): void {
  if (value === undefined) {
    delete row[field(col)];
  } else {
    row[field(col)] = value;
  }
  if (is !== CellClass.UNSPECIFIED) {
    row[classField(col)] = is;
  } else if (classField(col) in row) {
    delete row[classField(col)];
  }
  if (inexact !== "") {
    row[inexactField(col)] = inexact;
  } else if (inexactField(col) in row) {
    delete row[inexactField(col)];
  }
}

/** cellShown is a workbook's cell as Excel shows it, empty where that is as it is stored or is not known. */
export function cellShown(row: Record<string, unknown>, col: number): string {
  return String(row[shownField(col)] ?? "");
}

/** cellNote is why a data file's cell has no value: an error of Excel's, or a line that is not JSON. */
function cellNote(row: Record<string, unknown>, col: number): string {
  if (row.__problem === RowProblem.NOT_JSON) {
    return "not JSON";
  }
  return String(row[noteField(col)] ?? "");
}

/**
 * toGridRows shapes rows for the grid, each cell under its column's place: its own, or the one places gives it, none
 * where that is undefined. What a row holds past its `width` columns is no cell of it.
 */
export function toGridRows(
  rows: Row[],
  offset = 0,
  width = Infinity,
  places?: readonly (number | undefined)[],
): GridRow[] {
  return rows.map((row, i) => {
    const out: GridRow = { __i: offset + i };
    if (row.number !== 0n) {
      out.__n = Number(row.number);
      out.__problem = row.problem;
    }
    row.cells.forEach((cell, at) => {
      const j = places ? places[at] : at;
      if (at >= width || j === undefined) {
        return;
      }
      if (!cell.absent) {
        setCell(out, j, cell.isNull ? null : cell.text, cell.class, cell.inexact);
      }
      if (cell.note !== "") {
        out[noteField(j)] = cell.note;
      }
      if (cell.shown !== "") {
        out[shownField(j)] = cell.shown;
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

/** lackingOf is the word for a cell its row has no field for. */
function lackingOf(row: GridRow): string {
  return String(row.__lacking ?? "absent");
}

/** cellAbsence is what a cell without text holds: a note why, a new row's default, a field its document lacks, or NULL. */
export function cellAbsence(row: GridRow, col: number): string {
  const note = cellNote(row, col);
  if (note !== "") {
    return note;
  }
  return cellUnset(row, col) ? "default" : cellAbsent(row, col) ? lackingOf(row) : "NULL";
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

/** FileCells is how a data file's rows are drawn: as the file has them, each led by its number in it. */
interface FileCells {
  /** search is the text searched for, marked where a cell holds it. */
  search: () => string;
  /** digits is how many its last row's number has. */
  digits: number;
  /** generated are the columns a dump holds no values for, whose cells say so. */
  generated?: readonly string[];
  /** shown puts a workbook's value as Excel shows it beside the one stored. */
  shown?: boolean;
}

export interface ColumnOptions {
  sortable: boolean;
  filterable: boolean;
  /** unsorted and unfiltered are the columns, by name, that take no sort and no filter where the others do. */
  unsorted?: ReadonlySet<string>;
  unfiltered?: ReadonlySet<string>;
  /** pending draws the rows' pending changes: an edited cell, a deleted row, a new row and its defaults. */
  pending?: boolean;
  /** enumLabels supplies set-filter options per column name for enum columns in server mode. */
  enumLabels?: Map<string, string[]>;
  file?: FileCells;
}

export function gridColumns(
  columns: Pick<ResultColumn, "name" | "category">[],
  opts: ColumnOptions,
): DataGridColumn[] {
  const { file } = opts;
  const defs = columns.map((col, i) => {
    // The header must keep its label beside the sort, filter, and menu controls, whatever the cells need.
    const header = col.name.length * 8 + (opts.filterable ? 140 : 90);
    const def: DataGridColumn = {
      id: field(i),
      field: field(i),
      label: col.name,
      width: Math.max(widths[col.category] ?? 160, header, file?.shown ? SHOWN_WIDTH : 0),
      minWidth: Math.max(72, Math.min(header, 320)),
      maxWidth: 640,
      sortable: opts.sortable && !opts.unsorted?.has(col.name),
      resizable: true,
      align: col.category === TypeCategory.NUMBER ? "end" : "start",
      formatter: absentFormatter(formatterFor(col.category)),
      sortFn: col.category === TypeCategory.NUMBER ? "basic" : "text",
      sortUndefined: "last",
    };
    if (file) {
      def.formatter = writtenFormatter(file, i, file.generated?.includes(col.name) ?? false);
      def.cellClass = (value, row) =>
        value === undefined || cellNote(row, i) !== "" ? "pg-no-field" : "";
    } else if (opts.pending) {
      def.formatter = pendingFormatter(absentFormatter(formatterFor(col.category)), i);
      def.cellClass = (_value, row) => (cellEdited(row as GridRow, i) ? "pg-edited" : "");
    }
    if (opts.filterable && !opts.unfiltered?.has(col.name)) {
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
  return file ? [{ ...numberColumn, width: numberWidth(file.digits) }, ...defs] : defs;
}

/** SHOWN_WIDTH holds a value as it is stored and as Excel shows it. */
const SHOWN_WIDTH = 230;

/** numberWidth holds a number of so many digits, a comma between each three, beside the mark of a malformed row. */
function numberWidth(digits: number): number {
  return Math.max(88, 42 + 8 * (digits + Math.floor((digits - 1) / 3)));
}

const problemText: Partial<Record<RowProblem, string>> = {
  [RowProblem.LONG]: "too many fields",
  [RowProblem.SHORT]: "too few fields",
  [RowProblem.UNREADABLE]: "bytes the encoding cannot read",
  [RowProblem.NOT_JSON]: "not JSON",
};

/** numberColumn is a row's number in its file, which a filter and a sort leave as it is, and whether it is malformed. */
const numberColumn: DataGridColumn = {
  id: "number",
  field: "__n",
  label: "#",
  minWidth: 56,
  align: "end",
  sortable: false,
  filterable: false,
  hideable: false,
  movable: false,
  pinnable: false,
  pinned: "left",
  cellClass: "pg-row-number",
  formatter: (value, row) => {
    const problem = problemText[Number(row.__problem) as RowProblem];
    const number = grouping.format(Number(value));
    if (row.__deleted) {
      return html`<del aria-label=${`Row ${number}: marked deleted`}>${number}</del>`;
    }
    return problem
      ? html`<span role="img" aria-label=${`Row ${number}: ${problem}`} title=${problem}
          ><span class="pg-warn" aria-hidden="true">▲</span> ${number}</span
        >`
      : number;
  },
};

/** writtenFormatter draws a value as its file has it, the text searched for marked in it. */
function writtenFormatter(file: FileCells, col: number, generated: boolean): Formatter {
  const drawn: Formatter = (value, row) => {
    const note = cellNote(row, col);
    if (note !== "") {
      return html`<span class="pg-null">${note}</span>`;
    }
    if (value === undefined) {
      return generated ? generatedCell : noFieldCell;
    }
    if (value === null) {
      return nullCell;
    }
    const text = String(value);
    const needle = file.search().toLowerCase();
    const at = needle === "" ? -1 : text.toLowerCase().indexOf(needle);
    if (at < 0) {
      return text;
    }
    const end = at + needle.length;
    return html`${text.slice(0, at)}<mark>${text.slice(at, end)}</mark>${text.slice(end)}`;
  };
  const beside: Formatter = (value, row) => {
    const shown = file.shown ? cellShown(row, col) : "";
    return shown === ""
      ? drawn(value, row)
      : html`${drawn(value, row)}
          <span class="pg-shown" title="as the sheet shows it">${shown}</span>`;
  };
  return (value, row) =>
    row.__deleted ? html`<del>${drawn(value, row)}</del>` : beside(value, row);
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
  return (value, row) =>
    value === undefined
      ? html`<span class="pg-null">${lackingOf(row as GridRow)}</span>`
      : base(value, row);
}

/** rowClass names a row's pending state for cellSheet. */
export function rowClass(row: GridRow): string {
  const state = rowState(row);
  if (row.__deleted) {
    return "pg-row-deleted";
  }
  return state === "deleted" || state === "inserted"
    ? `pg-row-${state}`
    : row.__found
      ? "pg-row-found"
      : "";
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
const noFieldCell = html`<span class="pg-null">no field</span>`;
const generatedCell = html`<span class="pg-null">generated</span>`;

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
.pg-shown { margin-inline-start: 0.5em; color: var(--wa-color-text-quiet); }
.pg-true { color: var(--wa-color-success-on-quiet); }
.pg-false { color: var(--wa-color-text-quiet); }
.pg-json { color: var(--wa-color-text-normal); }
.pg-number { font-variant-numeric: tabular-nums; }
.pg-mark { display: inline-block; box-sizing: border-box; width: 0.85em; height: 0.85em; margin-inline-end: 0.5em; border: var(--db-rule-width) solid var(--wa-color-surface-border); vertical-align: -0.1em; }
.pg-mark-none { visibility: hidden; }
.pg-row-number { color: var(--wa-color-text-quiet); font-family: var(--wa-font-family-code); font-variant-numeric: tabular-nums; }
.pg-warn { color: var(--wa-color-warning-on-quiet); }
.pg-no-field { background-image: repeating-linear-gradient(135deg, var(--db-color-rule) 0 1px, transparent 1px 7px); }
.pg-row-found { background-color: var(--db-color-highlight); }
mark { background-color: var(--db-color-highlight-mark); color: var(--wa-color-black, black); }
ins { text-decoration: none; }
@keyframes pg-staged { from { background-color: var(--db-pending-stamp); color: var(--db-pending-on-stamp); } }
.pg-edited { background-color: var(--db-pending-edited); box-shadow: inset var(--wa-border-width-m) 0 0 var(--db-pending-edited-mark); animation: pg-staged calc(var(--wa-transition-slow) * 3) var(--wa-transition-easing); }
.pg-row-deleted { background-color: var(--db-pending-deleted); box-shadow: inset var(--wa-border-width-m) 0 0 var(--wa-color-danger-border-loud); }
.pg-row-inserted { background-color: var(--db-pending-inserted); box-shadow: inset var(--wa-border-width-m) 0 0 var(--wa-color-success-border-loud); animation: pg-staged calc(var(--wa-transition-slow) * 3) var(--wa-transition-easing); }
:is(.pg-edited, .pg-row-deleted, .pg-row-inserted) :is(.pg-null, .pg-true, .pg-false) { color: inherit; }
@media (prefers-reduced-motion: reduce) { .pg-edited, .pg-row-inserted { animation: none; } }
`;
