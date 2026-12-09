import { ChartType } from "~/gen/dbselect/v1/chart_pb";
import {
  PALETTE,
  mixTypes,
  numberX,
  onRight,
  round,
  type Cells,
  type Column,
  type Spec,
} from "./spec";

const OTHER = "Other";

export interface Point {
  x: number;
  y: number;
  /** size is a bubble's measure, which sets its area. */
  size?: number;
  /** row is the result row the point came from. */
  row?: number;
}

export interface Dataset {
  label: string;
  /** column is the y column the dataset draws. */
  column: string;
  /** values line up with the plot's labels; a scatter's and a bubble's are its points instead. */
  values: (number | null)[];
  points: Point[];
  /** rows line up with values: the result row each came from, or undefined for one summed from several. */
  rows: (number | undefined)[];
  /** other marks the dataset that sums what had no color of its own. */
  other: boolean;
}

/** Plot is a result arranged for drawing. */
export interface Plot {
  labels: string[];
  /** times are the labels as instants, when they are dates, and not all one, which a time axis spaces. */
  times?: number[];
  datasets: Dataset[];
  /** tooltip holds each result row's values of the spec's tooltip columns. */
  tooltip: (string | null)[][];
  /** folded counts the series, or a pie's slices, summed into Other. */
  folded: number;
  /** skipped counts the values that are not numbers, which are left out. */
  skipped: number;
  /** belowLog counts the values of zero or less, which a log axis has no place for. */
  belowLog: number;
  /** unsized counts the bubbles of a size of zero or less, which are left out. */
  unsized: number;
}

const DATE =
  /^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?)?\s*(Z|[+-]\d{2}(?::?\d{2})?)?$/;

/**
 * timeOf is a date as an engine writes it, as an instant: ISO 8601's order, a space or a T between the date and the
 * time, and a zone or none. One with no zone is this machine's wall time, as the database showed it.
 */
export function timeOf(text: string): number | undefined {
  const m = DATE.exec(text.trim());
  if (!m) {
    return undefined;
  }
  const [y, mo, d, h, mi, s] = [1, 2, 3, 4, 5, 6].map((i) => Number(m[i] ?? 0)) as [
    number,
    number,
    number,
    number,
    number,
    number,
  ];
  const ms = Number((m[7] ?? "0").padEnd(3, "0").slice(0, 3));
  if (mo < 1 || mo > 12 || d < 1 || d > 31 || h > 23 || mi > 59 || s > 59) {
    return undefined;
  }
  const zone = m[8];
  if (zone === undefined) {
    return new Date(y, mo - 1, d, h, mi, s, ms).getTime();
  }
  let offset = 0;
  if (zone !== "Z") {
    const digits = zone.slice(1).replace(":", "");
    offset = (Number(digits.slice(0, 2)) * 60 + Number(digits.slice(2) || 0)) * 60_000;
    offset *= zone.startsWith("-") ? -1 : 1;
  }
  return Date.UTC(y, mo - 1, d, h, mi, s, ms) - offset;
}

function numberOf(text: string | null | undefined): number | null {
  if (text === null || text === undefined || text.trim() === "") {
    return null;
  }
  const n = Number(text);
  return Number.isFinite(n) ? n : null;
}

function labelOf(text: string | null | undefined): string {
  return text ?? "NULL";
}

function total(values: (number | null)[]): number {
  return values.reduce<number>((sum, v) => sum + Math.abs(v ?? 0), 0);
}

function dataset(label: string, column: string, other = false): Dataset {
  return { label, column, values: [], points: [], rows: [], other };
}

/**
 * fold keeps as many of the items as there are colors: when there are more, the largest keep their place and
 * the rest are summed into one.
 */
function fold<T>(items: T[], size: (item: T) => number, sum: (rest: T[]) => T): [T[], number] {
  if (items.length <= PALETTE.length) {
    return [items, 0];
  }
  const kept = new Set([...items].sort((a, b) => size(b) - size(a)).slice(0, PALETTE.length - 1));
  const rest = items.filter((item) => !kept.has(item));
  return [[...items.filter((item) => kept.has(item)), sum(rest)], rest.length];
}

function sumAt(datasets: Dataset[], length: number): (number | null)[] {
  return Array.from({ length }, (_, i) =>
    datasets.reduce<number | null>((sum, d) => {
      const v = d.values[i] ?? null;
      return v === null ? sum : (sum ?? 0) + v;
    }, null),
  );
}

