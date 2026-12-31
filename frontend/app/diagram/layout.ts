import dagre from "@dagrejs/dagre";

import type { DiagramColumn, DiagramForeignKey, DiagramTable } from "~/gen/dbselect/v1/diagram_pb";

/** DRAW_ALL is the most tables drawn whole; a larger schema opens on a table and its neighbours. */
export const DRAW_ALL = 60;

export const HEADER = 28;
export const ROW = 20;
const PAD = 12;
const CHAR = 7.4;
/** GUTTER is the room a row leaves at its start for its mark, in Design. */
export const GUTTER = 12;
const MIN_WIDTH = 150;
const MAX_WIDTH = 360;

export interface Point {
  x: number;
  y: number;
}

/** Mark is what waits on a thing drawn: it is to be made, changed, or dropped. */
export type Mark = "new" | "changed" | "dropped";

/** ListedColumn is a column as its box lists it. foreign is false on one that is of no key, where every one is listed. */
export interface ListedColumn extends Pick<DiagramColumn, "name" | "dataType" | "primaryKey"> {
  /** id tells it from the table's others while its name changes: the name the database has for it, or its own. */
  id?: string;
  foreign?: boolean;
  mark?: Mark;
  /** misfit is a change that no longer fits the database. */
  misfit?: boolean;
}

/** Listed is a table as its box lists it: its key columns and a count of the rest, or in Design every column. */
export interface Listed {
  /** id is the box's own where that is not the table's name: a table not yet made, or one renamed. */
  id?: string;
  name: string;
  /** columns are the primary key's and every foreign key's of the table, in ordinal order. */
  columns: ListedColumn[];
  others: number;
  /** designed is a box drawn in Design, whose rows leave room for their marks. */
  designed?: boolean;
  mark?: Mark;
  misfit?: boolean;
}

/** Key is a foreign key as it is drawn. */
export interface Key extends Pick<
  DiagramForeignKey,
  "name" | "table" | "columns" | "referencedSchema" | "referencedTable" | "referencedColumns"
> {
  /** id tells a key not yet made from the others. */
  id?: number;
  mark?: Mark;
  misfit?: boolean;
}

