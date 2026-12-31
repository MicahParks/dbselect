import "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import type WaDataGrid from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import type { DataGridColumn } from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import { html, type TemplateResult } from "lit";
import { useMemo, useRef } from "react";

import { useAdoptedSheet } from "./adopted-sheet";

/** RowAction is a button a row of a MetaGrid carries. name says what it does to which row. */
interface RowAction {
  label: string;
  name: string;
  /** danger is an action that stages a drop: red under the pointer. */
  danger?: boolean;
  run: () => void;
}

/** RowChip is a fact about a row's pending change, as a button that shows more of it. name says it with the row's. */
export interface RowChip {
  text: string;
  name: string;
  danger: boolean;
  run: () => void;
}

/** MetaState is what a pending change does to a row of a listing: nothing, an edit, its drop, or a new row. */
type MetaState = "" | "edited" | "deleted" | "inserted";

/**
 * MetaRow is a row of a listing, with the pending change it shows and what can be done to it. was holds, by
 * field, what an edited row's changed values were, so the row shows each beside what it becomes. pk marks the
 * row's first cell as the primary key's, and chip follows its pending change's mark.
 */
export type MetaRow = Record<string, unknown> & {
  state?: MetaState;
  actions?: RowAction[];
  was?: Record<string, unknown>;
  pk?: boolean;
  chip?: RowChip;
};

/** Under is a field drawn under a column's own value, where a listing is too narrow to give it a column. */
interface Under {
  field: string;
  /** label says what the value is, before it. */
  label?: string;
  mono?: boolean;
}

/**
 * MetaColumn is a listing's column. mono draws its values in the code font: what the database said. under are
 * the row's other values the column also holds, each on a line of its own beneath.
 */
export type MetaColumn = DataGridColumn & { mono?: boolean; under?: Under[] };

type Formatter = NonNullable<DataGridColumn["formatter"]>;

const stateWords: Record<MetaState, string> = {
  "": "",
  edited: "edited",
  deleted: "drop",
  inserted: "new",
};

const text = (value: unknown) => (value === null || value === undefined ? "" : String(value));

/** marked is one value of a row as its pending change leaves it: struck, new, or beside what it was. */
function marked(row: MetaRow, field: string, mono: boolean | undefined): TemplateResult | string {
  const face = (value: unknown): TemplateResult | string =>
    mono ? html`<span class="mg-mono">${text(value)}</span>` : text(value);
  const value = row[field];
  const was = row.was?.[field];
  switch (row.state) {
    case "deleted":
      return html`<del>${face(value)}</del>`;
    case "inserted":
      return html`<ins>${face(value)}</ins>`;
    case "edited":
      return was === undefined
        ? face(value)
        : html`${text(was) === "" ? "" : html`<del class="mg-was">${face(was)}</del> `}<ins
              class="mg-now"
              >${text(value) === "" ? html`<span class="mg-none">none</span>` : face(value)}</ins
            >`;
  }
  return face(value);
}

function formatterOf(column: MetaColumn, first: boolean): Formatter {
  const field = column.field ?? "";
  return (_, data) => {
    const row = data as MetaRow;
    const state = row.state ?? "";
    const under = (column.under ?? []).map((part) =>
      text(row[part.field]) === "" && row.was?.[part.field] === undefined
        ? ""
        : html`<span class="mg-under"
            >${part.label ? html`<span class="mg-under-label">${part.label}</span> ` : ""}${marked(
              row,
              part.field,
              part.mono,
            )}</span
          >`,
    );
    const main = marked(row, field, column.mono);
    return html`${column.under ? html`<span class="mg-main">${main}</span>` : main}${
      first && row.pk ? html` <span class="mg-key" title="Primary key">PK</span>` : ""
    }${
      first && state
        ? html` <span class="mg-state mg-state-${state}">${stateWords[state]}</span>`
        : ""
    }${first && row.chip ? chipOf(row.chip) : ""}${under}`;
  };
}

const chipOf = (chip: RowChip) =>
  html` <button
    class=${chip.danger ? "mg-chip mg-chip-danger" : "mg-chip"}
    type="button"
    aria-label=${chip.name}
    @click=${chip.run}
  >
    ${chip.text}
  </button>`;

