import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faExpand } from "@fortawesome/sharp-solid-svg-icons/faExpand";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faLink } from "@fortawesome/sharp-solid-svg-icons/faLink";
import { faMinus } from "@fortawesome/sharp-solid-svg-icons/faMinus";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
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
import { type Direction, hit, rowY, straight, toward } from "./place";

/** View is the pan and zoom: a point of the layout is drawn at its coordinates times k, plus x and y. */
interface View {
  k: number;
  x: number;
  y: number;
}

const MIN_ZOOM = 0.1;
const MAX_ZOOM = 2.5;
const STEP = 1.25;
/** PAN is how far an arrow key moves the diagram, in pixels; with Shift, four times as far. */
const PAN = 48;
/** GRID is the paper's dots, a layout's unit apart. */
const GRID = 24;

/** SIGHT is the paper kept between a box brought into sight and the pane's edge, in pixels. */
const SIGHT = 24;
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

function clamp(k: number): number {
  return Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, k));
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
  const svg = useRef<SVGSVGElement>(null);
  const [view, setView] = useState<View>({ k: 1, x: 0, y: 0 });
  // A change of view by a button or a key glides; one by the hand follows it exactly.
  const [gliding, setGliding] = useState(false);
  const glide = useRef<ReturnType<typeof setTimeout>>(undefined);
  const [lit, setLit] = useState<string>();
  const legend = useRef<HTMLUListElement>(null);
  const zoomer = useRef<HTMLDivElement>(null);
  // touched is whether the view was moved by hand since it was last fitted: until then it follows its pane's size.
  const touched = useRef(false);
  const pointers = useRef(new Map<number, Point>());
  const gesture = useRef<{ start: Point; moved: boolean } | null>(null);
  const dragged = useRef(false);
  const [drawing, setDrawing] = useState<Drawn>();
  const word = useRef({ text: "", at: 0 });
  // What the canvas's listeners and its fit read, which outlive the render that made them.
  const latest = useRef({ layout, view, selected: design?.selected });
  latest.current = { layout, view, selected: design?.selected };

  const smoothly = useCallback(() => {
    setGliding(true);
    clearTimeout(glide.current);
    glide.current = setTimeout(() => setGliding(false), 320);
  }, []);
  useEffect(() => () => clearTimeout(glide.current), []);

  const fit = useCallback(() => {
    const box = svg.current?.getBoundingClientRect();
    const { layout } = latest.current;
    if (!box || box.width === 0 || layout.width === 0 || layout.height === 0) {
      return;
    }
    // The legend and the zoom buttons lie over the canvas's foot: the diagram is fitted above them.
    const over = [legend.current, zoomer.current].map(
      (el) => el?.getBoundingClientRect().top ?? box.bottom,
    );
    const height = Math.max(box.height / 2, Math.min(...over) - box.top);
    const k = clamp(Math.min(box.width / layout.width, height / layout.height, 1));
    setView({ k, x: (box.width - layout.width * k) / 2, y: (height - layout.height * k) / 2 });
    touched.current = false;
  }, []);

  /** show pans the least that brings a box into sight. */
  const show = useCallback((id: string) => {
    const box = svg.current?.getBoundingClientRect();
    const n = latest.current.layout.nodes.find((node) => node.id === id);
    if (!box || !n) {
      return;
    }
    const nudge = (from: number, length: number, room: number) =>
      from < SIGHT || length > room - 2 * SIGHT
        ? SIGHT - from
        : Math.min(0, room - SIGHT - from - length);
    setView((v) => {
      const dx = nudge(n.x * v.k + v.x, n.width * v.k, box.width);
      const dy = nudge(n.y * v.k + v.y, n.height * v.k, box.height);
      return dx === 0 && dy === 0 ? v : { ...v, x: v.x + dx, y: v.y + dy };
    });
  }, []);

  const zoomAt = useCallback((by: number, cx: number, cy: number) => {
    touched.current = true;
    setView((v) => {
      const k = clamp(v.k * by);
      return { k, x: cx - ((cx - v.x) * k) / v.k, y: cy - ((cy - v.y) * k) / v.k };
    });
  }, []);

  const zoom = useCallback(
    (by: number) => {
      const box = svg.current?.getBoundingClientRect();
      smoothly();
      zoomAt(by, (box?.width ?? 0) / 2, (box?.height ?? 0) / 2);
    },
    [smoothly, zoomAt],
  );
  const fitSmoothly = useCallback(() => {
    smoothly();
    fit();
  }, [smoothly, fit]);

  /** within is a point of the canvas as one of the layout. */
  const within = ({ x, y }: Point): Point => {
    const v = latest.current.view;
    return { x: (x - v.x) / v.k, y: (y - v.y) / v.k };
  };
  const centre = useCallback(() => {
    const box = svg.current?.getBoundingClientRect();
    return within({ x: (box?.width ?? 0) / 2, y: (box?.height ?? 0) / 2 });
  }, []);
  const focus = useCallback((table?: string, column?: string) => {
    const boxes = [...(svg.current?.querySelectorAll<SVGGElement>("[data-box]") ?? [])];
    const found = boxes.find((el) => el.dataset.box === table && el.dataset.column === column);
    (found ?? svg.current)?.focus();
  }, []);

  useImperativeHandle(ref, () => ({ zoom, fit: fitSmoothly, centre, focus }), [
    zoom,
    fitSmoothly,
    centre,
    focus,
  ]);

  useEffect(() => {
    const el = svg.current;
    if (!el) {
      return;
    }
    fit();
    const observer = new ResizeObserver(() => {
      if (!touched.current) {
        fit();
      } else if (latest.current.selected !== undefined) {
        show(latest.current.selected);
      }
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [fit, show, frame]);
  const selected = design?.selected;
  useEffect(() => {
    if (selected !== undefined) {
      show(selected);
    }
  }, [selected, show]);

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
    touched.current = true;
    const timer = setInterval(() => setView((v) => ({ ...v, x: v.x + dx, y: v.y + dy })), 16);
    return () => clearInterval(timer);
  }, [pointed]);

  // React's wheel listener is passive, so the page would scroll too: this one is not.
  useEffect(() => {
    const el = svg.current;
    if (!el) {
      return;
    }
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const box = el.getBoundingClientRect();
      // A wheel's notch is a step; a trackpad's small deltas, and its pinch, zoom as far as they moved.
      const by = Math.min(
        STEP,
        Math.max(1 / STEP, Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.0022))),
      );
      zoomAt(by, e.clientX - box.left, e.clientY - box.top);
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [zoomAt]);

  const open = (node: Placed) => {
    if (!dragged.current) {
      onOpen(node.schema || schema, node.name);
    }
  };

  const spread = () => {
    const [a, b] = [...pointers.current.values()];
    return a && b
      ? { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2, apart: Math.hypot(a.x - b.x, a.y - b.y) }
      : undefined;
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
  const onPointerDown = (e: PointerEvent<SVGSVGElement>) => {
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (pointers.current.size === 1) {
      gesture.current = { start: { x: e.clientX, y: e.clientY }, moved: false };
      dragged.current = false;
    } else if (gesture.current) {
      // A second finger makes it a pinch, which opens nothing when it ends.
      gesture.current.moved = true;
      e.currentTarget.setPointerCapture(e.pointerId);
    }
  };
  const onPointerMove = (e: PointerEvent<SVGSVGElement>) => {
    if (drawing?.at) {
      const at = over(e);
      setDrawing({ from: drawing.from, at, to: reached(at) });
      return;
    }
    const before = pointers.current.get(e.pointerId);
    const g = gesture.current;
    if (!before || !g || (e.pointerType === "mouse" && e.buttons === 0)) {
      return;
    }
    if (pointers.current.size >= 2) {
      const was = spread();
      pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      const now = spread();
      if (was && now && was.apart > 0) {
        const box = e.currentTarget.getBoundingClientRect();
        zoomAt(now.apart / was.apart, now.x - box.left, now.y - box.top);
        setView((v) => ({ ...v, x: v.x + now.x - was.x, y: v.y + now.y - was.y }));
      }
      return;
    }
    if (!g.moved) {
      if (Math.hypot(e.clientX - g.start.x, e.clientY - g.start.y) < 4) {
        return;
      }
      g.moved = true;
      e.currentTarget.setPointerCapture(e.pointerId);
    }
    const dx = e.clientX - before.x;
    const dy = e.clientY - before.y;
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
    touched.current = true;
    setView((v) => ({ ...v, x: v.x + dx, y: v.y + dy }));
  };
  const onPointerEnd = (e: PointerEvent<SVGSVGElement>) => {
    if (drawing?.at) {
      const to = e.type === "pointerup" ? reached(over(e)) : undefined;
      setDrawing(undefined);
      if (to && !(to.table === drawing.from.table && to.column === drawing.from.column)) {
        design?.onKey(drawing.from, to);
      }
      return;
    }
    pointers.current.delete(e.pointerId);
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId);
    }
    if (pointers.current.size === 0) {
      dragged.current = gesture.current?.moved ?? false;
      gesture.current = null;
    }
  };

  /** aim lights the box a key drawn by the keyboard would reference, and keeps it in sight. */
  const aim = (table: string | undefined) => {
    if (drawing && table !== undefined) {
      setDrawing({ from: drawing.from, to: { table } });
      touched.current = true;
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
    const far = e.shiftKey ? PAN * 4 : PAN;
    const pan: Record<string, [number, number]> = {
      ArrowLeft: [far, 0],
      ArrowRight: [-far, 0],
      ArrowUp: [0, far],
      ArrowDown: [0, -far],
    };
    const by = pan[e.key];
    if (by) {
      smoothly();
      touched.current = true;
      setView((v) => ({ ...v, x: v.x + by[0], y: v.y + by[1] }));
    } else if (e.key === "+" || e.key === "=") {
      zoom(STEP);
    } else if (e.key === "-" || e.key === "_") {
      zoom(1 / STEP);
    } else if (e.key === "0") {
      fitSmoothly();
    } else {
      return;
    }
    e.preventDefault();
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
        onPointerDown={onPointerDown}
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
        <defs>
          <pattern
            id={`${uid}-dots`}
            width={GRID}
            height={GRID}
            patternUnits="userSpaceOnUse"
            patternTransform={`translate(${view.x},${view.y}) scale(${view.k})`}
          >
            <circle className="er-dot" cx="1" cy="1" r="1" />
          </pattern>
        </defs>
        <rect
          width="100%"
          height="100%"
          fill={`url(#${uid}-dots)`}
          opacity={Math.min(1, view.k * 1.4)}
        />
        <g
          className={gliding ? "er-view er-glide" : "er-view"}
          style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.k})` }}
        >
          <Drawing layout={layout} uid={uid} live={live} />
          {drawnLine && <path className="er-drawn-key" d={drawnLine} />}
        </g>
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
      <div ref={zoomer} className="er-zoom" role="group" aria-label="Zoom">
        <wa-button id={`${uid}-out`} size="s" appearance="plain" onClick={() => zoom(1 / STEP)}>
          <FontAwesomeIcon icon={faMinus} />
          <span className="wa-visually-hidden">Zoom out</span>
        </wa-button>
        <wa-tooltip for={`${uid}-out`}>Zoom out (-)</wa-tooltip>
        <span className="er-zoom-level mono">{Math.round(view.k * 100)}%</span>
        <wa-button id={`${uid}-in`} size="s" appearance="plain" onClick={() => zoom(STEP)}>
          <FontAwesomeIcon icon={faPlus} />
          <span className="wa-visually-hidden">Zoom in</span>
        </wa-button>
        <wa-tooltip for={`${uid}-in`}>Zoom in (+)</wa-tooltip>
        <wa-button
          id={`${uid}-fit`}
          size="s"
          appearance="plain"
          className="er-zoom-fit"
          onClick={fitSmoothly}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faExpand} />
          </span>
          Fit
        </wa-button>
        <wa-tooltip for={`${uid}-fit`}>Fit to pane (0)</wa-tooltip>
      </div>
    </div>
  );
}
