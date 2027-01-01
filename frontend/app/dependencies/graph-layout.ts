import dagre from "@dagrejs/dagre";

import type { Point } from "~/diagram/layout";
import { DependencyDirection } from "~/gen/dbselect/v1/dependency_pb";
import {
  edgeLabel,
  type Graph,
  type GraphEdge,
  type GraphNode,
  kindLine,
  type More,
  ownLine,
  shortName,
} from "./graph";
import type { Named } from "./model";

const PAD = 12;
/** CHAR is a character of a name, and SMALL one of the smaller lines over and under it. */
const CHAR = 7.4;
const SMALL = 6.2;
/** ICON is the room a box's kind keeps for its icon. */
export const ICON = 16;
const MIN_WIDTH = 132;
const MAX_WIDTH = 288;
/** The lines of a box, by their middles: its kind, its name, and its own parts. */
export const LINES = { kind: 14, name: 31, own: 47 };
const HEIGHT = 44;
const HEIGHT_OWN = 58;
/** MORE is the box that stands for what is not drawn yet. */
const MORE = { width: 92, height: 26 };
/** MANY is how many boxes are still ranked by the shortest lines in all, whose time grows with the square of them. */
const MANY = 120;

/** Box is a thing of the graph where it is drawn, by its top left: an object, or what stands for those not drawn. */
export interface Box {
  id: string;
  x: number;
  y: number;
  width: number;
  height: number;
  node?: GraphNode;
  more?: More;
  /** name is the object's as it fits its box, cut where it is longer. */
  name: string;
}

/** Line is an edge where it is drawn. A box's own "more" hangs from it by a line with no edge. */
interface Line {
  id: string;
  from: string;
  to: string;
  edge?: GraphEdge;
  points: Point[];
  label: string;
  /** at is where the label is written. */
  at: Point;
}

export interface GraphLayout {
  boxes: Box[];
  lines: Line[];
  width: number;
  height: number;
}

/** fitted is a name cut to the widest a box is, with a mark that it was. */
function fitted(name: string): string {
  const most = Math.floor((MAX_WIDTH - 2 * PAD) / CHAR);
  return name.length > most ? `${name.slice(0, most - 1)}…` : name;
}

function sizeOf(node: GraphNode, root: Named): { width: number; height: number; name: string } {
  const name = fitted(shortName(node.object, root));
  const widest = Math.max(
    name.length * CHAR,
    ICON + kindLine(node.object).length * SMALL,
    ownLine(node.own).length * SMALL,
  );
  return {
    name,
    width: Math.min(MAX_WIDTH, Math.max(MIN_WIDTH, 2 * PAD + widest)),
    height: node.own.length > 0 ? HEIGHT_OWN : HEIGHT,
  };
}

/** labelWidth is the room a label takes on its line. */
export function labelWidth(label: string): number {
  return label === "" ? 0 : label.length * SMALL + 10;
}

/**
 * inOrder keeps the boxes that are joined to the same boxes, which may stand in any order without a line crossing
 * another, in the order they were listed, top to bottom: the layout would otherwise leave them as it last tried.
 */
function inOrder(
  ids: string[],
  drawn: { from: string; to: string }[],
): { left: string; right: string }[] {
  const joined = new Map<string, string[]>();
  for (const d of drawn) {
    joined.set(d.from, [...(joined.get(d.from) ?? []), `>${d.to}`]);
    joined.set(d.to, [...(joined.get(d.to) ?? []), `<${d.from}`]);
  }
  const last = new Map<string, string>();
  const constraints: { left: string; right: string }[] = [];
  for (const id of ids) {
    const alike = (joined.get(id) ?? []).sort().join("\n");
    const left = last.get(alike);
    if (left !== undefined) {
      constraints.push({ left, right: id });
    }
    last.set(alike, id);
  }
  return constraints;
}

/**
 * place lays the graph out left to right, each thing to the left of what it uses, so that what uses a box is on its
 * left and what it uses on its right.
 */
export function place(graph: Graph): GraphLayout {
  const root = graph.nodes[0]?.object;
  if (!root) {
    return { boxes: [], lines: [], width: 0, height: 0 };
  }
  const g = new dagre.graphlib.Graph();
  const ranker = graph.nodes.length > MANY ? "tight-tree" : "network-simplex";
  g.setGraph({ rankdir: "LR", nodesep: 14, ranksep: 64, marginx: 32, marginy: 32, ranker });
  g.setDefaultEdgeLabel(() => ({}));
  const names = new Map<string, string>();
  for (const node of graph.nodes) {
    const { name, ...size } = sizeOf(node, root);
    names.set(node.id, name);
    g.setNode(node.id, size);
  }
  const drawn: { id: string; from: string; to: string; edge?: GraphEdge; label: string }[] = [];
  for (const edge of graph.edges) {
    drawn.push({ id: edge.id, from: edge.from, to: edge.to, edge, label: edgeLabel(edge) });
  }
  for (const more of graph.more) {
    g.setNode(more.id, MORE);
    const [from, to] =
      more.side.direction === DependencyDirection.USED_BY ? [more.id, more.of] : [more.of, more.id];
    drawn.push({ id: more.id, from, to, label: "" });
  }
  for (const d of drawn) {
    g.setEdge(d.from, d.to, { width: labelWidth(d.label), height: d.label === "" ? 0 : 16, labelpos: "c" }); // prettier-ignore
  }
  dagre.layout(g, { constraints: inOrder(g.nodes(), drawn) });
  const nodes = new Map(graph.nodes.map((n) => [n.id, n]));
  const mores = new Map(graph.more.map((m) => [m.id, m]));
  const boxes: Box[] = g.nodes().map((id) => {
    const n = g.node(id);
    return {
      id,
      x: n.x - n.width / 2,
      y: n.y - n.height / 2,
      width: n.width,
      height: n.height,
      node: nodes.get(id),
      more: mores.get(id),
      name: names.get(id) ?? "",
    };
  });
  const lines: Line[] = drawn.map((d) => {
    const e = g.edge(d.from, d.to);
    const points: Point[] = e.points ?? [];
    return {
      id: d.id,
      from: d.from,
      to: d.to,
      edge: d.edge,
      points,
      label: d.label,
      at: { x: e.x ?? points[0]?.x ?? 0, y: e.y ?? points[0]?.y ?? 0 },
    };
  });
  const laid = g.graph();
  return { boxes, lines, width: laid.width ?? 0, height: laid.height ?? 0 };
}

/** found is whether a box's name, kind, or own parts hold needle, in any case. */
export function found(node: GraphNode, needle: string): boolean {
  const n = needle.trim().toLowerCase();
  const o = node.object;
  return (
    n === "" ||
    [o.schema, o.name, o.table, kindLine(o), ...node.own.map((p) => p.name)].some((text) =>
      text.toLowerCase().includes(n),
    )
  );
}