/** NARROW_PAIR is the room a narrow listing gives a row's first two actions: a wider pair wraps. */
const NARROW_PAIR = 130;

const actionWidth = (actions: RowAction[] | undefined) =>
  (actions ?? []).reduce((width, action) => width + action.label.length * 7.5 + 20, 0);

const actionsColumn = (width: number): DataGridColumn => ({
  field: "actions",
  label: "Actions",
  width: Math.ceil(width) + 24,
  resizable: false,
  formatter: (value) =>
    html`<span class="mg-actions"
      >${((value as RowAction[] | undefined) ?? []).map(
        (action) =>
          html`<button
            class=${action.danger ? "mg-action mg-action-danger" : "mg-action"}
            type="button"
            aria-label=${action.name}
            @click=${action.run}
          >
            ${action.label}
          </button>`,
      )}</span
    >`,
});

const metaSheet = `
[part~='body'] { height: auto !important; }
[part~='body'] .row { position: relative; height: auto; min-height: max(var(--row-height), 2.25rem); transform: none !important; }
[part~='body'] .row-main { display: contents; }
[part~='body'] .cell { padding-block: var(--wa-space-2xs); }
[part~='body'] .cell-content { overflow-wrap: anywhere; }
[part~='body'] .cell-content-text { white-space: normal; }
@keyframes mg-flash { from { background-color: color-mix(in oklab, var(--db-color-highlight-mark) 55%, transparent); } }
.mg-mono { font-family: var(--wa-font-family-code); }
.mg-none { font-style: italic; }
.mg-main { font-weight: var(--wa-font-weight-semibold); }
.mg-under { display: block; margin-block-start: 0.2em; }
.mg-under-label { color: var(--wa-color-text-quiet); font-family: var(--wa-font-family-body); font-size: 0.9em; }
:is(.mg-row-inserted, .mg-row-deleted) .mg-under-label { color: inherit; }
.mg-key { margin-inline-start: 0.35em; padding: 0 0.3em; border: var(--db-rule-width) solid currentColor; font-family: var(--wa-font-family-code); font-size: 0.75em; font-weight: var(--wa-font-weight-bold); white-space: nowrap; }
ins { text-decoration: none; }
.mg-was { text-decoration: line-through; text-decoration-thickness: var(--db-rule-width); }
.mg-now { padding: 0 0.25em; background-color: var(--db-color-highlight); color: var(--db-color-on-highlight); box-decoration-break: clone; -webkit-box-decoration-break: clone; }
.mg-state { display: inline-block; margin-inline-start: 0.4em; padding: 0 0.4em; font-family: var(--wa-font-family-code); font-size: 0.75em; font-weight: var(--wa-font-weight-bold); letter-spacing: 0.06em; text-transform: uppercase; white-space: nowrap; vertical-align: 0.05em; }
.mg-state-edited { background-color: var(--db-color-highlight); color: var(--db-color-on-highlight); }
.mg-state-inserted { background-color: var(--wa-color-success-fill-loud); color: var(--wa-color-success-on-loud); }
.mg-state-deleted { background-color: var(--wa-color-danger-fill-loud); color: var(--wa-color-danger-on-loud); }
.mg-chip { display: inline-block; margin-inline-start: 0.4em; padding: 0 0.4em; border: var(--db-rule-width) solid currentColor; background-color: var(--wa-color-surface-default); color: var(--wa-color-text-normal); font-family: var(--wa-font-family-code); font-size: 0.75em; font-weight: var(--wa-font-weight-bold); letter-spacing: 0.06em; text-transform: uppercase; white-space: nowrap; vertical-align: 0.05em; cursor: pointer; }
.mg-chip-danger { color: var(--wa-color-danger-on-quiet); }
.mg-chip:hover { background-color: var(--wa-color-neutral-fill-quiet); }
.mg-chip:focus-visible { outline: var(--wa-focus-ring); outline-offset: var(--db-rule-width); }
[part~='body'] .row.mg-row-edited { box-shadow: inset var(--wa-space-2xs) 0 0 var(--wa-color-warning-border-loud); animation: mg-flash var(--wa-transition-slow) linear; }
[part~='body'] .row.mg-row-inserted { background-color: var(--wa-color-success-fill-quiet); box-shadow: inset var(--wa-space-2xs) 0 0 var(--wa-color-success-border-loud); animation: mg-flash var(--wa-transition-slow) linear; }
[part~='body'] .row.mg-row-deleted { background-color: var(--wa-color-danger-fill-quiet); box-shadow: inset var(--wa-space-2xs) 0 0 var(--wa-color-danger-border-loud); animation: mg-flash var(--wa-transition-slow) linear; }
.mg-actions { display: inline-flex; flex-wrap: wrap; gap: 0.125rem; margin-inline-start: -0.5em; }
.mg-action { font: inherit; font-family: var(--wa-font-family-body); font-weight: var(--wa-font-weight-semibold); padding: 0.15em 0.5em; border: var(--db-rule-width) solid transparent; background: transparent; color: var(--wa-color-text-quiet); cursor: pointer; transition: color var(--wa-transition-fast), background-color var(--wa-transition-fast), border-color var(--wa-transition-fast); }
.row:hover .mg-action, .row:focus-within .mg-action, :is(.mg-row-edited, .mg-row-inserted, .mg-row-deleted) .mg-action { color: var(--wa-color-text-normal); }
.mg-action:hover { border-color: var(--wa-color-surface-border); background-color: var(--wa-color-surface-default); }
.mg-action-danger:hover { border-color: var(--wa-color-danger-border-loud); background-color: var(--wa-color-danger-fill-quiet); color: var(--wa-color-danger-on-quiet); }
.mg-action:focus-visible { outline: var(--wa-focus-ring); outline-offset: var(--db-rule-width); color: var(--wa-color-text-normal); }
@media (hover: none) { .mg-action { color: var(--wa-color-text-normal); } }
@media (pointer: coarse) { .mg-action { padding: 0.45em 0.6em; } .mg-chip { padding: 0.3em 0.6em; } }
@media (prefers-reduced-motion: reduce) { [part~='body'] .row { animation: none !important; } }
`;

