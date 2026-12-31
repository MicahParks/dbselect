import {
  edgeName,
  HEADER,
  type Edge,
  type Key,
  type Layout,
  type Listed,
  loop,
  type Placed,
  type Point,
  ROW,
  size,
  target,
} from "./layout";

/** GAP is the paper left between boxes, and between a box and the diagram's edge. */
const GAP = 24;

type Box = Pick<Placed, "x" | "y" | "width" | "height">;

const across = (a: Box, b: Box, gap = 0) => a.x < b.x + b.width + gap && b.x < a.x + a.width + gap;
const apart = (a: Box, b: Box, gap: number) =>
  !across(a, b, gap) || a.y >= b.y + b.height + gap || b.y >= a.y + a.height + gap;

const boxId = (t: Listed) => t.id ?? t.name;

/** rowY is where a box's row i is centred, the first under its name. */
export const rowY = (i: number) => HEADER + i * ROW + ROW / 2 + 2;

/**
 * placeOver draws tables and keys over a layout of the database's own, so staging a change moves nothing else: a
 * box keeps its place, one not yet made is where at has it, and a box that grew pushes down only those it would
 * cover. A key whose ends moved, or that isn't of the layout, runs straight from the row that holds it to the row
 * it references.
 */
export function placeOver(
  base: Layout,
  tables: Listed[],
  keys: Key[],
  at: ReadonlyMap<string, Point>,
): Layout {
  const before = new Map(base.nodes.map((n) => [n.id, n]));
  const nodes: Placed[] = tables.flatMap((t) => {
    const id = boxId(t);
    const place = before.get(id) ?? at.get(id);
    return place ? [{ id, schema: "", name: t.name, table: t, x: place.x, y: place.y, ...size(t) }] : []; // prettier-ignore
  });
  pushDown(nodes, before);
  const known = new Set(nodes.map((n) => n.id));
  for (const n of base.nodes) {
    if (!n.table && !known.has(n.id)) {
      nodes.push(n);
      known.add(n.id);
    }
  }
  // A new key to a table of another schema brings its stub, beside the table that holds it.
  for (const k of keys) {
    const from = nodes.find((n) => n.id === k.table);
    const id = target(k);
    if (from && k.referencedSchema !== "" && !known.has(id)) {
      const stub = { name: id, columns: [], others: 0 };
      const { width } = size(stub);
      const spot = freeSpot(
        nodes,
        { width, height: HEADER },
        {
          x: from.x + from.width + 3 * GAP + width / 2,
          y: from.y + HEADER / 2,
        },
      );
      nodes.push({
        id,
        schema: k.referencedSchema,
        name: k.referencedTable,
        ...spot,
        width,
        height: HEADER,
      });
      known.add(id);
    }
  }

  const placed = new Map(nodes.map((n) => [n.id, n]));
  const routes = new Map(base.edges.map((e) => [edgeName(e.key), e]));
  const stays = (n: Placed) => {
    const was = before.get(n.id);
    return was?.x === n.x && was.y === n.y && was.width === n.width;
  };
  const edges = keys.flatMap((key): Edge[] => {
    const [from, to] = [placed.get(key.table), placed.get(target(key))];
    if (!from || !to) {
      return [];
    }
    const route = routes.get(edgeName(key));
    const points =
      route && stays(from) && stays(to)
        ? route.points
        : from === to
          ? loop(from)
          : straight(from, rowOf(from, key.columns[0]), to, rowOf(to, key.referencedColumns[0]));
    return [{ key, from: from.id, to: to.id, points }];
  });
  const far = (of: (n: Placed) => number, least: number) =>
    Math.max(least, ...nodes.map((n) => of(n) + GAP));
  return {
    nodes,
    edges,
    width: far((n) => n.x + n.width, base.width),
    height: far((n) => n.y + n.height, base.height),
  };
}

/** pushDown moves each box down clear of one above it that grew over it. */
function pushDown(nodes: Placed[], before: ReadonlyMap<string, Placed>): void {
  const order = nodes.filter((n) => before.has(n.id)).sort((a, b) => a.y - b.y);
  for (const [i, upper] of order.entries()) {
    const was = before.get(upper.id)!;
    for (const lower of order.slice(i + 1)) {
      const held = before.get(lower.id)!;
      if (across(upper, lower) && held.y >= was.y + was.height) {
        lower.y = Math.max(lower.y, upper.y + upper.height + Math.min(GAP, held.y - was.y - was.height)); // prettier-ignore
      }
    }
  }
}

