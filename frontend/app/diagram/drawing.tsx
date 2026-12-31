import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faLink } from "@fortawesome/sharp-solid-svg-icons/faLink";
import type { KeyboardEvent, PointerEvent } from "react";

import {
  edgeName,
  GUTTER,
  HEADER,
  type Key,
  type Layout,
  type Mark,
  path,
  type Placed,
  type Point,
  ROW,
} from "./layout";
import { middle, rowY } from "./place";

/** SHADOW is a box's hard shadow, as the theme's small one falls. */
const SHADOW = { x: 3, y: 4.5 };

const signs: Record<Mark, string> = { new: "+", changed: "~", dropped: "\u2212" };

/** Designing is what a drawing in Design answers to more: which box is selected, and a key being drawn. */
export interface Designing {
  selected: string | undefined;
  /** flash is the box an undone or drawn change was on. */
  flash: string | undefined;
  /** from is the column a key is being drawn from, and to the box and the column it would reference. */
  from?: { table: string; column: string };
  to?: { table: string; column?: string };
  onSelect: (table: string) => void;
  /** onHandle takes hold of a column's handle, to draw a key from it. */
  onHandle: (e: PointerEvent, table: string, column: string) => void;
}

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
  design?: Designing;
}

/** curve is an edge's points as a smooth path through them: a B-spline that begins and ends on the boxes. */
export function curve(points: Point[]): string {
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
  const design = live?.design;
  // A key's marks take its line's color, which an exported picture writes into them: one pair for each color.
  const inks = ["", ...new Set(edges.flatMap((e) => (e.key.mark ? [`-${e.key.mark}`] : [])))];
  return (
    <>
      <defs>
        {inks.map((ink) => (
          <Marks key={ink} uid={uid} ink={ink} />
        ))}
      </defs>
      {/* The lit table's keys are drawn last, over the others. */}
      {[...edges.filter((e) => !e.on), ...edges.filter((e) => e.on)].map((e) => {
        const d = e.from === e.to ? path(e.points) : curve(e.points);
        const mark = e.key.mark;
        const ink = mark ? `-${mark}` : "";
        const says = keyText(layout, e.key, e.from, e.to);
        const at = middle(e.points);
        return (
          <g
            key={edgeName(e.key)}
            className={[
              "er-edge",
              e.on && "er-on",
              mark && `er-key-${mark}`,
              e.key.misfit && "er-misfit",
              live?.dimmed(e.from) && live.dimmed(e.to) && "er-dim",
            ]
              .filter(Boolean)
              .join(" ")}
            {...(design &&
              mark && {
                role: "button",
                tabIndex: 0,
                "aria-label": `${mark === "new" ? "New" : "Dropped"} key: ${says}`,
                "data-key": edgeName(e.key),
                onClick: () => design.onSelect(e.from),
              })}
          >
            <title>{says}</title>
            {live && <path className="er-edge-reach" d={d} />}
            <path
              className="er-edge-line"
              d={d}
              markerStart={`url(#${uid}-foot${ink})`}
              markerEnd={`url(#${uid}-arrow${ink})`}
            />
            {mark && (
              <g transform={`translate(${at.x},${at.y})`}>
                <circle className="er-edge-sign" r="7" />
                <text
                  className="er-edge-glyph"
                  y="0"
                  textAnchor="middle"
                  dominantBaseline="central"
                >
                  {e.key.misfit ? "!" : mark === "new" ? "+" : "\u00d7"}
                </text>
              </g>
            )}
          </g>
        );
      })}
      {layout.nodes.map((n) => (
        <TableBox key={n.id} node={n} live={live} />
      ))}
    </>
  );
}

/** keyText is a key in words, by its tables' names as they are drawn. */
function keyText(layout: Layout, key: Key, from: string, to: string): string {
  const name = (id: string) => {
    const n = layout.nodes.find((node) => node.id === id);
    return n?.table ? n.name : id;
  };
  return `${key.name ? key.name + ": " : ""}${name(from)} (${key.columns.join(", ")}) references ${name(to)} (${key.referencedColumns.join(", ")})`;
}

/** Marks are what a key's line begins and ends in, named by uid and ink. */
export function Marks({ uid, ink }: { uid: string; ink: string }) {
  return (
    <>
      <marker
        id={`${uid}-arrow${ink}`}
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
        id={`${uid}-foot${ink}`}
        viewBox="0 0 8 8"
        refX="4"
        refY="4"
        markerWidth="7"
        markerHeight="7"
        markerUnits="userSpaceOnUse"
      >
        <circle cx="4" cy="4" r="3.5" fill="context-stroke" />
      </marker>
    </>
  );
}

const words: Record<Mark, string> = { new: "NEW", changed: "CHANGED", dropped: "DROPPED" };

