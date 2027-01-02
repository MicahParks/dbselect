import { Ticks, type CartesianScaleOptions, type FontSpec, type Scale, type Tick } from "chart.js";
import { toFont, toPadding } from "chart.js/helpers";

import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import { formatter, type Formatter } from "./format";
import type { Plot } from "./plot";
import {
  canStack,
  cartesian,
  drawnAs,
  numberX,
  onRight,
  radial,
  sideways,
  styleOf,
  type AxisSpec,
  type Spec,
} from "./spec";
import type { ChartTheme } from "./theme";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

/**
 * TIME_UNITS are the units Chart.js ticks a time axis in of its own accord, longest first, each with the shortest
 * it runs: a year, a February, and a day, each less the hour the clocks go forward by. It ticks in weeks and
 * quarters only when told to.
 */
const TIME_UNITS: [string, number][] = [
  ["year", 365 * DAY - HOUR],
  ["month", 28 * DAY - HOUR],
  ["day", DAY - HOUR],
  ["hour", HOUR],
  ["minute", 60_000],
  ["second", 1_000],
];

/** LEVEL_GAP is how near its step Chart.js lets an axis's widest label come before it turns them all. */
const LEVEL_GAP = 6;

/** axisFormat is the format of an axis's ticks: its first column's that has one. */
function axisFormat(spec: Spec, right: boolean): Formatter | undefined {
  for (const column of spec.y) {
    const write =
      onRight(spec, column) === right ? formatter(styleOf(spec, column).format) : undefined;
    if (write) {
      return write;
    }
  }
  return undefined;
}

/** axisOptions are an axis's settings as Chart.js takes them, with its ticks written in its format. */
function axisOptions(axis: AxisSpec, write: Formatter | undefined): Record<string, unknown> {
  const options: Record<string, unknown> = {};
  if (axis.log) {
    options.type = "logarithmic";
  }
  if (axis.min !== undefined) {
    options.min = axis.min;
  }
  if (axis.max !== undefined) {
    options.max = axis.max;
  }
  if (write) {
    options.ticks = {
      // A log axis labels only its round ticks, 1, 2, and 5 of each power of ten, as Chart.js would.
      callback: axis.log
        ? function (this: Scale, value: number, index: number, ticks: Tick[]) {
            return Ticks.formatters.logarithmic.call(this, value, index, ticks) === ""
              ? ""
              : write(value);
          }
        : (value: number) => write(value),
    };
  }
  return options;
}

/**
 * uncrowd drops each tick whose label would run into the next one's. A tick at the bars alone stands at the
 * first bar on or after its date, so the tick of the year an axis starts in stands at its first bar, which may be
 * a month before the next year's. Chart.js skips ticks only as if they were evenly spaced, and kept both, one
 * label over the other. The later of two is the one at its own date, so it stays. Labels that stand near each
 * other without touching stay too: Chart.js keeps some nearer than the padding it skips by, and they read well.
 */
function uncrowd(scale: Scale<CartesianScaleOptions>): void {
  const { ticks } = scale.options;
  const font = toFont(ticks.font as Partial<FontSpec>, scale.chart.options.font);
  scale.ctx.font = font.string;
  const level = scale.isHorizontal();
  const kept: Tick[] = [];
  let next: { at: number; size: number } | undefined;
  for (const tick of [...scale.ticks].reverse()) {
    const at = scale.getPixelForValue(tick.value);
    const size = level
      ? Math.max(...[tick.label ?? ""].flat().map((line) => scale.ctx.measureText(line).width))
      : font.lineHeight;
    if (next && Math.abs(next.at - at) < (next.size + size) / 2 + LEVEL_GAP) {
      continue;
    }
    kept.unshift(tick);
    next = { at, size };
  }
  scale.ticks = kept;
}

/**
 * timeScale is a time axis over those instants, which are not all one. Chart.js ticks one as finely as the
 * chart's width has room for, in hours over a result of days, so it ticks no finer than the labels' smallest
 * step. Under bars Chart.js leaves half the gap between two of its ticks at either end, which cuts the end bars,
 * and draws a bar no wider than that gap, thinner than its step on a wide chart: there the axis runs half a step
 * past its first and last labels, and ticks at the bars alone.
 */
function timeScale(times: number[], bars: boolean): Record<string, unknown> {
  const sorted = [...times].sort((a, b) => a - b);
  const first = sorted[0] ?? 0;
  let step = Infinity;
  let last = first;
  for (const time of sorted) {
    if (time > last) {
      step = Math.min(step, time - last);
    }
    last = time;
  }
  const minUnit = TIME_UNITS.find(([, least]) => step >= least)?.[0] ?? "millisecond";
  const ticks = { maxRotation: 0, autoSkipPadding: 16 };
  return bars
    ? {
        type: "time",
        time: { minUnit },
        ticks: { ...ticks, source: "data" },
        offset: false,
        min: first - step / 2,
        max: last + step / 2,
        beforeFit: uncrowd,
      }
    : { type: "time", time: { minUnit }, ticks };
}

/**
 * cut is the text shortened to that width as measure has it, an ellipsis where the rest was: at its end, or in
 * its middle, which keeps both its ends.
 */