/** rowOf is where the row of a box's column is, from the box's top: its name's where it lists no such column. */
function rowOf(n: Placed, column: string | undefined): number {
  const i = n.table?.columns.findIndex((c) => c.id === column || c.name === column) ?? -1;
  return i < 0 ? HEADER / 2 : rowY(i);
}

/**
 * straight is a line from a row of one box to a row of another: out of the side that faces it, and into the side it
 * comes to. Boxes one over the other are joined round their end.
 */
export function straight(from: Box, fromRow: number, to: Box, toRow: number): Point[] {
  const start = from.y + fromRow;
  const end = to.y + toRow;
  if (across(from, to)) {
    const out = Math.max(from.x + from.width, to.x + to.width) + GAP;
    return [
      { x: from.x + from.width, y: start },
      { x: out, y: start },
      { x: out, y: end },
      { x: to.x + to.width, y: end },
    ];
  }
  const right = to.x > from.x;
  const [a, b] = right ? [from.x + from.width, to.x] : [from.x, to.x + to.width];
  const middle = (a + b) / 2;
  return [
    { x: a, y: start },
    { x: middle, y: start },
    { x: middle, y: end },
    { x: b, y: end },
  ];
}

/** freeSpot is the top left of the free paper nearest a point that holds a box of this size, in a widening spiral. */
export function freeSpot(
  boxes: readonly Box[],
  { width, height }: { width: number; height: number },
  near: Point,
): Point {
  const around = (dx: number, dy: number): Box => ({
    x: Math.max(GAP, Math.round(near.x - width / 2 + dx)),
    y: Math.max(GAP, Math.round(near.y - height / 2 + dy)),
    width,
    height,
  });
  const free = (box: Box) => boxes.every((other) => apart(box, other, GAP));
  for (let ring = 0; ring < 400; ring++) {
    const reach = ring * GAP;
    const steps = Math.max(1, ring * 8);
    for (let i = 0; i < steps; i++) {
      const turn = (i / steps) * 2 * Math.PI;
      const box = around(Math.cos(turn) * reach, Math.sin(turn) * reach);
      if (free(box)) {
        return { x: box.x, y: box.y };
      }
    }
  }
  return { x: GAP, y: Math.max(0, ...boxes.map((b) => b.y + b.height)) + GAP };
}

/** middle is the point half way along a line as it is drawn, for a mark on it. */
export function middle(points: readonly Point[]): Point {
  const mix = (a: Point, b: Point): Point => ({ x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 });
  const [a, b, c] = points;
  if (!a || !b) {
    return a ?? { x: 0, y: 0 };
  }
  if (points.length === 2) {
    return mix(a, b);
  }
  if (points.length === 3) {
    return mix(b, mix(a, c!));
  }
  const i = Math.floor((points.length - 1) / 2);
  return mix(points[i]!, points[i + 1]!);
}

/** hit is the box a point is on, and the row of it, by their ids. */
export function hit(
  layout: Pick<Layout, "nodes">,
  { x, y }: Point,
): { table: string; column?: string } | undefined {
  const n = layout.nodes.findLast(
    (box) => x >= box.x && x <= box.x + box.width && y >= box.y && y <= box.y + box.height,
  );
  if (!n) {
    return undefined;
  }
  const column = n.table?.columns[Math.floor((y - n.y - HEADER - 2) / ROW)];
  return { table: n.id, column: column && y >= n.y + HEADER ? (column.id ?? column.name) : undefined }; // prettier-ignore
}

export type Direction = "ArrowLeft" | "ArrowRight" | "ArrowUp" | "ArrowDown";

/** toward is the box nearest another one that way: the least far along it, and further where it is off to a side. */
export function toward(nodes: readonly Placed[], from: string, way: Direction): string | undefined {
  const start = nodes.find((n) => n.id === from);
  if (!start) {
    return nodes[0]?.id;
  }
  const centre = (n: Placed) => ({ x: n.x + n.width / 2, y: n.y + n.height / 2 });
  const o = centre(start);
  let best: { id: string; far: number } | undefined;
  for (const n of nodes) {
    const c = centre(n);
    const [dx, dy] = [c.x - o.x, c.y - o.y];
    const [along, aside] = {
      ArrowLeft: [-dx, dy],
      ArrowRight: [dx, dy],
      ArrowUp: [-dy, dx],
      ArrowDown: [dy, dx],
    }[way] as [number, number];
    const far = along + 2 * Math.abs(aside);
    if (n.id !== from && along > 1 && far < (best?.far ?? Infinity)) {
      best = { id: n.id, far };
    }
  }
  return best?.id;
}