/**
 * MetaGrid is a naturally sized data grid for a structure's listings: every row drawn, each as tall as its
 * wrapped text, a row's pending change marked, and its actions as buttons named for what they do to which row.
 */
export function MetaGrid({
  label,
  columns,
  rows,
  narrow,
}: {
  label: string;
  columns: MetaColumn[];
  rows: MetaRow[];
  /** narrow is a listing with little room: a row's actions wrap under one another past two. */
  narrow?: boolean;
}) {
  const grid = useRef<WaDataGrid | null>(null);
  useAdoptedSheet(grid, metaSheet);
  const widest = Math.max(
    0,
    ...rows.map((row) =>
      narrow
        ? Math.min(actionWidth(row.actions?.slice(0, 2)), NARROW_PAIR)
        : actionWidth(row.actions),
    ),
  );
  const least = rows.reduce((height, row) => {
    const under = columns[0]?.under?.filter((part) => text(row[part.field]) !== "").length ?? 0;
    return height + Math.max(2.25, 1.7 + under * 1.35);
  }, 0);
  const shown = useMemo(
    () => [
      ...columns.map(({ mono, under, ...column }, i) => ({
        ...column,
        formatter: formatterOf({ ...column, mono, under }, i === 0),
      })),
      ...(widest > 0 ? [actionsColumn(widest)] : []),
    ],
    [columns, widest],
  );
  return (
    <wa-data-grid
      ref={(el: WaDataGrid | null) => {
        grid.current = el;
      }}
      label={label}
      className="meta-grid"
      appearance="plain"
      size="s"
      row-key="__i"
      columns={shown}
      data={rows.map((r, i) => ({ __i: i, ...r }))}
      rowClass={(row) => (row.state ? `mg-row-${String(row.state)}` : "")}
      resizable
      style={{ "--max-height": "none", minHeight: `calc(var(--header-row-height) + ${least}rem)` }}
    ></wa-data-grid>
  );
}
