import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faArrowRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateLeft";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { faFilterCircleXmark } from "@fortawesome/sharp-solid-svg-icons/faFilterCircleXmark";
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faHashtag } from "@fortawesome/sharp-solid-svg-icons/faHashtag";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import type { ReactNode } from "react";

import type { Command } from "~/components/palette";
import type { Tool, ToolbarItem } from "~/components/toolbar";
import type { RowCount } from "~/gen/dbselect/v1/result_pb";
import { formatCount } from "~/lib/text";
import { choiceLabel, committedLabel, timeOf } from "./committed";
import type { useUndoCommit } from "./committed-bar";

/** RowsAction is one thing to do with the rows. why is why it cannot be done now, or "". */
interface RowsAction {
  why: string;
  run: () => void;
}

/** RowsActions are what there is to do with a table's rows: its toolbar, the palette, and an empty table offer them. */
export interface RowsActions {
  insert: RowsAction;
  /** remove deletes the rows selected. rows is how many they are. */
  remove: RowsAction & { rows: number };
  refresh: RowsAction;
  import: RowsAction;
  /** fill adds test data, where the table is one that takes it. */
  fill?: RowsAction;
  /** merge reads the rows as the table's engine merges them, ClickHouse's FINAL. */
  merge?: { on: boolean; set: (on: boolean) => void };
  undo: ReturnType<typeof useUndoCommit>;
  /** count counts the rows, where their number is not exact. */
  count?: { busy: boolean; run: () => void };
  /** clear shows every row again, where a filter is on. */
  clear?: () => void;
  export: Tool;
}

/** toolOf is an action as a tool, off with its reason where it cannot be done now. */
function toolOf(
  id: string,
  label: string,
  icon: IconDefinition,
  { why, run }: RowsAction,
  more?: Partial<Tool>,
): Tool {
  return { id, label, icon, disabled: why !== "", why, onSelect: run, ...more };
}

const refreshTool = ({ refresh }: RowsActions) =>
  toolOf("refresh", "Refresh rows", faArrowsRotate, refresh, { iconOnly: true, keep: 6 });

/**
 * fileTools are the toolbar over the rows of a data file, or of a table in a dump, which is dumped. filter is the
 * condition box, where the bar has room for it.
 */
export function fileTools(
  actions: RowsActions,
  { filter, search, dumped }: { filter?: ReactNode; search: ReactNode; dumped: boolean },
): ToolbarItem[] {
  return [
    ...(filter ? [{ id: "filter", slot: filter, grow: true, basis: 16 }] : []),
    { id: "search", slot: search, grow: true, basis: 12 },
    // A dump's rows are looked for where a table's are changed, and each says why they are not.
    ...(dumped
      ? [
          toolOf("insert", "Insert", faPlus, actions.insert, { keep: 1 }),
          toolOf("delete", "Delete", faTrash, actions.remove, { keep: 0 }),
        ]
      : []),
    refreshTool(actions),
    actions.export,
  ];
}

