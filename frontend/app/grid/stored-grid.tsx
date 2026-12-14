import type WaDataGrid from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import type { DataGridRequest } from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import { useCallback, useEffect, useImperativeHandle, useMemo, useRef, type Ref } from "react";

import { TypeCategory, type ResultColumn } from "~/gen/dbselect/v1/result_pb";
import { gridColumns, type GridRow } from "./cells";
import { ResultGrid, type CellRef, type ResultGridHandle } from "./result-grid";
import type { ResultRows, RowSort } from "./result-rows";

/** STORED_PAGE is how many of a stored result's rows the grid holds at a time: more are a page on. */
export const STORED_PAGE = 10_000;

/** A sorted result that is still arriving is sorted again this often at most, and no more often than a sort takes. */
const RESORT_MS = 500;

const pageSizes = [STORED_PAGE];

function sortOf(sort: { id: string; desc: boolean }[], columns: ResultColumn[]): RowSort[] {
  return sort.flatMap(({ id, desc }) => {
    const col = Number(id.slice(1));
    const column = columns[col];
    return column ? [{ col, desc, numeric: column.category === TypeCategory.NUMBER }] : [];
  });
}

/** shownRows are a stored result's rows as its grid orders them: all of them, or the ones of the keys given. */
export function shownRows(
  rows: ResultRows,
  columns: ResultColumn[],
  grid: WaDataGrid | null | undefined,
  keys?: number[],
): GridRow[] {
  const order = rows.order(sortOf(grid?.getState().sort ?? [], columns));
  if (!keys) {
    return rows.page(0, rows.length, order);
  }
  const picked = new Set(keys);
  const out: GridRow[] = [];
  for (let i = 0; i < rows.length; i++) {
    const index = order ? order[i]! : i;
    if (picked.has(index)) {
      out.push(rows.at(index)!);
    }
  }
  return out;
}

/**
 * StoredGrid draws a result's rows from their store, a page of them at a time, so the grid never holds more than
 * a page however many the result keeps: it reads its page again while rows arrive for it, and past it only the
 * count moves. A result of one page has no pager. It sorts every row, not the page.
 */
export function StoredGrid({
  ref,
  rows,
  kept,
  settled,
  columns,
  label,
  onCellClick,
  onCellContextMenu,
}: {
  ref?: Ref<ResultGridHandle>;
  rows: ResultRows;
  /** kept is how many rows the store holds now: it changes as they arrive, where the store does not. */
  kept: number;
  /** settled is a result no more rows arrive for. */
  settled: boolean;
  columns: ResultColumn[];
  label: string;
  onCellClick?: (cell: CellRef) => void;
  onCellContextMenu?: (cell: CellRef, event: MouseEvent) => void;
}) {
  const inner = useRef<ResultGridHandle>(null);
  useImperativeHandle(ref, () => ({ grid: () => inner.current?.grid() ?? null }));
  const defs = useMemo(
    () => gridColumns(columns, { sortable: true, filterable: false }),
    [columns],
  );
  const total = useMemo(() => ({ rows: kept, estimated: false }), [kept]);
  /** served is what the grid last read: how many rows the store held, whether they were sorted, and how long it took. */
  const served = useRef({ rows, length: -1, sorted: false, at: 0, took: 0 });

  const dataSource = useCallback(
    (request: DataGridRequest) => {
      const start = performance.now();
      const sort = sortOf(request.sort, columns);
      const first = request.page * STORED_PAGE;
      const page = rows.page(first, first + STORED_PAGE, rows.order(sort));
      const at = performance.now();
      served.current = { rows, length: rows.length, sorted: sort.length > 0, at, took: at - start };
      return Promise.resolve({ rows: page, total: rows.length });
    },
    [rows, columns],
  );

  useEffect(() => {
    const grid = inner.current?.grid();
    const last = served.current;
    if (!grid || last.rows !== rows || last.length === kept) {
      return;
    }
    if (last.sorted) {
      if (settled || performance.now() - last.at > Math.max(RESORT_MS, last.took * 4)) {
        grid.reload();
      }
    } else if (last.length < (grid.page + 1) * STORED_PAGE) {
      grid.reload();
    }
  }, [rows, kept, settled]);

  return (
    <ResultGrid
      ref={inner}
      label={label}
      columns={defs}
      dataSource={dataSource}
      count={kept}
      paginate={kept > STORED_PAGE}
      pageSize={STORED_PAGE}
      pageSizeOptions={pageSizes}
      total={total}
      selectable
      onCellClick={onCellClick}
      onCellContextMenu={onCellContextMenu}
    />
  );
}
