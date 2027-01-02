import { describe, expect, it } from "vitest";

import { ChartType, LegendPosition, LineShape, NumberStyle } from "~/gen/dbselect/v1/chart_pb";
import { configOf } from "./config";
import { date, number, spec, text } from "./fixtures";
import { plotOf } from "./plot";
import { PALETTE, withStyle, type Cells, type Spec } from "./spec";
import type { ChartTheme } from "./theme";

const theme: ChartTheme = {
  text: "gray",
  grid: "silver",
  surface: "white",
  reference: "black",
  band: "rgba(0, 0, 0, 0.1)",
  font: { family: "Inter", size: 12 },
  titleFont: { family: "Inter", size: 16, weight: 700 },
};

const columns = [text("month"), number("revenue"), number("cost"), text("region")];
const cells = [
  ["Jan", "10", "4", "east"],
  ["Feb", "12", "5", "west"],
];
const config = (s: Spec, rows: Cells = cells) => configOf(plotOf(s, columns, rows), s, theme);

interface Tooltip {
  callbacks: {
    label: (item: unknown) => string;
    afterLabel?: (item: unknown) => string[];
    title?: (items: unknown[]) => string;
  };
}
const tooltipOf = (s: Spec, rows: Cells = cells) =>
  (config(s, rows).options.plugins as { tooltip: Tooltip }).tooltip.callbacks;

