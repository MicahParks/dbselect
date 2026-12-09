import {
  DashboardRefresh,
  TileSize,
  type Dashboard,
  type Tile,
} from "~/gen/dbselect/v1/dashboard_pb";

/** TileSpec is one tile as the dashboard's tab holds it while it is arranged. */
export interface TileSpec {
  chartId: string;
  size: TileSize;
}

export const tileSizes = [TileSize.UNSPECIFIED, TileSize.WIDE, TileSize.TALL, TileSize.LARGE];

export const tileSizeText: Record<TileSize, string> = {
  [TileSize.UNSPECIFIED]: "Small",
  [TileSize.WIDE]: "Wide",
  [TileSize.TALL]: "Tall",
  [TileSize.LARGE]: "Large",
};

/** tileSizeName is a size as the grid's CSS names it. */
export const tileSizeName: Record<TileSize, string> = {
  [TileSize.UNSPECIFIED]: "small",
  [TileSize.WIDE]: "wide",
  [TileSize.TALL]: "tall",
  [TileSize.LARGE]: "large",
};

export const refreshes = [
  DashboardRefresh.UNSPECIFIED,
  DashboardRefresh.THIRTY_SECONDS,
  DashboardRefresh.ONE_MINUTE,
  DashboardRefresh.FIVE_MINUTES,
  DashboardRefresh.FIFTEEN_MINUTES,
  DashboardRefresh.ONE_HOUR,
];

export const refreshText: Record<DashboardRefresh, string> = {
  [DashboardRefresh.UNSPECIFIED]: "Off",
  [DashboardRefresh.THIRTY_SECONDS]: "Every 30 seconds",
  [DashboardRefresh.ONE_MINUTE]: "Every minute",
  [DashboardRefresh.FIVE_MINUTES]: "Every 5 minutes",
  [DashboardRefresh.FIFTEEN_MINUTES]: "Every 15 minutes",
  [DashboardRefresh.ONE_HOUR]: "Every hour",
};

/** refreshMs is how often a refresh runs the tiles again, or false for never. */
export function refreshMs(refresh: DashboardRefresh): number | false {
  switch (refresh) {
    case DashboardRefresh.THIRTY_SECONDS:
      return 30_000;
    case DashboardRefresh.ONE_MINUTE:
      return 60_000;
    case DashboardRefresh.FIVE_MINUTES:
      return 300_000;
    case DashboardRefresh.FIFTEEN_MINUTES:
      return 900_000;
    case DashboardRefresh.ONE_HOUR:
      return 3_600_000;
    default:
      return false;
  }
}

/** dashboardKey changes whenever what the server holds of a dashboard does. */
export function dashboardKey(d: Dashboard): string {
  return JSON.stringify([d.id, d.title, d.refresh, d.saved, tilesOf(d.tiles)]);
}

export function tilesOf(tiles: Tile[]): TileSpec[] {
  return tiles.map((t) => ({ chartId: t.chartId, size: t.size }));
}

/** moved is the tiles with the one at from taken to the place of the one at to. */
export function moved(tiles: TileSpec[], from: number, to: number): TileSpec[] {
  const tile = tiles[from];
  if (tile === undefined || to < 0 || to >= tiles.length || from === to) {
    return tiles;
  }
  const rest = tiles.filter((_, i) => i !== from);
  return [...rest.slice(0, to), tile, ...rest.slice(to)];
}

export function resized(tiles: TileSpec[], index: number, size: TileSize): TileSpec[] {
  return tiles.map((t, i) => (i === index ? { ...t, size } : t));
}

export function removed(tiles: TileSpec[], index: number): TileSpec[] {
  return tiles.filter((_, i) => i !== index);
}

/** added is the tiles with a small one of the chart at the end, unless the chart has one. */
export function added(tiles: TileSpec[], chartId: string): TileSpec[] {
  if (tiles.some((t) => t.chartId === chartId)) {
    return tiles;
  }
  return [...tiles, { chartId, size: TileSize.UNSPECIFIED }];
}

export function sameTiles(a: TileSpec[], b: TileSpec[]): boolean {
  return (
    a.length === b.length && a.every((t, i) => t.chartId === b[i]?.chartId && t.size === b[i]?.size)
  );
}
