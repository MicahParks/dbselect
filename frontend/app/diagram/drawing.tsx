import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faLink } from "@fortawesome/sharp-solid-svg-icons/faLink";
import type { KeyboardEvent } from "react";

import { HEADER, ROW, edgeName, path, type Layout, type Placed, type Point } from "./layout";

/** SHADOW is a box's hard shadow, as the theme's small one falls. */
const SHADOW = { x: 3, y: 4.5 };

/** rowY is where a box's row i is centred, the first under its name. */
const rowY = (i: number) => HEADER + i * ROW + ROW / 2 + 2;

/** Live is what the tab's drawing answers to and an exported one does not: the filter, the pointer, the keyboard. */
export interface Live {
  /** dimmed is a table the filter does not match. */
  dimmed: (name: string) => boolean;
  /** hidden counts each table's neighbours not drawn, which its button adds. */
  hidden: ReadonlyMap<string, number>;
  /** lit is the box under the pointer or the focus, whose keys are drawn in the brand. */
  lit: string | undefined;
  /** onLight says the pointer or the focus came to a box, or left it. */
  onLight: (id: string, on: boolean) => void;
  onOpen: (node: Placed) => void;
  onAdd: (name: string) => void;
}

/** curve is an edge's points as a smooth path through them: a B-spline that begins and ends on the boxes. */
function curve(points: Point[]): string {
  const [first, ...rest] = points;
  const last = points.at(-1);
  if (!first || !last || points.length < 3) {
    return path(points);
  }
  const at = (p: Point) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`;
  const mix = (a: Point, b: Point, t: number): Point => ({
    x: a.x + (b.x - a.x) * t,
    y: a.y + (b.y - a.y) * t,
  });
  let d = `M${at(first)}`;
  for (let i = 0; i < rest.length - 1; i++) {
    const corner = rest[i]!;
    const to = i === rest.length - 2 ? last : mix(corner, rest[i + 1]!, 0.5);
    d += ` Q${at(corner)} ${at(to)}`;
  }
  return d;
}

/**
 * Drawing is the layout's keys and boxes at the layout's own coordinates, with the marks a key ends in, named by
 * uid: what the tab pans and zooms, and all an exported image holds. Without live it is the picture alone: nothing
 * dimmed or lit, no "+N" buttons, and nothing to focus or click.
 */
export function Drawing({ layout, uid, live }: { layout: Layout; uid: string; live?: Live }) {
  const edges = layout.edges.map((e) => ({
    ...e,
    on: live !== undefined && (live.lit === e.from || live.lit === e.to),
  }));
  return (
    <>
      <defs>
        <marker
          id={`${uid}-arrow`}
          viewBox="0 0 10 10"
          refX="9"
          refY="5"
          markerWidth="9"
          markerHeight="9"
          markerUnits="userSpaceOnUse"
          orient="auto-start-reverse"
        >
          <path d="M0,0.5 L10,5 L0,9.5 z" fill="context-stroke" />
        </marker>
        <marker
          id={`${uid}-foot`}
          viewBox="0 0 8 8"
          refX="4"
          refY="4"
          markerWidth="7"
          markerHeight="7"
          markerUnits="userSpaceOnUse"
        >
          <circle cx="4" cy="4" r="3.5" fill="context-stroke" />
        </marker>
      </defs>
      {/* The lit table's keys are drawn last, over the others. */}
      {[...edges.filter((e) => !e.on), ...edges.filter((e) => e.on)].map((e) => {
        const d = e.from === e.to ? path(e.points) : curve(e.points);
        return (
          <g
            key={edgeName(e.key)}
            className={[
              "er-edge",
              e.on && "er-on",
              live?.dimmed(e.from) && live.dimmed(e.to) && "er-dim",
            ]
              .filter(Boolean)
              .join(" ")}
          >
            <title>
              {`${e.key.name ? e.key.name + ": " : ""}${e.from} (${e.key.columns.join(", ")}) references ${e.to} (${e.key.referencedColumns.join(", ")})`}
            </title>
            {live && <path className="er-edge-reach" d={d} />}
            <path
              className="er-edge-line"
              d={d}
              markerStart={`url(#${uid}-foot)`}
              markerEnd={`url(#${uid}-arrow)`}
            />
          </g>
        );
      })}
      {layout.nodes.map((n) => (
        <TableBox key={n.id} node={n} live={live} />
      ))}
    </>
  );
}

