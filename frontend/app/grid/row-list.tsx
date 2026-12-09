import { type KeyboardEvent, useEffect, useRef } from "react";

import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { boolText, cellAbsence, cellEdited, cellText, type GridRow } from "./cells";
import type { ViewerCell } from "./cell-viewer";

/** The longest value the row's list draws whole: a list item is one line, and the cell itself shows the rest. */
const LISTED = 160;

/** listed is a cell's text as the row's list writes it: a boolean as the grid does, the rest as it is. */
function listed(category: TypeCategory, text: string | null): string | null {
  return category === TypeCategory.BOOL && text !== null ? boolText(text) : text;
}

/**
 * RowList is the opened cell's row, a column a line, the opened one marked: picking another opens it. A listbox,
 * so the arrow keys walk the row.
 */
export function RowList({
  cell,
  row,
  onPick,
  labelledBy,
}: {
  cell: ViewerCell;
  row: GridRow;
  onPick: (col: number) => void;
  labelledBy: string;
}) {
  const list = useRef<HTMLUListElement>(null);
  const focused = useRef(false);
  useEffect(() => {
    if (focused.current) {
      list.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
    }
  }, [cell.col]);
  const walk = (event: KeyboardEvent<HTMLUListElement>) => {
    const last = cell.columns.length - 1;
    const to =
      event.key === "ArrowDown"
        ? Math.min(cell.col + 1, last)
        : event.key === "ArrowUp"
          ? Math.max(cell.col - 1, 0)
          : event.key === "Home"
            ? 0
            : event.key === "End"
              ? last
              : -1;
    if (to < 0) {
      return;
    }
    event.preventDefault();
    onPick(to);
  };
  return (
    <section className="cell-row">
      <h3 id={labelledBy} className="eyebrow">
        This row
      </h3>
      <ul
        ref={list}
        role="listbox"
        aria-labelledby={labelledBy}
        className="cell-row-list"
        onKeyDown={walk}
        onFocus={() => (focused.current = true)}
        onBlur={() => (focused.current = false)}
      >
        {cell.columns.map((c, i) => {
          const value = listed(c.category, cellText(row, i));
          return (
            <li
              key={i}
              role="option"
              aria-selected={i === cell.col}
              tabIndex={i === cell.col ? 0 : -1}
              className={"cell-row-item" + (cellEdited(row, i) ? " cell-row-edited" : "")}
              onClick={() => onPick(i)}
            >
              <span className="cell-row-name truncate">{c.name}</span>
              {value === null ? (
                <span className="cell-row-value cell-row-null">{cellAbsence(row, i)}</span>
              ) : (
                <span className="cell-row-value truncate">
                  {value.length > LISTED ? `${value.slice(0, LISTED)}…` : value}
                </span>
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
