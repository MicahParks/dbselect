import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faFilterSlash } from "@fortawesome/sharp-solid-svg-icons/faFilterSlash";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faSquare } from "@fortawesome/sharp-solid-svg-icons/faSquare";
import { faSquareCheck } from "@fortawesome/sharp-solid-svg-icons/faSquareCheck";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { UseQueryResult } from "@tanstack/react-query";
import { useEffect, useId, useMemo, useRef } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { unfinished, useDump } from "~/dump/model";
import { overCut } from "~/dump/over-cut";
import type { ListDataTablesResponse } from "~/gen/dbselect/v1/dbselect_service_pb";
import { formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import {
  compareSpecs,
  isIncluded,
  rowsToRead,
  setIncluded,
  shownPairs,
  type Pair,
} from "./data-plan";
import type { DataCompare, DataState, Sides } from "./data-store";
import { FilterField } from "./filter-field";
import { countPairs } from "./files";
import type { Frame } from "./frame";
import { PairItem } from "./pair-item";

/**
 * DataSetup is a data compare before it reads a row: the pairs of tables, each to compare or not, with what
 * narrows it folded under it, and the button that starts the compare. Listing the tables reads no row of them.
 */
export function DataSetup({
  frame,
  store,
  state,
  listing,
  pairs,
  sides,
  structureHref,
  onEvery,
}: {
  frame: Frame;
  store: DataCompare;
  state: DataState;
  listing: UseQueryResult<ListDataTablesResponse>;
  /** pairs are the listed pairs, of the one table where the compare is of one alone. */
  pairs: Pair[];
  sides: Sides;
  structureHref: string | undefined;
  /** onEvery widens a compare of one table to every table. */
  onEvery: () => void;
}) {
  const { narrowing, included, needle, folds, run } = state;
  const { table } = frame.comparison;
  const filed = frame.files.source || frame.files.target;
  const compareId = useId();
  const list = useRef<HTMLUListElement>(null);
  const shown = useMemo(() => shownPairs(pairs, needle), [pairs, needle]);
  const chosen = pairs.filter((pair) => isIncluded(pair, included));
  const able = pairs.filter((pair) => pair.why === "").length;
  const estimate = rowsToRead(chosen.map((pair) => pair.table));
  // A narrowing just changed is still being read: what is listed is not yet what would be compared.
  const reading = listing.isFetching;
  const held = run.phase !== "idle";
  const { connection } = useWorkspace();
  const sourceDump = useDump(frame.source);
  const targetDump = useDump(connection);
  const unread = unfinished(sourceDump) || unfinished(targetDump);
  const why =
    chosen.length === 0
      ? "Check a table to compare it"
      : reading
        ? "The tables are being read again"
        : unread;
  const start = () =>
    overCut([frame.source, connection], "compare", () =>
      store.compare(sides, compareSpecs(pairs, narrowing, included)),
    );
  const check = (on: boolean) => store.set({ included: setIncluded(shown, included, on) });
  const filtered = needle.trim() !== "";

  // A pair sent here to be fixed is the one to see.
  const first = folds[0];
  useEffect(() => {
    if (first !== undefined) {
      list.current
        ?.querySelector(`[data-pair="${CSS.escape(first)}"]`)
        ?.scrollIntoView({ block: "nearest" });
    }
  }, [first, listing.isPending]);

  const items: ToolbarItem[] = [
    {
      id: "filter",
      grow: true,
      basis: 9,
      slot: (
        <FilterField
          label="Filter the tables"
          placeholder="Filter by table…"
          value={needle}
          onChange={(next) => store.set({ needle: next })}
        />
      ),
    },
    {
      id: "all",
      label: "Check all",
      icon: faSquareCheck,
      why: `Compare every table${filtered ? " shown" : ""} that can be compared`,
      onSelect: () => check(true),
    },
    {
      id: "none",
      label: "Check none",
      icon: faSquare,
      why: filtered ? "Untick every table shown" : "Untick every table",
      onSelect: () => check(false),
    },
    {
      id: "reload",
      label: "Read the tables again",
      icon: faArrowsRotate,
      place: "more",
      why: "List both schemas' tables, columns, and keys as they are now",
      disabled: reading,
      onSelect: () => void listing.refetch(),
    },
  ];

  useCommands((): Command[] => [
    ...(why === ""
      ? [
          {
            id: "data:compare",
            group: "This compare",
            label: `Compare ${countPairs(chosen.length, frame.files)}`,
            detail: `${frame.sourceName} → ${frame.targetName}`,
            icon: faPlay,
            keywords: "rows data diff start run",
            run: start,
          },
        ]
      : []),
    {
      id: "data:all",
      group: "This compare",
      label: "Check all tables",
      icon: faSquareCheck,
      keywords: "tick select include",
      run: () => check(true),
    },
    {
      id: "data:none",
      group: "This compare",
      label: "Check no table",
      icon: faSquare,
      keywords: "untick clear exclude",
      run: () => check(false),
    },
    ...(held
      ? [
          {
            id: "data:results",
            group: "This compare",
            label: "Back to the results",
            icon: faTableRows,
            keywords: "differences rows compare",
            run: () => store.set({ editing: false }),
          },
        ]
      : []),
    ...(table === undefined
      ? []
      : [
          {
            id: "data:every",
            group: "This compare",
            label: "Compare every table",
            detail: frame.targetName,
            icon: faTableRows,
            keywords: "all schema widen",
            run: onEvery,
          },
        ]),
  ]);

  return (
    <>
      <Toolbar
        label="Tables to compare"
        items={items}
        end={
          listing.data && (
            <span role="status">
              {chosen.length} of {able} checked
            </span>
          )
        }
      />
      {table !== undefined && !frame.files.target && (
        <p className="pane-note data-scope">
          <span>
            Only <b className="mono">{table}</b> is listed.
          </span>
          <wa-button size="s" appearance="plain" onClick={onEvery}>
            Compare every table
          </wa-button>
        </p>
      )}
      {frame.same && !filed && (
        <p className="pane-note">
          The source and the target are one schema, so each table is paired with itself. Pair a
          table with another one, under Narrow, to compare the two.
        </p>
      )}
      <div className="pane-scroll compare-scroll" tabIndex={-1}>
        {listing.isPending ? (
          <div className="pane-state compare-reading">
            <Busy>
              Listing the tables of {frame.sourceName} and {frame.targetName}…
            </Busy>
            <div className="compare-skeleton" aria-hidden="true">
              {Array.from({ length: 6 }, (_, i) => (
                <wa-skeleton key={i} effect="sheen"></wa-skeleton>
              ))}
            </div>
          </div>
        ) : listing.error ? (
          <ErrorCallout
            title="The tables could not be listed"
            error={listing.error}
            onRetry={() => void listing.refetch()}
            retrying={listing.isFetching}
          >
            {Object.keys(narrowing).length > 0 && (
              <wa-button
                size="s"
                appearance="outlined"
                onClick={() => store.set({ narrowing: {}, folds: [] })}
              >
                Clear the narrowing
              </wa-button>
            )}
          </ErrorCallout>
        ) : pairs.length === 0 ? (
          <EmptyState
            icon={faTableRows}
            title={table === undefined ? "No table to compare" : `No table ${table}`}
            actions={
              table !== undefined && (
                <wa-button appearance="outlined" onClick={onEvery}>
                  Compare every table
                </wa-button>
              )
            }
          >
            {table === undefined
              ? `Neither ${frame.sourceName} nor ${frame.targetName} has a table.`
              : `${frame.targetName} has no table of that name.`}
          </EmptyState>
        ) : shown.length === 0 ? (
          <EmptyState
            icon={faFilterSlash}
            title="No table matches"
            actions={
              <wa-button appearance="outlined" onClick={() => store.set({ needle: "" })}>
                Clear the filter
              </wa-button>
            }
          >
            None of the {countPairs(pairs.length, frame.files)} names “{needle.trim()}”.
          </EmptyState>
        ) : (
          <ul ref={list} className="diff-list" aria-label="Tables to compare">
            {shown.map((pair) => (
              <PairItem
                key={pair.id}
                pair={pair}
                store={store}
                state={state}
                tables={listing.data?.tables ?? []}
                structureHref={structureHref}
                files={frame.files}
              />
            ))}
          </ul>
        )}
      </div>
      <section className="compare-bar" aria-label="What is compared">
        <div className="compare-strip">
          <strong className="compare-count">
            {chosen.length === 0
              ? frame.files.target && !frame.files.tables
                ? "No file checked"
                : "No table checked"
              : `${countPairs(chosen.length, frame.files)} to compare`}
          </strong>
          {chosen.length > 0 && (
            <span className="compare-why">
              {estimate === undefined
                ? chosen.length === 1
                  ? "Every row of it is read, on both sides."
                  : "Every row of each is read."
                : `About ${formatCount(estimate)} rows to read.`}
            </span>
          )}
          <span className="compare-space"></span>
          {held && (
            <wa-button size="s" appearance="outlined" onClick={() => store.set({ editing: false })}>
              Back to the results
            </wa-button>
          )}
          <wa-button
            id={compareId}
            size="s"
            variant="brand"
            className="cta"
            disabled={why !== ""}
            onClick={start}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPlay} />
            </span>
            Compare{" "}
            {chosen.length === 0
              ? frame.files.target && !frame.files.tables
                ? "files"
                : "tables"
              : countPairs(chosen.length, frame.files)}
          </wa-button>
          <wa-tooltip for={compareId}>
            {why ||
              `Read every row of ${chosen.length === 1 ? "it" : "them"} on both sides. Nothing is written.`}
          </wa-tooltip>
        </div>
      </section>
    </>
  );
}