/** plotOf arranges a result as the spec asks. It expects a spec problemOf has passed. */
export function plotOf(spec: Spec, columns: Column[], cells: Cells): Plot {
  const at = (name: string) => columns.findIndex((c) => c.name === name);
  const x = at(spec.x);
  const counts = { skipped: 0, belowLog: 0, unsized: 0 };
  const logged = (column: string) =>
    onRight(spec, column) ? spec.rightAxis.log : spec.leftAxis.log && !round(spec.type);
  const measure = (text: string | null | undefined, log = false): number | null => {
    const n = numberOf(text);
    // NULL and blank are a gap; anything else that is not a number is counted, to be said on the screen.
    if (n === null && text !== null && text !== undefined && text.trim() !== "") {
      counts.skipped++;
    }
    if (n !== null && log && n <= 0) {
      counts.belowLog++;
      return null;
    }
    return n;
  };
  const tooltipAt = spec.tooltip.map(at);
  const tooltip =
    tooltipAt.length === 0 ? [] : cells.map((row) => tooltipAt.map((i) => row[i] ?? null));
  const plot = (labels: string[], datasets: Dataset[], folded: number): Plot => ({
    labels,
    datasets,
    tooltip,
    folded,
    ...counts,
  });

  if (numberX(spec.type)) {
    const groups = new Map<string, Dataset>();
    const series = spec.series === "" ? -1 : at(spec.series);
    const size = spec.type === ChartType.BUBBLE ? at(spec.size) : -1;
    cells.forEach((row, r) => {
      const px = measure(row[x], spec.xAxis.log);
      const ps = size < 0 ? undefined : measure(row[size]);
      if (ps !== undefined && ps !== null && ps <= 0) {
        counts.unsized++;
        return;
      }
      for (const name of spec.y) {
        const py = measure(row[at(name)], logged(name));
        if (px === null || py === null || ps === null) {
          continue;
        }
        const label = series < 0 ? name : labelOf(row[series]);
        const group = groups.get(label) ?? dataset(label, name);
        group.points.push({ x: px, y: py, size: ps, row: r });
        groups.set(label, group);
      }
    });
    const [datasets, folded] = fold(
      [...groups.values()],
      (d) => d.points.length,
      (rest) => ({
        ...dataset(OTHER, rest[0]?.column ?? "", true),
        points: rest.flatMap((d) => d.points),
      }),
    );
    return plot([], datasets, folded);
  }

  if (round(spec.type)) {
    const column = spec.y[0] ?? "";
    const y = at(column);
    const slices = cells
      .map((row, r) => ({
        label: labelOf(row[x]),
        value: measure(row[y]),
        row: r as number | undefined,
      }))
      .filter(
        (slice): slice is { label: string; value: number; row: number | undefined } =>
          slice.value !== null,
      );
    const [kept, folded] = fold(
      slices,
      (slice) => Math.abs(slice.value),
      (rest) => ({
        label: OTHER,
        value: rest.reduce((sum, slice) => sum + slice.value, 0),
        row: undefined,
      }),
    );
    const only = {
      ...dataset(column, column, folded > 0),
      values: kept.map((slice) => slice.value),
      rows: kept.map((slice) => slice.row),
    };
    return plot(
      kept.map((slice) => slice.label),
      [only],
      folded,
    );
  }

  let drawn: Plot;
  if (spec.series !== "") {
    // One number column, split by another column's values: a dataset for each, summed where a pair repeats.
    const column = spec.y[0] ?? "";
    const series = at(spec.series);
    const y = at(column);
    const labels: string[] = [];
    const index = new Map<string, number>();
    const groups = new Map<string, Dataset>();
    cells.forEach((row, r) => {
      const label = labelOf(row[x]);
      let i = index.get(label);
      if (i === undefined) {
        i = labels.push(label) - 1;
        index.set(label, i);
      }
      const name = labelOf(row[series]);
      const group = groups.get(name) ?? dataset(name, column);
      groups.set(name, group);
      const value = measure(row[y], logged(column));
      if (value !== null) {
        const first = group.values[i] === undefined;
        group.values[i] = (group.values[i] ?? 0) + value;
        group.rows[i] = first ? r : undefined;
      }
    });
    const filled = [...groups.values()].map((d) => ({
      ...d,
      values: Array.from({ length: labels.length }, (_, i) => d.values[i] ?? null),
      rows: Array.from({ length: labels.length }, (_, i) => d.rows[i]),
    }));
    const [datasets, folded] = fold(
      filled,
      (d) => total(d.values),
      (rest) => ({
        ...dataset(OTHER, column, true),
        values: sumAt(rest, labels.length),
        rows: [],
      }),
    );
    drawn = plot(labels, datasets, folded);
  } else {
    drawn = plot(
      cells.map((row) => labelOf(row[x])),
      spec.y.map((name) => ({
        ...dataset(name, name),
        values: cells.map((row) => measure(row[at(name)], logged(name))),
        rows: cells.map((_, r) => r),
      })),
      0,
    );
  }
  // Dates are spaced by time: a DATE column's, and text that holds them, as SQLite keeps them. One date has no
  // other to be spaced from, and stays the text the database wrote.
  if (mixTypes.includes(spec.type)) {
    const times = drawn.labels.map(timeOf);
    if (times.every((t) => t !== undefined) && times.some((t) => t !== times[0])) {
      drawn.times = times;
    }
  }
  return drawn;
}
