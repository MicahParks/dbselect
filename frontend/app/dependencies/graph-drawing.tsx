import type { KeyboardEvent } from "react";

import { curve, Glyph, Marks } from "~/diagram/drawing";
import type { Point } from "~/diagram/layout";
import { DependencyDirection } from "~/gen/dbselect/v1/dependency_pb";
import { formatCount } from "~/lib/text";
import { kindIcons } from "./dependency-row";
import {
  edgeText,
  fullName,
  type Graph,
  type GraphNode,
  type More,
  nodeText,
  ownLine,
  type Side,
  STEP,
  strokeOf,
} from "./graph";
import { type Box, type GraphLayout, ICON, labelWidth, LINES } from "./graph-layout";
import { kindWord } from "./model";

/** SHADOW is a box's hard shadow, as the theme's small one falls. */
const SHADOW = { x: 3, y: 4.5 };
const PAD = 12;

/** LiveGraph is what the tab's drawing answers to and an exported one does not: the pointer and the keyboard. */
export interface LiveGraph {
  /** dimmed is a box the search does not match. */
  dimmed: (node: GraphNode) => boolean;
  /** lit is the box under the pointer or the focus, whose lines are drawn in the brand. */
  lit: string | undefined;
  /** selected is the box the lists beside the graph are of, and current the one the Tab key comes to. */
  selected: string;
  current: string;
  /** labels is whether every line says what it is through, or only the lit box's. */
  labels: boolean;
  onLight: (id: string, on: boolean) => void;
  onFocus: (id: string) => void;
  onSelect: (id: string) => void;
  onSide: (node: GraphNode, side: Side) => void;
  onMore: (more: More) => void;
  /** hold keeps each box's element, by its id, for the keyboard to go to. */
  hold: (id: string, element: SVGGElement | null) => void;
}

/** sideLabel is what a box's side does when it is pressed, or what it found. */
export function sideLabel(node: GraphNode, side: Side): string {
  const name = fullName(node.object);
  const what =
    side.direction === DependencyDirection.USED_BY ? `what uses ${name}` : `what ${name} uses`;
  switch (side.state) {
    case "shut":
      return `Read ${what}`;
    case "reading":
      return `Reading ${what}`;
    case "failed":
      return `Could not read ${what}: ${side.failure} Press to try again`;
  }
  const found = side.found === 0 ? "none found" : `${formatCount(side.found)} found`;
  return node.root
    ? `${what.charAt(0).toUpperCase()}${what.slice(1)}: ${found}`
    : `Hide ${what}: ${found}`;
}

/** DOT is how far along its line the dot of a use through a part is: clear of the handle its line starts under. */
const DOT = 17;

/** along is the point this far from a line's start, toward its next point. */
function along(points: Point[], far: number): Point | undefined {
  const [a, b] = points;
  if (!a || !b) {
    return undefined;
  }
  const length = Math.hypot(b.x - a.x, b.y - a.y) || 1;
  return { x: a.x + ((b.x - a.x) * far) / length, y: a.y + ((b.y - a.y) * far) / length };
}

/** moreLabel is what the box that stands for those not drawn does, after the count it shows. */
function moreLabel(more: More, of: GraphNode): string {
  const next = Math.min(STEP, more.side.left);
  const name = fullName(of.object);
  const rest =
    more.side.direction === DependencyDirection.USED_BY ? `use ${name}` : `are used by ${name}`;
  return `+${formatCount(more.side.left)} more ${rest}: draw ${formatCount(next)} of them`;
}

const glyphs: Record<Side["state"], string> = {
  shut: "+",
  reading: "\u2026",
  failed: "!",
  read: "\u2212",
};

/**
 * GraphDrawing is the graph's lines and boxes at the layout's own coordinates: what the tab pans and zooms, and all
 * an exported image holds. Without live it is the picture alone: nothing lit or dimmed, nothing to press, every
 * line's label written, and a kind in its word alone.
 */
