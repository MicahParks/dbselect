import { bracketMatching } from "@codemirror/language";
import { highlightSelectionMatches, search } from "@codemirror/search";
import { EditorState, StateEffect, StateField, type Extension, type Text } from "@codemirror/state";
import {
  Decoration,
  drawSelection,
  EditorView,
  lineNumbers,
  type DecorationSet,
} from "@codemirror/view";

import { theme } from "./theme";

/** ErrorMark is the text an error is about, underlined until the text changes. */
export interface ErrorMark {
  from: number;
  to: number;
}

export const setErrorMark = StateEffect.define<ErrorMark | null>();

function errorDecorations(doc: Text, mark: ErrorMark): DecorationSet {
  const first = doc.lineAt(mark.from).number;
  const last = doc.lineAt(mark.to).number;
  const ranges = [];
  for (let n = first; n <= last; n++) {
    ranges.push(Decoration.line({ class: "cm-error-line" }).range(doc.line(n).from));
  }
  if (first === last) {
    ranges.push(Decoration.mark({ class: "cm-error-mark" }).range(mark.from, mark.to));
  }
  return Decoration.set(ranges, true);
}

const errorField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(marks, tr) {
    let next = marks.map(tr.changes);
    for (const effect of tr.effects) {
      if (effect.is(setErrorMark)) {
        next = effect.value ? errorDecorations(tr.state.doc, effect.value) : Decoration.none;
      }
    }
    if (tr.docChanged && next.size > 0 && !tr.effects.some((e) => e.is(setErrorMark))) {
      next = Decoration.none;
    }
    return next;
  },
  provide: (f) => EditorView.decorations.from(f),
});

/** clipMark is mark kept inside the view's text, or null when nothing of it is left to underline. */
export function clipMark(view: EditorView, mark: ErrorMark | null | undefined): ErrorMark | null {
  if (!mark) {
    return null;
  }
  const length = view.state.doc.length;
  const clipped = { from: Math.min(mark.from, length), to: Math.min(mark.to, length) };
  return clipped.to > clipped.from ? clipped : null;
}

const phrases = EditorState.phrases.of({
  next: "Next",
  previous: "Previous",
  all: "All",
  "match case": "Match case",
  regexp: "Regexp",
  "by word": "By word",
  replace: "Replace",
  "replace all": "Replace all",
  close: "Close",
});

/** shared is what every editor has: the selection, the search panel along the top, the error's underline, the theme. */
export const shared: Extension[] = [
  drawSelection(),
  bracketMatching(),
  highlightSelectionMatches(),
  search({ top: true }),
  phrases,
  EditorView.contentAttributes.of({ tabindex: "0" }),
  errorField,
  theme,
];

/** common is what the SQL and the JSON editor share: the gutter beside it. */
export const common: Extension[] = [lineNumbers(), ...shared];

/** createView mounts an editor on doc in host. */
export function createView(host: HTMLElement, doc: string, extensions: Extension[]): EditorView {
  // The host may be slotted into a Web Awesome shadow root, which CodeMirror would otherwise pick as its style
  // root; slotted light DOM is styled by the document, so the styles must mount there.
  return new EditorView({
    state: EditorState.create({ doc, extensions }),
    parent: host,
    root: document,
  });
}
