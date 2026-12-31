import { isFieldSet, type MessageInitShape } from "@bufbuild/protobuf";

import {
  AxisSchema,
  ChartType,
  LegendPosition,
  LineShape,
  NumberFormatSchema,
  NumberStyle,
  ReferenceSchema,
  type Axis,
  type ChartSpec,
  type ChartSpecSchema,
  type NumberFormat,
} from "~/gen/dbselect/v1/chart_pb";
import { TypeCategory, type ResultColumn, type Row } from "~/gen/dbselect/v1/result_pb";

/** FormatSpec is how a column's numbers are written, as a NumberFormat holds it. */
export interface FormatSpec {
  style: NumberStyle;
  currency: string;
  unit: string;
  decimals?: number;
  compact: boolean;
}

/** StyleSpec is how one y column is drawn where it differs from the chart. */
export interface StyleSpec {
  column: string;
  type: ChartType;
  rightAxis: boolean;
  format?: FormatSpec;
}

export interface AxisSpec {
  title: string;
  min?: number;
  max?: number;
  log: boolean;
}

export interface ReferenceSpec {
  label: string;
  rightAxis: boolean;
  value: number;
  to?: number;
}

/** Spec is how a result is drawn: the fields of a ChartSpec, as the chart's controls hold them. */
export interface Spec {
  type: ChartType;
  x: string;
  y: string[];
  series: string;
  stacked: boolean;
  horizontal: boolean;
  size: string;
  columns: StyleSpec[];
  tooltip: string[];
  xAxis: AxisSpec;
  leftAxis: AxisSpec;
  rightAxis: AxisSpec;
  references: ReferenceSpec[];
  legend: LegendPosition;
  lineShape: LineShape;
}

export type Column = Pick<ResultColumn, "name" | "category">;

/** Cells are a result's values as the engine wrote them, a row at a time. */
export type Cells = (string | null)[][];

export function cellsOf(rows: Row[]): Cells {
  return rows.map((row) => row.cells.map((cell) => (cell.isNull ? null : cell.text)));
}

export const chartTypes = [
  ChartType.BAR,
  ChartType.LINE,
  ChartType.AREA,
  ChartType.SCATTER,
  ChartType.BUBBLE,
  ChartType.PIE,
  ChartType.DOUGHNUT,
  ChartType.POLAR_AREA,
  ChartType.RADAR,
];

export const chartTypeText: Record<ChartType, string> = {
  [ChartType.UNSPECIFIED]: "",
  [ChartType.BAR]: "Bar",
  [ChartType.LINE]: "Line",
  [ChartType.AREA]: "Area",
  [ChartType.SCATTER]: "Scatter",
  [ChartType.PIE]: "Pie",
  [ChartType.DOUGHNUT]: "Doughnut",
  [ChartType.RADAR]: "Radar",
  [ChartType.POLAR_AREA]: "Polar area",
  [ChartType.BUBBLE]: "Bubble",
};

/**
 * PALETTE is the charts' colors: the theme's own ramps at one step, in the order that keeps neighbors apart
 * for color-blind eyes in both schemes. A chart never draws more series than it has colors.
 */
export const PALETTE = ["blue", "yellow", "pink", "purple", "orange", "indigo"].map(
  (hue) => `var(--wa-color-${hue}-50)`,
);

const noAxis: AxisSpec = { title: "", log: false };

/** blankSpec is a spec of no more than its type and columns. */
export function blankSpec(type: ChartType, x: string, y: string[]): Spec {
  return {
    type,
    x,
    y,
    series: "",
    stacked: false,
    horizontal: false,
    size: "",
    columns: [],
    tooltip: [],
    xAxis: noAxis,
    leftAxis: noAxis,
    rightAxis: noAxis,
    references: [],
    legend: LegendPosition.UNSPECIFIED,
    lineShape: LineShape.UNSPECIFIED,
  };
}

/** round reports a chart of slices: one number column, no axes. */
export function round(type: ChartType): boolean {
  return type === ChartType.PIE || type === ChartType.DOUGHNUT || type === ChartType.POLAR_AREA;
}

/** radial reports a chart whose values reach out from a center along one axis. */
export function radial(type: ChartType): boolean {
  return type === ChartType.RADAR || type === ChartType.POLAR_AREA;
}

/** cartesian reports a chart drawn on an x and a y axis. */
export function cartesian(type: ChartType): boolean {
  return !round(type) && type !== ChartType.RADAR;
}

/** numberX reports a chart whose x is a number column. */
export function numberX(type: ChartType): boolean {
  return type === ChartType.SCATTER || type === ChartType.BUBBLE;
}

/** sideways reports a chart whose bars run across: `horizontal` turns a bar chart and no other. */
export function sideways(spec: Spec): boolean {
  return spec.type === ChartType.BAR && spec.horizontal;
}

/** mixTypes are the types a mixable chart is drawn as, and each of its columns may be drawn as. */
export const mixTypes: readonly ChartType[] = [ChartType.BAR, ChartType.LINE, ChartType.AREA];

