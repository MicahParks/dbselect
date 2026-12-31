import type { MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import type { ChartPicture } from "~/chart/chart-view";
import type { ImageSize } from "~/chart/image";
import { columnsDrawn, specOf } from "~/chart/spec";
import type { Chart } from "~/gen/dbselect/v1/chart_pb";
import type { RunChartResponse } from "~/gen/dbselect/v1/chart_service_pb";
import { TileState, type ExportTileSchema } from "~/gen/dbselect/v1/dashboard_service_pb";
import { TileSize } from "~/gen/dbselect/v1/dashboard_pb";

export type ExportedTile = MessageInitShape<typeof ExportTileSchema>;

/** pictureSize is how large each tile's chart is drawn for the file, whatever size its window gives it. */
export const pictureSize: Record<TileSize, ImageSize> = {
  [TileSize.UNSPECIFIED]: { width: 560, height: 360 },
  [TileSize.WIDE]: { width: 960, height: 380 },
  [TileSize.TALL]: { width: 560, height: 640 },
  [TileSize.LARGE]: { width: 960, height: 640 },
};

/** ShownRun is a tile's run as the screen shows it. */
export interface ShownRun {
  /** data is the last run that gave rows, and error the last one's refusal, which the tile shows instead. */
  data: RunChartResponse | undefined;
  error: unknown;
  dataUpdatedAt: number;
  errorUpdatedAt: number;
}

/** tileStateOf is what a tile shows: chart is undefined while the list loads, and null once the chart is gone. */
export function tileStateOf(
  chart: Chart | null | undefined,
  run: Pick<ShownRun, "data" | "error">,
): TileState {
  if (chart === null) {
    return TileState.GONE;
  }
  if (run.error) {
    return TileState.FAILED;
  }
  return chart && run.data ? TileState.READ : TileState.UNSPECIFIED;
}

/**
 * exportTileOf is a tile for the file, as the screen shows it: of a run's result, only the columns its chart draws,
 * since a reader of the file sees every column in it and the dashboard shows no other.
 */
export async function exportTileOf(
  title: string,
  size: TileSize,
  chart: Chart | null | undefined,
  run: ShownRun,
  picture: () => Promise<ChartPicture> | undefined,
): Promise<ExportedTile> {
  const state = tileStateOf(chart, run);
  const tile = { title, size, state, sql: chart?.sql ?? "" };
  if (state === TileState.FAILED) {
    return { ...tile, time: timestampFromMs(run.errorUpdatedAt) };
  }
  if (state !== TileState.READ || !run.data) {
    return tile;
  }
  const { result, rowCount } = run.data;
  const columns = result?.columns ?? [];
  const drawn = columnsDrawn(specOf(chart?.spec), columns);
  const made = await picture();
  const bytes = async (image?: Blob) => new Uint8Array((await image?.arrayBuffer()) ?? []);
  return {
    ...tile,
    time: timestampFromMs(run.dataUpdatedAt),
    light: await bytes(made?.light),
    dark: await bytes(made?.dark),
    description: made?.description,
    notes: made?.notes,
    result: {
      columns: drawn.map((i) => columns[i]!),
      rows: (result?.rows ?? []).map((row) => ({ cells: drawn.map((i) => row.cells[i]!) })),
    },
    rowCount,
  };
}
