import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faLink } from "@fortawesome/sharp-solid-svg-icons/faLink";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import {
  useCallback,
  useEffect,
  useId,
  useImperativeHandle,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
  type Ref,
} from "react";

import { type Designing, Drawing, type Live } from "./drawing";
import type { Layout, Placed, Point } from "./layout";
import { usePanZoom } from "./pan-zoom";
import { Paper } from "./paper";
import { type Direction, hit, rowY, straight, toward } from "./place";
import { ZoomButtons } from "./zoom-buttons";

/** EDGE is how near its pane's edge a key being drawn pans it, in pixels, and by how much a frame. */
const EDGE = { near: 36, by: 9 };
/** TYPING is how long the letters of a table's name are one word, in milliseconds. */
const TYPING = 900;

export interface DiagramHandle {
  zoom: (by: number) => void;
  fit: () => void;
  /** centre is the point of the layout in the middle of what is shown. */
  centre: () => Point;
  /** focus puts the keyboard on a box, or on one of its columns, or on the canvas where there is no such box. */
  focus: (table?: string, column?: string) => void;
}

/** From is the column a key is drawn from, and To what it is drawn to: a table, or one of its columns. */
export interface From {
  table: string;
  column: string;
}
export interface To {
  table: string;
  column?: string;
}

/** Design is what the diagram does in Design, where a click selects and the pointer draws. */
export interface DesignMode extends Pick<Designing, "selected" | "flash" | "onSelect"> {
  /** busy is while the changes are applied: nothing is drawn then. */
  busy: boolean;
  /** onEdit selects a box and takes the keyboard to its fields, and onLeave lets go of it. */
  onEdit: (table: string) => void;
  onLeave: () => void;
  onAddTable: (at: Point) => void;
  onKey: (from: From, to: To) => void;
  /** onRemove drops a box or its column, or takes back a key by its edge's name. */
  onRemove: (what: To | { key: string }) => void;
}

/** Drawn is a key being drawn: at is the pointer over the canvas, where a pointer draws it. */
interface Drawn {
  from: From;
  to?: To;
  at?: Point;
}

interface DiagramProps extends Pick<Live, "dimmed" | "hidden" | "onAdd"> {
  schema: string;
  layout: Layout;
  /** frame is the layout whose change fits the diagram to its pane again: the database's own, in Design. */
  frame: Layout;
  design?: DesignMode;
  onOpen: (schema: string, name: string) => void;
  ref?: Ref<DiagramHandle>;
}

/**
 * Diagram draws the layout as SVG on dotted paper. It pans by a drag, a finger, or the arrow keys, and zooms by
 * the wheel at the pointer, a pinch, the keys + and -, or its buttons; 0 fits it to its pane. A table opens on
 * click or Enter, and the table under the pointer or the focus shows its keys in the brand.
 */