/** mixable reports a chart whose columns can each be drawn as a bar, a line, or an area. */
export function mixable(spec: Spec): boolean {
  return mixTypes.includes(spec.type) && !sideways(spec);
}

/** canSplitAxes reports a chart that can measure a column on a right axis. */
export function canSplitAxes(spec: Spec): boolean {
  return cartesian(spec.type) && !sideways(spec) && spec.y.length > 1;
}

function numeric(column: Column): boolean {
  return column.category === TypeCategory.NUMBER;
}

/** canStack reports a chart whose datasets can sit on one another. */
export function canStack(spec: Spec): boolean {
  return mixTypes.includes(spec.type) && (spec.y.length > 1 || spec.series !== "");
}

/** styleOf is how a y column is drawn: its entry in columns, or the chart's own way. */
export function styleOf(spec: Spec, column: string): StyleSpec {
  return (
    spec.columns.find((c) => c.column === column) ?? {
      column,
      type: ChartType.UNSPECIFIED,
      rightAxis: false,
    }
  );
}

/** drawnAs is the type a y column is drawn as. */
export function drawnAs(spec: Spec, column: string): ChartType {
  const own = styleOf(spec, column).type;
  return own === ChartType.UNSPECIFIED ? spec.type : own;
}

/** onRight reports a y column measured on the right axis. */
export function onRight(spec: Spec, column: string): boolean {
  return styleOf(spec, column).rightAxis;
}

/** drawsLines reports a chart with a line or an area in it, which a line shape shapes. */
function drawsLines(spec: Spec): boolean {
  return spec.y.some((column) =>
    [ChartType.LINE, ChartType.AREA, ChartType.RADAR].includes(drawnAs(spec, column)),
  );
}

/** guessSpec is a first drawing of a result: its first label column across, its number columns up. */
export function guessSpec(columns: Column[]): Spec | undefined {
  const x = columns.find((c) => !numeric(c)) ?? columns[0];
  const y = columns.filter((c) => numeric(c) && c !== x).slice(0, PALETTE.length);
  if (!x || y.length === 0) {
    return undefined;
  }
  return blankSpec(
    x.category === TypeCategory.DATETIME ? ChartType.LINE : ChartType.BAR,
    x.name,
    y.map((c) => c.name),
  );
}

/**
 * fitted is the spec with what its type and columns cannot draw let go, so that every control's choice leaves a
 * spec the server's rules take.
 */
export function fitted(spec: Spec): Spec {
  const next = { ...spec };
  if (round(next.type)) {
    next.y = next.y.slice(0, 1);
    next.series = "";
  }
  if (next.y.length !== 1) {
    next.series = "";
  }
  if (next.type !== ChartType.BAR) {
    next.horizontal = false;
  }
  if (next.type !== ChartType.BUBBLE) {
    next.size = "";
  }
  next.columns = next.columns
    .filter((c) => next.y.includes(c.column))
    .map((c) => ({
      ...c,
      type: mixable(next) ? c.type : ChartType.UNSPECIFIED,
      rightAxis: c.rightAxis && cartesian(next.type) && !sideways(next),
    }));
  if (next.y.every((column) => onRight(next, column))) {
    next.columns = next.columns.map((c) => ({ ...c, rightAxis: false }));
  }
  const right = next.y.some((column) => onRight(next, column));
  if (!cartesian(next.type)) {
    next.xAxis = noAxis;
    next.references = [];
  } else if (!numberX(next.type)) {
    next.xAxis = { ...noAxis, title: next.xAxis.title };
  }
  if (round(next.type) && !radial(next.type)) {
    next.leftAxis = noAxis;
  } else if (radial(next.type)) {
    next.leftAxis = { ...noAxis, min: next.leftAxis.min, max: next.leftAxis.max };
  }
  if (!right) {
    next.rightAxis = noAxis;
    next.references = next.references.filter((r) => !r.rightAxis);
  }
  if (
    !drawsLines(next) ||
    (next.type === ChartType.RADAR && next.lineShape === LineShape.STEPPED)
  ) {
    next.lineShape = LineShape.UNSPECIFIED;
  }
  if (!canStack(next)) {
    next.stacked = false;
  }
  return next;
}

/** withType is the spec after the type changes: what the new type cannot draw is let go. */
export function withType(spec: Spec, type: ChartType, columns: Column[] = []): Spec {
  const next = fitted({ ...spec, type });
  if (type === ChartType.BUBBLE && next.size === "") {
    next.size =
      columns.find((c) => numeric(c) && c.name !== next.x && !next.y.includes(c.name))?.name ?? "";
  }
  return next;
}

/** withY is the spec after its number columns change: a series splits one column, so it goes with a second. */
export function withY(spec: Spec, y: string[]): Spec {
  return fitted({ ...spec, y: round(spec.type) ? y.slice(-1) : y.slice(0, PALETTE.length) });
}

