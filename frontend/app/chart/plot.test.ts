import { describe, expect, it } from "vitest";

import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { date, number, spec, text } from "./fixtures";
import { plotOf, timeOf } from "./plot";
import { withStyle } from "./spec";

describe("plotOf", () => {
  const columns = [text("month"), number("revenue"), number("cost"), text("region")];

  it("draws each number column over the rows as they come", () => {
    const plot = plotOf(spec({ y: ["revenue", "cost"] }), columns, [
      ["Jan", "10", "4.5", "east"],
      ["Feb", "12", null, "east"],
      [null, "n/a", "", "east"],
    ]);
    expect(plot.labels).toEqual(["Jan", "Feb", "NULL"]);
    expect(plot.datasets.map((d) => [d.label, d.values, d.rows])).toEqual([
      ["revenue", [10, 12, null], [0, 1, 2]],
      ["cost", [4.5, null, null], [0, 1, 2]],
    ]);
    expect(plot).toMatchObject({ folded: 0, skipped: 1 });
    expect(plot.times).toBeUndefined();
  });

  it("splits one column by a series, summing a pair that repeats and leaving a gap where one is absent", () => {
    const plot = plotOf(spec({ series: "region" }), columns, [
      ["Jan", "10", null, "east"],
      ["Jan", "7", null, "west"],
      ["Feb", "12", null, "east"],
      ["Feb", "3", null, "east"],
      ["Mar", "5", null, null],
    ]);
    expect(plot.labels).toEqual(["Jan", "Feb", "Mar"]);
    expect(plot.datasets.map((d) => [d.label, d.values])).toEqual([
      ["east", [10, 15, null]],
      ["west", [7, null, null]],
      ["NULL", [null, null, 5]],
    ]);
    // A value summed from two rows came from neither.
    expect(plot.datasets[0]?.rows).toEqual([0, undefined, undefined]);
  });

  it("keeps the largest series in their own colors and sums the rest into Other", () => {
    const regions = ["a", "b", "c", "d", "e", "f", "g", "h"];
    const cells = regions.map((region, i) => ["Jan", String(i + 1), null, region]);
    const plot = plotOf(spec({ series: "region" }), columns, cells);
    expect(plot.datasets.map((d) => d.label)).toEqual(["d", "e", "f", "g", "h", "Other"]);
    expect(plot.datasets.at(-1)).toMatchObject({ other: true, values: [6] });
    expect(plot.folded).toBe(3);
  });

  it.each([ChartType.PIE, ChartType.POLAR_AREA])(
    "gives a %s a slice a row, the smallest folded into Other, and leaves out what is not a number",
    (type) => {
      const cells = ["9", "1", "8", "x", "2", "7", "3", "6", null].map((v, i) => [`m${i}`, v]);
      const plot = plotOf(spec({ type }), columns, cells);
      expect(plot.labels).toEqual(["m0", "m2", "m5", "m6", "m7", "Other"]);
      expect(plot.datasets[0]?.values).toEqual([9, 8, 7, 3, 6, 3]);
      expect(plot.datasets[0]?.rows).toEqual([0, 2, 5, 6, 7, undefined]);
      expect(plot).toMatchObject({ folded: 2, skipped: 1 });
    },
  );

  it("places a scatter's points by two numbers, a dataset for each series", () => {
    const plot = plotOf(
      spec({ type: ChartType.SCATTER, x: "revenue", y: ["cost"], series: "region" }),
      columns,
      [
        ["Jan", "10", "4", "east"],
        ["Feb", "12", "5", "west"],
        ["Mar", "x", "6", "east"],
        ["Apr", "14", "7", "east"],
      ],
    );
    expect(plot.datasets.map((d) => [d.label, d.points])).toEqual([
      [
        "east",
        [
          { x: 10, y: 4, size: undefined, row: 0 },
          { x: 14, y: 7, size: undefined, row: 3 },
        ],
      ],
      ["west", [{ x: 12, y: 5, size: undefined, row: 1 }]],
    ]);
    expect(plot.skipped).toBe(1);
  });

  it("sizes a bubble by its column, and leaves out a size of zero or less", () => {
    const plot = plotOf(
      spec({ type: ChartType.BUBBLE, x: "revenue", y: ["cost"], size: "orders" }),
      [...columns, number("orders")],
      [
        ["Jan", "10", "4", "east", "30"],
        ["Feb", "12", "5", "west", "0"],
        ["Mar", "14", "6", "east", null],
      ],
    );
    expect(plot.datasets[0]?.points).toEqual([{ x: 10, y: 4, size: 30, row: 0 }]);
    expect(plot.unsized).toBe(1);
  });

  it("leaves out what a log axis has no place for, on that axis alone", () => {
    const s = withStyle(
      spec({ y: ["revenue", "cost"], rightAxis: { title: "", log: true } }),
      "cost",
      { rightAxis: true },
    );
    const plot = plotOf(s, columns, [
      ["Jan", "0", "0", "east"],
      ["Feb", "-1", "4", "east"],
    ]);
    expect(plot.datasets.map((d) => d.values)).toEqual([
      [0, -1],
      [null, 4],
    ]);
    expect(plot.belowLog).toBe(1);
  });

  it("holds each row's tooltip columns", () => {
    const plot = plotOf(spec({ tooltip: ["region", "cost"] }), columns, [
      ["Jan", "10", "4", "east"],
      ["Feb", "12", null, null],
    ]);
    expect(plot.tooltip).toEqual([
      ["east", "4"],
      [null, null],
    ]);
  });

  it("spaces dates by time, a date column's or text's, and labels by text when one is not a date", () => {
    const dated = [text("day"), number("signups")];
    const s = spec({ type: ChartType.LINE, x: "day", y: ["signups"] });
    const plot = plotOf(s, dated, [
      ["2026-11-01", "3"],
      ["2026-11-08 12:00:00+00", "5"],
    ]);
    expect(plot.labels).toEqual(["2026-11-01", "2026-11-08 12:00:00+00"]);
    expect(plot.times).toEqual([new Date(2026, 10, 1).getTime(), Date.UTC(2026, 10, 8, 12)]);
    expect(
      plotOf(s, dated, [
        ["2026-11-01", "3"],
        [null, "5"],
      ]).times,
    ).toBeUndefined();
    expect(
      plotOf({ ...s, type: ChartType.RADAR }, dated, [
        ["2026-11-01", "3"],
        ["2026-11-08", "5"],
      ]).times,
    ).toBeUndefined();
    expect(
      plotOf(
        s,
        [date("day"), number("signups")],
        [
          ["2026-11-01", "3"],
          ["2026-11-08", "5"],
        ],
      ).times,
    ).toHaveLength(2);
  });

  it("leaves one date, which has no other to be spaced from, as text", () => {
    const dated = [date("day"), number("signups")];
    const s = spec({ x: "day", y: ["signups"] });
    expect(plotOf(s, dated, [["2026-11-01", "3"]]).times).toBeUndefined();
    expect(
      plotOf(s, dated, [
        ["2026-11-01", "3"],
        ["2026-11-01 00:00:00", "5"],
      ]).times,
    ).toBeUndefined();
  });
});

describe("timeOf", () => {
  it.each([
    ["2026-11-18", new Date(2026, 10, 18).getTime()],
    ["2026-11-18 10:30:00", new Date(2026, 10, 18, 10, 30).getTime()],
    ["2026-11-18T10:30:00.25Z", Date.UTC(2026, 10, 18, 10, 30, 0, 250)],
    ["2026-11-18 10:30:00+00", Date.UTC(2026, 10, 18, 10, 30)],
    ["2026-11-18 10:30:00 -07:00", Date.UTC(2026, 10, 18, 17, 30)],
    ["2026-11-18 10:30:00.123456+0530", Date.UTC(2026, 10, 18, 5, 0, 0, 123)],
    ["10:30:00", undefined],
    ["2026-13-01", undefined],
    ["infinity", undefined],
    ["0044-03-15 BC", undefined],
  ])("%s is %s", (text, want) => {
    expect(timeOf(text)).toBe(want);
  });
});
