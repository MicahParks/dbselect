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

import { Drawing, type Live } from "./drawing";
import type { Layout, Placed, Point } from "./layout";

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

export interface DiagramHandle {
  zoom: (by: number) => void;
  fit: () => void;
}

interface DiagramProps extends Pick<Live, "dimmed" | "hidden" | "onAdd"> {
  schema: string;
  layout: Layout;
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
export function Diagram({ schema, layout, dimmed, hidden, onOpen, onAdd, ref }: DiagramProps) {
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

  const smoothly = useCallback(() => {
    setGliding(true);
    clearTimeout(glide.current);
    glide.current = setTimeout(() => setGliding(false), 320);
  }, []);
  useEffect(() => () => clearTimeout(glide.current), []);

  const fit = useCallback(() => {
    const box = svg.current?.getBoundingClientRect();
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
  }, [layout]);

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

  useImperativeHandle(ref, () => ({ zoom, fit: fitSmoothly }), [zoom, fitSmoothly]);

  useEffect(() => {
    const el = svg.current;
    if (!el) {
      return;
    }
    fit();
    const observer = new ResizeObserver(() => {
      if (!touched.current) {
        fit();
      }
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [fit]);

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
    pointers.current.delete(e.pointerId);
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId);
    }
    if (pointers.current.size === 0) {
      dragged.current = gesture.current?.moved ?? false;
      gesture.current = null;
    }
  };

  const onKeyDown = (e: KeyboardEvent<SVGSVGElement>) => {
    if (e.ctrlKey || e.metaKey || e.altKey) {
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
  };
  return (
    <div className="er-stage">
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
        </g>
      </svg>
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
        <li id={`${uid}-keys`} className="er-legend-keys">
          Drag to pan, scroll to zoom. Keys: arrows pan, <kbd>+</kbd> <kbd>-</kbd> zoom,{" "}
          <kbd>0</kbd> fits.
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
