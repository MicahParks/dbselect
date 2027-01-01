import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import { faArrowDown } from "@fortawesome/sharp-solid-svg-icons/faArrowDown";
import { faArrowUp } from "@fortawesome/sharp-solid-svg-icons/faArrowUp";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faChartSimple } from "@fortawesome/sharp-solid-svg-icons/faChartSimple";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faGripDotsVertical } from "@fortawesome/sharp-solid-svg-icons/faGripDotsVertical";
import { faLinkSlash } from "@fortawesome/sharp-solid-svg-icons/faLinkSlash";
import { faUpRightAndDownLeftFromCenter } from "@fortawesome/sharp-solid-svg-icons/faUpRightAndDownLeftFromCenter";
import { faUpRightFromSquare } from "@fortawesome/sharp-solid-svg-icons/faUpRightFromSquare";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useImperativeHandle, useMemo, useRef, type DragEvent, type Ref } from "react";
import { Link, useNavigate } from "react-router";

import { ChartSkeleton, ChartView, type ChartViewHandle } from "~/chart/chart-view";
import { cellsOf, specOf } from "~/chart/spec";
import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import type { Chart } from "~/gen/dbselect/v1/chart_pb";
import type { TileSize } from "~/gen/dbselect/v1/dashboard_pb";
import type { ResultSet } from "~/gen/dbselect/v1/result_pb";
import { drawn } from "~/chart/saved-tab";
import { unclaimedOf } from "~/lib/claims";
import { selectedValue } from "~/lib/events";
import { isFileId } from "~/lib/folder";
import { useChartRun } from "~/lib/kept";
import { useWorkspace } from "~/workspace/context";
import { chartHref } from "~/workspace/store";
import { exportTileOf, pictureSize, type ExportedTile } from "./export";
import { tileSizeName, tileSizeText, tileSizes, type TileSpec } from "./layout";

/** TileChange is what a tile's menu asks of the dashboard. */
export type TileChange = { size: TileSize } | { move: -1 | 1 } | { remove: true };

/** TileHandle gives a tile as it is shown now, for a file of the dashboard. */
export interface TileHandle {
  exported(): Promise<ExportedTile>;
}

/**
 * Tile is one chart on a dashboard: its title, linking to its tab, its menu, a grip to drag it by, and the chart
 * drawn from its run. chart is undefined while the list loads, and null once the chart is gone.
 */
