import {
  type Extension,
  Prec,
  RangeSet,
  StateEffect,
  StateField,
  type Text,
} from "@codemirror/state";
import {
  Decoration,
  type DecorationSet,
  EditorView,
  gutter,
  GutterMarker,
  keymap,
  lineNumbers,
} from "@codemirror/view";

/** GutterPoint is a breakpoint as a source's gutter draws it. */
export interface GutterPoint {
  id: string;
  line: number;
  /** mark is how it stands: set, off, moved here, refused, or waiting for the run's next stop. */
  mark: "set" | "off" | "moved" | "refused" | "pending";
  /** when is true of one that does not stop each time: it has a condition, or a pass to wait for. */
  when: boolean;
  says: string;
}

/** Stand is the line a run stands on in a source. waits is a caller's line, which waits for what it called. */
interface Stand {
  line: number;
  waits: boolean;
}

/** GutterState is all a source's gutter draws. breakable are the lines that take a breakpoint, or null where unknown. */
export interface GutterState {
  points: GutterPoint[];
  stand: Stand | null;
  breakable: readonly number[] | null;
}

const setGutter = StateEffect.define<GutterState>();

class PointMarker extends GutterMarker {
  constructor(readonly of: GutterPoint) {
    super();
  }

  override eq(other: GutterMarker): boolean {
    return (
      other instanceof PointMarker &&
      other.of.id === this.of.id &&
      other.of.mark === this.of.mark &&
      other.of.when === this.of.when &&
      other.of.says === this.of.says
    );
  }

  override toDOM(): HTMLElement {
    const el = document.createElement("span");
    el.className = `cm-debug-point cm-debug-point-${this.of.mark}${this.of.when ? " cm-debug-point-when" : ""}`;
    el.title = this.of.says;
    return el;
  }
}

class WordMarker extends GutterMarker {
  constructor(readonly word: "stand" | "waits" | "can") {
    super();
  }

  override eq(other: GutterMarker): boolean {
    return other instanceof WordMarker && other.word === this.word;
  }

  override toDOM(): HTMLElement {
    const el = document.createElement("span");
    el.className = `cm-debug-${this.word}`;
    return el;
  }
}

const stands = new WordMarker("stand");
const waits = new WordMarker("waits");
const can = new WordMarker("can");

interface Drawn {
  points: RangeSet<PointMarker>;
  stand: Stand | null;
  breakable: ReadonlySet<number> | null;
}

/** placed are breakpoints as markers, each at the start of its line, clipped to the text there is. */
function placed(doc: Text, points: GutterPoint[]): RangeSet<PointMarker> {
  const taken = new Set<number>();
  const ranges = [];
  for (const point of [...points].sort((a, b) => a.line - b.line)) {
    const line = Math.min(Math.max(point.line, 1), doc.lines);
    if (!taken.has(line)) {
      taken.add(line);
      ranges.push(new PointMarker(point).range(doc.line(line).from));
    }
  }
  return RangeSet.of(ranges);
}

/** pointsOf are the markers as breakpoints again, each with the line it stands on now. */
function pointsOf(doc: Text, points: RangeSet<PointMarker>): GutterPoint[] {
  const found: GutterPoint[] = [];
  for (const cursor = points.iter(); cursor.value; cursor.next()) {
    found.push({ ...cursor.value.of, line: doc.lineAt(cursor.from).number });
  }
  return found;
}

const drawn = StateField.define<Drawn>({
  create: () => ({ points: RangeSet.empty, stand: null, breakable: null }),
  update(value, tr) {
    let next = value;
    if (tr.docChanged) {
      // A text put in whole is another text: a breakpoint keeps its line's number, which no edit carried along.
      const whole = tr.changes.touchesRange(0, tr.startState.doc.length) === "cover";
      next = {
        ...next,
        points: whole
          ? placed(tr.state.doc, pointsOf(tr.startState.doc, value.points))
          : value.points.map(tr.changes),
      };
    }
    for (const effect of tr.effects) {
      if (effect.is(setGutter)) {
        next = {
          points: placed(tr.state.doc, effect.value.points),
          stand: effect.value.stand,
          breakable: effect.value.breakable && new Set(effect.value.breakable),
        };
      }
    }
    return next;
  },
  provide: (field) =>
    EditorView.decorations.compute([field], (state): DecorationSet => {
      const { stand } = state.field(field);
      if (!stand || stand.line < 1 || stand.line > state.doc.lines) {
        return Decoration.none;
      }
      const line = Decoration.line({
        class: stand.waits ? "cm-debug-waits-line" : "cm-debug-stand-line",
      });
      return Decoration.set(line.range(state.doc.line(stand.line).from));
    }),
});

/**
 * breakpointGutter draws a source's breakpoints and where a run stands in it. A click in the gutter, on a line's
 * number, or F9 on the cursor's line asks for the line's breakpoint to be set or removed; an edit carries each
 * along with its line, and onLines is told where they are then.
 */
export function breakpointGutter(
  onToggle: (line: number) => void,
  onLines: (lines: Map<string, number>) => void,
): Extension {
  const toggle = (view: EditorView, from: number) => {
    onToggle(view.state.doc.lineAt(from).number);
    return true;
  };
  return [
    drawn,
    // The breakpoints stand before the line numbers, as every debugger draws them.
    Prec.high(
      gutter({
        class: "cm-debug-gutter",
        markers: (view) => view.state.field(drawn).points,
        lineMarker(view, line, others) {
          const { stand, breakable } = view.state.field(drawn);
          const number = view.state.doc.lineAt(line.from).number;
          if (stand?.line === number) {
            return stand.waits ? waits : stands;
          }
          if (others.length > 0) {
            return null;
          }
          return breakable ? (breakable.has(number) ? can : null) : line.length > 0 ? can : null;
        },
        lineMarkerChange: (update) =>
          update.state.field(drawn).stand !== update.startState.field(drawn).stand ||
          update.state.field(drawn).breakable !== update.startState.field(drawn).breakable,
        initialSpacer: () => can,
        domEventHandlers: { mousedown: (view, line) => toggle(view, line.from) },
      }),
    ),
    lineNumbers({ domEventHandlers: { mousedown: (view, line) => toggle(view, line.from) } }),
    keymap.of([{ key: "F9", run: (view) => toggle(view, view.state.selection.main.head) }]),
    EditorView.updateListener.of((update) => {
      if (
        !update.docChanged ||
        update.changes.touchesRange(0, update.startState.doc.length) === "cover" ||
        update.transactions.some((tr) => tr.effects.some((e) => e.is(setGutter)))
      ) {
        return;
      }
      const before = pointsOf(update.startState.doc, update.startState.field(drawn).points);
      const after = pointsOf(update.state.doc, update.state.field(drawn).points);
      if (after.some((p, i) => p.line !== before[i]?.line)) {
        onLines(new Map(after.map((p) => [p.id, p.line])));
      }
    }),
  ];
}

/** gutterShows gives a view's gutter what to draw, and with reveal brings the line the run stands on into sight. */
export function gutterShows(view: EditorView, state: GutterState, reveal: boolean): void {
  const line = state.stand && Math.min(Math.max(state.stand.line, 1), view.state.doc.lines);
  const at = line ? view.state.doc.line(line).from : undefined;
  view.dispatch({
    effects: [
      setGutter.of(state),
      ...(reveal && at !== undefined ? [EditorView.scrollIntoView(at, { y: "center" })] : []),
    ],
    ...(reveal && at !== undefined ? { selection: { anchor: at } } : {}),
  });
}