/** Placed is a box at its top left: a table of the schema, or a stub for one another schema holds. */
export interface Placed {
  id: string;
  schema: string;
  name: string;
  table?: Listed;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface Edge {
  key: Key;
  from: string;
  to: string;
  points: Point[];
}

export interface Layout {
  nodes: Placed[];
  edges: Edge[];
  width: number;
  height: number;
}

/** target is the box a key points at: a table of the schema by its name, another schema's as schema.name. */
export function target(key: Key): string {
  return key.referencedSchema === ""
    ? key.referencedTable
    : `${key.referencedSchema}.${key.referencedTable}`;
}

/** listed reads each table as its box lists it, from every column it has and the schema's foreign keys. */
export function listed(tables: DiagramTable[], keys: DiagramForeignKey[]): Listed[] {
  const foreign = new Map<string, Set<string>>();
  for (const k of keys) {
    const held = foreign.get(k.table) ?? new Set<string>();
    for (const c of k.columns) {
      held.add(c);
    }
    foreign.set(k.table, held);
  }
  return tables.map((t) => {
    const columns = t.columns.filter((c) => c.primaryKey || foreign.get(t.name)?.has(c.name));
    return { name: t.name, columns, others: t.columns.length - columns.length };
  });
}

export function size(t: Listed): { width: number; height: number } {
  const lines = t.columns.map((c) => `${c.name}  ${c.dataType}`.length + 3);
  const chars = Math.max(t.name.length, ...lines, t.others > 0 ? 12 : 0);
  const rows = t.columns.length + (t.others > 0 ? 1 : 0);
  return {
    width: Math.min(
      MAX_WIDTH,
      Math.max(MIN_WIDTH, PAD * 2 + (t.designed ? GUTTER : 0) + chars * CHAR),
    ),
    height: HEADER + Math.max(rows, 1) * ROW + PAD / 2,
  };
}

/**
 * layout places the tables and the keys among them left to right, a key's table before the one it references,
 * with a stub for each table of another schema a key reaches. A key to a table not given is left out.
 */
export function layout(tables: Listed[], keys: Key[]): Layout {
  const g = new dagre.graphlib.Graph({ multigraph: true });
  g.setGraph({ rankdir: "RL", nodesep: 28, ranksep: 72, marginx: 24, marginy: 24 });
  g.setDefaultEdgeLabel(() => ({}));
  const byName = new Map(tables.map((t) => [t.name, t]));
  for (const t of tables) {
    g.setNode(t.name, size(t));
  }
  const drawn = keys.filter(
    (k) => byName.has(k.table) && (k.referencedSchema !== "" || byName.has(k.referencedTable)),
  );
  // A key to its own table is drawn as a loop beside it (loop), not routed by dagre.
  for (const k of drawn) {
    const to = target(k);
    if (to === k.table) {
      continue;
    }
    if (!g.hasNode(to)) {
      g.setNode(to, { width: Math.max(MIN_WIDTH, PAD * 2 + to.length * CHAR), height: HEADER });
    }
    g.setEdge(k.table, to, {}, edgeName(k));
  }
  dagre.layout(g);
  const nodes: Placed[] = g.nodes().map((id) => {
    const n = g.node(id);
    const table = byName.get(id);
    const [schema, name] = table ? ["", id] : splitStub(id);
    return {
      id,
      schema,
      name,
      table,
      x: n.x - n.width / 2,
      y: n.y - n.height / 2,
      width: n.width,
      height: n.height,
    };
  });
  const placed = new Map(nodes.map((n) => [n.id, n]));
  const edges: Edge[] = drawn.map((k) => {
    const to = target(k);
    const points =
      to === k.table ? loop(placed.get(to)!) : (g.edge(k.table, to, edgeName(k)).points ?? []);
    return { key: k, from: k.table, to, points };
  });
  const graph = g.graph();
  return { nodes, edges, width: graph.width ?? 0, height: graph.height ?? 0 };
}

/** edgeName names a key's edge among the schema's: its table, its name, and its columns. */
export function edgeName(k: Key): string {
  return k.id !== undefined ? `+${k.id}` : `${k.table}:${k.name}:${k.columns.join(",")}`;
}

/**
 * loop is a key to its own table, drawn over the box's top left corner into the side of its name: clear of the
 * edges, which meet a box's sides at its middle, and of its "+N" button at the top right.
 */
export function loop(n: Placed): Point[] {
  const into = n.y + HEADER / 2;
  return [
    { x: n.x + 28, y: n.y },
    { x: n.x + 28, y: n.y - 16 },
    { x: n.x - 16, y: n.y - 16 },
    { x: n.x - 16, y: into },
    { x: n.x, y: into },
  ];
}

function splitStub(id: string): [string, string] {
  const dot = id.indexOf(".");
  return [id.slice(0, dot), id.slice(dot + 1)];
}

/** neighbours are the schema's tables one key from name, either way, less name itself. */
export function neighbours(name: string, keys: DiagramForeignKey[]): Set<string> {
  const out = new Set<string>();
  for (const k of keys) {
    if (k.referencedSchema !== "") {
      continue;
    }
    if (k.table === name) {
      out.add(k.referencedTable);
    }
    if (k.referencedTable === name) {
      out.add(k.table);
    }
  }
  out.delete(name);
  return out;
}

/**
 * shown is the tables drawn: every one where the schema has DRAW_ALL or fewer and none is in focus, else the
 * centre, its neighbours, and those of each table added.
 */
export function shown(
  tables: DiagramTable[],
  keys: DiagramForeignKey[],
  centre: string | undefined,
  added: ReadonlySet<string>,
): DiagramTable[] {
  if (centre === undefined) {
    return tables.length <= DRAW_ALL ? tables : [];
  }
  const names = new Set([centre, ...neighbours(centre, keys)]);
  for (const name of added) {
    names.add(name);
    for (const n of neighbours(name, keys)) {
      names.add(n);
    }
  }
  return tables.filter((t) => names.has(t.name));
}

/** matches is a table whose name or a listed column's holds needle, in any case. */
export function matches(t: Listed, needle: string): boolean {
  const n = needle.trim().toLowerCase();
  return (
    n === "" ||
    t.name.toLowerCase().includes(n) ||
    t.columns.some((c) => c.name.toLowerCase().includes(n))
  );
}

/** path is an edge's points as an SVG path. */
export function path(points: Point[]): string {
  return points
    .map((p, i) => `${i === 0 ? "M" : "L"}${p.x.toFixed(1)},${p.y.toFixed(1)}`)
    .join(" ");
}
