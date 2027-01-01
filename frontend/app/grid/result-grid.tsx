import "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import type WaDataGrid from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import type {
  DataGridColumn,
  DataGridRequest,
  DataGridResponse,
} from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import {
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type Ref,
} from "react";

import { Busy } from "~/components/feedback";
import { gridDrawn, useAdoptedSheet } from "./adopted-sheet";
import { cellSheet, rowClass, type GridRow } from "./cells";
import { Pager, type PageDrawn, type PageRef, type RowTotal } from "./pager";

export interface CellRef {
  row: GridRow;
  col: number;
  rowIndex: number;
}

export interface ResultGridHandle {
  grid(): WaDataGrid | null;
}

export interface ResultGridProps {
  ref?: Ref<ResultGridHandle>;
  columns: DataGridColumn[];
  rows?: GridRow[];
  dataSource?: (request: DataGridRequest) => Promise<DataGridResponse>;
  /** count is how many rows a dataSource's caller holds, which sizes the columns to the first of them drawn. */
  count?: number;
  paginate?: boolean;
  pageSize?: number;
  pageSizeOptions?: number[];
  /** total is the rows a grid that pages counts through. Its pager is drawn once the count is known. */
  total?: RowTotal | null;
  selectable?: boolean;
  label: string;
  /** pagerEnd is drawn in the pager after its controls. */
  pagerEnd?: ReactNode;
  /** locked holds the pager on the page drawn: nothing more can be read. */
  locked?: boolean;
  /** empty fills the grid when it has no rows, in place of "No rows.": what the state is and what ends it. */
  empty?: ReactNode;
  /** failure covers the grid while the rows it would show could not be read. */
  failure?: ReactNode;
  onCellClick?: (cell: CellRef) => void;
  onCellContextMenu?: (cell: CellRef, event: MouseEvent) => void;
  onSelectionChange?: (keys: string[]) => void;
  /** rowKey is the field that names a row to the grid, which a selection holds: a row's index unless it is given. */
  rowKey?: "__i" | "__id";
}

interface CellDetail {
  column: string;
  value: unknown;
  row: GridRow;
  index: number;
  originalEvent?: MouseEvent;
}

function colOf(detail: CellDetail): number {
  return Number(detail.column.slice(1));
}

/** A read shorter than this shows no busy bar: one that flickers says nothing. */
const BUSY_AFTER_MS = 120;

const PAGE_SIZE_OPTIONS = [25, 50, 100, 250, 500, 1000];

/**
 * ResultGrid wraps wa-data-grid: it fills its container, its pager at its foot however few the rows, styles cell
 * content, says a read is under way, and maps grid events to cells.
 */