export function GraphDrawing({
  graph,
  layout,
  uid,
  live,
}: {
  graph: Graph;
  layout: GraphLayout;
  uid: string;
  live?: LiveGraph;
}) {
  const nodes = new Map(graph.nodes.map((n) => [n.id, n]));
  const lines = layout.lines.map((line) => ({
    ...line,
    on: live?.lit !== undefined && (live.lit === line.from || live.lit === line.to),
  }));
  return (
    <>
      <defs>
        <Marks uid={uid} ink="" />
      </defs>
      {/* The lit box's lines are drawn last, over the others. */}
      {[...lines.filter((l) => !l.on), ...lines.filter((l) => l.on)].map((line) => {
        const [from, to] = [nodes.get(line.from), nodes.get(line.to)];
        const d = curve(line.points);
        if (!line.edge || !from || !to) {
          return <path key={line.id} className="dg-edge-line dg-more-line" d={d} />;
        }
        const stroke = strokeOf(line.edge);
        const dot = along(line.points, DOT);
        const dim = live?.dimmed(from) && live.dimmed(to);
        const width = labelWidth(line.label);
        return (
          <g
            key={line.id}
            className={["dg-edge", `dg-${stroke}`, line.on && "dg-on", dim && "er-dim"]
              .filter(Boolean)
              .join(" ")}
          >
            <title>{edgeText(line.edge, from.object, to.object)}</title>
            {live && <path className="er-edge-reach" d={d} />}
            <path className="dg-edge-line" d={d} markerEnd={`url(#${uid}-arrow)`} />
            {stroke === "part" && dot && (
              <circle className="dg-edge-dot" cx={dot.x} cy={dot.y} r="3.5" />
            )}
            {line.label !== "" && (!live || live.labels || line.on) && (
              <g className="dg-edge-label" transform={`translate(${line.at.x},${line.at.y})`}>
                <rect x={-width / 2} y="-8" width={width} height="16" />
                <text textAnchor="middle" dominantBaseline="central">
                  {line.label}
                </text>
              </g>
            )}
          </g>
        );
      })}
      {layout.boxes.map((box) =>
        box.node ? (
          <NodeBox key={box.id} box={box} node={box.node} graph={graph} live={live} />
        ) : (
          box.more &&
          nodes.has(box.more.of) && (
            <MoreBox
              key={box.id}
              box={box}
              more={box.more}
              of={nodes.get(box.more.of)!}
              live={live}
            />
          )
        ),
      )}
    </>
  );
}

