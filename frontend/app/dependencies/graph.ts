import {
  type Dependency,
  DependencyDirection,
  DependencyEvidence,
  DependencyKind,
  type DependencyLevel,
} from "~/gen/dbselect/v1/dependency_pb";
import { listOf } from "~/lib/text";
import { callName, countedKinds, kindWord, type Named, objectKey, opensLevel } from "./model";

/** STEP is how many of a long list are drawn at a time. */
export const STEP = 24;

const relations = new Set([
  DependencyKind.TABLE,
  DependencyKind.VIEW,
  DependencyKind.MATERIALIZED_VIEW,
]);

/** boxed are the kinds drawn as boxes of their own; what else is on a table is the line to that table. */
const boxed = new Set([DependencyKind.TRIGGER, DependencyKind.EVENT]);

/** isPart is what is on a table and has no box: a key, a check, an index, a generated column, a policy. */
function isPart(o: Named): boolean {
  return o.table !== "" && !boxed.has(o.kind);
}

/** nodeId tells one box from the others. A relation is one box whichever kind of relation it was listed as. */
export function nodeId(o: Named): string {
  return relations.has(o.kind) ? JSON.stringify(["relation", o.schema, o.name]) : objectKey(o);
}

/** sideKey names one side of a box: what uses it, or what it uses. */
export function sideKey(id: string, direction: DependencyDirection): string {
  return `${direction} ${id}`;
}

/** Way is one way a thing uses another. */
interface Way {
  /** via is the part of a table the use is through: a foreign key, a check, an index. */
  via?: Named;
  evidence: DependencyEvidence;
  columns: readonly string[];
  note: string;
}

/** Side is one side of a box, as far as it is read. */
export interface Side {
  key: string;
  direction: DependencyDirection;
  state: "shut" | "reading" | "failed" | "read";
  /** found counts what the list holds that is not the box's own, and left those of them not drawn. */
  found: number;
  left: number;
  /** failure is why it could not be read, and unread what the login could not read of it. */
  failure: string;
  unread: readonly string[];
}

export interface GraphNode {
  id: string;
  object: Named;
  root: boolean;
  /** own are the box's own parts that use it: its keys, its checks, its indexes. */
  own: Named[];
  usedBy?: Side;
  uses?: Side;
}

/** GraphEdge is every way one thing uses another: from uses to. */
export interface GraphEdge {
  id: string;
  from: string;
  to: string;
  ways: Way[];
}

/** More stands for what one side of a box lists and the graph does not draw yet. */
export interface More {
  id: string;
  of: string;
  side: Side;
}

export interface Graph {
  nodes: GraphNode[];
  edges: GraphEdge[];
  more: More[];
  /** levels are the lists read, for what each says it could not see. */
  levels: DependencyLevel[];
}

/** Answer is one side's list as far as it is read. */
export interface Answer {
  level?: DependencyLevel;
  failure?: string;
}

export interface Asked {
  /** open are the sides opened, by sideKey; the root's are open always. */
  open: ReadonlySet<string>;
  read: (key: string) => Answer | undefined;
  /** shown is how many of a side's list are drawn, where that is more than STEP; all draws every one. */
  shown: ReadonlyMap<string, number>;
  all: boolean;
  /** kindOf is what a table named by one of its parts is: a table, or a view an index is on. */
  kindOf?: (schema: string, name: string) => DependencyKind | undefined;
}

/**
 * build is the graph around root: its two lists, and those of every box whose side is open, as far as each is read.
 * A box is drawn once however many lists hold it, and one reached only through a side since shut is not drawn.
 */
