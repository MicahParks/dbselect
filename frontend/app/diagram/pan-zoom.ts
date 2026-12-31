import {
  type KeyboardEvent,
  type PointerEvent,
  type RefObject,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";

import type { Point } from "./layout";

/** View is the pan and zoom: a point of the drawing is at its coordinates times k, plus x and y. */
export interface View {
  k: number;
  x: number;
  y: number;
}

/** Rect is a box of the drawing, by its top left. */
export interface Rect extends Point {
  width: number;
  height: number;
}

const MIN_ZOOM = 0.1;
const MAX_ZOOM = 2.5;
export const ZOOM_STEP = 1.25;
/** PAN is how far an arrow key moves the drawing, in pixels; with Shift, four times as far. */
const PAN = 48;
/** SIGHT is the paper kept between a box brought into sight and the pane's edge, in pixels. */
const SIGHT = 24;

function clamp(k: number): number {
  return Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, k));
}

interface Options {
  /** size is the drawing's, in its own units. */
  size: { width: number; height: number };
  /** frame is what the view is fitted to again when it changes, and whenever its pane changes size untouched. */
  frame: unknown;
  /** foot are what lies over the canvas's foot, which the drawing is fitted above. */
  foot?: readonly RefObject<Element | null>[];
  /**
   * readable is the least zoom a fit of its own accord goes to: a drawing too large for it is shown at that zoom
   * around home, and only a fit that is asked for shows it whole.
   */
  readable?: number;
  home?: () => Rect | undefined;
  /** resized is what a view moved by hand does when its pane changes size, where one not moved is fitted again. */
  resized?: () => void;
}

/**
 * usePanZoom is a drawing's view on an SVG canvas: panned by a drag, a finger, or the arrow keys, and zoomed by the
 * wheel at the pointer, a pinch, or the keys + and -; 0 fits it to its pane.
 */
export function usePanZoom({ size, frame, foot, readable, home, resized }: Options) {
  const svg = useRef<SVGSVGElement>(null);
  const [view, setView] = useState<View>({ k: 1, x: 0, y: 0 });
  // A change of view by a button or a key glides; one by the hand follows it exactly.
  const [gliding, setGliding] = useState(false);
  const glide = useRef<ReturnType<typeof setTimeout>>(undefined);
  // touched is whether the view was moved by hand since it was last fitted: until then it follows its pane's size.
  const touched = useRef(false);
  const pointers = useRef(new Map<number, Point>());
  const gesture = useRef<{ start: Point; moved: boolean } | null>(null);
  const dragged = useRef(false);
  const latest = useRef({ size, view, foot, readable, home, resized });
  latest.current = { size, view, foot, readable, home, resized };

  const smoothly = useCallback(() => {
    setGliding(true);
    clearTimeout(glide.current);
    glide.current = setTimeout(() => setGliding(false), 320);
  }, []);
  useEffect(() => () => clearTimeout(glide.current), []);

  const fit = useCallback((whole = false) => {
    const box = svg.current?.getBoundingClientRect();
    const { size, foot = [], readable, home } = latest.current;
    if (!box || box.width === 0 || size.width === 0 || size.height === 0) {
      return;
    }
    const over = foot.map((el) => el.current?.getBoundingClientRect().top ?? box.bottom);
    const height = Math.max(box.height / 2, Math.min(box.bottom, ...over) - box.top);
    const k = clamp(Math.min(box.width / size.width, height / size.height, 1));
    touched.current = false;
    if (whole || readable === undefined || k >= readable) {
      setView({ k, x: (box.width - size.width * k) / 2, y: (height - size.height * k) / 2 });
      return;
    }
    // Along an axis the drawing fits at that size it is centred whole; along the other, around its home.
    const at = home?.() ?? { x: 0, y: 0, ...size };
    const along = (room: number, length: number, from: number, span: number) =>
      length * readable <= room
        ? (room - length * readable) / 2
        : room / 2 - (from + span / 2) * readable;
    setView({
      k: readable,
      x: along(box.width, size.width, at.x, at.width),
      y: along(height, size.height, at.y, at.height),
    });
  }, []);

  /** show pans the least that brings a box into sight. */
  const show = useCallback((n: Rect) => {
    const box = svg.current?.getBoundingClientRect();
    if (!box) {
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
  const fitSmoothly = useCallback(
    (whole = true) => {
      smoothly();
      fit(whole);
    },
    [smoothly, fit],
  );

  /** shift moves the view as far as what is drawn moved under it, in the drawing's units, so that it stays put. */
  const shift = useCallback((dx: number, dy: number) => {
    setView((v) => (dx === 0 && dy === 0 ? v : { ...v, x: v.x + dx * v.k, y: v.y + dy * v.k }));
  }, []);
  /** pan moves the view by pixels, as a hand does. */
  const pan = useCallback((dx: number, dy: number) => {
    touched.current = true;
    setView((v) => ({ ...v, x: v.x + dx, y: v.y + dy }));
  }, []);
  /** within is a point of the canvas as one of the drawing. */
  const within = useCallback(({ x, y }: Point): Point => {
    const v = latest.current.view;
    return { x: (x - v.x) / v.k, y: (y - v.y) / v.k };
  }, []);

  useEffect(() => {
    const el = svg.current;
    if (!el) {
      return;
    }
    fit();
    const observer = new ResizeObserver(() => {
      if (!touched.current) {
        fit();
      } else {
        latest.current.resized?.();
      }
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [fit, frame]);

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
        ZOOM_STEP,
        Math.max(1 / ZOOM_STEP, Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.0022))),
      );
      zoomAt(by, e.clientX - box.left, e.clientY - box.top);
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [zoomAt]);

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
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
    pan(e.clientX - before.x, e.clientY - before.y);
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

  /** key answers the keys that pan, zoom, and fit, and says whether it did. */
  const key = (e: KeyboardEvent): boolean => {
    const far = e.shiftKey ? PAN * 4 : PAN;
    const moves: Record<string, [number, number]> = {
      ArrowLeft: [far, 0],
      ArrowRight: [-far, 0],
      ArrowUp: [0, far],
      ArrowDown: [0, -far],
    };
    const by = moves[e.key];
    if (by) {
      smoothly();
      pan(by[0], by[1]);
    } else if (e.key === "+" || e.key === "=") {
      zoom(ZOOM_STEP);
    } else if (e.key === "-" || e.key === "_") {
      zoom(1 / ZOOM_STEP);
    } else if (e.key === "0") {
      fitSmoothly();
    } else {
      return false;
    }
    return true;
  };

  return {
    svg,
    view,
    gliding,
    /** dragged is whether the press that just ended moved the drawing, so that its click opens nothing. */
    dragged,
    touched,
    smoothly,
    fit: fitSmoothly,
    zoom,
    show,
    shift,
    pan,
    within,
    key,
    pointer: {
      onPointerDown,
      onPointerMove,
      onPointerUp: onPointerEnd,
      onPointerCancel: onPointerEnd,
    },
  };
}
