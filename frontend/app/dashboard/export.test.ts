import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { describe, expect, it, vi } from "vitest";

import { ChartSchema, ChartType } from "~/gen/dbselect/v1/chart_pb";
import { RunChartResponseSchema } from "~/gen/dbselect/v1/chart_service_pb";
import { TileState } from "~/gen/dbselect/v1/dashboard_service_pb";
import { TileSize } from "~/gen/dbselect/v1/dashboard_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { exportTileOf, tileStateOf } from "./export";

const chart = create(ChartSchema, {
  title: "Revenue",
  sql: "SELECT region, email, revenue FROM ledger",
  spec: { type: ChartType.BAR, x: "region", y: ["revenue"] },
});
const data = create(RunChartResponseSchema, {
  result: {
    columns: [
      { name: "region", category: TypeCategory.TEXT },
      { name: "email", category: TypeCategory.TEXT },
      { name: "revenue", category: TypeCategory.NUMBER },
    ],
    rows: [{ cells: [{ text: "North" }, { text: "ada@example.com" }, { isNull: true }] }],
  },
  rowCount: 5000n,
});
const run = { data, error: null, dataUpdatedAt: Date.UTC(2026, 2, 4, 5, 6, 7), errorUpdatedAt: 0 };
const picture = async () => ({
  light: new Blob(["light"]),
  dark: new Blob(["dark"]),
  description: "A bar chart",
  notes: ["One value is left out."],
});

describe("tileStateOf", () => {
  it.each([
    ["a chart with rows is read", chart, { data, error: null }, TileState.READ],
    ["one with none yet waits", chart, { data: undefined, error: null }, TileState.UNSPECIFIED],
    [
      "one the list has not named yet waits",
      undefined,
      { data, error: null },
      TileState.UNSPECIFIED,
    ],
    [
      "one whose last run failed is failed, whatever it read before",
      chart,
      { data, error: new Error("no") },
      TileState.FAILED,
    ],
    ["one deleted is gone", null, { data, error: null }, TileState.GONE],
  ])("%s", (_, c, r, want) => {
    expect(tileStateOf(c, r)).toBe(want);
  });
});

describe("exportTileOf", () => {
  it("holds the columns the chart draws alone, when they were read, and how many rows there were", async () => {
    const tile = await exportTileOf("Revenue", TileSize.WIDE, chart, run, picture);
    expect(tile.result).toMatchObject({
      columns: [{ name: "region" }, { name: "revenue" }],
      rows: [{ cells: [{ text: "North" }, { isNull: true }] }],
    });
    expect(JSON.stringify(tile.result)).not.toContain("ada@example.com");
    expect(timestampDate(tile.time as Timestamp).getTime()).toBe(run.dataUpdatedAt);
    expect(tile.rowCount).toBe(5000n);
    expect(new TextDecoder().decode(tile.light)).toBe("light");
    expect(new TextDecoder().decode(tile.dark)).toBe("dark");
    expect(tile.notes).toEqual(["One value is left out."]);
  });

  it("holds nothing of a chart whose last run failed", async () => {
    const draw = vi.fn(picture);
    const failed = {
      ...run,
      error: new Error('relation "ledger" does not exist'),
      errorUpdatedAt: 1000,
    };
    const tile = await exportTileOf("Revenue", TileSize.WIDE, chart, failed, draw);
    expect(tile).toEqual({
      title: "Revenue",
      size: TileSize.WIDE,
      state: TileState.FAILED,
      sql: chart.sql,
      time: timestampFromMs(1000),
    });
    expect(draw).not.toHaveBeenCalled();
  });

  it("keeps the numbers of a chart that is not drawn", async () => {
    const tile = await exportTileOf("Revenue", TileSize.WIDE, chart, run, () => undefined);
    expect(tile.light).toHaveLength(0);
    expect(tile.result?.rows).toHaveLength(1);
  });
});