function TableBox({ node, live }: { node: Placed; live?: Live }) {
  const t = node.table;
  const label = t ? node.name : `${node.schema}.${node.name}`;
  const hidden = live?.hidden.get(node.id) ?? 0;
  const adds = `Add the ${hidden} table${hidden === 1 ? "" : "s"} one key from ${node.name}`;
  const design = t && live?.design;
  const open = design ? () => design.onSelect(node.id) : () => live?.onOpen(node);
  const inset = t?.designed ? GUTTER : 0;
  const tag = t?.misfit ? "NO LONGER FITS" : t?.mark && words[t.mark];
  const target = design && design.to?.table === node.id;
  return (
    <g
      transform={`translate(${node.x},${node.y})`}
      className={t && live?.dimmed(node.name) ? "er-dim" : undefined}
    >
      <g
        className={[
          t ? "er-table" : "er-table er-stub",
          t?.mark && `er-table-${t.mark}`,
          t?.misfit && "er-misfit",
          design && design.selected === node.id && "er-selected",
          design && design.flash === node.id && "er-flash",
          target && "er-target",
        ]
          .filter(Boolean)
          .join(" ")}
        data-table={label}
        {...(live && {
          onClick: open,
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
            tabIndex: 0,
            ...(design
              ? {
                  role: "button",
                  "aria-label": `Design ${label}${tag ? `, ${tag.toLowerCase()}` : ""}`,
                  "aria-pressed": design.selected === node.id,
                  "data-box": node.id,
                }
              : {
                  role: "link",
                  "aria-label": `Open ${label}`,
                  onKeyDown: (e: KeyboardEvent) => {
                    if (e.key === "Enter") {
                      live.onOpen(node);
                    }
                  },
                }),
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
          const id = c.id ?? c.name;
          const kind = c.primaryKey ? "er-key" : c.foreign === false ? "" : "er-fk";
          return (
            <g
              key={id}
              className={[
                "er-row",
                c.mark && `er-row-${c.mark}`,
                c.misfit && "er-misfit",
                target && design.to?.column === id && "er-row-target",
                design &&
                  design.from?.table === node.id &&
                  design.from.column === id &&
                  "er-row-target",
              ]
                .filter(Boolean)
                .join(" ")}
              {...(design && {
                role: "button",
                tabIndex: -1,
                "aria-label": `Column ${c.name} ${c.dataType}${c.mark ? `, ${c.mark}` : ""}`,
                "data-box": node.id,
                "data-column": id,
                onFocus: () => live.onLight(node.id, true),
                onBlur: () => live.onLight(node.id, false),
              })}
            >
              {t.designed && (
                <rect
                  className="er-row-fill"
                  x="1"
                  y={y - ROW / 2}
                  width={node.width - 2}
                  height={ROW}
                />
              )}
              {c.mark && (
                <text className="er-row-sign" x="9" y={y} dominantBaseline="central">
                  {c.misfit ? "!" : signs[c.mark]}
                </text>
              )}
              {kind === "" ? null : live ? (
                <Glyph
                  icon={c.primaryKey ? faKey : faLink}
                  x={10 + inset}
                  y={y - 5}
                  size={10}
                  className={kind}
                />
              ) : (
                // An export writes the key's kind where the tab draws a Pro icon: an exported file is the
                // customer's to change, and a Pro icon's paths may not be handed on so.
                <text
                  className={`er-mark ${kind}`}
                  x={15 + inset}
                  y={y}
                  textAnchor="middle"
                  dominantBaseline="central"
                >
                  {c.primaryKey ? "PK" : "FK"}
                </text>
              )}{" "}
              <text className="er-column" x={26 + inset} y={y} dominantBaseline="central">
                {c.name}
              </text>{" "}
              <text
                className="er-type"
                x={node.width - 10}
                y={y}
                textAnchor="end"
                dominantBaseline="central"
              >
                {c.dataType}
              </text>
              {t.designed && c.mark === "dropped" && (
                <path className="er-row-strike" d={`M${24 + inset},${y}H${node.width - 8}`} />
              )}
              {design && t.mark !== "dropped" && c.mark !== "dropped" && (
                <g
                  className="er-handle"
                  aria-hidden="true"
                  transform={`translate(${node.width},${y})`}
                  onPointerDown={(e) => design.onHandle(e, node.id, id)}
                  onClick={(e) => e.stopPropagation()}
                >
                  <circle className="er-handle-reach" r="14" />
                  <circle className="er-handle-dot" r="5.5" />
                </g>
              )}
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
        {tag && (
          <g
            className="er-tag"
            transform={`translate(${node.width - (hidden > 0 ? 36 : 0) + 4 - (tag.length * 6.4 + 10)},-9)`}
          >
            <rect width={tag.length * 6.4 + 10} height="16" />
            <text x="5" y="8" dominantBaseline="central">
              {tag}
            </text>
          </g>
        )}
      </g>
      {live && hidden > 0 && (
        <g
          className="er-add"
          role="button"
          tabIndex={0}
          aria-label={adds}
          transform={`translate(${node.width - 4},${-4})`}
          onClick={() => live.onAdd(node.id)}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              live.onAdd(node.id);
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
export function Glyph({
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
