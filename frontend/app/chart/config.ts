import { ChartType, LegendPosition, LineShape } from "~/gen/dbselect/v1/chart_pb";
import { formatter } from "./format";
import type { Dataset, Plot, Point } from "./plot";
import { scalesOf } from "./scales";
import {
  PALETTE,
  canStack,
  drawnAs,
  numberX,
  onRight,
  round,
  sideways,
  styleOf,
  type Spec,
} from "./spec";
import type { ChartTheme } from "./theme";

/** OTHER_COLOR is the series or slice that holds what PALETTE has no color for. */
const OTHER_COLOR = "var(--wa-color-neutral-50)";
const SURFACE = "var(--wa-color-surface-default)";

/** BUBBLE_RADIUS is the largest bubble's radius: 24 pixels across. The smallest is drawn at MIN_RADIUS. */
const BUBBLE_RADIUS = 12;
const MIN_RADIUS = 2;

/** ChartConfig is the part of a Chart.js configuration the app writes; Web Awesome's chart fills in the rest. */
export interface ChartConfig {
  type: "bar" | "line" | "scatter" | "bubble" | "pie" | "doughnut" | "polarArea" | "radar";
  data: {
    labels: (string | number)[];
    datasets: Record<string, unknown>[];
  };
  options: Record<string, unknown>;
}

const kinds: Record<ChartType, ChartConfig["type"]> = {
  [ChartType.UNSPECIFIED]: "bar",
  [ChartType.BAR]: "bar",
  [ChartType.LINE]: "line",
  [ChartType.AREA]: "line",
  [ChartType.SCATTER]: "scatter",
  [ChartType.PIE]: "pie",
  [ChartType.DOUGHNUT]: "doughnut",
  [ChartType.RADAR]: "radar",
  [ChartType.POLAR_AREA]: "polarArea",
  [ChartType.BUBBLE]: "bubble",
};

const legendPositions: Record<LegendPosition, string | undefined> = {
  [LegendPosition.UNSPECIFIED]: undefined,
  [LegendPosition.TOP]: "top",
  [LegendPosition.BOTTOM]: "bottom",
  [LegendPosition.LEFT]: "left",
  [LegendPosition.RIGHT]: "right",
  [LegendPosition.NONE]: undefined,
};

function colorOf(d: Dataset, i: number): string {
  return d.other ? OTHER_COLOR : (PALETTE[i] ?? OTHER_COLOR);
}

function fill(color: string, percent: number): string {
  return `color-mix(in srgb, ${color} ${percent}%, transparent)`;
}

function lineShape(spec: Spec): Record<string, unknown> {
  switch (spec.lineShape) {
    case LineShape.SMOOTH:
      return spec.type === ChartType.RADAR
        ? { tension: 0.3 }
        : { cubicInterpolationMode: "monotone" };
    case LineShape.STEPPED:
      return { stepped: true };
    default:
      return {};
  }
}

function datasetOf(
  plot: Plot,
  spec: Spec,
  d: Dataset,
  i: number,
  maxSize: number,
): Record<string, unknown> {
  const color = colorOf(d, i);
  const stacked = spec.stacked && canStack(spec);
  const axis = onRight(spec, d.column) ? { yAxisID: "y1" } : {};
  switch (spec.type) {
    case ChartType.SCATTER:
    case ChartType.BUBBLE: {
      const bubble = spec.type === ChartType.BUBBLE;
      return {
        label: d.label,
        data: d.points.map((p) => ({
          ...p,
          r: bubble
            ? Math.max(MIN_RADIUS, BUBBLE_RADIUS * Math.sqrt((p.size ?? 0) / maxSize))
            : undefined,
        })),
        // Bubbles overlap: a fill a little short of solid shows the one behind, and a rim in the color keeps each.
        backgroundColor: bubble ? fill(color, 70) : color,
        // Web Awesome's chart fills a point with its border's color where the dataset names none.
        pointBackgroundColor: bubble ? fill(color, 70) : color,
        borderColor: bubble ? color : SURFACE,
        pointRadius: bubble ? undefined : 4,
        pointHoverRadius: bubble ? undefined : 6,
        borderWidth: 1,
        ...axis,
      };
    }
    case ChartType.PIE:
    case ChartType.DOUGHNUT:
    case ChartType.POLAR_AREA: {
      const last = d.values.length - 1;
      return {
        label: d.label,
        data: d.values,
        backgroundColor: d.values.map((_, slice) =>
          d.other && slice === last ? OTHER_COLOR : (PALETTE[slice] ?? OTHER_COLOR),
        ),
        // A gap of the surface's own color sets the slices apart, where a drawn border would add ink.
        borderColor: SURFACE,
        borderWidth: 2,
      };
    }
    case ChartType.RADAR:
      return {
        label: d.label,
        data: d.values,
        borderColor: color,
        backgroundColor: fill(color, 20),
        pointBackgroundColor: color,
        fill: true,
        borderWidth: 2,
        pointRadius: 3,
        pointHoverRadius: 5,
        ...lineShape(spec),
      };
  }
  const own = drawnAs(spec, d.column);
  const mixed = own !== spec.type;
  if (own === ChartType.LINE || own === ChartType.AREA) {
    return {
      ...(mixed ? { type: "line" } : {}),
      label: d.label,
      data: d.values,
      borderColor: color,
      backgroundColor: own === ChartType.AREA ? fill(color, 30) : color,
      // A stacked area fills down to the one beneath it in its stack: bars stack with bars, lines with lines.
      fill: own === ChartType.AREA ? (stacked ? "stack" : "origin") : false,
      pointRadius: plot.labels.length > 60 ? 0 : 3,
      pointHoverRadius: 5,
      // A series absent at a label is not a gap in it: its line runs on to its next point. A NULL is one.
      spanGaps: spec.series !== "",
      ...order(own),
      ...lineShape(spec),
      ...axis,
    };
  }
  return {
    ...(mixed ? { type: "bar" } : {}),
    label: d.label,
    data: d.values,
    backgroundColor: color,
    borderColor: SURFACE,
    borderWidth: stacked ? 1 : 0,
    ...order(own),
    ...axis,
  };
}

