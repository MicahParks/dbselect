import "@awesome.me/webawesome-pro/dist/components/chart/chart.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import type WaChart from "@awesome.me/webawesome-pro/dist/components/chart/chart.js";
import { faChartSimple } from "@fortawesome/sharp-solid-svg-icons/faChartSimple";
import { Chart, LogarithmicScale, TimeScale } from "chart.js";
import "chartjs-adapter-date-fns";
import annotation from "chartjs-plugin-annotation";
import { useImperativeHandle, useMemo, useRef, type ReactNode, type Ref } from "react";

import { EmptyState } from "~/components/feedback";
import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import type { Backdrop } from "~/lib/backdrop";
import { useScheme } from "~/lib/scheme";
import { formatCount } from "~/lib/text";
import { configOf, type ChartConfig } from "./config";
import { chartImage, type ImageSize } from "./image";
import { plotOf, type Plot } from "./plot";
import {
  PALETTE,
  canStack,
  cartesian,
  chartTypeText,
  numberX,
  onRight,
  problemOf,
  round,
  sideways,
  type Cells,
  type Column,
  type Spec,
} from "./spec";
import { chartTheme } from "./theme";

// Web Awesome's chart registers Chart.js's own types and axes; a log axis, a time axis, and reference lines are the app's.
Chart.register(LogarithmicScale, TimeScale, annotation);

/** ChartViewHandle exports the chart drawn as an image. */
export interface ChartViewHandle {
  image(backdrop: Backdrop): Promise<Blob>;
  /** picture is the chart for a document that says its title and its numbers itself, or undefined where none is drawn. */
  picture(size: ImageSize): Promise<ChartPicture> | undefined;
}

/** ChartPicture is a chart as a document shows it: drawn in each scheme, what it plots, and what it leaves out. */
export interface ChartPicture {
  light: Blob;
  dark: Blob;
  description: string;
  notes: string[];
}

/** withoutTitle is a chart's config with no title on the drawing, where what holds the chart already says it. */
function withoutTitle(config: ChartConfig): ChartConfig {
  const plugins = config.options.plugins as Record<string, unknown> | undefined;
  return {
    ...config,
    options: { ...config.options, plugins: { ...plugins, title: { display: false } } },
  };
}

/** ChartView draws a result as its spec asks, or says why it cannot. */
export function ChartView({
  title,
  spec,
  columns,
  cells,
  untitled,
  ref,
}: {
  title: string;
  spec: Spec;
  columns: Column[];
  cells: Cells;
  /** untitled leaves the title off the drawing, where what holds the chart already says it: a dashboard's tile. */
  untitled?: boolean;
  ref?: Ref<ChartViewHandle>;
}) {
  const { dark } = useScheme();
  // The theme's colors follow the scheme: they are read again when it changes.
  const theme = useMemo(chartTheme, [dark]);
  const problem = problemOf(spec, columns);
  const plot = useMemo(
    () => (problem === undefined ? plotOf(spec, columns, cells) : undefined),
    [problem, spec, columns, cells],
  );
  const config = useMemo(() => {
    const drawn = plot && configOf(plot, spec, theme);
    return drawn && untitled ? withoutTitle(drawn) : drawn;
  }, [plot, spec, theme, untitled]);
  const shown = useRef<WaChart | null>(null);
  useImperativeHandle(
    ref,
    () => ({
      image: async (backdrop) => {
        if (!plot || !shown.current) {
          throw new Error(problem ?? "There is no chart drawn to export.");
        }
        return chartImage(shown.current, (t) => configOf(plot, spec, t), backdrop);
      },
      picture: (size) => {
        const chart = shown.current;
        if (!plot || !chart) {
          return undefined;
        }
        const draw = (backdrop: Backdrop) =>
          chartImage(chart, (t) => withoutTitle(configOf(plot, spec, t)), backdrop, size);
        return (async () => ({
          light: await draw("light"),
          dark: await draw("dark"),
          description: describe(plot, spec),
          notes: notesOf(plot, spec),
        }))();
      },
    }),
    [plot, spec, problem],
  );
  if (!plot || !config) {
    return <ChartProblem>{problem}</ChartProblem>;
  }
  if (plot.datasets.every((d) => d.points.length === 0 && d.values.every((v) => v === null))) {
    return (
      <ChartProblem>
        There is no number to draw: {spec.y.join(", ")} holds none in this result.
      </ChartProblem>
    );
  }
  const side = sideways(spec);
  const left = spec.y.filter((column) => !onRight(spec, column));
  const across = cartesian(spec.type) ? spec.xAxis.title || spec.x : null;
  const up = cartesian(spec.type)
    ? spec.leftAxis.title || (left.length === 1 ? (left[0] ?? null) : null)
    : null;
  return (
    <figure className="chart-view">
      <wa-chart
        ref={(el: WaChart | null) => {
          shown.current = el;
        }}
        label={title}
        description={`${describe(plot, spec)} The grid view holds the same rows as a table.`}
        // The app writes the part of a Chart.js config that is its own, which Chart.js's types do not take.
        config={config as unknown as WaChart["config"]}
        stacked={spec.stacked && canStack(spec)}
        index-axis={side ? "y" : "x"}
        // Lines across the measure alone: a scatter has two measures, a pie none.
        grid={round(spec.type) ? "none" : numberX(spec.type) ? "both" : side ? "x" : "y"}
        x-label={side ? up : across}
        y-label={side ? across : up}
        without-animation
      ></wa-chart>
      <Caption plot={plot} spec={spec} />
    </figure>
  );
}

