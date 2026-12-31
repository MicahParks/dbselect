import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faSliders } from "@fortawesome/sharp-solid-svg-icons/faSliders";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import { ErrorCallout } from "~/components/error-callout";
import type { DataTable, DataTableResult } from "~/gen/dbselect/v1/data_compare_pb";
import { countOf, formatCount } from "~/lib/text";
import { running } from "~/tools/lifecycle";
import { pairName } from "./data-plan";
import { standing } from "./data-run";
import {
  countOfKind,
  KINDS,
  LISTED,
  kindTicked,
  setKind,
  setTables,
  tableTicked,
  type Kind,
  type Ticked,
} from "./data-selection";
import type { DataCompare, DataState } from "./data-store";
import { type FileSides, sidesOf } from "./files";
import { kindMarks, Mark } from "./mark";
import { TableNotes } from "./pair-item";
import { RowsView } from "./rows-view";

/** CHANGED ends the refusal of a file that is no longer as it was opened. */
const CHANGED = "since it was opened";

/** where ends a kind's box for assistive technology: "1 insert into plans". */
const where: Record<Kind, string> = { insert: "into", update: "of", delete: "from" };

/** Asides says what of a file is compared with nothing: keys of several rows, and rows the target cannot hold. */
function Asides({ result }: { result: DataTableResult | undefined }) {
  const repeated = countOfKind(result, "repeated");
  const skipped = countOfKind(result, "skipped");
  return (
    <>
      {repeated > 0 && (
        <span className="chip chip-danger">{countOf(repeated, "repeated key")}</span>
      )}
      {skipped > 0 && (
        <span className="chip chip-warning">{countOf(skipped, "row")} not compared</span>
      )}
    </>
  );
}

/** settle draws a box as what it stands over is now ticked: the element turned itself as it was pressed. */
function settle(box: WaCheckbox, ticked: Ticked) {
  box.checked = ticked === "all";
  box.indeterminate = ticked === "some";
}

interface ItemProps {
  store: DataCompare;
  state: DataState;
  /** place is the table's in the compare. */
  place: number;
}

/** foundWords says what is found of a kind between two files, which no sync writes: "3 only in orders". */
function foundWords(table: DataTable, files: FileSides, kind: Kind, count: number): string {
  const sides = sidesOf(table, files);
  return `${formatCount(count)} ${kind === "update" ? "different" : `only in ${kind === "insert" ? sides.source : sides.target}`}`;
}

/**
 * TableItem is one table whose rows differ: a box over all of it, a box for each kind of row with its exact
 * count, the rows the two sides share, and what a sync of it will meet. Its rows open under it.
 */
