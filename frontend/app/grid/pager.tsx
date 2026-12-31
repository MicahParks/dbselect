import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/pagination/pagination.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/spinner/spinner.js";
import type WaPagination from "@awesome.me/webawesome-pro/dist/components/pagination/pagination.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { type ReactNode, useEffect, useRef } from "react";

import { formatCount } from "~/lib/text";

/** RowTotal is how many rows a grid pages through, and whether the database only estimated them. */
export interface RowTotal {
  rows: number;
  estimated: boolean;
  /** counting is a file still being read, with the rows found so far. */
  counting?: boolean;
}

/** PageRef is a page by its number, from zero, and its size. */
export interface PageRef {
  page: number;
  pageSize: number;
}

/** PageDrawn is the page whose rows a grid shows: a page asked for is not drawn until its rows land. */
export interface PageDrawn extends PageRef {
  rows: number;
}

/** pageRange says which rows a drawn page holds, and of how many: "26–50 of ~1,200". */
export function pageRange(drawn: PageDrawn, total: RowTotal): string {
  const of = `of ${total.estimated ? "~" : ""}${formatCount(total.rows)}${total.counting ? "+ · counting…" : ""}`;
  if (drawn.rows === 0) {
    return `0 ${of}`;
  }
  const first = drawn.page * drawn.pageSize + 1;
  return `${formatCount(first)}–${formatCount(first + drawn.rows - 1)} ${of}`;
}

interface PagerProps {
  drawn: PageDrawn;
  total: RowTotal;
  /** asked is the page the grid was last asked for, which the controls show while its rows are read. */
  asked: PageRef;
  sizes: number[];
  /** end is drawn after the controls. */
  end?: ReactNode;
  /** locked offers no other page. */
  locked?: boolean;
  onPage: (page: number) => void;
  onPageSize: (pageSize: number) => void;
}

/**
 * Pager is the foot of a grid that pages: the rows drawn and of how many, the page size, and the pages. It is the
 * app's, not wa-data-grid's own, which words its range from the page asked for before that page's rows land, leaves
 * the counts unformatted, and cannot say that a count is an estimate.
 */
export function Pager({ drawn, total, asked, sizes, end, locked, onPage, onPageSize }: PagerProps) {
  const pages = useRef<WaPagination>(null);
  // The control moves itself at a press. A grid that lands on another page, its last, moves it back.
  useEffect(() => {
    if (pages.current) {
      pages.current.page = asked.page + 1;
    }
  });
  return (
    <div className="pager">
      <span className="pager-range">
        {total.counting && <wa-spinner></wa-spinner>}
        {pageRange(drawn, total)}
      </span>
      {sizes.length > 1 && !locked && (
        <wa-select
          className="inline-label pager-size"
          label="Rows per page"
          size="s"
          value={String(asked.pageSize)}
          onInput={(e) => onPageSize(Number((e.target as WaSelect).value))}
        >
          {sizes.map((size) => (
            <wa-option key={size} value={String(size)}>
              {formatCount(size)}
            </wa-option>
          ))}
        </wa-select>
      )}
      {end}
      {!locked && (
        <wa-pagination
          ref={(el: WaPagination | null) => {
            pages.current = el;
          }}
          className="pager-pages"
          label="Pages"
          appearance="plain"
          // The last page is not known until the count ends.
          with-edges={!total.counting}
          sibling-count={1}
          total={total.rows}
          page-size={asked.pageSize}
          page={asked.page + 1}
          onwa-page-change={(e) => onPage((e.target as WaPagination).page - 1)}
        />
      )}
    </div>
  );
}