/** ChartProblem says, where the chart would be, why there is none and what in the options would draw one. */
function ChartProblem({ children }: { children: ReactNode }) {
  return (
    <div className="chart-problem">
      <EmptyState icon={faChartSimple} title="Nothing to draw yet">
        {children}
      </EmptyState>
    </div>
  );
}

/** ChartSkeleton is the shape of a chart that has not been drawn yet, while its statement runs. */
export function ChartSkeleton() {
  return (
    <div className="chart-skeleton" aria-hidden="true">
      {Array.from({ length: 7 }, (_, i) => (
        <wa-skeleton key={i} effect="sheen"></wa-skeleton>
      ))}
    </div>
  );
}

/** Caption says what the chart leaves out, and why. */
function Caption({ plot, spec }: { plot: Plot; spec: Spec }) {
  const notes = notesOf(plot, spec);
  return notes.length > 0 && <figcaption>{notes.join(" ")}</figcaption>;
}

/** notesOf is a sentence for each kind of thing the chart leaves out, and why. */
function notesOf(plot: Plot, spec: Spec): string[] {
  const notes: string[] = [];
  if (plot.folded > 0) {
    notes.push(
      `${formatCount(plot.folded)} more ${round(spec.type) ? "slices" : "series"} are summed into Other, the largest ${PALETTE.length - 1} keeping a color each.`,
    );
  }
  if (plot.skipped > 0) {
    notes.push(
      `${formatCount(plot.skipped)} ${plot.skipped === 1 ? "value is not a number and is" : "values are not numbers and are"} left out.`,
    );
  }
  if (plot.belowLog > 0) {
    notes.push(
      `${formatCount(plot.belowLog)} ${plot.belowLog === 1 ? "value is" : "values are"} zero or less, which a log axis has no place for, and left out.`,
    );
  }
  if (plot.unsized > 0) {
    notes.push(
      `${formatCount(plot.unsized)} ${plot.unsized === 1 ? "point has" : "points have"} a size of zero or less and ${plot.unsized === 1 ? "is" : "are"} left out.`,
    );
  }
  return notes;
}

/** describe is the chart in a sentence, for a reader who cannot see the drawing. */
function describe(plot: Plot, spec: Spec): string {
  const kind = chartTypeText[spec.type].toLowerCase();
  const series = plot.datasets.map((d) => d.label).join(", ");
  const count = numberX(spec.type)
    ? plot.datasets.reduce((n, d) => n + d.points.length, 0)
    : plot.labels.length;
  const sized = spec.type === ChartType.BUBBLE ? `, sized by ${spec.size}` : "";
  return `A ${kind} chart of ${series} by ${spec.x}${sized}, ${formatCount(count)} ${count === 1 ? "point" : "points"}.`;
}