export function Diagram({
  schema,
  layout,
  frame,
  design,
  dimmed,
  hidden,
  onOpen,
  onAdd,
  ref,
}: DiagramProps) {
  const uid = useId().replace(/:/g, "");
  const [lit, setLit] = useState<string>();
  const legend = useRef<HTMLUListElement>(null);
  const zoomer = useRef<HTMLDivElement>(null);
  const [drawing, setDrawing] = useState<Drawn>();
  const word = useRef({ text: "", at: 0 });
  // What the canvas's listeners read, which outlive the render that made them.
  const latest = useRef({ layout, selected: design?.selected });
  latest.current = { layout, selected: design?.selected };

  /** show pans the least that brings a box into sight. */
  const show = (id: string) => {
    const n = latest.current.layout.nodes.find((node) => node.id === id);
    if (n) {
      pz.show(n);
    }
  };
  const pz = usePanZoom({
    size: layout,
    frame,
    foot: [legend, zoomer],
    resized: () => {
      if (latest.current.selected !== undefined) {
        show(latest.current.selected);
      }
    },
  });
  const { svg, view, within, dragged } = pz;
  const smoothly = pz.smoothly;
  const centre = useCallback(() => {
    const box = svg.current?.getBoundingClientRect();
    return within({ x: (box?.width ?? 0) / 2, y: (box?.height ?? 0) / 2 });
  }, [svg, within]);
  const focus = useCallback(
    (table?: string, column?: string) => {
      const boxes = [...(svg.current?.querySelectorAll<SVGGElement>("[data-box]") ?? [])];
      const found = boxes.find((el) => el.dataset.box === table && el.dataset.column === column);
      (found ?? svg.current)?.focus();
    },
    [svg],
  );

  useImperativeHandle(ref, () => ({ zoom: pz.zoom, fit: pz.fit, centre, focus }), [
    pz.zoom,
    pz.fit,
    centre,
    focus,
  ]);

  const selected = design?.selected;
  useEffect(() => {
    if (selected !== undefined) {
      show(selected);
    }
  }, [selected]);

  const dragging = drawing?.at !== undefined;
  useEffect(() => {
    if (!dragging) {
      return;
    }
    const cancel = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        setDrawing(undefined);
      }
    };
    window.addEventListener("keydown", cancel);
    return () => window.removeEventListener("keydown", cancel);
  }, [dragging]);

  // A key drawn to the pane's edge pans it, for as long as the pointer stays there.
  const pointed = drawing?.at;
  useEffect(() => {
    const box = svg.current?.getBoundingClientRect();
    if (!pointed || !box) {
      return;
    }
    const by = (at: number, room: number) =>
      at < EDGE.near ? EDGE.by : at > room - EDGE.near ? -EDGE.by : 0;
    const [dx, dy] = [by(pointed.x, box.width), by(pointed.y, box.height)];
    if (dx === 0 && dy === 0) {
      return;
    }
    const timer = setInterval(() => pz.pan(dx, dy), 16);
    return () => clearInterval(timer);
  }, [pointed]);

  const open = (node: Placed) => {
    if (!dragged.current) {
      onOpen(node.schema || schema, node.name);
    }
  };

  const over = (e: PointerEvent): Point => {
    const box = svg.current!.getBoundingClientRect();
    return { x: e.clientX - box.left, y: e.clientY - box.top };
  };
  /** reached is what a key would reference at a point: nothing on paper, or on a table that is dropped. */
  const reached = (at: Point): To | undefined => {
    const to = hit(layout, within(at));
    const t = layout.nodes.find((n) => n.id === to?.table)?.table;
    if (!to || t?.mark === "dropped") {
      return undefined;
    }
    const dropped = t?.columns.some((c) => (c.id ?? c.name) === to.column && c.mark === "dropped");
    return dropped ? { table: to.table } : to;
  };
  const onHandle = (e: PointerEvent, table: string, column: string) => {
    if (!design || design.busy || e.button !== 0) {
      return;
    }
    e.stopPropagation();
    e.preventDefault();
    svg.current?.setPointerCapture(e.pointerId);
    setDrawing({ from: { table, column }, at: over(e) });
  };
  const onPointerMove = (e: PointerEvent<SVGSVGElement>) => {
    if (!drawing?.at) {
      pz.pointer.onPointerMove(e);
      return;
    }
    const at = over(e);
    setDrawing({ from: drawing.from, at, to: reached(at) });
  };
  const onPointerEnd = (e: PointerEvent<SVGSVGElement>) => {
    if (!drawing?.at) {
      pz.pointer.onPointerUp(e);
      return;
    }
    const to = e.type === "pointerup" ? reached(over(e)) : undefined;
    setDrawing(undefined);
    if (to && !(to.table === drawing.from.table && to.column === drawing.from.column)) {
      design?.onKey(drawing.from, to);
    }
  };

  /** aim lights the box a key drawn by the keyboard would reference, and keeps it in sight. */
  const aim = (table: string | undefined) => {
    if (drawing && table !== undefined) {
      setDrawing({ from: drawing.from, to: { table } });
      pz.touched.current = true;
      smoothly();
      show(table);
    }
  };
  /** drawKey answers the keys while a key is drawn: which table, Enter, and Escape. It says whether it did. */
  const drawKey = (e: KeyboardEvent, { from, to }: Drawn): boolean => {
    const boxes = layout.nodes.filter((n) => n.table?.mark !== "dropped");
    if (e.key === "Escape") {
      setDrawing(undefined);
    } else if (e.key === "Enter") {
      if (to) {
        setDrawing(undefined);
        design?.onKey(from, to);
      }
    } else if (e.key.startsWith("Arrow")) {
      aim(toward(boxes, to?.table ?? from.table, e.key as Direction));
    } else if (e.key.length === 1) {
      const { text, at } = word.current;
      const typed = (e.timeStamp - at < TYPING ? text : "") + e.key.toLowerCase();
      word.current = { text: typed, at: e.timeStamp };
      const named = (n: Placed) => n.name.toLowerCase().startsWith(typed);
      aim(boxes.filter(named).sort((a, b) => a.name.localeCompare(b.name))[0]?.id);
    } else {
      return false;
    }
    return true;
  };
  /** designKey answers a key in Design, by what has the focus, and says whether it did. */
  const designKey = (e: KeyboardEvent, mode: DesignMode): boolean => {
    if (drawing) {
      return drawKey(e, drawing);
    }
    const on = (e.target as Element).closest<SVGGElement>("[data-box], [data-key]");
    const { box: table, column, key } = on?.dataset ?? {};
    if (e.key === "Escape") {
      if (mode.selected === undefined) {
        return false;
      }
      mode.onLeave();
    } else if (mode.busy) {
      return false;
    } else if (e.key === "n" || e.key === "N") {
      mode.onAddTable(centre());
    } else if (key !== undefined && (e.key === "Delete" || e.key === "Backspace")) {
      mode.onRemove({ key });
    } else if (key !== undefined && (e.key === "Enter" || e.key === " ")) {
      on?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    } else if (table === undefined) {
      return false;
    } else if (e.key === "Enter" || e.key === " ") {
      mode.onEdit(table);
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      const rows = layout.nodes.find((n) => n.id === table)?.table?.columns ?? [];
      const ids = [undefined, ...rows.map((c) => c.id ?? c.name)];
      const next = ids.indexOf(column) + (e.key === "ArrowDown" ? 1 : -1);
      if (next >= 0 && next < ids.length) {
        focus(table, ids[next]);
      }
    } else if (e.key === "Delete" || e.key === "Backspace") {
      mode.onRemove({ table, column });
    } else if ((e.key === "f" || e.key === "F") && column !== undefined) {
      const t = layout.nodes.find((n) => n.id === table)?.table;
      const stays = t?.columns.find((c) => (c.id ?? c.name) === column)?.mark !== "dropped";
      if (t?.mark !== "dropped" && stays) {
        word.current = { text: "", at: 0 };
        setDrawing({ from: { table, column } });
      }
    } else {
      return e.key.startsWith("Arrow");
    }
    return true;
  };

  const onKeyDown = (e: KeyboardEvent<SVGSVGElement>) => {
    if (e.ctrlKey || e.metaKey || e.altKey) {
      return;
    }
    if (design && designKey(e, design)) {
      e.preventDefault();
      return;
    }
    if (pz.key(e)) {
      e.preventDefault();
    }
  };

  const live: Live = {
    dimmed,
    hidden,
    lit,
    onLight: (id, on) => setLit((before) => (on ? id : before === id ? undefined : before)),
    onOpen: open,
    onAdd,
    design: design && {
      selected: design.selected,
      flash: design.flash,
      from: drawing?.from,
      to: drawing?.to,
      onHandle,
      onSelect: (table) => {
        if (!dragged.current) {
          design.onSelect(table);
        }
      },
    },
  };
  const source = layout.nodes.find((n) => n.id === drawing?.from.table);
  const row = source?.table?.columns.findIndex((c) => (c.id ?? c.name) === drawing?.from.column);
  const column = row === undefined ? undefined : source?.table?.columns[row];
  const aimed = layout.nodes.find((n) => n.id === drawing?.to?.table);
  /** line is the key being drawn, to the pointer or to the box it would reference. */
  const line = () => {
    const end = drawing?.at && within(drawing.at);
    const to = end ? { ...end, width: 0, height: 0 } : aimed;
    if (!source || row === undefined || !to) {
      return undefined;
    }
    return straight(source, rowY(row), to, end ? 0 : 14)
      .map((p, i) => `${i === 0 ? "M" : "L"}${p.x},${p.y}`)
      .join(" ");
  };
  const drawnLine = drawing && line();
  return (
    <div
      className="er-stage"
      data-designing={design !== undefined}
      data-drawing={drawing !== undefined}
      data-busy={design?.busy}
    >
      <svg
        ref={svg}
        className="er-canvas"
        role="group"
        aria-label={`ER diagram of ${schema}`}
        aria-describedby={`${uid}-keys`}
        tabIndex={0}
        onPointerDown={pz.pointer.onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerEnd}
        onPointerCancel={onPointerEnd}
        onKeyDown={onKeyDown}
        onDoubleClick={(e) => {
          const on = (e.target as Element).closest(".er-table, .er-edge, .er-add");
          if (design && !design.busy && !on) {
            const box = e.currentTarget.getBoundingClientRect();
            design.onAddTable(within({ x: e.clientX - box.left, y: e.clientY - box.top }));
          }
        }}
      >
        <Paper uid={uid} view={view} gliding={pz.gliding}>
          <Drawing layout={layout} uid={uid} live={live} />
          {drawnLine && <path className="er-drawn-key" d={drawnLine} />}
        </Paper>
      </svg>
      <p className="er-status" role="status" data-shown={drawing !== undefined}>
        {drawing &&
          (drawing.at
            ? `Foreign key from ${source?.name}.${column?.name}. Drop it on the table or the column it references.`
            : `Foreign key from ${source?.name}.${column?.name}${aimed ? ` to ${aimed.name}` : ""}. Arrow keys or a table's name choose the table, Enter draws it, Escape cancels.`)}
      </p>
      <ul ref={legend} className="er-legend" aria-label="Legend">
        <li>
          <FontAwesomeIcon icon={faKey} className="er-legend-key" /> primary key
        </li>
        <li>
          <FontAwesomeIcon icon={faLink} /> foreign key
        </li>
        <li>
          <span className="er-legend-stub" aria-hidden="true"></span> another schema's table
        </li>
        {design && (
          <>
            <li>
              <span className="er-legend-new" aria-hidden="true"></span> new, not made yet
            </li>
            <li>
              <span className="er-legend-changed" aria-hidden="true"></span> changed
            </li>
            <li>
              <span className="er-legend-dropped" aria-hidden="true"></span> dropped
            </li>
          </>
        )}
        <li id={`${uid}-keys`} className="er-legend-keys">
          {design ? (
            <>
              Drag a column's handle to a table to draw a key. Keys: <kbd>N</kbd> adds a table,{" "}
              <kbd>F</kbd> on a column draws a key, <kbd>Delete</kbd> removes.
            </>
          ) : (
            <>
              Drag to pan, scroll to zoom. Keys: arrows pan, <kbd>+</kbd> <kbd>-</kbd> zoom,{" "}
              <kbd>0</kbd> fits.
            </>
          )}
        </li>
      </ul>
      <ZoomButtons ref={zoomer} k={view.k} onZoom={pz.zoom} onFit={pz.fit} />
    </div>
  );
}
