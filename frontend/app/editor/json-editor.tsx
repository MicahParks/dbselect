import { closeBrackets, closeBracketsKeymap } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { json } from "@codemirror/lang-json";
import { foldGutter, foldKeymap, indentOnInput } from "@codemirror/language";
import { searchKeymap } from "@codemirror/search";
import { Compartment, EditorState, type Extension } from "@codemirror/state";
import {
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
} from "@codemirror/view";
import { useEffect, useRef } from "react";

import { sameSpot } from "~/lib/text";
import type { JsonError } from "./json";
import { jsonHighlighting } from "./theme";
import { clipMark, common, createView, setErrorMark } from "./view";

interface JsonEditorProps {
  /** value is the text shown; one that differs from the editor's replaces it, as one step to undo. */
  value: string;
  /** onChange makes it an editor; without it the value is only read. Which of the two it is holds from its mount. */
  onChange?: (value: string) => void;
  /** onFormat is the editor's own shortcut, Shift+Alt+F as the SQL editor's, asking its owner to lay the value out. */
  onFormat?: () => void;
  wrap: boolean;
  /** label names the content for a screen reader. */
  label: string;
  /** error is where the value stops being JSON, underlined; one at the very end underlines the last character. */
  error?: JsonError | null;
  autoFocus?: boolean;
}

function wrapping(wrap: boolean): Extension {
  return wrap ? EditorView.lineWrapping : [];
}

/** JsonEditor shows a JSON value highlighted, with a gutter that folds its objects and arrays, to read or to edit. */
export function JsonEditor({
  value,
  onChange,
  onFormat,
  wrap,
  label,
  error,
  autoFocus,
}: JsonEditorProps) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const callbacks = useRef({ onChange, onFormat });
  callbacks.current = { onChange, onFormat };
  const wrapped = useRef(new Compartment());
  /** sent is the texts handed to onChange that have not come back as value: a value among them is an echo. */
  const sent = useRef<string[]>([]);
  const replacing = useRef(false);

  useEffect(() => {
    const reads = callbacks.current.onChange === undefined;
    const extensions: Extension[] = [
      ...common,
      foldGutter(),
      jsonHighlighting,
      json(),
      wrapped.current.of(wrapping(wrap)),
      EditorView.contentAttributes.of(
        reads ? { "aria-label": label, "aria-readonly": "true" } : { "aria-label": label },
      ),
    ];
    if (reads) {
      // Read-only keeps the caret, so the keyboard still moves, selects, searches, and folds.
      extensions.push(
        EditorState.readOnly.of(true),
        keymap.of([...defaultKeymap, ...searchKeymap, ...foldKeymap]),
      );
    } else {
      extensions.push(
        highlightActiveLineGutter(),
        history(),
        indentOnInput(),
        closeBrackets(),
        highlightActiveLine(),
        keymap.of([
          { key: "Shift-Alt-f", run: () => (callbacks.current.onFormat?.(), true) },
          ...closeBracketsKeymap,
          ...defaultKeymap,
          ...searchKeymap,
          ...historyKeymap,
          ...foldKeymap,
          indentWithTab,
        ]),
        EditorView.updateListener.of((update) => {
          if (update.docChanged && !replacing.current) {
            const text = update.state.doc.toString();
            sent.current.push(text);
            callbacks.current.onChange?.(text);
          }
        }),
      );
    }
    const v = createView(host.current!, value, extensions);
    view.current = v;
    if (autoFocus) {
      v.focus();
    }
    return () => {
      v.destroy();
      view.current = null;
    };
    // The mount reads the first props; the effects below apply the later ones.
  }, []);

  useEffect(() => {
    const v = view.current;
    if (!v) {
      return;
    }
    // Typing may run ahead of the owner's state: a value the editor sent is behind it, and is never put back.
    const echo = sent.current.indexOf(value);
    if (echo >= 0) {
      sent.current.splice(0, echo + 1);
      return;
    }
    sent.current = [];
    const text = v.state.doc.toString();
    if (text === value) {
      return;
    }
    // A value laid out again keeps the cursor after the same characters; another value starts at its top.
    const head = v.state.readOnly ? 0 : sameSpot(text, value, v.state.selection.main.head);
    replacing.current = true;
    v.dispatch({
      changes: { from: 0, to: text.length, insert: value },
      selection: { anchor: head },
      scrollIntoView: true,
      userEvent: "input.format",
    });
    replacing.current = false;
  }, [value]);

  useEffect(() => {
    view.current?.dispatch({ effects: wrapped.current.reconfigure(wrapping(wrap)) });
  }, [wrap]);

  useEffect(() => {
    const v = view.current;
    if (!v) {
      return;
    }
    const mark = error && {
      from: error.to > error.from ? error.from : error.from - 1,
      to: Math.max(error.to, error.from),
    };
    v.dispatch({ effects: setErrorMark.of(clipMark(v, mark && mark.from >= 0 ? mark : null)) });
  }, [error, value]);

  return <div ref={host} className="json-editor" />;
}