/** tableTools are the toolbar over a database's rows. undoes is a connection whose commits can be undone. */
export function tableTools(
  actions: RowsActions,
  { filter, undoes }: { filter?: ReactNode; undoes: boolean },
): ToolbarItem[] {
  const { insert, remove, fill, merge, undo, count } = actions;
  const [last, ...earlier] = undo.undoable;
  return [
    ...(filter ? [{ id: "filter", slot: filter, grow: true, basis: 20 }] : []),
    toolOf("insert", "Insert", faPlus, insert, { appearance: "outlined", keep: 9 }),
    toolOf("delete", "Delete", faTrash, remove, {
      suffix: remove.rows > 0 ? ` ${remove.rows}` : "",
      variant: remove.rows > 0 ? "danger" : "neutral",
      appearance: remove.rows > 0 ? "outlined" : "plain",
      keep: 8,
    }),
    refreshTool(actions),
    ...(merge
      ? [
          {
            id: "final",
            slot: (
              <>
                <wa-switch
                  id="merged-rows"
                  size="s"
                  checked={merge.on}
                  onInput={(e) => merge.set((e.target as WaSwitch).checked)}
                >
                  FINAL
                </wa-switch>
                <wa-tooltip for="merged-rows">
                  Show the rows merged, as SELECT … FINAL reads them: slower on a large table.
                </wa-tooltip>
              </>
            ),
          },
        ]
      : []),
    actions.export,
    toolOf("import", "Import", faFileImport, actions.import, {
      keep: 2,
      why: actions.import.why || "a CSV or JSON file",
    }),
    ...(fill
      ? [
          toolOf("test-data", "Generate test data…", faFlaskVial, fill, {
            place: "more",
            why: fill.why || "made-up rows, added to this table",
          }),
        ]
      : []),
    ...(undoes
      ? [
          {
            id: "undo-commit",
            label: "Undo commit",
            icon: faArrowRotateLeft,
            place: "more" as const,
            disabled: !last || undo.stage.isPending,
            why: last
              ? "stage the opposite changes for review"
              : "Nothing committed here since you connected",
            ...(earlier.length > 0
              ? {
                  choices: undo.undoable.map((c) => ({
                    id: c.undoId,
                    label: choiceLabel(c),
                    onSelect: () => undo.stage.mutate(c),
                  })),
                }
              : { onSelect: () => last && undo.stage.mutate(last) }),
          },
        ]
      : []),
    // A bar with no room for the condition has none for the count's own button.
    ...(count && !filter
      ? [
          {
            id: "count",
            label: "Count exactly",
            icon: faHashtag,
            place: "more" as const,
            disabled: count.busy,
            why: "the count is an estimate",
            onSelect: count.run,
          },
        ]
      : []),
  ];
}

/** rowsCommands are the palette's for the rows of a table: on names it. goTo is a file's way to a row by its number. */
export function rowsCommands(actions: RowsActions, on: string, goTo?: () => void): Command[] {
  const { insert, refresh, undo, fill, count, clear } = actions;
  const last = undo.undoable[0];
  const offer = (
    id: string,
    label: string,
    icon: IconDefinition | undefined,
    run: () => void,
    keywords?: string,
    detail = on,
  ): Command => ({
    id: `rows:${id}`,
    group: "This table's rows",
    label,
    detail,
    icon,
    keywords,
    run,
  });
  return [
    ...(goTo ? [offer("go-to", "Go to row…", faHashtag, goTo, "line number jump", "Ctrl+G")] : []),
    ...(insert.why === "" ? [offer("insert", "Insert a row", faPlus, insert.run, "add new")] : []),
    offer("refresh", "Refresh rows", faArrowsRotate, refresh.run, "reload read again"),
    ...(last
      ? [
          offer(
            "undo-commit",
            `Undo commit of ${on}`,
            faArrowRotateLeft,
            () => undo.stage.mutate(last),
            "revert put back old values",
            `${committedLabel(last.count)} at ${timeOf(last.at)}`,
          ),
        ]
      : []),
    ...(actions.import.why === ""
      ? [offer("import", "Import a file…", faFileImport, actions.import.run, "csv json load")]
      : []),
    ...(fill?.why === ""
      ? [
          offer(
            "test-data",
            "Generate test data…",
            faFlaskVial,
            fill.run,
            "mock fake seed dummy sample fill rows",
          ),
        ]
      : []),
    ...(clear
      ? [
          offer(
            "clear",
            "Clear filters",
            faFilterCircleXmark,
            clear,
            "where condition show every row",
          ),
        ]
      : []),
    ...(count ? [offer("count", "Count exactly", faHashtag, count.run)] : []),
    ...(actions.export.choices ?? []).map((choice) =>
      offer(
        `export:${choice.id}`,
        `Export: ${choice.label}`,
        choice.icon,
        choice.onSelect,
        "save copy rows",
      ),
    ),
  ];
}

/** RowsTotal is how many rows there are, and where that is an estimate the button that counts them. */
export function RowsTotal({ total, count }: { total: RowCount; count: RowsActions["count"] }) {
  return (
    <>
      <span className="rows-total">
        <strong>
          {total.exact || total.counting ? "" : "~"}
          {formatCount(total.value)}
          {total.counting && "+"}
        </strong>{" "}
        {total.value === 1n ? "row" : "rows"}
      </span>
      {count && !total.counting && (
        <wa-button size="s" appearance="plain" loading={count.busy} onClick={count.run}>
          count exactly
        </wa-button>
      )}
    </>
  );
}
