import { isFieldSet } from "@bufbuild/protobuf";

import {
  PlanMeasureSchema,
  PlanNodeSchema,
  PlanSchema,
  PlanUnit,
  PlanWarning,
  type Plan,
  type PlanMeasure,
  type PlanNode,
} from "~/gen/dbselect/v1/result_pb";
import { countOf, formatBytes } from "~/lib/text";

type Figure = "estimatedRows" | "cost" | "actualRows" | "actualMillis" | "loops";

/** figure is a number the engine reported for the node: an unset one would read as zero. */
export function figure(node: PlanNode, field: Figure): number | undefined {
  return isFieldSet(node, PlanNodeSchema.field[field]) ? node[field] : undefined;
}

/** A Step is a node of a plan in its place in the tree, with the times the tree and the flame graph draw. */
export interface Step {
  node: PlanNode;
  index: number;
  /** parent is the index of the step this one feeds, -1 for the root. */
  parent: number;
  children: number[];
  depth: number;
  /** path is the step's place in the tree: which child it is of its parent, after its parent's path. */
  path: string;
  /**
   * time is how long the step took over all its loops with its children's time, in ms. It is wall time: what the
   * processes of a parallel step each took is counted once. own leaves the children's out.
   */
  time?: number;
  own: number;
}

/** stepsOf is a plan's nodes, a parent before its children. */
export function stepsOf(plan: Plan): Step[] {
  const steps: Step[] = [];
  const walk = (node: PlanNode, parent: number, depth: number, path: string): number => {
    const millis = figure(node, "actualMillis");
    const time =
      millis === undefined
        ? undefined
        : (millis * (figure(node, "loops") ?? 1)) / Math.max(node.parallel, 1);
    const step: Step = {
      node,
      index: steps.length,
      parent,
      children: [],
      depth,
      path,
      time,
      own: 0,
    };
    steps.push(step);
    let below = 0;
    node.children.forEach((child, i) => {
      step.children.push(steps.length);
      below += walk(child, step.index, depth + 1, `${path}.${i}`);
    });
    step.own = Math.max(0, (time ?? 0) - below);
    return time ?? below;
  };
  if (plan.root) {
    walk(plan.root, -1, 0, "0");
  }
  return steps;
}

/** The warnings a node can carry, in the order they are counted and drawn. */
const WARNINGS = [PlanWarning.SPILL, PlanWarning.DISK_READ, PlanWarning.MISESTIMATE] as const;
export type Warning = (typeof WARNINGS)[number];

/** warningText is a warning's name, one and many, and what it says of its step. */
export const warningText: Record<Warning, { one: string; many: string; says: string }> = {
  [PlanWarning.SPILL]: {
    one: "spill",
    many: "spills",
    says: "Its work did not fit in memory, and went to disk",
  },
  [PlanWarning.DISK_READ]: {
    one: "disk read",
    many: "disk reads",
    says: "Most of what it read was not in the cache",
  },
  [PlanWarning.MISESTIMATE]: {
    one: "misestimate",
    many: "misestimates",
    says: "Its rows are ten times or more off the estimate",
  },
};

/** warningsOf is a node's warnings among those drawn, in their order. */
export function warningsOf(node: PlanNode): Warning[] {
  return WARNINGS.filter((w) => node.warnings.includes(w));
}

/** A Shape is what a plan has to draw: its steps, and which numbers any of them carries. */
export interface Shape {
  steps: Step[];
  /** total is the time the steps account for: the root's, or the longest step's where the root reports none. */
  total: number;
  estimated: boolean;
  costed: boolean;
  /** ran, looped, and timed are a plan with a step's actual rows, its loops, and its time. */
  ran: boolean;
  looped: boolean;
  timed: boolean;
  /** repeats is a plan with a step that ran more or less than once, whose rows are then one loop's. */
  repeats: boolean;
  /** analyzed is a plan of a statement that ran: it has an execution time, or a step with what it did. */
  analyzed: boolean;
  /** counts are how many steps carry each warning, the ones no step carries left out. */
  counts: { warning: Warning; count: number }[];
}