function NodeBox({
  box,
  node,
  graph,
  live,
}: {
  box: Box;
  node: GraphNode;
  graph: Graph;
  live?: LiveGraph;
}) {
  const o = node.object;
  const short = [...(node.usedBy?.unread ?? []), ...(node.uses?.unread ?? [])];
  const kind = o.table === "" ? kindWord(o).toUpperCase() : `${kindWord(o).toUpperCase()} · ${o.table}`; // prettier-ignore
  return (
    <g
      transform={`translate(${box.x},${box.y})`}
      className={live?.dimmed(node) ? "er-dim" : undefined}
    >
      <g
        className={[
          "dg-node",
          node.root && "dg-root",
          live?.selected === box.id && "dg-selected",
          live?.lit === box.id && "dg-lit",
        ]
          .filter(Boolean)
          .join(" ")}
        data-name={fullName(o)}
        {...(live && {
          "data-node": box.id,
          onClick: () => live.onSelect(box.id),
          onPointerEnter: () => live.onLight(box.id, true),
          onPointerLeave: () => live.onLight(box.id, false),
        })}
      >
        <title>{fullName(o)}</title>
        <rect
          className="er-shadow"
          x={SHADOW.x}
          y={SHADOW.y}
          width={box.width}
          height={box.height}
        />
        <rect className="dg-box" width={box.width} height={box.height} />
        {live && (
          <Glyph
            icon={kindIcons[o.kind]}
            x={PAD}
            y={LINES.kind - 5}
            size={10}
            className="dg-kind-icon"
          />
        )}
        <text
          className="dg-kind"
          x={PAD + (live ? ICON : 0)}
          y={LINES.kind}
          dominantBaseline="central"
        >
          {kind}
        </text>
        {/* The name is the button, so its accessible name begins with what it shows; a press anywhere selects. */}
        <g
          ref={(element) => live?.hold(box.id, element)}
          className="dg-title"
          {...(live && {
            role: "button",
            tabIndex: live.current === box.id ? 0 : -1,
            "aria-label": nodeText(graph, node, box.name),
            "aria-pressed": live.selected === box.id,
            "data-node": box.id,
            onFocus: () => live.onFocus(box.id),
            onBlur: () => live.onLight(box.id, false),
          })}
        >
          <text className="dg-name" x={PAD} y={LINES.name} dominantBaseline="central">
            {box.name}
          </text>
        </g>
        {node.own.length > 0 && (
          <text className="dg-own" x={PAD} y={LINES.own} dominantBaseline="central">
            {ownLine(node.own)}
          </text>
        )}
        {short.length > 0 && (
          <g className="dg-short" transform={`translate(${box.width - 22},-8)`}>
            <title>{`This list is short. ${[...new Set(short)].join(" ")}`}</title>
            <rect width="16" height="16" />
            <text x="8" y="8" textAnchor="middle" dominantBaseline="central">
              !
            </text>
          </g>
        )}
      </g>
      {live &&
        [node.usedBy, node.uses].map(
          (side, i) =>
            side && (
              <Handle
                key={side.key}
                node={node}
                side={side}
                x={i === 0 ? 0 : box.width}
                y={box.height / 2}
                live={live}
              />
            ),
        )}
    </g>
  );
}

/** Handle is one side of a box: what reads that side's list, hides it again, and says what was found. */
function Handle({
  node,
  side,
  x,
  y,
  live,
}: {
  node: GraphNode;
  side: Side;
  x: number;
  y: number;
  live: LiveGraph;
}) {
  // The root's lists are always drawn, so its sides say only what is still being read, failed, or found nothing.
  const fixed = node.root && side.state !== "failed";
  if (fixed && side.state === "read" && side.found > 0) {
    return null;
  }
  const label = sideLabel(node, side);
  const press = () => live.onSide(node, side);
  return (
    <g
      className={`dg-handle dg-handle-${side.state}`}
      transform={`translate(${x},${y})`}
      data-side={side.direction === DependencyDirection.USED_BY ? "used-by" : "uses"}
      {...(fixed
        ? { role: "img", "aria-label": label }
        : {
            role: "button",
            tabIndex: -1,
            "aria-label": label,
            "aria-expanded": side.state !== "shut",
            onClick: press,
            onKeyDown: (e: KeyboardEvent) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                e.stopPropagation();
                press();
              }
            },
          })}
    >
      <title>{label}</title>
      {!fixed && <circle className="dg-handle-reach" r="13" />}
      <rect x="-9" y="-9" width="18" height="18" />
      <text textAnchor="middle" dominantBaseline="central">
        {side.state === "read" && side.found === 0 ? "\u2205" : glyphs[side.state]}
      </text>
    </g>
  );
}

function MoreBox({
  box,
  more,
  of,
  live,
}: {
  box: Box;
  more: More;
  of: GraphNode;
  live?: LiveGraph;
}) {
  const label = moreLabel(more, of);
  return (
    <g
      ref={(element) => live?.hold(box.id, element)}
      className="dg-more"
      transform={`translate(${box.x},${box.y})`}
      {...(live && {
        role: "button",
        tabIndex: live.current === box.id ? 0 : -1,
        "aria-label": label,
        "data-node": box.id,
        onClick: () => live.onMore(more),
        onFocus: () => live.onFocus(box.id),
      })}
    >
      <title>{label}</title>
      <rect width={box.width} height={box.height} />
      <text x={box.width / 2} y={box.height / 2} textAnchor="middle" dominantBaseline="central">
        {`+${formatCount(more.side.left)} more`}
      </text>
    </g>
  );
}