/** order draws lines in front of areas, and areas in front of bars; Chart.js draws a lower order last. */
function order(type: ChartType): { order: number } {
  return { order: type === ChartType.LINE ? 0 : type === ChartType.AREA ? 1 : 2 };
}

/** tooltipOptions write a point's numbers in its column's format, and add the tooltip columns of its row. */
function tooltipOptions(plot: Plot, spec: Spec): Record<string, unknown> {
  interface Item {
    datasetIndex: number;
    dataIndex: number;
    label: string;
    formattedValue: string;
    raw: unknown;
  }
  const writers = new Map(
    spec.y.map((column) => [column, formatter(styleOf(spec, column).format)]),
  );
  const write = (d: Dataset | undefined, n: number, fallback: string) => {
    const w = d && writers.get(d.column);
    return w ? w(n) : fallback;
  };
  const sizeName = spec.size;
  const callbacks: Record<string, unknown> = {
    label: (item: Item) => {
      const d = plot.datasets[item.datasetIndex];
      if (numberX(spec.type)) {
        const p = item.raw as Point;
        const size = p.size === undefined ? "" : `, ${sizeName}: ${p.size.toLocaleString()}`;
        return `${d?.label ?? ""}: (${p.x.toLocaleString()}, ${write(d, p.y, String(p.y))})${size}`;
      }
      const name = round(spec.type) ? item.label : (d?.label ?? "");
      const value =
        typeof item.raw === "number"
          ? write(d, item.raw, item.formattedValue)
          : item.formattedValue;
      return `${name}: ${value}`;
    },
  };
  if (plot.tooltip.length > 0) {
    callbacks.afterLabel = (item: Item) => {
      const d = plot.datasets[item.datasetIndex];
      const row = numberX(spec.type) ? (item.raw as Point).row : d?.rows[item.dataIndex];
      const values = row === undefined ? undefined : plot.tooltip[row];
      return values ? spec.tooltip.map((name, i) => `${name}: ${values[i] ?? "NULL"}`) : [];
    };
  }
  if (plot.times) {
    // A time axis would write the instant its own way: the title is the date as the database wrote it.
    callbacks.title = (items: Item[]) => plot.labels[items[0]?.dataIndex ?? 0] ?? "";
  }
  // A line is drawn in front of the bars it is mixed with; the tooltip keeps the datasets in their own order.
  return { callbacks, itemSort: (a: Item, b: Item) => a.datasetIndex - b.datasetIndex };
}

/** annotationsOf are the spec's reference lines and bands, as chartjs-plugin-annotation draws them. */
function annotationsOf(spec: Spec, theme: ChartTheme): Record<string, unknown>[] {
  const label = (content: string, position: unknown) => ({
    display: content !== "",
    content,
    position,
    color: theme.text,
    backgroundColor: theme.surface,
    font: theme.font,
    padding: 4,
  });
  const side = sideways(spec);
  return spec.references.map((ref) => {
    const scale = side ? "x" : ref.rightAxis ? "y1" : "y";
    if (ref.to === undefined) {
      return {
        type: "line",
        scaleID: scale,
        value: ref.value,
        borderColor: theme.reference,
        borderWidth: 1.5,
        borderDash: [6, 4],
        drawTime: "afterDatasetsDraw",
        label: label(ref.label, "end"),
      };
    }
    const [low, high] = [Math.min(ref.value, ref.to), Math.max(ref.value, ref.to)];
    const bounds = side ? { xMin: low, xMax: high } : { yScaleID: scale, yMin: low, yMax: high };
    return {
      type: "box",
      ...bounds,
      backgroundColor: theme.band,
      borderWidth: 0,
      drawTime: "beforeDatasetsDraw",
      label: { ...label(ref.label, { x: "start", y: "start" }), backgroundColor: "transparent" },
    };
  });
}

function legendOf(plot: Plot, spec: Spec): Record<string, unknown> {
  if (spec.legend === LegendPosition.NONE) {
    return { display: false };
  }
  // The legend keeps the datasets in their own order, which a line drawn in front of bars would change.
  const labels = {
    sort: (a: { datasetIndex: number }, b: { datasetIndex: number }) =>
      a.datasetIndex - b.datasetIndex,
  };
  const position = legendPositions[spec.legend];
  if (position) {
    return { display: true, position, labels };
  }
  // One series is named by the chart's title; a pie's slices are its legend.
  return { display: plot.datasets.length > 1 || round(spec.type), labels };
}

/** configOf is the plot as Web Awesome's chart takes it: each dataset in its own color, by its place. */
export function configOf(plot: Plot, spec: Spec, theme: ChartTheme): ChartConfig {
  const sizes = plot.datasets.flatMap((d) => d.points.map((p) => p.size ?? 0));
  const maxSize = Math.max(1e-300, ...sizes);
  const options: Record<string, unknown> = {
    plugins: {
      legend: legendOf(plot, spec),
      tooltip: tooltipOptions(plot, spec),
      annotation: { annotations: annotationsOf(spec, theme) },
    },
  };
  const scales = scalesOf(plot, spec, theme);
  if (scales) {
    options.scales = scales;
  }
  return {
    type: kinds[spec.type],
    data: {
      labels: plot.times ?? plot.labels,
      datasets: plot.datasets.map((d, i) => datasetOf(plot, spec, d, i, maxSize)),
    },
    options,
  };
}