describe("configOf", () => {
  it("colors each dataset by its place and names one series by no legend", () => {
    const two = config(spec({ y: ["revenue", "cost"] }));
    expect(two.type).toBe("bar");
    expect(two.data.datasets.map((d) => d.backgroundColor)).toEqual(PALETTE.slice(0, 2));
    expect(two.options).toMatchObject({ plugins: { legend: { display: true } } });
    expect(config(spec({})).options).toMatchObject({ plugins: { legend: { display: false } } });
  });

  it("places the legend where the spec says, or hides it", () => {
    expect(config(spec({ legend: LegendPosition.BOTTOM })).options).toMatchObject({
      plugins: { legend: { display: true, position: "bottom" } },
    });
    expect(
      config(spec({ y: ["revenue", "cost"], legend: LegendPosition.NONE })).options,
    ).toMatchObject({
      plugins: { legend: { display: false } },
    });
  });

  it("draws Other in gray, whatever its place", () => {
    const regions = ["a", "b", "c", "d", "e", "f", "g"];
    const many = config(
      spec({ series: "region" }),
      regions.map((region, i) => ["Jan", String(i + 1), null, region]),
    );
    expect(many.data.datasets.at(-1)?.backgroundColor).toBe("var(--wa-color-neutral-50)");
    expect(many.data.datasets.at(-2)?.backgroundColor).toBe(PALETTE[4]);
  });

  it("fills an area and stacks it on the one beneath in its stack", () => {
    const area = config(spec({ type: ChartType.AREA, y: ["revenue", "cost"], stacked: true }));
    expect(area.type).toBe("line");
    expect(area.data.datasets.map((d) => d.fill)).toEqual(["stack", "stack"]);
    expect(config(spec({ type: ChartType.AREA })).data.datasets[0]?.fill).toBe("origin");
    expect(config(spec({ type: ChartType.LINE })).data.datasets[0]?.fill).toBe(false);
  });

  it("joins a series across the labels it is absent at, and breaks a line at a NULL", () => {
    expect(
      config(spec({ type: ChartType.LINE, series: "region" })).data.datasets[0]?.spanGaps,
    ).toBe(true);
    expect(config(spec({ type: ChartType.LINE })).data.datasets[0]?.spanGaps).toBe(false);
  });

  it("gives a pie a color a slice and always a legend", () => {
    const pie = config(spec({ type: ChartType.DOUGHNUT }));
    expect(pie.type).toBe("doughnut");
    expect(pie.data.datasets[0]?.backgroundColor).toEqual(PALETTE.slice(0, 2));
    expect(pie.options).toMatchObject({ plugins: { legend: { display: true } } });
  });

  it("draws a polar area as a pie on spokes that begin at zero", () => {
    const polar = config(
      spec({ type: ChartType.POLAR_AREA, leftAxis: { title: "", max: 20, log: false } }),
    );
    expect(polar.type).toBe("polarArea");
    expect(polar.data.datasets[0]?.backgroundColor).toEqual(PALETTE.slice(0, 2));
    expect(polar.options.scales).toMatchObject({
      r: { beginAtZero: true, max: 20, grid: { z: 1 }, ticks: { z: 1, backdropColor: "white" } },
    });
  });

  it("outlines a radar's datasets over a light fill, smooth if asked", () => {
    const radar = config(
      spec({ type: ChartType.RADAR, y: ["revenue", "cost"], lineShape: LineShape.SMOOTH }),
    );
    expect(radar.type).toBe("radar");
    expect(radar.data.datasets[1]).toMatchObject({
      borderColor: PALETTE[1],
      backgroundColor: `color-mix(in srgb, ${PALETTE[1]} 20%, transparent)`,
      fill: true,
      tension: 0.3,
    });
  });

  it("sizes bubbles by area, the largest 24 pixels across", () => {
    const s = spec({ type: ChartType.BUBBLE, x: "revenue", y: ["cost"], size: "orders" });
    const bubbles = configOf(
      plotOf(
        s,
        [...columns, number("orders")],
        [
          ["Jan", "10", "4", "east", "100"],
          ["Feb", "12", "5", "west", "25"],
          ["Mar", "14", "6", "west", "0.0001"],
        ],
      ),
      s,
      theme,
    );
    expect(bubbles.type).toBe("bubble");
    const radii = (bubbles.data.datasets[0]?.data as { r: number }[]).map((p) => p.r);
    expect(radii).toEqual([12, 6, 2]);
  });

  it("separates stacked bars by the surface and draws no border otherwise", () => {
    expect(
      config(spec({ y: ["revenue", "cost"], stacked: true })).data.datasets[0]?.borderWidth,
    ).toBe(1);
    expect(config(spec({ y: ["revenue", "cost"] })).data.datasets[0]?.borderWidth).toBe(0);
  });

  it("mixes a line into bars, in front of them, on a right axis of its own", () => {
    const s = withStyle(spec({ y: ["revenue", "cost"] }), "cost", {
      type: ChartType.LINE,
      rightAxis: true,
    });
    const mixed = config({ ...s, rightAxis: { title: "Cost", min: 0, log: false } });
    expect(mixed.type).toBe("bar");
    expect(mixed.data.datasets[0]).not.toHaveProperty("type");
    expect(mixed.data.datasets[0]).toMatchObject({ order: 2 });
    expect(mixed.data.datasets[0]).toMatchObject({ order: 2 });
    expect(mixed.data.datasets[1]).toMatchObject({
      type: "line",
      order: 0,
      yAxisID: "y1",
      fill: false,
    });
    expect(mixed.options.scales).toMatchObject({
      x: { offset: true },
      y: {},
      y1: {
        position: "right",
        min: 0,
        grid: { drawOnChartArea: false, color: "silver" },
        ticks: { color: "gray" },
        title: { display: true, text: "Cost", color: "gray" },
      },
    });
  });

  it("offsets the labels of a line chart with a bar in it", () => {
    const s = withStyle(spec({ type: ChartType.LINE, y: ["revenue", "cost"] }), "cost", {
      type: ChartType.BAR,
    });
    expect(config(s).options.scales).toMatchObject({ x: { offset: true } });
    expect(config(s).data.datasets[1]).toMatchObject({ type: "bar" });
  });

  it("draws a log axis and fixes its ends", () => {
    const scales = config(spec({ leftAxis: { title: "", min: 1, max: 1000, log: true } })).options
      .scales as Record<string, Record<string, unknown>>;
    expect(scales.y).toMatchObject({ type: "logarithmic", min: 1, max: 1000 });
  });

  it("spaces dates by time, titling a tooltip with the date as the database wrote it", () => {
    const s = spec({ type: ChartType.LINE, x: "day", y: ["n"] });
    const plot = plotOf(
      s,
      [date("day"), number("n")],
      [
        ["2026-11-01", "1"],
        ["2026-11-02", "2"],
      ],
    );
    const timed = configOf(plot, s, theme);
    expect(timed.data.labels).toEqual(plot.times);
    expect(timed.options.scales).toMatchObject({ x: { type: "time" } });
    const { title } = (timed.options.plugins as { tooltip: Tooltip }).tooltip.callbacks;
    expect(title?.([{ dataIndex: 1 }])).toBe("2026-11-02");
  });

  describe("a time axis", () => {
    const hour = 3_600_000;
    const ticks = { maxRotation: 0, autoSkipPadding: 16 };
    const days = ["2026-11-01 00:00:00+00", "2026-11-02 00:00:00+00", "2026-11-04 00:00:00+00"];
    const [first, last] = [Date.UTC(2026, 10, 1), Date.UTC(2026, 10, 4)];
    const daily = { type: "time", time: { minUnit: "day" }, ticks };
    const padded = {
      ...daily,
      ticks: { ...ticks, source: "data" },
      offset: false,
      min: first - 12 * hour,
      max: last + 12 * hour,
      beforeFit: expect.any(Function),
    };
    const bars = spec({ x: "day", y: ["n", "m"] });
    const lines = { ...bars, type: ChartType.LINE };
    const cases: Record<string, { spec: Spec; labels: string[]; axis?: string; want: object }> = {
      "runs half the labels' smallest step past either end under bars, and ticks at the bars alone":
        {
          spec: bars,
          labels: days,
          want: padded,
        },
      "runs as far under stacked bars": {
        spec: { ...bars, stacked: true },
        labels: days,
        want: padded,
      },
      "runs as far under a bar mixed into lines": {
        spec: withStyle(lines, "m", { type: ChartType.BAR }),
        labels: days,
        want: padded,
      },
      "runs as far up the side of sideways bars": {
        spec: { ...bars, horizontal: true },
        labels: days,
        axis: "y",
        want: padded,
      },
      "takes its ends from the labels in any order": {
        spec: bars,
        labels: [...days].reverse(),
        want: padded,
      },
      "ends at its labels under lines, ticking no finer than their step": {
        spec: lines,
        labels: days,
        want: daily,
      },
      "runs across under a line the file says is sideways, which only a bar chart is": {
        spec: { ...lines, horizontal: true },
        labels: days,
        want: daily,
      },
      "ticks in hours over a step of an hour": {
        spec: bars,
        labels: ["2026-11-01 00:00:00+00", "2026-11-01 01:00:00+00"],
        want: {
          type: "time",
          time: { minUnit: "hour" },
          ticks: { ...ticks, source: "data" },
          offset: false,
          min: first - hour / 2,
          max: first + hour + hour / 2,
          beforeFit: expect.any(Function),
        },
      },
      "counts the 23 hours of a day the clocks go forward as a day": {
        spec: lines,
        labels: ["2026-03-07 05:00:00+00", "2026-03-08 05:00:00+00", "2026-03-09 04:00:00+00"],
        want: daily,
      },
      "ticks in days over a step of a week, which Chart.js ticks in only when told to": {
        spec: lines,
        labels: ["2026-11-02", "2026-11-09", "2026-11-16"],
        want: daily,
      },
      "ticks in months over a step of a month, February's 28 days among them": {
        spec: lines,
        labels: ["2026-01-01", "2026-02-01", "2026-03-01", "2026-04-01"],
        want: { type: "time", time: { minUnit: "month" }, ticks },
      },
      "ticks in months over a step of a quarter": {
        spec: lines,
        labels: ["2026-01-01", "2026-04-01", "2026-07-01"],
        want: { type: "time", time: { minUnit: "month" }, ticks },
      },
      "ticks in years over a step of a year": {
        spec: lines,
        labels: ["2024-01-01", "2025-01-01", "2026-01-01"],
        want: { type: "time", time: { minUnit: "year" }, ticks },
      },
    };
    for (const [name, tt] of Object.entries(cases)) {
      it(name, () => {
        const plot = plotOf(
          tt.spec,
          [date("day"), number("n"), number("m")],
          tt.labels.map((label, i) => [label, String(i), String(i * 2)]),
        );
        const scales = configOf(plot, tt.spec, theme).options.scales as Record<string, unknown>;
        expect(scales[tt.axis ?? "x"]).toEqual(tt.want);
      });
    }

    describe("under bars drops a tick whose label would run into the next one's", () => {
      // An axis as Chart.js hands it over before it is fitted: a pixel a value, every character 10 pixels wide.
      const scale = (level: boolean, at: Record<string, number>) => ({
        chart: { options: { font: {} } },
        options: { ticks: { font: { size: 12, lineHeight: 1.5 } } },
        ctx: { font: "", measureText: (text: string) => ({ width: text.length * 10 }) },
        isHorizontal: () => level,
        getPixelForValue: (value: number) => value,
        ticks: Object.entries(at).map(([label, value]) => ({ value, label })),
      });
      const fitOf = (s: Spec) => {
        const plot = plotOf(
          s,
          [date("day"), number("n"), number("m")],
          days.map((label, i) => [label, String(i), String(i * 2)]),
        );
        const scales = configOf(plot, s, theme).options.scales as Record<
          string,
          { beforeFit?: (axis: unknown) => void }
        >;
        return scales[s.horizontal ? "y" : "x"]?.beforeFit;
      };
      const cases: Record<string, { level?: boolean; at: Record<string, number>; want: string[] }> =
        {
          "the year the axis starts in, at its first bar two months before the next year's": {
            at: { "2024": 8, "2025": 28, "2026": 148 },
            want: ["2025", "2026"],
          },
          "and none that has its room": {
            at: { "2024": 8, "2025": 64, "2026": 120 },
            want: ["2024", "2025", "2026"],
          },
          "each that stands late, wherever it is": {
            at: { "Jan 2026": 40, "Feb 2026": 200, "Mar 2026": 230, "Apr 2026": 400 },
            want: ["Jan 2026", "Mar 2026", "Apr 2026"],
          },
          "and none that stands near the next without touching it, which Chart.js chose to keep": {
            at: { "May 2026": 40, "Aug 2026": 130 },
            want: ["May 2026", "Aug 2026"],
          },
          "by its height up the side of sideways bars": {
            level: false,
            at: { "2024": 148, "2025": 130, "2026": 8 },
            want: ["2025", "2026"],
          },
        };
      for (const [name, tt] of Object.entries(cases)) {
        it(name, () => {
          const level = tt.level ?? true;
          const axis = scale(level, tt.at);
          fitOf({ ...bars, horizontal: !level })?.(axis);
          expect(axis.ticks.map(({ label }) => label)).toEqual(tt.want);
        });
      }
      it("and is not asked under lines, whose ticks stand at their own dates", () => {
        expect(fitOf(lines)).toBeUndefined();
      });
    });

    it("is not drawn for one date, which is labelled as the database wrote it", () => {
      const plot = plotOf(
        bars,
        [date("day"), number("n"), number("m")],
        [["2026-11-01", "1", "2"]],
      );
      const one = configOf(plot, bars, theme);
      expect(one.data.labels).toEqual(["2026-11-01"]);
      expect(one.options.scales).toMatchObject({ x: { offset: true } });
      expect(one.options.scales).not.toMatchObject({ x: { type: "time" } });
    });
  });

  describe("an axis's label", () => {
    const long = "a label far too long";
    // An axis as Chart.js hands it over once its ticks have their labels, every character 10 pixels wide.
    const scale = (maxWidth: number, maxHeight: number, titled: boolean, labels: string[]) => ({
      maxWidth,
      maxHeight,
      chart: { options: { font: {} } },
      options: {
        ticks: { padding: 3, font: { size: 12 } },
        grid: { drawTicks: true, tickLength: 8 },
        title: { display: titled, font: { size: 16, lineHeight: 1.25 }, padding: 4 },
      },
      ctx: { font: "", measureText: (text: string) => ({ width: text.length * 10 }) },
      ticks: labels.map((label, value) => ({ value, label })),
    });
    const fitOf = (s: Spec) =>
      (config(s).options.scales as Record<string, { afterTickToLabelConversion?: unknown }>)[
        s.horizontal ? "y" : "x"
      ]?.afterTickToLabelConversion as ((axis: unknown) => void) | undefined;
    const cases: Record<
      string,
      {
        spec?: Partial<Spec>;
        labels: string[];
        maxWidth: number;
        maxHeight?: number;
        titled?: boolean;
        want: string[];
      }
    > = {
      "is whole beside sideways bars where the axis has the room": {
        labels: [long],
        maxWidth: 214,
        want: [long],
      },
      "is cut to the axis's room, less its tick marks and padding": {
        labels: [long],
        maxWidth: 100,
        want: ["a label…"],
      },
      "leaves the axis's title its room": {
        labels: [long],
        maxWidth: 100,
        titled: true,
        want: ["a la…"],
      },
      "ends at a word, not at the space after it": {
        labels: ["ab cdefghij"],
        maxWidth: 60,
        want: ["ab…"],
      },
      "is cut between characters, never inside one": {
        labels: ["😀😀😀😀😀😀"],
        maxWidth: 60,
        want: ["😀…"],
      },
      "is an ellipsis alone where there is no room": {
        labels: [long],
        maxWidth: 10,
        want: ["…"],
      },
      "is cut in its middle where its end alone would leave it like another": {
        labels: ["monitor name 1", "monitor name 2", "a label far too long", "short"],
        maxWidth: 114,
        want: ["monit…me 1", "monit…me 2", "a label f…", "short"],
      },
      "is cut at its end where another label is the same label": {
        labels: ["monitor name 1", "monitor name 1"],
        maxWidth: 114,
        want: ["monitor n…", "monitor n…"],
      },
      "is whole under upright bars where it is no longer than its step": {
        spec: { horizontal: false },
        labels: [long, "short"],
        maxWidth: 412,
        want: [long, "short"],
      },
      "is cut to its step under upright bars, where it lies level": {
        spec: { horizontal: false },
        labels: [long, "short"],
        maxWidth: 212,
        want: ["a label f…", "short"],
      },
      "is cut to half the axis's height where that is longer than its step, and turned": {
        spec: { horizontal: false },
        labels: [long, "short"],
        maxWidth: 100,
        maxHeight: 240,
        want: ["a label far…", "short"],
      },
      "is cut as far under a line": {
        spec: { horizontal: false, type: ChartType.LINE },
        labels: [long, "short"],
        maxWidth: 100,
        maxHeight: 240,
        want: ["a label far…", "short"],
      },
    };
    for (const [name, tt] of Object.entries(cases)) {
      it(name, () => {
        const axis = scale(tt.maxWidth, tt.maxHeight ?? 0, tt.titled ?? false, tt.labels);
        fitOf(spec({ horizontal: true, ...tt.spec }))?.(axis);
        expect(axis.ticks.map((tick) => tick.label)).toEqual(tt.want);
      });
    }

    it("is cut on the axis that holds labels alone, and whole in a tooltip's title", () => {
      expect(fitOf(spec({ horizontal: true }))).toBeTypeOf("function");
      expect(fitOf(spec({}))).toBeTypeOf("function");
      const scatter = config(spec({ type: ChartType.SCATTER, x: "revenue", y: ["cost"] })).options
        .scales as Record<string, { afterTickToLabelConversion?: unknown }>;
      expect(scatter.x?.afterTickToLabelConversion).toBeUndefined();
      expect(scatter.y?.afterTickToLabelConversion).toBeUndefined();
      // Chart.js titles a tooltip with the label itself where the config names no title.
      expect(tooltipOf(spec({ horizontal: true })).title).toBeUndefined();
    });
  });

  it("writes a tooltip's number in its column's format and adds the tooltip columns of its row", () => {
    const s = withStyle(spec({ tooltip: ["region"] }), "revenue", {
      format: {
        style: NumberStyle.CURRENCY,
        currency: "USD",
        unit: "",
        decimals: 0,
        compact: false,
      },
    });
    const { label, afterLabel } = tooltipOf(s);
    expect(
      label({ datasetIndex: 0, dataIndex: 1, label: "Feb", formattedValue: "12", raw: 12 }),
    ).toMatch(/^revenue: .*12$/);
    expect(
      label({ datasetIndex: 0, dataIndex: 1, label: "Feb", formattedValue: "12", raw: 12 }),
    ).toContain("$");
    expect(afterLabel?.({ datasetIndex: 0, dataIndex: 1, raw: 12 })).toEqual(["region: west"]);
    expect(tooltipOf(spec({})).afterLabel).toBeUndefined();
  });

  it("writes an axis's ticks in the format of its first column that has one", () => {
    const s = withStyle(spec({ y: ["revenue", "cost"] }), "cost", {
      format: { style: NumberStyle.PERCENT, currency: "", unit: "", compact: false },
    });
    const scales = config(s).options.scales as {
      y: { ticks: { callback: (v: number) => string } };
    };
    expect(scales.y.ticks.callback(0.25)).toMatch(/^25\s?%$/);
  });

  it("draws a reference line and a band on the axis they name", () => {
    const s = withStyle(
      spec({
        y: ["revenue", "cost"],
        references: [
          { label: "Target", rightAxis: false, value: 11 },
          { label: "", rightAxis: true, value: 5, to: 3 },
        ],
      }),
      "cost",
      { rightAxis: true },
    );
    const { annotations } = (
      config(s).options.plugins as { annotation: { annotations: unknown[] } }
    ).annotation;
    expect(annotations).toEqual([
      expect.objectContaining({
        type: "line",
        scaleID: "y",
        value: 11,
        borderColor: "black",
        label: expect.objectContaining({ display: true, content: "Target" }),
      }),
      expect.objectContaining({
        type: "box",
        yScaleID: "y1",
        yMin: 3,
        yMax: 5,
        backgroundColor: "rgba(0, 0, 0, 0.1)",
        label: expect.objectContaining({ display: false }),
      }),
    ]);
  });
});