export function shapeOf(plan: Plan): Shape {
  const steps = stepsOf(plan);
  const has = (field: Figure) => steps.some((s) => figure(s.node, field) !== undefined);
  const ran = has("actualRows");
  const timed = has("actualMillis");
  return {
    steps,
    total: steps.reduce((max, s) => Math.max(max, s.time ?? 0), 0),
    estimated: has("estimatedRows"),
    costed: has("cost"),
    ran,
    looped: has("loops"),
    timed,
    repeats: steps.some((s) => (figure(s.node, "loops") ?? 1) !== 1),
    analyzed: isFieldSet(plan, PlanSchema.field.executionMillis) || ran || timed,
    counts: WARNINGS.map((warning) => ({
      warning,
      count: steps.filter((s) => s.node.warnings.includes(warning)).length,
    })).filter((c) => c.count > 0),
  };
}

/** rowsSay names a column of rows: one loop's where a step of either plan shown ran more than once. */
export function rowsSay(name: string, ...shapes: Shape[]): string {
  return shapes.some((s) => s.repeats) ? `${name} / loop` : name;
}

/** countedWarning is a count of a warning in words: "1 spill", "3 disk reads". */
export function countedWarning(warning: Warning, count: number): string {
  return countOf(count, warningText[warning].one, warningText[warning].many);
}

const counts = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
const hundredths = new Intl.NumberFormat(undefined, {
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
});
const tenths = new Intl.NumberFormat(undefined, {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

/** formatRows is a count of rows or loops: an average over loops keeps two decimals. */
export function formatRows(n: number): string {
  return counts.format(n);
}

export function formatMillis(ms: number): string {
  return `${hundredths.format(ms)} ms`;
}

/** formatCost keeps two digits of a cost under 10: MariaDB's and SQL Server's are fractions. */
export function formatCost(n: number): string {
  return n >= 10 || n === 0 ? tenths.format(n) : n.toPrecision(2);
}

/** formatShare is a part of a whole as a percentage: a part too small to round to one is "<1%". */
export function formatShare(share: number): string {
  const percent = Math.round(share * 100);
  return percent === 0 && share > 0 ? "<1%" : `${percent}%`;
}

/** formatMeasure is a measure's number in its unit. */
export function formatMeasure(value: number, unit: PlanUnit): string {
  switch (unit) {
    case PlanUnit.BYTES:
      return formatBytes(Math.round(value));
    case PlanUnit.MILLIS:
      return formatMillis(value);
    default:
      return formatRows(value);
  }
}

/** READ names the measure of what a node read, from the cache or from disk, on every engine that reports it. */
export const READ = "Read";

/** measureOf is the node's measure of this name. */
export function measureOf(node: PlanNode, name: string): PlanMeasure | undefined {
  return node.measures.find((m) => m.name === name);
}

/** A Reading is a measure as a step shows it: its own number, and the number with its children's where that is more. */
export interface Reading {
  name: string;
  own?: string;
  total?: string;
}

/**
 * readingsOf are the measures a step shows: those it has a number of its own for. The root shows every measure by
 * its total, which is the plan's.
 */
export function readingsOf(step: Step): Reading[] {
  return step.node.measures.flatMap((m): Reading[] => {
    const total = isFieldSet(m, PlanMeasureSchema.field.total) && m.total > m.value ? m.total : 0;
    if (m.value <= 0 && (step.parent >= 0 || total <= 0)) {
      return [];
    }
    return [
      {
        name: m.name,
        own: m.value > 0 ? formatMeasure(m.value, m.unit) : undefined,
        total: total > 0 ? formatMeasure(total, m.unit) : undefined,
      },
    ];
  });
}

/** titleOf is a step's name in a line: its operation and what it reads. */
export function titleOf(node: PlanNode): string {
  return node.relation ? `${node.operation} on ${node.relation}` : node.operation;
}