export function ResultGrid({
  ref,
  columns,
  rows,
  dataSource,
  count,
  paginate,
  pageSize,
  pageSizeOptions = PAGE_SIZE_OPTIONS,
  total,
  selectable,
  label,
  pagerEnd,
  locked,
  empty,
  failure,
  onCellClick,
  onCellContextMenu,
  onSelectionChange,
  rowKey = "__i",
}: ResultGridProps) {
  const host = useRef<HTMLDivElement>(null);
  const grid = useRef<WaDataGrid>(null);
  const handlers = useRef({ onCellClick, onCellContextMenu, onSelectionChange });
  handlers.current = { onCellClick, onCellContextMenu, onSelectionChange };
  const [busy, setBusy] = useState(false);
  const [filtered, setFiltered] = useState(false);
  const reading = useRef(0);
  // asked is the page of the newest read and drawn the page whose rows landed last: the grid itself moves to a
  // page when it is asked for.
  const [asked, setAsked] = useState<PageRef | null>(null);
  const [drawn, setDrawn] = useState<PageDrawn | null>(null);
  const newest = useRef(0);

  useImperativeHandle(ref, () => ({ grid: () => grid.current }));
  useAdoptedSheet(grid, cellSheet);

  const source = useMemo(
    () =>
      dataSource &&
      (async (request: DataGridRequest) => {
        reading.current += 1;
        newest.current += 1;
        const read = newest.current;
        const page = { page: request.page, pageSize: request.pageSize };
        setAsked(page);
        const timer = window.setTimeout(() => setBusy(reading.current > 0), BUSY_AFTER_MS);
        // The grid shows its no-results slot, not its empty one, while a column of its own is filtered.
        setFiltered(request.filters.length > 0);
        try {
          const response = await dataSource(request);
          if (read === newest.current) {
            setDrawn({ ...page, rows: response.rows.length });
          }
          return response;
        } finally {
          window.clearTimeout(timer);
          reading.current -= 1;
          if (reading.current === 0) {
            setBusy(false);
          }
        }
      }),
    [dataSource],
  );

  // The grid's height is its container's, by the stylesheet. Columns are sized to their content once rows have
  // rendered, which also covers a grid that starts inside a hidden tab panel.
  const sized = useRef(false);
  const rowCount = rows?.length ?? count ?? 0;
  useEffect(() => {
    sized.current = false;
  }, [columns]);
  useEffect(() => {
    const container = host.current;
    const g = grid.current;
    if (!container || !g || rowCount === 0) {
      return;
    }
    let frame = 0;
    const autoSize = (attempt: number) => {
      if (sized.current || container.clientHeight === 0) {
        return;
      }
      if (g.shadowRoot?.querySelector('[part~="row"]')) {
        sized.current = true;
        g.autoSizeColumns();
        return;
      }
      if (attempt < 30) {
        frame = requestAnimationFrame(() => autoSize(attempt + 1));
      }
    };
    const size = () => autoSize(0);
    const observer = new ResizeObserver(size);
    observer.observe(container);
    void gridDrawn(g).then(size);
    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
    };
  }, [columns, rowCount > 0]);

  // A count made apart from a read, an exact one in place of an estimate, is the grid's too: its last page moves.
  const counted = total?.rows;
  useEffect(() => {
    if (grid.current && counted !== undefined) {
      grid.current.total = counted;
    }
  }, [counted]);

  return (
    <div ref={host} className="grid-fill grid-host" data-busy={busy} aria-busy={busy}>
      <wa-data-grid
        ref={(el: WaDataGrid | null) => {
          grid.current = el;
        }}
        label={label}
        className="results"
        appearance="plain"
        size="s"
        row-key={rowKey}
        columns={columns}
        {...(source ? { dataSource: source } : { data: rows ?? [] })}
        paginate={paginate ?? false}
        page-size={pageSize ?? 25}
        selectable={selectable ? "multiple" : "none"}
        rowClass={(row) => rowClass(row as GridRow)}
        resizable
        pinnable
        with-column-menu
        onwa-cell-click={(e) => {
          const detail = (e as CustomEvent<CellDetail>).detail;
          // A file's row number is no cell of it.
          if (Number.isNaN(colOf(detail))) {
            return;
          }
          handlers.current.onCellClick?.({
            row: detail.row,
            col: colOf(detail),
            rowIndex: detail.row.__i,
          });
        }}
        onwa-cell-contextmenu={(e) => {
          if (!handlers.current.onCellContextMenu) {
            return;
          }
          e.preventDefault();
          const detail = (e as CustomEvent<CellDetail>).detail;
          if (Number.isNaN(colOf(detail))) {
            return;
          }
          handlers.current.onCellContextMenu(
            { row: detail.row, col: colOf(detail), rowIndex: detail.row.__i },
            detail.originalEvent ?? (e as unknown as MouseEvent),
          );
        }}
        onwa-row-select={(e) => {
          const keys = (e as CustomEvent<{ selectedKeys: (string | number)[] }>).detail
            .selectedKeys;
          handlers.current.onSelectionChange?.(keys.map(String));
        }}
        onwa-filter-change={(e) => {
          if (!source) {
            setFiltered((e.target as WaDataGrid).filters.length > 0);
          }
        }}
      >
        <div slot={filtered ? "no-results" : "empty"} className="grid-empty" role="row">
          <div role="gridcell" className="grid-empty-cell">
            {empty ?? <span className="text-quiet">No rows.</span>}
          </div>
        </div>
        <div slot="loading" className="grid-loading">
          {busy && <Busy>Loading rows…</Busy>}
        </div>
      </wa-data-grid>
      {paginate && total && asked && drawn && (drawn.rows > 0 || drawn.page > 0) && (
        <Pager
          drawn={drawn}
          total={total}
          asked={asked}
          sizes={pageSizeOptions}
          end={pagerEnd}
          locked={locked}
          onPage={(page) => {
            if (grid.current) {
              grid.current.page = page;
            }
          }}
          onPageSize={(pageSize) => {
            if (grid.current) {
              grid.current.pageSize = pageSize;
              grid.current.page = 0;
            }
          }}
        />
      )}
      {failure !== undefined && failure !== null && failure !== false && (
        <div className="grid-cover">{failure}</div>
      )}
    </div>
  );
}
