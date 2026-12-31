import {
  autocompletion,
  closeBrackets,
  closeBracketsKeymap,
  completionKeymap,
  snippet,
} from "@codemirror/autocomplete";
import { defaultKeymap, indentWithTab } from "@codemirror/commands";
import { ensureSyntaxTree, indentOnInput } from "@codemirror/language";
import { searchKeymap } from "@codemirror/search";
import { Annotation, Compartment, EditorState } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { useEffect, useImperativeHandle, useRef, type Ref } from "react";

import { changeBetween } from "~/lib/text";
import { mongodb, type MongoCatalog } from "./mongodb";
import { templateOf } from "./snippets";
import { sqlHighlighting } from "./theme";
import { createView, shared } from "./view";

/** fromOutside marks a change that came from the query's text, so it is not sent back to it. */
const fromOutside = Annotation.define<boolean>();

/** endsInLineComment reports text whose last line a // comment holds, which would take whatever followed it. */
function endsInLineComment(state: EditorState): boolean {
  const end = state.doc.length;
  const node = ensureSyntaxTree(state, end, 100)?.resolveInner(end, -1);
  return (
    node?.name.includes("comment") === true && state.sliceDoc(node.from, node.from + 2) === "//"
  );
}

/** TypedStage is a stage's text as it was just changed in its editor. */
export interface TypedStage {
  text: string;
  cursor: number;
  endsInLineComment: boolean;
  /** event is CodeMirror's name for the change, by which its history joins what is typed. */
  event: string;
}

export interface StageEditorHandle {
  /** focus puts the cursor at a place in the stage's text, or leaves it where it was. */
  focus(at?: number): void;
  /** fill writes a template over the text from one place to another, the cursor in its first place. */
  fill(template: string, from: number, to: number): void;
}

/**
 * StageEditor is the query editor over one stage's part of the query's text. It keeps no history: undo is the whole
 * text's, whichever stage was changed last.
 */
export function StageEditor({
  ref,
  value,
  label,
  invalid,
  describedBy,
  readOnly,
  catalog,
  before,
  onChange,
  onCursor,
  onUndo,
  onRedo,
  onRun,
  onSave,
}: {
  ref?: Ref<StageEditorHandle>;
  value: string;
  label: string;
  invalid: boolean;
  describedBy?: string;
  readOnly: boolean;
  catalog: MongoCatalog;
  /** before is the statement up to the pipeline, for the completion to know the collection by. */
  before: string;
  /** onChange is what was typed: the text, where its cursor is, and what kind of change it was. */
  onChange: (typed: TypedStage) => void;
  onCursor: (at: number) => void;
  onUndo: () => void;
  onRedo: () => void;
  onRun: (all: boolean) => void;
  onSave: () => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const callbacks = useRef({ onChange, onCursor, onUndo, onRedo, onRun, onSave });
  callbacks.current = { onChange, onCursor, onUndo, onRedo, onRun, onSave };
  const lead = useRef(before);
  lead.current = before;
  const language = useRef(new Compartment());
  const settings = useRef(new Compartment());
  const settled = [
    EditorState.readOnly.of(readOnly),
    EditorView.contentAttributes.of({
      "aria-label": label,
      ...(invalid ? { "aria-invalid": "true" } : {}),
      ...(describedBy ? { "aria-describedby": describedBy } : {}),
    }),
  ];

  useEffect(() => {
    const v = createView(host.current!, value, [
      ...shared,
      indentOnInput(),
      closeBrackets(),
      autocompletion(),
      sqlHighlighting,
      language.current.of(mongodb(catalog, () => lead.current)),
      settings.current.of(settled),
      keymap.of([
        { key: "Mod-z", run: () => (callbacks.current.onUndo(), true), preventDefault: true },
        { key: "Mod-y", run: () => (callbacks.current.onRedo(), true), preventDefault: true },
        { key: "Mod-Shift-z", run: () => (callbacks.current.onRedo(), true), preventDefault: true },
        { key: "Mod-Enter", run: () => (callbacks.current.onRun(false), true) },
        { key: "Mod-Shift-Enter", run: () => (callbacks.current.onRun(true), true) },
        { key: "Mod-s", run: () => (callbacks.current.onSave(), true), preventDefault: true },
        ...closeBracketsKeymap,
        ...defaultKeymap,
        ...searchKeymap,
        ...completionKeymap,
        indentWithTab,
      ]),
      EditorView.updateListener.of((update) => {
        const own = update.transactions.filter(
          (tr) => tr.docChanged && !tr.annotation(fromOutside),
        );
        if (own.length > 0) {
          const event = own.some((tr) => tr.isUserEvent("input.type"))
            ? "input.type"
            : own.some((tr) => tr.isUserEvent("delete"))
              ? "delete"
              : "input";
          callbacks.current.onChange({
            text: update.state.doc.toString(),
            cursor: update.state.selection.main.head,
            endsInLineComment: endsInLineComment(update.state),
            event,
          });
        } else if (update.view.hasFocus && (update.selectionSet || update.focusChanged)) {
          callbacks.current.onCursor(update.state.selection.main.head);
        }
      }),
    ]);
    view.current = v;
    return () => {
      v.destroy();
      view.current = null;
    };
    // The view is made once; what changes after that is applied to it below.
  }, []);

  useEffect(() => {
    const v = view.current;
    const now = v?.state.doc.toString();
    if (v && now !== undefined && now !== value) {
      v.dispatch({ changes: changeBetween(now, value), annotations: fromOutside.of(true) });
    }
  }, [value]);

  useEffect(() => {
    view.current?.dispatch({ effects: settings.current.reconfigure(settled) });
  }, [label, invalid, describedBy, readOnly]);

  useEffect(() => {
    view.current?.dispatch({
      effects: language.current.reconfigure(mongodb(catalog, () => lead.current)),
    });
  }, [catalog]);

  useImperativeHandle(ref, () => ({
    focus(at) {
      const v = view.current;
      if (v) {
        if (at !== undefined) {
          v.dispatch({ selection: { anchor: Math.min(at, v.state.doc.length) } });
        }
        v.focus();
      }
    },
    fill(template, from, to) {
      const v = view.current;
      if (v) {
        v.focus();
        snippet(templateOf(template))(v, null, from, Math.min(to, v.state.doc.length));
      }
    },
  }));

  return <div ref={host} className="stage-editor" />;
}
