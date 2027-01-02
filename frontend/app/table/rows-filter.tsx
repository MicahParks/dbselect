import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faFilterCircleXmark } from "@fortawesome/sharp-solid-svg-icons/faFilterCircleXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import type { CellClass } from "~/gen/dbselect/v1/result_pb";
import { equalTo, type NamedColumn } from "~/lib/condition";
import { engineText } from "~/lib/engine";
import { typed } from "~/lib/events";
import { documentKey, documentEqual, matchLiteral, quoteIdent } from "~/lib/syntax";

/**
 * Condition is the words of the rows' condition box: a WHERE clause, a filter document on MongoDB, or a key
 * pattern on Redis and Valkey.
 */
interface Condition {
  label: string;
  prefix: string;
  placeholder: string;
}

const whereClause: Condition = {
  label: "WHERE clause",
  prefix: "WHERE",
  placeholder: "column_name = 'example'",
};

const filterDocument: Condition = {
  label: "Filter document",
  prefix: "FILTER",
  placeholder: '{status: "shipped"}',
};

/** keyPattern is a key pattern's box, which a cell's menu filters by on the key alone. */
export const keyPattern: Condition = {
  label: "Key pattern",
  prefix: "MATCH",
  placeholder: "key pattern: user:*",
};

/** conditionBox is the box an engine's rows are read under. */
export function conditionBox(engine: Engine): Condition {
  const words = engineText(engine);
  return words.keyPattern ? keyPattern : words.extendedJSON ? filterDocument : whereClause;
}

/**
 * narrowed is a condition with a cell's value added to it, in the box's own language: a key pattern of the value
 * alone, a filter document joined by $and, or a WHERE clause joined by AND. An undefined value is a field that the row
 * lacks. It is undefined where the value is one no condition finds.
 */
export function narrowed(
  engine: Engine,
  box: Condition,
  current: string,
  column: NamedColumn,
  value: string | null | undefined,
  is?: CellClass,
): string | undefined {
  if (box === keyPattern) {
    return matchLiteral(value ?? "");
  }
  if (box === filterDocument) {
    const added = `{${documentKey(column.name)}: ${documentEqual(column.dataType ?? "", value ?? null)}}`;
    return current
      ? `{$and: [${current.startsWith("{") ? current : `{${current}}`}, ${added}]}`
      : added;
  }
  const added =
    value === null || value === undefined
      ? `${quoteIdent(engine, column.name)} IS ${value === undefined && engine === Engine.DYNAMODB ? "MISSING" : "NULL"}`
      : equalTo(engine, column, value, is);
  if (!current || added === undefined) {
    return added;
  }
  return `${/\bor\b/i.test(current) ? `(${current})` : current} AND ${added}`;
}

/**
 * withLines is the box's text after typing in it, with the line breaks it had, which a box of one line leaves out of
 * what it shows and gives back.
 */
export function withLines(before: string, typed: string): string {
  const shown = before.replace(/[\r\n]/g, "");
  if (shown === before) {
    return typed;
  }
  const most = Math.min(shown.length, typed.length);
  let head = 0;
  while (head < most && shown[head] === typed[head]) {
    head++;
  }
  let tail = 0;
  while (tail < most - head && shown.at(-1 - tail) === typed.at(-1 - tail)) {
    tail++;
  }
  const at = [...before.matchAll(/[^\r\n]/g)].map((m) => m.index);
  const from = head === shown.length ? before.length : at[head]!;
  const to = tail === 0 ? before.length : at[shown.length - tail]!;
  return before.slice(0, from) + typed.slice(head, typed.length - tail) + before.slice(to);
}

/**
 * RowsFilter is the rows' condition box: what is typed, its word marked while it is the condition the rows are read
 * under, and ahead of it how many filters are on, with the way to clear them all.
 */
export function RowsFilter({
  box,
  where,
  condition,
  filters,
  disabled,
  onType,
  onApply,
  onClear,
}: {
  box: Condition;
  /** where is the box's text as typed. */
  where: string;
  /** condition is the one the rows are read under. */
  condition: string;
  /** filters counts the condition and the columns' own filters. */
  filters: number;
  disabled?: boolean;
  onType: (where: string) => void;
  /** onApply reads the rows under next, or under what is typed. */
  onApply: (next?: string) => void;
  onClear: () => void;
}) {
  const clearId = useId();
  return (
    <form
      className="rows-filter"
      data-applied={condition !== ""}
      onSubmit={(e) => {
        e.preventDefault();
        onApply();
      }}
    >
      {filters > 0 && (
        <>
          <wa-button
            id={clearId}
            size="s"
            appearance="plain"
            className="rows-filter-clear pop"
            onClick={onClear}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faFilterCircleXmark} />
            </span>
            <span className="wa-visually-hidden">Clear filters</span>
            <span aria-hidden="true">{filters}</span>
          </wa-button>
          <wa-tooltip for={clearId}>
            {filters === 1 ? "1 filter is" : `${filters} filters are`} on. Clear{" "}
            {filters === 1 ? "it" : "them"} to show every row.
          </wa-tooltip>
        </>
      )}
      <wa-input
        size="s"
        className="mono-value label-hidden"
        label={box.label}
        placeholder={box.placeholder}
        value={where}
        disabled={disabled}
        with-clear
        onInput={(e) => onType(withLines(where, typed(e)))}
        onwa-clear={() => onApply("")}
      >
        <span slot="start" className="rows-filter-prefix">
          {box.prefix}
        </span>
      </wa-input>
      <wa-button
        size="s"
        type="submit"
        appearance="outlined"
        disabled={disabled}
        variant={where.trim() === condition ? "neutral" : "brand"}
      >
        Apply
      </wa-button>
    </form>
  );
}