function cut(
  text: string,
  room: number,
  measure: (text: string) => number,
  middle = false,
): string {
  const whole = measure(text);
  if (whole <= room) {
    return text;
  }
  // By code points, so that no character is cut in two.
  const chars = Array.from(text);
  const part = (start: number, end?: number) => chars.slice(start, end).join("");
  const short = (keep: number) => {
    const tail = middle ? Math.floor(keep / 2) : 0;
    return `${part(0, keep - tail).trimEnd()}…${part(chars.length - tail).trimStart()}`;
  };
  // The share of the text that fits is a first guess, which the text's own glyphs then correct.
  let keep = Math.max(0, Math.min(chars.length - 1, Math.floor((chars.length * room) / whole)));
  while (keep > 0 && measure(short(keep)) > room) {
    keep--;
  }
  while (keep < chars.length - 1 && measure(short(keep + 1)) <= room) {
    keep++;
  }
  return short(keep);
}

type LabelAxis = Scale<CartesianScaleOptions>;

/**
 * roomBeside is the room a label has on a sideways chart's upright axis: Chart.js gives the axis half the chart
 * at most, and draws a longer label over the axis's title and off the chart's edge. It is what Chart.js's own
 * fit leaves the labels.
 */
function roomBeside(scale: LabelAxis): number {
  const { ticks, title, grid } = scale.options;
  const titled = title.display
    ? toFont(title.font as Partial<FontSpec>, scale.chart.options.font).lineHeight +
      toPadding(title.padding as number).height
    : 0;
  const marks = grid.drawTicks ? (grid.tickLength ?? 0) : 0;
  return scale.maxWidth - titled - marks - 2 * ticks.padding;
}

/**
 * roomUnder is the room a label has under an upright chart: its step, where it lies level, or where that is
 * longer, half the height Chart.js gives the axis, a quarter of the chart's. Chart.js turns labels longer than
 * their step, and with no end to their length the axis took half the chart and its first label pushed the plot
 * aside.
 */
function roomUnder(scale: LabelAxis): number {
  return Math.max(scale.maxWidth / scale.ticks.length - LEVEL_GAP, scale.maxHeight / 2);
}

/**
 * fitLabels cuts a label axis's labels to the room each has, at their ends, and in their middles where their
 * ends alone would leave two labels alike. A tooltip's title is the label whole.
 */
function fitLabels(roomOf: (scale: LabelAxis) => number): (scale: LabelAxis) => void {
  return (scale) => {
    const room = roomOf(scale);
    scale.ctx.font = toFont(
      scale.options.ticks.font as Partial<FontSpec>,
      scale.chart.options.font,
    ).string;
    const measure = (text: string) => scale.ctx.measureText(text).width;
    const labels = scale.ticks.flatMap((tick) =>
      typeof tick.label === "string"
        ? [{ tick, whole: tick.label, end: cut(tick.label, room, measure) }]
        : [],
    );
    const behind = new Map<string, Set<string>>();
    for (const { whole, end } of labels) {
      behind.set(end, (behind.get(end) ?? new Set<string>()).add(whole));
    }
    for (const { tick, whole, end } of labels) {
      tick.label = (behind.get(end)?.size ?? 0) > 1 ? cut(whole, room, measure, true) : end;
    }
  };
}

/** scalesOf are the chart's axes as Chart.js takes them: none for a pie or a doughnut. */
export function scalesOf(
  plot: Plot,
  spec: Spec,
  theme: ChartTheme,
): Record<string, unknown> | undefined {
  if (radial(spec.type)) {
    const r = axisOptions({ ...spec.leftAxis, log: false }, axisFormat(spec, false));
    // A polar area's slices are solid: its rings and their numbers are drawn over them, the numbers on the surface.
    // A radar's numbers sit bare under its lines. Web Awesome hides a radial axis's numbers unless told.
    const over = spec.type === ChartType.POLAR_AREA;
    return {
      r: {
        ...r,
        beginAtZero: true,
        grid: over ? { z: 1 } : {},
        ticks: {
          ...(r.ticks as object),
          display: true,
          maxTicksLimit: 6,
          ...(over
            ? { z: 1, showLabelBackdrop: true, backdropColor: theme.surface }
            : { z: 0, backdropColor: "transparent" }),
        },
      },
    };
  }
  if (!cartesian(spec.type)) {
    return undefined;
  }
  const side = sideways(spec);
  const index = side ? "y" : "x";
  const value = side ? "x" : "y";
  const scales: Record<string, Record<string, unknown>> = {
    [index]: numberX(spec.type) ? axisOptions(spec.xAxis, undefined) : {},
    [value]: axisOptions(spec.leftAxis, axisFormat(spec, false)),
  };
  const bars = spec.y.some((column) => drawnAs(spec, column) === ChartType.BAR);
  if (bars || plot.labels.length === 1) {
    // Bars take half a step on either side of their label, which a line chart's axis does not leave: one label's
    // point would be at the axis's start, and with the half step it is in its middle.
    scales[index] = { ...scales[index], offset: true };
  }
  if (plot.times) {
    scales[index] = { ...scales[index], ...timeScale(plot.times, bars) };
  } else if (!numberX(spec.type)) {
    scales[index] = {
      ...scales[index],
      afterTickToLabelConversion: fitLabels(side ? roomBeside : roomUnder),
    };
  }
  if (spec.y.some((column) => onRight(spec, column))) {
    const right = axisOptions(spec.rightAxis, axisFormat(spec, true));
    scales.y1 = {
      ...right,
      position: "right",
      stacked: spec.stacked && canStack(spec),
      beginAtZero: spec.type === ChartType.BAR,
      // Its numbers are its own, and only the left axis rules the plot.
      grid: { drawOnChartArea: false, color: theme.grid },
      border: { color: theme.grid },
      ticks: { ...(right.ticks as object), color: theme.text, font: theme.font },
      title: {
        display: spec.rightAxis.title !== "",
        text: spec.rightAxis.title,
        color: theme.text,
        font: theme.titleFont,
      },
    };
  }
  return scales;
}