export function build(root: Named, asked: Asked): Graph {
  const nodes = new Map<string, GraphNode>();
  const edges = new Map<string, GraphEdge>();
  const more: More[] = [];
  const levels: DependencyLevel[] = [];
  const queue: GraphNode[] = [];
  const add = (object: Named): GraphNode => {
    const id = nodeId(object);
    const had = nodes.get(id);
    if (had) {
      return had;
    }
    const node: GraphNode = { id, object, root: queue.length === 0, own: [] };
    nodes.set(id, node);
    queue.push(node);
    return node;
  };
  const tableOf = (part: Named): Named => ({
    kind: asked.kindOf?.(part.schema, part.table) ?? DependencyKind.TABLE,
    schema: part.schema,
    name: part.table,
    table: "",
    id: "",
    type: "",
  });
  add(root);
  for (let i = 0; i < queue.length; i++) {
    const node = queue[i]!;
    for (const direction of [DependencyDirection.USED_BY, DependencyDirection.USES]) {
      if (!opensLevel(node.object, direction)) {
        continue;
      }
      const key = sideKey(node.id, direction);
      const side: Side = { key, direction, state: "shut", found: 0, left: 0, failure: "", unread: [] }; // prettier-ignore
      node[direction === DependencyDirection.USED_BY ? "usedBy" : "uses"] = side;
      if (!node.root && !asked.open.has(key)) {
        continue;
      }
      const answer = asked.read(key);
      if (answer?.failure !== undefined) {
        side.state = "failed";
        side.failure = answer.failure;
        continue;
      }
      if (!answer?.level) {
        side.state = "reading";
        continue;
      }
      side.state = "read";
      side.unread = answer.level.unread;
      levels.push(answer.level);
      const room = asked.all ? Infinity : (asked.shown.get(key) ?? STEP);
      for (const d of answer.level.dependencies) {
        if (!d.object) {
          continue;
        }
        const part = isPart(d.object);
        const at = part ? tableOf(d.object) : d.object;
        const id = nodeId(at);
        if (id === node.id) {
          if (part) {
            node.own.push(d.object);
          }
          continue;
        }
        side.found++;
        if (side.found > room) {
          side.left++;
          continue;
        }
        const other = add(at);
        const [from, to] =
          direction === DependencyDirection.USED_BY ? [other.id, node.id] : [node.id, other.id];
        const name = `${from} ${to}`;
        const edge = edges.get(name) ?? { id: name, from, to, ways: [] };
        edges.set(name, edge);
        way(edge, d, part ? d.object : undefined);
      }
      if (side.left > 0) {
        more.push({ id: `more ${key}`, of: node.id, side });
      }
    }
  }
  return { nodes: queue, edges: [...edges.values()], more, levels };
}

/** way adds one way to an edge, once: both ends' lists hold it, one by the key and one by the table. */
function way(edge: GraphEdge, d: Dependency, via: Named | undefined): void {
  const next: Way = { via, evidence: d.evidence, columns: d.columns, note: d.note };
  const same = (w: Way) => w.evidence === next.evidence;
  if (via === undefined) {
    if (!edge.ways.some(same)) {
      edge.ways.push(next);
    }
    return;
  }
  if (edge.ways.some((w) => w.via !== undefined && objectKey(w.via) === objectKey(via))) {
    return;
  }
  edge.ways = [...edge.ways.filter((w) => w.via !== undefined || !same(w)), next];
}

/** Stroke is how an edge is drawn, which its legend says in words. */
export type Stroke = "recorded" | "part" | "named";

/**
 * strokeOf is an edge's line: dashed where every way of it was only read in a source, with a dot at its start where
 * it is through a part of a table, and plain otherwise.
 */
export function strokeOf(edge: GraphEdge): Stroke {
  if (edge.ways.every((w) => w.evidence === DependencyEvidence.NAMED)) {
    return "named";
  }
  return edge.ways.some((w) => w.via !== undefined) ? "part" : "recorded";
}

