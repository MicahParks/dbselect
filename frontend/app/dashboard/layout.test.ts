import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DashboardRefresh, DashboardSchema, TileSize } from "~/gen/dbselect/v1/dashboard_pb";
import {
  added,
  dashboardKey,
  moved,
  refreshMs,
  removed,
  resized,
  sameTiles,
  type TileSpec,
} from "./layout";

const tiles: TileSpec[] = [
  { chartId: "a", size: TileSize.UNSPECIFIED },
  { chartId: "b", size: TileSize.WIDE },
  { chartId: "c", size: TileSize.LARGE },
];

const ids = (t: TileSpec[]) => t.map((tile) => tile.chartId).join("");

describe("moved", () => {
  const cases: Record<string, { from: number; to: number; want: string }> = {
    "earlier by one": { from: 1, to: 0, want: "bac" },
    "later by one": { from: 1, to: 2, want: "acb" },
    "the first to the end": { from: 0, to: 2, want: "bca" },
    "the last to the start": { from: 2, to: 0, want: "cab" },
    "onto itself": { from: 1, to: 1, want: "abc" },
    "past the start": { from: 0, to: -1, want: "abc" },
    "past the end": { from: 2, to: 3, want: "abc" },
    "a tile that is not there": { from: 5, to: 0, want: "abc" },
  };
  for (const [name, c] of Object.entries(cases)) {
    it(name, () => {
      expect(ids(moved(tiles, c.from, c.to))).toBe(c.want);
    });
  }

  it("keeps each tile's size", () => {
    expect(moved(tiles, 2, 0)[0]).toEqual({ chartId: "c", size: TileSize.LARGE });
  });
});

describe("the tiles", () => {
  it("resizes one tile alone", () => {
    expect(resized(tiles, 0, TileSize.TALL).map((t) => t.size)).toEqual([
      TileSize.TALL,
      TileSize.WIDE,
      TileSize.LARGE,
    ]);
  });

  it("removes one", () => {
    expect(ids(removed(tiles, 1))).toBe("ac");
  });

  it("adds a chart once, small, at the end", () => {
    expect(added(tiles, "d").at(-1)).toEqual({ chartId: "d", size: TileSize.UNSPECIFIED });
    expect(added(tiles, "b")).toBe(tiles);
  });

  it("compares order and size", () => {
    expect(sameTiles(tiles, [...tiles])).toBe(true);
    expect(sameTiles(tiles, moved(tiles, 0, 1))).toBe(false);
    expect(sameTiles(tiles, resized(tiles, 0, TileSize.WIDE))).toBe(false);
    expect(sameTiles(tiles, removed(tiles, 2))).toBe(false);
  });
});

describe("refreshMs", () => {
  it("is off by default and each interval otherwise", () => {
    expect(refreshMs(DashboardRefresh.UNSPECIFIED)).toBe(false);
    expect(refreshMs(DashboardRefresh.THIRTY_SECONDS)).toBe(30_000);
    expect(refreshMs(DashboardRefresh.ONE_HOUR)).toBe(3_600_000);
  });
});

describe("dashboardKey", () => {
  it("follows every field the tab edits", () => {
    const make = ({
      title = "Sales",
      saved = false,
      refresh = DashboardRefresh.UNSPECIFIED,
      tiles = [{ chartId: "a" }],
    }: {
      title?: string;
      saved?: boolean;
      refresh?: DashboardRefresh;
      tiles?: { chartId: string }[];
    } = {}) =>
      create(DashboardSchema, {
        id: "d",
        title,
        saved,
        refresh,
        tiles,
        createTime: { seconds: 1n },
      });
    const key = dashboardKey(make());
    expect(dashboardKey(make())).toBe(key);
    expect(dashboardKey(make({ title: "Sales by region" }))).not.toBe(key);
    expect(dashboardKey(make({ saved: true }))).not.toBe(key);
    expect(dashboardKey(make({ refresh: DashboardRefresh.ONE_HOUR }))).not.toBe(key);
    expect(dashboardKey(make({ tiles: [] }))).not.toBe(key);
  });
});