function TableBox({ node, live }: { node: Placed; live?: Live }) {
  const t = node.table;
  const label = t ? node.name : `${node.schema}.${node.name}`;
  const hidden = live?.hidden.get(node.name) ?? 0;
  const adds = `Add the ${hidden} table${hidden === 1 ? "" : "s"} one key from ${node.name}`;
  return (
    <g
      transform={`translate(${node.x},${node.y})`}
      className={t && live?.dimmed(node.name) ? "er-dim" : undefined}
    >
      <g
        className={t ? "er-table" : "er-table er-stub"}
        data-table={label}
        {...(live && {
          onClick: () => live.onOpen(node),
          onPointerEnter: () => live.onLight(node.id, true),
          onPointerLeave: () => live.onLight(node.id, false),
        })}
      >
        {t && (
          <rect
            className="er-shadow"
            x={SHADOW.x}
            y={SHADOW.y}
            width={node.width}
            height={node.height}
          />
        )}
        <rect className="er-box" width={node.width} height={node.height} />
        {/* The name is the link, so its accessible name holds what it shows; a click anywhere on the box opens it too. */}
        <g
          className="er-title"
          {...(live && {
            role: "link",
            tabIndex: 0,
            "aria-label": `Open ${label}`,
            onKeyDown: (e: KeyboardEvent) => {
              if (e.key === "Enter") {
                live.onOpen(node);
              }
            },
            onFocus: () => live.onLight(node.id, true),
            onBlur: () => live.onLight(node.id, false),
          })}
        >
          <rect className="er-header" width={node.width} height={HEADER} />
          <text className="er-name" x="10" y={HEADER / 2} dominantBaseline="central">
            {label}
          </text>
        </g>
        {t?.columns.map((c, i) => {
          const y = rowY(i);
          return (
            <g key={c.name}>
              {live ? (
                <Glyph
                  icon={c.primaryKey ? faKey : faLink}
                  x={10}
                  y={y - 5}
                  size={10}
                  className={c.primaryKey ? "er-key" : "er-fk"}
                />
              ) : (
                // An export writes the key's kind where the tab draws a Pro icon: an exported file is the
                // customer's to change, and a Pro icon's paths may not be handed on so.
                <text
                  className={c.primaryKey ? "er-mark er-key" : "er-mark er-fk"}
                  x="15"
                  y={y}
                  textAnchor="middle"
                  dominantBaseline="central"
                >
                  {c.primaryKey ? "PK" : "FK"}
                </text>
              )}
              <text className="er-column" x="26" y={y} dominantBaseline="central">
                {c.name}
              </text>
              <text
                className="er-type"
                x={node.width - 10}
                y={y}
                textAnchor="end"
                dominantBaseline="central"
              >
                {c.dataType}
              </text>
            </g>
          );
        })}
        {t && t.others > 0 && (
          <text className="er-more" x="26" y={rowY(t.columns.length)} dominantBaseline="central">
            {`+${t.others} column${t.others === 1 ? "" : "s"}`}
          </text>
        )}
        {t && t.columns.length === 0 && t.others === 0 && (
          <text className="er-more" x="26" y={rowY(0)} dominantBaseline="central">
            no columns
          </text>
        )}
      </g>
      {live && hidden > 0 && (
        <g
          className="er-add"
          role="button"
          tabIndex={0}
          aria-label={adds}
          transform={`translate(${node.width - 4},${-4})`}
          onClick={() => live.onAdd(node.name)}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              live.onAdd(node.name);
            }
          }}
        >
          <title>{adds}</title>
          <rect x="-26" y="-9" width="34" height="18" />
          <text x="-9" y="0" textAnchor="middle" dominantBaseline="central">
            {`+${hidden}`}
          </text>
        </g>
      )}
    </g>
  );
}

/** Glyph draws a Font Awesome icon's path inside the SVG, size units tall, its top left at x and y. */
function Glyph({
  icon,
  x,
  y,
  size,
  className,
}: {
  icon: IconDefinition;
  x: number;
  y: number;
  size: number;
  className: string;
}) {
  const [width, height, , , data] = icon.icon;
  const scale = size / height;
  return (
    <path
      className={className}
      d={Array.isArray(data) ? data.join(" ") : data}
      transform={`translate(${x + (size - width * scale) / 2},${y}) scale(${scale})`}
    />
  );
}