export function TableItem({
  store,
  state,
  place,
  held,
  files,
}: ItemProps & {
  files: FileSides;
  /** held is a compare the server keeps: only then are its rows listed and checked. */
  held: boolean;
}) {
  const rowsId = useId();
  const { run, selection } = state;
  const table = run.tables[place]!;
  const result = run.results[place];
  const name = pairName(table);
  const ticked = tableTicked(selection, run, place);
  const kinds = KINDS.filter((kind) => countOfKind(result, kind) > 0);
  const listed = LISTED.filter((kind) => countOfKind(result, kind) > 0);
  // Nothing is checked of a file: it is never written.
  const boxes = held && !files.target;
  const frozen = running(state.sync);
  // The table's box ticks what a sync adds or changes, never what it deletes: with none of that, it has no use.
  const safe = (["insert", "update"] as const).some(
    (kind) => kindTicked(selection, run, place, kind) !== "off",
  );
  const open = held && state.rows[place] !== undefined;
  const toggle = () => {
    const { [place]: shown, ...rest } = state.rows;
    store.set({ rows: shown === undefined ? { ...rest, [place]: listed[0]! } : rest });
  };
  return (
    <li className="diff-group">
      <div className="diff table-row">
        {boxes && (
          <wa-checkbox
            size="s"
            checked={ticked === "all"}
            indeterminate={ticked === "some"}
            disabled={frozen || !safe}
            onInput={(e) => {
              // The box ticks what is safe; with that ticked already, it unticks them all.
              const on = setTables(selection, [place], true);
              const next =
                ticked === "all" || tableTicked(on, run, place) === ticked
                  ? setTables(selection, [place], false)
                  : on;
              settle(e.target as WaCheckbox, tableTicked(next, run, place));
              store.check(next);
            }}
          >
            <span className="wa-visually-hidden">Every insert and update of {name}</span>
          </wa-checkbox>
        )}
        {held ? (
          <wa-button
            size="s"
            appearance="plain"
            className="table-name"
            aria-expanded={open}
            aria-controls={open ? rowsId : undefined}
            onClick={toggle}
          >
            <span slot="start">
              <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
            </span>
            <span className="wa-visually-hidden">Rows of </span>
            <span className="diff-object mono">{name}</span>
          </wa-button>
        ) : (
          <span className="diff-object mono table-name">{name}</span>
        )}
        <span className="table-kinds">
          {kinds.map((kind) => {
            const now = kindTicked(selection, run, place, kind);
            const words = (
              <span className="diff-name">
                <Mark action={kindMarks[kind]} />
                <span>
                  {files.target ? (
                    foundWords(table, files, kind, countOfKind(result, kind))
                  ) : (
                    <>
                      {countOf(countOfKind(result, kind), kind)}
                      <span className="wa-visually-hidden">
                        {" "}
                        {where[kind]} {name}
                      </span>
                    </>
                  )}
                </span>
              </span>
            );
            // Nothing is checked of a compare until the server holds it: until then a kind is its count alone.
            return boxes ? (
              <wa-checkbox
                key={kind}
                size="s"
                checked={now === "all"}
                indeterminate={now === "some"}
                disabled={frozen || now === "off"}
                onInput={(e) => {
                  const next = setKind(selection, place, kind, now !== "all");
                  settle(e.target as WaCheckbox, kindTicked(next, run, place, kind));
                  store.check(next);
                }}
              >
                {words}
              </wa-checkbox>
            ) : (
              <span key={kind}>{words}</span>
            );
          })}
        </span>
        <Asides result={result} />
        <span className="diff-text text-quiet table-same">
          {formatCount(result?.same ?? 0n)} the same
        </span>
        {!files.target && <TableNotes table={table} result={result} />}
      </div>
      {open && <RowsView id={rowsId} store={store} state={state} place={place} files={files} />}
    </li>
  );
}

/**
 * FailedItem is a table that was not compared to its end, with why in the database's own words, and the way to
 * what answers it: its key's columns, or its narrowing.
 */
export function FailedItem({
  state,
  place,
  onFix,
  onReopen,
}: Omit<ItemProps, "store"> & {
  /** onReopen reads the files again as they are on disk now, and compares them. */
  onReopen?: () => void;
  /** onFix opens the table's narrowing among the tables to compare. */
  onFix: (place: number) => void;
}) {
  const table = state.run.tables[place]!;
  const result = state.run.results[place];
  const name = pairName(table);
  return (
    <li className="diff-group">
      <div className="diff table-row">
        <span className="diff-object mono">{name}</span>
        <div className="table-failure">
          <ErrorCallout
            title={
              result?.keyError
                ? `The key of ${name} does not name one row`
                : `${name} could not be compared`
            }
            error={new Error(result?.error)}
            details={result?.refusal}
          >
            {onReopen && result?.error.endsWith(CHANGED) && (
              <>
                <span className="callout-next">
                  No result is shown: it would mix what was read with what was not.
                </span>
                <wa-button size="s" appearance="outlined" onClick={onReopen}>
                  <span slot="start">
                    <FontAwesomeIcon icon={faArrowsRotate} />
                  </span>
                  Open it again and compare
                </wa-button>
              </>
            )}
            <wa-button size="s" appearance="outlined" onClick={() => onFix(place)}>
              <span slot="start">
                <FontAwesomeIcon icon={faSliders} />
              </span>
              {result?.keyError ? "Pick other key columns" : "Change its narrowing"}
            </wa-button>
          </ErrorCallout>
        </div>
      </div>
    </li>
  );
}

/** QuietItem is a table with nothing to do about it: one whose rows are the same, or one not read yet. */
export function QuietItem({ state, place }: Omit<ItemProps, "store">) {
  const { run } = state;
  const table = run.tables[place]!;
  const result = run.results[place];
  const at = standing(run, place);
  return (
    <li className="diff-group">
      <div className="diff table-row" data-off="true">
        <span className="diff-name">
          <span className="diff-object mono">{pairName(table)}</span>
        </span>
        <span className="diff-text text-quiet">
          {result
            ? `${countOf(Number(result.same), "row")} the same`
            : at === "reading"
              ? `reading: ${formatCount(run.reading?.sourceRows ?? 0n)} of the source's rows, ${formatCount(run.reading?.targetRows ?? 0n)} of the target's`
              : running(run)
                ? "waiting"
                : "not compared"}
        </span>
      </div>
    </li>
  );
}