export function Tile({
  tile,
  chart,
  first,
  last,
  freshWaits,
  refetchInterval,
  dropping,
  dragging,
  flash,
  onChange,
  onClaim,
  onDragStart,
  onDragOver,
  onDrop,
  onDragEnd,
  ref,
}: {
  tile: TileSpec;
  chart: Chart | null | undefined;
  first: boolean;
  last: boolean;
  /** freshWaits holds a file's chart that was never run here, on a dashboard whose file gained it. */
  freshWaits: boolean;
  refetchInterval: number | false;
  dropping: boolean;
  /** dragging is this tile while it is carried. */
  dragging: boolean;
  /** flash marks the tile that was just moved or resized. */
  flash: boolean;
  onChange: (change: TileChange) => void;
  /** onClaim shows the statement of a chart whose author is not known, for the customer to say whose it is. */
  onClaim: () => void;
  onDragStart: () => void;
  onDragOver: () => void;
  onDrop: () => void;
  onDragEnd: () => void;
  ref?: Ref<TileHandle>;
}) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const article = useRef<HTMLElement>(null);
  const view = useRef<ChartViewHandle>(null);
  const title = chart?.title ?? (chart === null ? "A chart that is gone" : "Loading…");
  const readable = !!chart && drawn(chart.file, chart.sql !== "");
  const {
    run,
    waiting,
    start: runNow,
  } = useChartRun(chart, connection.id, {
    enabled: readable,
    freshWaits,
    refetchInterval,
  });
  const unclaimed = unclaimedOf(run.error);
  useImperativeHandle(ref, () => ({
    exported: () =>
      exportTileOf(title, tile.size, chart, run, () =>
        view.current?.picture(pictureSize[tile.size]),
      ),
  }));
  const start = (event: DragEvent) => {
    event.dataTransfer.effectAllowed = "move";
    event.dataTransfer.setData("text/plain", tile.chartId);
    if (article.current) {
      event.dataTransfer.setDragImage(article.current, 16, 16);
    }
    onDragStart();
  };
  const open = () => {
    if (chart) {
      store.openChart(chart.id, chart.title);
      void navigate(chartHref(connection.id, chart.id));
    }
  };
  const classes = [
    "tile",
    "panel",
    dropping && "dropping",
    dragging && "dragging",
    flash && "flash",
  ]
    .filter(Boolean)
    .join(" ");
  return (
    <article
      ref={article}
      className={classes}
      data-size={tileSizeName[tile.size]}
      data-busy={run.isFetching}
      aria-label={title}
      aria-busy={run.isFetching}
      onDragOver={(event) => {
        event.preventDefault();
        event.dataTransfer.dropEffect = "move";
        onDragOver();
      }}
      onDrop={(event) => {
        event.preventDefault();
        onDrop();
      }}
    >
      <header className="tile-header">
        {/* Dragging is the mouse's way; Move earlier and later in the menu are the keyboard's and a finger's. */}
        <span
          className="tile-grip"
          draggable
          title="Drag to move"
          aria-hidden="true"
          onDragStart={start}
          onDragEnd={onDragEnd}
        >
          <FontAwesomeIcon icon={faGripDotsVertical} />
        </span>
        {chart ? (
          <Link
            to={chartHref(connection.id, chart.id)}
            className="tile-title truncate"
            onClick={() => store.openChart(chart.id, chart.title)}
          >
            {chart.title}
          </Link>
        ) : (
          <span className="tile-title truncate text-quiet">{title}</span>
        )}
        {chart && !chart.saved && <span className="chip chip-highlight">unsaved</span>}
        <wa-dropdown
          placement="bottom-end"
          onwa-select={(e) => {
            const value = selectedValue(e);
            if (value.startsWith("size:")) {
              onChange({ size: Number(value.slice(5)) as TileSize });
            } else if (value === "earlier" || value === "later") {
              onChange({ move: value === "earlier" ? -1 : 1 });
            } else if (value === "remove") {
              onChange({ remove: true });
            } else if (value === "open") {
              open();
            } else if (value === "run") {
              runNow();
            }
          }}
        >
          <wa-button slot="trigger" size="s" appearance="plain">
            <FontAwesomeIcon icon={faEllipsisVertical} />
            <span className="wa-visually-hidden">Tile of {title}</span>
          </wa-button>
          <wa-dropdown-item value="open" disabled={!chart}>
            <FontAwesomeIcon slot="icon" icon={faUpRightFromSquare} fixedWidth />
            Open the chart
          </wa-dropdown-item>
          <wa-dropdown-item value="run" disabled={!readable}>
            <FontAwesomeIcon slot="icon" icon={faArrowsRotate} fixedWidth />
            Run this chart again
          </wa-dropdown-item>
          <wa-divider></wa-divider>
          <wa-dropdown-item value="">
            <FontAwesomeIcon slot="icon" icon={faUpRightAndDownLeftFromCenter} fixedWidth />
            Size
            <span slot="details" className="text-quiet">
              {tileSizeText[tile.size]}
            </span>
            {tileSizes.map((size) => (
              <wa-dropdown-item
                key={size}
                slot="submenu"
                type="checkbox"
                value={`size:${size}`}
                checked={size === tile.size}
              >
                {tileSizeText[size]}
              </wa-dropdown-item>
            ))}
          </wa-dropdown-item>
          <wa-dropdown-item value="earlier" disabled={first}>
            <FontAwesomeIcon slot="icon" icon={faArrowUp} fixedWidth />
            Move earlier
          </wa-dropdown-item>
          <wa-dropdown-item value="later" disabled={last}>
            <FontAwesomeIcon slot="icon" icon={faArrowDown} fixedWidth />
            Move later
          </wa-dropdown-item>
          <wa-divider></wa-divider>
          <wa-dropdown-item value="remove" variant="danger">
            <FontAwesomeIcon slot="icon" icon={faXmark} fixedWidth />
            Remove from the dashboard
          </wa-dropdown-item>
        </wa-dropdown>
      </header>
      <div className="tile-body">
        {chart === undefined && <Waiting />}
        {chart === null && (
          <EmptyState
            icon={faLinkSlash}
            title={isFileId(tile.chartId) ? "This chart's file is gone" : "This chart was deleted"}
            actions={
              <wa-button size="s" appearance="outlined" onClick={() => onChange({ remove: true })}>
                Remove its tile
              </wa-button>
            }
          >
            {isFileId(tile.chartId) ? (
              <>
                There is no <span className="mono file-line">{tile.chartId}</span> in the folder.
              </>
            ) : (
              "Remove its tile, then save the dashboard."
            )}
          </EmptyState>
        )}
        {chart &&
          (!readable ? (
            <ErrorCallout
              title="This chart's file cannot be read"
              error={new Error(chart.file?.problem)}
            />
          ) : waiting ? (
            <EmptyState
              icon={faFileCode}
              title="Its statement changed on disk"
              actions={
                <>
                  <wa-button size="s" appearance="outlined" onClick={runNow}>
                    Run it
                  </wa-button>
                  <wa-button size="s" appearance="plain" onClick={open}>
                    Open the chart
                  </wa-button>
                </>
              }
            >
              It is not one you ran here, so it was not run.
            </EmptyState>
          ) : unclaimed === "waits" ? (
            <EmptyState
              icon={faFileCode}
              title="Is its statement yours?"
              actions={
                <wa-button size="s" appearance="outlined" onClick={onClaim}>
                  See the statement…
                </wa-button>
              }
            >
              It was saved before dbSelect noted who wrote one, so it has not run.
            </EmptyState>
          ) : run.error ? (
            <ErrorCallout
              title={
                unclaimed
                  ? "The statement failed as the connection's AI login"
                  : "The chart's statement failed"
              }
              error={run.error}
              onRetry={() => void run.refetch()}
              retrying={run.isFetching}
            >
              {unclaimed && (
                <wa-button size="s" appearance="plain" onClick={onClaim}>
                  Is it yours?
                </wa-button>
              )}
            </ErrorCallout>
          ) : !run.data ? (
            <Waiting />
          ) : (
            <TileChart chart={chart} result={run.data.result} view={view} />
          ))}
      </div>
    </article>
  );
}

function Waiting() {
  return (
    <>
      <ChartSkeleton />
      <span className="wa-visually-hidden" role="status">
        Running the chart's statement…
      </span>
    </>
  );
}

/** TileChart draws a tile's chart from its run, or says the statement returned nothing to draw. */
function TileChart({
  chart,
  result,
  view,
}: {
  chart: Chart;
  result: ResultSet | undefined;
  view: Ref<ChartViewHandle>;
}) {
  const spec = useMemo(() => specOf(chart.spec), [chart.spec]);
  const columns = useMemo(() => result?.columns ?? [], [result]);
  const cells = useMemo(() => cellsOf(result?.rows ?? []), [result]);
  if (cells.length === 0) {
    return (
      <EmptyState icon={faChartSimple} title="No rows">
        The chart's statement returned none.
      </EmptyState>
    );
  }
  return (
    <ChartView
      ref={view}
      title={chart.title}
      spec={spec}
      columns={columns}
      cells={cells}
      untitled
    />
  );
}