/** edgeLabel is what is written on an edge: the parts it is through, and that it was only read. Often nothing. */
export function edgeLabel(edge: GraphEdge): string {
  const parts = countedKinds(edge.ways.flatMap((w) => (w.via ? [w.via] : [])));
  const said = parts.length === 1 && parts[0]!.startsWith("1 ") ? [parts[0]!.slice(2)] : parts;
  return [...said, ...(strokeOf(edge) === "named" ? ["named"] : [])].join(", ");
}

/** shortName is a box's name as it is drawn: without its schema where that is the root's. */
export function shortName(o: Named, root: Named): string {
  const name = callName(o);
  return o.schema === "" || o.schema === root.schema ? name : `${o.schema}.${name}`;
}

/** kindLine is what a box says over its name: its kind, and the table a trigger is on. */
export function kindLine(o: Named): string {
  return o.table === "" ? kindWord(o) : `${kindWord(o)} on ${o.table}`;
}

/** ownLine counts a box's own parts in one line: "2 keys, 3 indexes". */
export function ownLine(own: readonly Named[]): string {
  return countedKinds(own).join(", ");
}

/** fullName is a thing as a sentence names it: its kind and its whole name. */
export function fullName(o: Named): string {
  const name = o.schema === "" ? callName(o) : `${o.schema}.${callName(o)}`;
  return `${kindLine(o)} ${name}`;
}

/** edgeText is an edge in words, as its title and a screen reader say it. */
export function edgeText(edge: GraphEdge, from: Named, to: Named): string {
  const ways = edge.ways.map((w) => {
    const through = w.via ? `through its ${kindWord(w.via)} ${w.via.name}` : "";
    const columns = w.columns.length > 0 ? `(${w.columns.join(", ")})` : "";
    const known =
      w.evidence === DependencyEvidence.NAMED ? "named in its source, not recorded" : "recorded";
    return [through, columns, w.note, known].filter(Boolean).join(" ");
  });
  return `${fullName(from)} uses ${fullName(to)}: ${ways.join("; ")}`;
}

const NAMED = 5;

function names(objects: readonly Named[], root: Named): string {
  const said = objects.slice(0, NAMED).map((o) => shortName(o, root));
  return listOf(objects.length > NAMED ? [...said, `${objects.length - NAMED} more`] : said);
}

function sideText(side: Side | undefined, lead: string, drawn: readonly Named[], root: Named) {
  switch (side?.state) {
    case "shut":
      return drawn.length > 0 ? `${lead}: ${names(drawn, root)}, and others not read.` : "";
    case "reading":
      return `${lead}: being read.`;
    case "failed":
      return `${lead}: could not be read.`;
    case "read":
      return drawn.length === 0 ? `${lead}: none found.` : `${lead}: ${names(drawn, root)}.`;
  }
  return drawn.length > 0 ? `${lead}: ${names(drawn, root)}.` : "";
}

/**
 * nodeText is a box in words: what it is, what is drawn using it, and what it is drawn using. It begins with shown,
 * the name as the box draws it, which is what someone who speaks to the screen calls it.
 */
export function nodeText(graph: Graph, node: GraphNode, shown: string): string {
  const root = graph.nodes[0]!.object;
  const o = node.object;
  const whole = shown === shortName(o, root);
  const within = whole && o.schema !== "" && o.schema === root.schema ? ` in ${o.schema}` : "";
  const what = whole ? `${kindLine(o)}${within}` : fullName(o);
  const by = new Map(graph.nodes.map((n) => [n.id, n.object]));
  const ends = (mine: "from" | "to", theirs: "from" | "to") =>
    graph.edges.filter((e) => e[mine] === node.id).flatMap((e) => by.get(e[theirs]) ?? []);
  return [
    `${shown}, ${what}${node.root ? ", which this graph is of" : ""}.`,
    node.own.length > 0 ? `On it: ${ownLine(node.own)}.` : "",
    sideText(node.usedBy, "Used by", ends("to", "from"), root),
    sideText(node.uses, "Uses", ends("from", "to"), root),
  ]
    .filter(Boolean)
    .join(" ");
}
