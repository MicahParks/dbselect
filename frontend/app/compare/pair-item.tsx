import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { faBolt } from "@fortawesome/sharp-solid-svg-icons/faBolt";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import type { DataTable, DataTableResult } from "~/gen/dbselect/v1/data_compare_pb";
import { countOf, formatCount, listOf } from "~/lib/text";
import { factsOf, isIncluded, narrowOf, notCompared, pairName, type Pair } from "./data-plan";
import type { DataCompare, DataState } from "./data-store";
import { editNotes, NoteItems, sourceNotes } from "./excel-notes";
import type { FileSides } from "./files";
import { PairFold } from "./pair-fold";

/** rowsText is the planners' estimate of each side's rows, where they gave one. */
function rowsText(table: DataTable): string {
  const side = (rows: number) => (rows < 0 ? "" : `~${formatCount(Math.round(rows))}`);
  const source = side(table.sourceRows);
  const target = side(table.targetRows);
  if (source !== "" && target !== "") {
    return source === target ? `${source} rows` : `${source} → ${target} rows`;
  }
  return source !== "" ? `${source} rows in the source` : target !== "" ? `${target} rows` : "";
}

/**
 * TableNotes say what a sync of a table's rows will meet: what cannot be written to it, its triggers, and once
 * it is compared the columns that keep less than the source's values have.
 */
export function TableNotes({ table, result }: { table: DataTable; result?: DataTableResult }) {
  const triggers = table.targetTriggers;
  const rounded = result?.rounded ?? [];
  const noSync = table.noSyncReason || (result?.noSyncReason ?? "");
  const excel = [...sourceNotes(table), ...editNotes(table, result)];
  if (
    excel.length === 0 &&
    triggers.length === 0 &&
    rounded.length === 0 &&
    noSync === "" &&
    table.noInsertReason === ""
  ) {
    return null;
  }
  return (
    <ul className="data-notes">
      {noSync !== "" && (
        <li>
          <span className="chip chip-danger">no sync</span>
          <span>Its rows are compared and none is written: {noSync}.</span>
        </li>
      )}
      <NoteItems notes={excel} />
      {table.noInsertReason !== "" && (
        <li>
          <span className="chip chip-warning">no insert</span>
          <span>No row is inserted into it: {table.noInsertReason}.</span>
        </li>
      )}
      {rounded.map((column) => (
        <li key={column.column}>
          <span className="chip chip-warning">rounded</span>
          <span>
            <span className="mono">{column.column}</span> keeps less than{" "}
            {countOf(Number(column.values), "value of the source has", "values of the source have")}
            : each is compared, and written, as the target keeps it.
          </span>
        </li>
      ))}
      {triggers.length > 0 && (
        <li>
          <span className="chip">
            <FontAwesomeIcon icon={faBolt} />
            {countOf(triggers.length, "trigger")}
          </span>
          <span>
            <span className="mono">{listOf(triggers)}</span>{" "}
            {triggers.length === 1 ? "fires" : "fire"} as a sync writes its rows: dbSelect never
            disables a trigger.
          </span>
        </li>
      )}
    </ul>
  );
}

/** sameKey reports a key the customer picked, which the pair's chip says already. */
function sameKey(used: readonly string[], picked: readonly string[]) {
  return used.length === picked.length && used.every((column, i) => column === picked[i]);
}

/**
 * PairItem is one pair of tables before a compare: its box, its key, the planners' row estimates, what a sync of
 * it will meet, and in chips what narrows it. The narrowing itself is folded under it.
 */
export function PairItem({
  pair,
  store,
  state,
  tables,
  structureHref,
  files,
}: {
  pair: Pair;
  store: DataCompare;
  state: DataState;
  /** tables are every pair listed, which a table is paired from by hand. */
  tables: readonly DataTable[];
  /** structureHref is the compare's structure view, where its two engines are one. */
  structureHref: string | undefined;
  files: FileSides;
}) {
  const fold = useId();
  const { table, id, why } = pair;
  const name = pairName(table);
  const open = state.folds.includes(id);
  const narrow = narrowOf(state.narrowing, table);
  const skipped = notCompared(table).length;
  const rows = rowsText(table);
  const toggle = () =>
    store.set({ folds: open ? state.folds.filter((f) => f !== id) : [...state.folds, id] });
  const paired = table.source !== "" && table.target !== "";
  return (
    <li className="diff-group" data-pair={id}>
      <div className="diff pair" data-off={why === "" ? undefined : "true"}>
        <wa-checkbox
          size="s"
          checked={isIncluded(pair, state.included)}
          disabled={why !== ""}
          onInput={(e) =>
            store.set({
              included: { ...state.included, [id]: (e.target as WaCheckbox).checked },
            })
          }
        >
          <span className="diff-name">
            <span className="wa-visually-hidden">Compare </span>
            <span className="diff-object mono">{name}</span>
          </span>
        </wa-checkbox>
        {why !== "" && <span className="diff-reason pair-why">Not compared: {why}.</span>}
        {table.key.length > 0 && !sameKey(table.key, narrow.key) && (
          <span className="diff-text text-quiet">
            key <span className="mono">{table.key.join(", ")}</span>
          </span>
        )}
        {rows !== "" && <span className="diff-text text-quiet pair-rows">{rows}</span>}
        {factsOf(narrow).map((fact) => (
          <span key={fact} className="chip chip-name">
            {fact}
          </span>
        ))}
        {paired && skipped > 0 && (
          <span className="chip chip-warning">{countOf(skipped, "column")} not compared</span>
        )}
        <wa-button
          size="s"
          appearance="plain"
          className="diff-more"
          aria-expanded={open}
          aria-controls={open ? fold : undefined}
          onClick={toggle}
        >
          <span slot="start">
            <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
          </span>
          {table.needsKey
            ? "Pick the key"
            : paired
              ? files.target
                ? "How it is compared"
                : "Narrow"
              : "Pair a table"}
          <span className="wa-visually-hidden">
            {table.needsKey ? " of " : paired ? " " : " with "}
            {name}
          </span>
        </wa-button>
        {!files.target && <TableNotes table={table} />}
      </div>
      {open && (
        <PairFold
          id={fold}
          pair={pair}
          narrow={narrow}
          store={store}
          state={state}
          tables={tables}
          structureHref={structureHref}
          files={files}
        />
      )}
    </li>
  );
}