/** withStyle is the spec with one y column's way of drawing changed. */
export function withStyle(spec: Spec, column: string, change: Partial<StyleSpec>): Spec {
  const style = { ...styleOf(spec, column), ...change };
  return fitted({
    ...spec,
    columns: [...spec.columns.filter((c) => c.column !== column), style].sort(
      (a, b) => spec.y.indexOf(a.column) - spec.y.indexOf(b.column),
    ),
  });
}

/** columnsDrawn are the positions, in the result's order, of the columns the chart shows: drawn, or in its tooltip. */
export function columnsDrawn(spec: Spec, columns: Column[]): number[] {
  const names = [spec.x, ...spec.y, spec.series, spec.size, ...spec.tooltip];
  const at = names.map((name) => columns.findIndex((c) => name !== "" && c.name === name));
  return [...new Set(at)].filter((i) => i >= 0).sort((a, b) => a - b);
}

/** problemOf says why a result cannot be drawn as the spec asks, in words for the screen. */
export function problemOf(spec: Spec, columns: Column[]): string | undefined {
  const has = (name: string) => columns.some((c) => c.name === name);
  const missing = [spec.x, ...spec.y, spec.series, spec.size, ...spec.tooltip].find(
    (name) => name !== "" && !has(name),
  );
  if (missing !== undefined) {
    return `The result has no column named ${missing}.`;
  }
  if (spec.x === "") {
    return "Pick the column that labels each row.";
  }
  if (spec.y.length === 0) {
    return "Pick a number column to draw.";
  }
  if (spec.type === ChartType.BUBBLE && spec.size === "") {
    return "Pick the number column that sizes each point.";
  }
  const axes: [string, AxisSpec][] = [
    ["x axis", spec.xAxis],
    ["left axis", spec.leftAxis],
    ["right axis", spec.rightAxis],
  ];
  for (const [name, axis] of axes) {
    if (axis.min !== undefined && axis.max !== undefined && axis.min >= axis.max) {
      return `The ${name}'s min is not below its max.`;
    }
    if (axis.log && ((axis.min ?? 1) <= 0 || (axis.max ?? 1) <= 0)) {
      return `The ${name} is a log axis, which has no place for zero or less.`;
    }
  }
  return undefined;
}

function axisOf(axis: Axis | undefined): AxisSpec {
  if (!axis) {
    return noAxis;
  }
  return {
    title: axis.title,
    min: isFieldSet(axis, AxisSchema.field.min) ? axis.min : undefined,
    max: isFieldSet(axis, AxisSchema.field.max) ? axis.max : undefined,
    log: axis.log,
  };
}

function formatOf(format: NumberFormat | undefined): FormatSpec | undefined {
  if (!format) {
    return undefined;
  }
  return {
    style: format.style,
    currency: format.currency,
    unit: format.unit,
    decimals: isFieldSet(format, NumberFormatSchema.field.decimals) ? format.decimals : undefined,
    compact: format.compact,
  };
}

/** specOf is a chart's spec as the controls hold it. */
export function specOf(spec: ChartSpec | undefined): Spec {
  if (!spec) {
    return blankSpec(ChartType.UNSPECIFIED, "", []);
  }
  return {
    type: spec.type,
    x: spec.x,
    y: spec.y,
    series: spec.series,
    stacked: spec.stacked,
    horizontal: spec.horizontal,
    size: spec.size,
    columns: spec.columns.map((c) => ({
      column: c.column,
      type: c.type,
      rightAxis: c.rightAxis,
      format: formatOf(c.format),
    })),
    tooltip: spec.tooltip,
    xAxis: axisOf(spec.xAxis),
    leftAxis: axisOf(spec.leftAxis),
    rightAxis: axisOf(spec.rightAxis),
    references: spec.references.map((r) => ({
      label: r.label,
      rightAxis: r.rightAxis,
      value: r.value,
      to: isFieldSet(r, ReferenceSchema.field.to) ? r.to : undefined,
    })),
    legend: spec.legend,
    lineShape: spec.lineShape,
  };
}

function emptyFormat(format: FormatSpec | undefined): boolean {
  return (
    !format ||
    (format.style === NumberStyle.UNSPECIFIED &&
      format.currency === "" &&
      format.unit === "" &&
      format.decimals === undefined &&
      !format.compact)
  );
}

function axisInit(axis: AxisSpec): AxisSpec | undefined {
  const empty = axis.title === "" && axis.min === undefined && axis.max === undefined && !axis.log;
  return empty ? undefined : { ...axis };
}

/**
 * specInit is the spec as a request carries it, with nothing that draws as the default would: what the server
 * keeps, so two specs that draw alike compare alike.
 */
export function specInit(spec: Spec): MessageInitShape<typeof ChartSpecSchema> {
  return {
    ...spec,
    columns: spec.columns
      .map((c) => ({ ...c, format: emptyFormat(c.format) ? undefined : c.format }))
      .filter((c) => c.type !== ChartType.UNSPECIFIED || c.rightAxis || c.format !== undefined),
    xAxis: axisInit(spec.xAxis),
    leftAxis: axisInit(spec.leftAxis),
    rightAxis: axisInit(spec.rightAxis),
  };
}
