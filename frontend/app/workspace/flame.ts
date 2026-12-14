import { figure, type Step } from "./plan";

/** FlameBy is what a flame graph's widths measure: time where the plan ran, else its cost, else only its shape. */
export type FlameBy = "time" | "cost" | "shape";

/** HEAT is where each step of the color scale begins, as a step's own share of the whole. */
export const HEAT = [0, 0.05, 0.15, 0.3, 0.5] as const;

/** SLIVER is the least part of the graph's width a step takes, so one that took no time can still be seen. */
const SLIVER = 0.002;

/** A FlameCell is a step's box in the graph: as wide as what it and its children took, under the step it feeds. */
export interface FlameCell {
  /** step is the index of the cell's step. */
  step: number;
  depth: number;
  /** x and width are fractions of the graph's width. */
  x: number;
  width: number;
  /** share is the step's own part of the whole, 0 to 1, and heat its place on the color scale. */
  share: number;
  heat: number;
  /** above is a step over the one zoomed to: drawn full width, as the way back out. */
  above: boolean;
}

export interface Flame {
  by: FlameBy;
  /** cells holds a cell for each step, at the step's index. */
  cells: FlameCell[];
  rows: number;
}

function heatOf(share: number): number {
  return HEAT.findLastIndex((from) => share >= from);
}

/**
 * flameOf lays a plan out as an icicle: the root across the top, each step under its parent and as wide as its part
 * of the parent's time. A step whose children report more than it does is as wide as they are.
 */
export function flameOf(steps: Step[]): Flame {
  const cost = (s: Step) => figure(s.node, "cost") ?? 0;
  const by: FlameBy = steps.some((s) => (s.time ?? 0) > 0)
    ? "time"
    : steps.some((s) => cost(s) > 0)
      ? "cost"
      : "shape";
  const own = steps.map((s) => {
    switch (by) {
      case "time":
        return s.own;
      case "cost":
        return Math.max(0, cost(s) - s.children.reduce((sum, c) => sum + cost(steps[c]!), 0));
      default:
        return s.children.length === 0 ? 1 : 0;
    }
  });
  const whole = own.reduce((sum, n) => sum + n, 0);
  const least = by === "shape" ? 0 : whole * SLIVER;
  // A child comes after its parent, so walking back sums a step's children before the step.
  const sized = own.map((n) => Math.max(n, least));
  for (let i = steps.length - 1; i > 0; i--) {
    sized[steps[i]!.parent]! += sized[i]!;
  }
  const cells: FlameCell[] = [];
  for (const s of steps) {
    const share = by === "shape" || whole === 0 ? 0 : own[s.index]! / whole;
    const up = cells[s.parent];
    let x = up?.x ?? 0;
    if (up) {
      for (const sibling of steps[s.parent]!.children) {
        if (sibling === s.index) {
          break;
        }
        x += cells[sibling]!.width;
      }
    }
    cells.push({
      step: s.index,
      depth: s.depth,
      x,
      width: up ? (up.width * sized[s.index]!) / sized[s.parent]! : 1,
      share,
      heat: heatOf(share),
      above: false,
    });
  }
  return { by, cells, rows: steps.reduce((max, s) => Math.max(max, s.depth + 1), 0) };
}

/**
 * zoomed is the graph with one step across its whole width: that step's subtree scaled to it, and the steps above
 * it full width, each a way back out.
 */
export function zoomed(flame: Flame, steps: Step[], root: number): FlameCell[] {
  const at = flame.cells[root];
  if (!at || root === 0) {
    return flame.cells;
  }
  const above = new Set<number>();
  for (let up = steps[root]!.parent; up >= 0; up = steps[up]!.parent) {
    above.add(up);
  }
  return flame.cells.flatMap((cell): FlameCell[] => {
    if (above.has(cell.step)) {
      return [{ ...cell, x: 0, width: 1, above: true }];
    }
    return inSubtree(steps, cell.step, root)
      ? [{ ...cell, x: (cell.x - at.x) / at.width, width: cell.width / at.width }]
      : [];
  });
}

function inSubtree(steps: Step[], step: number, root: number): boolean {
  for (let up = step; up >= 0; up = steps[up]!.parent) {
    if (up === root) {
      return true;
    }
  }
  return false;
}

export type FlameMove = "up" | "down" | "left" | "right" | "first" | "last";

/**
 * moved is the step the keyboard reaches from one drawn: its parent above, its first child below, and its
 * neighbors of the same depth beside it. It stays where there is none.
 */
export function moved(cells: FlameCell[], steps: Step[], from: number, move: FlameMove): number {
  const drawn = new Map(cells.map((c) => [c.step, c]));
  const here = drawn.get(from);
  if (!here) {
    return cells[0]?.step ?? from;
  }
  switch (move) {
    case "up":
      return drawn.has(steps[from]!.parent) ? steps[from]!.parent : from;
    case "down":
      return steps[from]!.children.find((c) => drawn.has(c)) ?? from;
    case "first":
      return cells[0]!.step;
    case "last":
      return cells.at(-1)!.step;
    default: {
      const row = cells.filter((c) => c.depth === here.depth).sort((a, b) => a.x - b.x);
      const next = row[row.indexOf(here) + (move === "left" ? -1 : 1)];
      return next?.step ?? from;
    }
  }
}
