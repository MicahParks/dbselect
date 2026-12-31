import {
  type KeyboardEvent,
  type Ref,
  useCallback,
  useEffect,
  useId,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { usePanZoom } from "~/diagram/pan-zoom";
import { Paper } from "~/diagram/paper";
import { type Direction, toward } from "~/diagram/place";
import { ZoomButtons } from "~/diagram/zoom-buttons";
import { type Graph, type GraphNode, type More, type Side } from "./graph";
import { GraphDrawing, type LiveGraph } from "./graph-drawing";
import { found, type GraphLayout } from "./graph-layout";

/** READABLE is the least zoom the graph takes of its own accord: under it a name is no longer read. */
const READABLE = 0.7;
/** LABELLED is the most lines that all say what they are through; past it only the lit box's do. */
const LABELLED = 48;

export interface GraphHandle {
  zoom: (by: number) => void;
  fit: () => void;
  /** focus puts the keyboard on a box, and brings it into sight. */
  focus: (id: string) => void;
  /** show brings a box into sight and lights it, the keyboard staying where it is. */
  show: (id: string) => void;
}

/**
 * GraphCanvas draws the graph as SVG on dotted paper, each thing to the left of what it uses. It pans and zooms as
 * the ER diagram does. A box is selected on click or Enter; its sides read what uses it and what it uses, by a
 * press or by Shift with the arrow of that side; the arrows alone go from box to box.
 */
export function GraphCanvas({
  label,
  graph,
  layout,
  frame,
  selected,
  needle,
  said,
  onSelect,
  onSide,
  onMore,
  onOpen,
  ref,
}: {
  label: string;
  graph: Graph;
  layout: GraphLayout;
  /** frame is what the graph is fitted to its pane for again when it changes: its root, and its first lists. */
  frame: string;
  selected: string;
  needle: string;
  /** said is what just happened, for a screen reader. */
  said: string;
  onSelect: (id: string) => void;
  onSide: (node: GraphNode, side: Side) => void;
  onMore: (more: More) => void;
  onOpen: (node: GraphNode) => void;
  ref?: Ref<GraphHandle>;
}) {
  const uid = useId().replace(/:/g, "");
  const legend = useRef<HTMLUListElement>(null);
  const zoomer = useRef<HTMLDivElement>(null);
  const root = graph.nodes[0]?.id ?? "";
  const [lit, setLit] = useState<string>();
  const [current, setCurrent] = useState(root);
  const elements = useRef(new Map<string, SVGGElement>());
  const boxes = new Map(layout.boxes.map((b) => [b.id, b]));
  const latest = useRef({ boxes, root });
  latest.current = { boxes, root };
  const pz = usePanZoom({
    size: layout,
    frame,
    foot: [legend, zoomer],
    readable: READABLE,
    home: () => latest.current.boxes.get(latest.current.root),
  });
  const { show, shift, smoothly, touched } = pz;
  const at = boxes.has(current) ? current : root;

  // What is drawn moves when a side is read: the box the keyboard is on stays where it was.
  const placed = useRef(new Map<string, { x: number; y: number }>());
  const refocus = useRef<string>(undefined);
  useLayoutEffect(() => {
    const before = placed.current.get(at);
    const now = boxes.get(at);
    if (before && now) {
      shift(before.x - now.x, before.y - now.y);
      // What a box's side has just read comes into sight beside it, and the box stays in sight.
      const beside = new Set(graph.edges.flatMap((e) => (e.from === at ? [e.to] : e.to === at ? [e.from] : []))); // prettier-ignore
      const read = layout.boxes.filter((b) => !placed.current.has(b.id) && (beside.has(b.id) || b.more?.of === at)); // prettier-ignore
      if (touched.current && read.length > 0) {
        const x = Math.min(now.x, ...read.map((b) => b.x));
        const end = Math.max(now.x + now.width, ...read.map((b) => b.x + b.width));
        show({ x, y: now.y, width: end - x, height: now.height });
      }
    }
    placed.current = new Map(layout.boxes.map((b) => [b.id, { x: b.x, y: b.y }]));
    // A box that stood for what was not drawn is gone once all of it is: the keyboard goes to the box it was of.
    if (refocus.current !== undefined && !elements.current.has(current)) {
      elements.current.get(refocus.current)?.focus();
    }
    refocus.current = undefined;
  }, [layout]);

  const focus = useCallback(
    (id: string) => {
      const box = latest.current.boxes.get(id);
      if (box) {
        smoothly();
        show(box);
      }
      elements.current.get(id)?.focus({ preventScroll: true });
    },
    [show, smoothly],
  );
  const reveal = useCallback(
    (id: string) => {
      const box = latest.current.boxes.get(id);
      if (box) {
        smoothly();
        show(box);
        setLit(id);
      }
    },
    [show, smoothly],
  );
  useImperativeHandle(ref, () => ({ zoom: pz.zoom, fit: pz.fit, focus, show: reveal }), [
    pz.zoom,
    pz.fit,
    focus,
    reveal,
  ]);

  const acted = () => {
    touched.current = true;
  };
  const live: LiveGraph = {
    dimmed: (node) => !found(node, needle),
    lit,
    selected,
    current: at,
    labels: graph.edges.length <= LABELLED,
    onLight: (id, on) => setLit((before) => (on ? id : before === id ? undefined : before)),
    onFocus: (id) => {
      setCurrent(id);
      setLit(id);
      const box = boxes.get(id);
      if (box) {
        show(box);
      }
    },
    onSelect: (id) => {
      if (!pz.dragged.current) {
        onSelect(id);
      }
    },
    onSide: (node, side) => {
      if (!pz.dragged.current) {
        acted();
        setCurrent(node.id);
        onSide(node, side);
      }
    },
    onMore: (more) => {
      if (!pz.dragged.current) {
        acted();
        refocus.current = more.of;
        onMore(more);
      }
    },
    hold: (id, element) => {
      if (element) {
        elements.current.set(id, element);
      } else {
        elements.current.delete(id);
      }
    },
  };

  const onKeyDown = (e: KeyboardEvent<SVGSVGElement>) => {
    if (e.ctrlKey || e.metaKey || e.altKey) {
      return;
    }
    const id = (e.target as Element).closest<SVGGElement>("[data-node]")?.dataset.node;
    const box = id === undefined ? undefined : boxes.get(id);
    if (!box) {
      if (pz.key(e)) {
        e.preventDefault();
      }
      return;
    }
    const node = box.node;
    const sideways = e.key === "ArrowLeft" || e.key === "ArrowRight";
    if (e.shiftKey && sideways && node) {
      const side = e.key === "ArrowLeft" ? node.usedBy : node.uses;
      if (side && !(node.root && side.state !== "failed")) {
        live.onSide(node, side);
      }
    } else if (e.key.startsWith("Arrow")) {
      const all = layout.boxes.map((b) => ({ ...b, schema: "" }));
      const next = toward(all, box.id, e.key as Direction);
      if (next !== undefined) {
        focus(next);
      }
    } else if (e.key === "Enter" || e.key === " ") {
      if (box.more) {
        live.onMore(box.more);
      } else {
        onSelect(box.id);
      }
    } else if ((e.key === "o" || e.key === "O") && node) {
      onOpen(node);
    } else if (e.key === "Home") {
      focus(root);
    } else if (!pz.key(e)) {
      return;
    }
    e.preventDefault();
  };

  // A search that finds one box brings it into sight.
  useEffect(() => {
    const matches = needle.trim() === "" ? [] : graph.nodes.filter((n) => found(n, needle));
    const box = matches.length === 1 ? latest.current.boxes.get(matches[0]!.id) : undefined;
    if (box) {
      smoothly();
      show(box);
    }
  }, [needle, graph.nodes.length, show, smoothly]);

  const { view } = pz;
  return (
    <div className="er-stage dg-stage" data-far={view.k < 0.55}>
      <svg
        ref={pz.svg}
        className="er-canvas"
        role="group"
        aria-label={label}
        aria-describedby={`${uid}-keys`}
        tabIndex={-1}
        {...pz.pointer}
        onKeyDown={onKeyDown}
      >
        <Paper uid={uid} view={view} gliding={pz.gliding}>
          <GraphDrawing graph={graph} layout={layout} uid={uid} live={live} />
        </Paper>
      </svg>
      <p className="wa-visually-hidden" role="status">
        {said}
      </p>
      <ul ref={legend} className="er-legend dg-legend" aria-label="Legend">
        <li>
          <LineSample stroke="recorded" /> recorded by the database
        </li>
        <li>
          <LineSample stroke="part" /> through a key, a check, or an index
        </li>
        <li>
          <LineSample stroke="named" /> named in a source, which can be wrong
        </li>
        <li>
          <span className="dg-legend-side" aria-hidden="true">
            +
          </span>{" "}
          reads what uses a box (its left) or what it uses (its right)
        </li>
        <li id={`${uid}-keys`} className="er-legend-keys">
          Keys: arrows go from box to box, <kbd>Shift</kbd> <kbd>←</kbd> <kbd>→</kbd> read a side,{" "}
          <kbd>O</kbd> opens, <kbd>Home</kbd> returns, <kbd>+</kbd> <kbd>-</kbd> zoom, <kbd>0</kbd>{" "}
          fits.
        </li>
      </ul>
      <ZoomButtons ref={zoomer} k={view.k} onZoom={pz.zoom} onFit={pz.fit} />
    </div>
  );
}

/** LineSample is a line of the legend, drawn as the graph draws it. */
function LineSample({ stroke }: { stroke: "recorded" | "part" | "named" }) {
  return (
    <svg className={`dg-sample dg-${stroke}`} width="34" height="10" aria-hidden="true">
      <path className="dg-edge-line" d="M1,5H27" />
      {stroke === "part" && <circle className="dg-sample-end" cx="10" cy="5" r="3" />}
      <path className="dg-sample-end" d="M26,1.5L33,5L26,8.5z" />
    </svg>
  );
}
